package network

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
)

type PBPatch struct {
	Op       string          `json:"op"`
	Path     string          `json:"path"`
	Value    json.RawMessage `json:"value,omitempty"`
	Selector *PBSelector     `json:"selector,omitempty"`
}

type PBSelector struct {
	Collection string          `json:"collection"`
	Field      string          `json:"field"`
	Equals     json.RawMessage `json:"equals"`
}

func pointerTokens(path string) ([]string, error) {
	if !strings.HasPrefix(path, "/") {
		return nil, fmt.Errorf("a non-root JSON Pointer is required")
	}
	parts := strings.Split(path[1:], "/")
	for i, p := range parts {
		for j := 0; j < len(p); j++ {
			if p[j] == '~' {
				if j+1 == len(p) || (p[j+1] != '0' && p[j+1] != '1') {
					return nil, fmt.Errorf("invalid pointer escape")
				}
				j++
			}
		}
		parts[i] = strings.ReplaceAll(strings.ReplaceAll(p, "~1", "/"), "~0", "~")
	}
	return parts, nil
}

func validatePatches(patches []PBPatch) error {
	if len(patches) == 0 || len(patches) > 256 {
		return fmt.Errorf("PB patch requires 1..256 operations")
	}
	for _, p := range patches {
		if _, e := pointerTokens(p.Path); e != nil {
			return e
		}
		if p.Selector != nil {
			if e := validatePBSelector(p); e != nil {
				return e
			}
		}
		switch p.Op {
		case "inject_feed_item", "inject_story_item":
			if len(p.Value) == 0 || p.Selector != nil || len(strings.Split(p.Path, "/")) != 4 || !strings.HasPrefix(p.Path, "/data/items/") || !json.Valid(p.Value) {
				return fmt.Errorf("feed or Story injection requires /data/items/index and an item value")
			}
		case "assert_no_view_ad":
			if p.Path != "/cm" || len(p.Value) > 0 || p.Selector != nil {
				return fmt.Errorf("View ad guard requires /cm and no value or selector")
			}
		case "assert_no_feed_ad":
			if len(p.Value) > 0 || p.Selector != nil || len(strings.Split(p.Path, "/")) != 4 || !strings.HasPrefix(p.Path, "/data/items/") {
				return fmt.Errorf("Feed ad guard requires /data/items/index and no value or selector")
			}
		case "assert_unset":
			if p.Path == "" || len(p.Value) > 0 || p.Selector != nil {
				return fmt.Errorf("unset guard requires field path without value or selector")
			}
		case "remove":
			if len(p.Value) > 0 {
				return fmt.Errorf("remove has no value")
			}
		case "add", "replace", "test":
			if !json.Valid(p.Value) || bytes.Equal(bytes.TrimSpace(p.Value), []byte("null")) {
				return fmt.Errorf("%s needs a non-null value; use remove to clear", p.Op)
			}
		default:
			return fmt.Errorf("unsupported PB patch operation")
		}
	}
	return nil
}

// unaryPayload requires exactly one complete message; it never flattens streams.
func unaryPayload(wire []byte, encoding string) ([]byte, byte, error) {
	if len(wire) < 5 || wire[0] > 1 {
		return nil, 0, fmt.Errorf("invalid unary gRPC frame")
	}
	n := int(binary.BigEndian.Uint32(wire[1:5]))
	if n > MaxMessage || n != len(wire)-5 {
		return nil, 0, fmt.Errorf("unary gRPC length mismatch or multiple frames")
	}
	body := wire[5:]
	if wire[0] == 1 {
		if encoding != "gzip" {
			return nil, 0, fmt.Errorf("unsupported gRPC compression")
		}
		z, e := gzip.NewReader(bytes.NewReader(body))
		if e != nil {
			return nil, 0, e
		}
		defer z.Close()
		body, e = io.ReadAll(io.LimitReader(z, MaxMessage+1))
		if e != nil {
			return nil, 0, e
		}
		if len(body) > MaxMessage {
			return nil, 0, fmt.Errorf("decompressed message exceeds limit")
		}
	}
	return body, wire[0], nil
}

func (r *Registry) PatchUnary(method string, wire []byte, encoding string, patches []PBPatch) ([]byte, error) {
	if e := validatePatches(patches); e != nil {
		return nil, e
	}
	streaming, e := r.Streaming(method)
	if e != nil {
		return nil, e
	}
	if streaming {
		return nil, fmt.Errorf("PB patches require unary RPC")
	}
	body, flag, e := unaryPayload(wire, encoding)
	if e != nil {
		return nil, e
	}
	msg, e := r.message(method, false)
	if e != nil {
		return nil, e
	}
	if e = (proto.UnmarshalOptions{Resolver: r.Types}).Unmarshal(body, msg); e != nil {
		return nil, e
	}
	for _, p := range patches {
		if p.Op == "assert_unset" {
			parts, _ := pointerTokens(p.Path)
			if e = r.assertUnset(msg.ProtoReflect(), parts); e != nil {
				return nil, fmt.Errorf("assert_unset %s: %w", p.Path, e)
			}
		}
		if p.Op == "assert_no_view_ad" {
			if method != "/bilibili.app.viewunite.v1.View/View" {
				return nil, fmt.Errorf("View ad guard requires View/View")
			}
			if e = r.assertNoViewAd(msg.ProtoReflect()); e != nil {
				return nil, e
			}
		}
	}
	// This fresh message is isolated from upstream bytes. Untouched messages,
	// unknown fields and opaque Any payloads stay in protobuf representation.
	for _, p := range patches {
		if p.Op == "assert_no_feed_ad" || p.Op == "inject_feed_item" {
			return nil, fmt.Errorf("Feed JSON guard cannot apply to PB")
		}
		if p.Op == "assert_no_view_ad" || p.Op == "assert_unset" {
			continue
		}
		parts, _ := pointerTokens(p.Path)
		if p.Selector != nil {
			parts, e = r.resolvePBSelector(msg, p, parts)
			if e != nil {
				return nil, fmt.Errorf("%s %s: %w", p.Op, p.Path, e)
			}
		}
		if e = r.patchMessage(msg, parts, p); e != nil {
			return nil, fmt.Errorf("%s %s: %w", p.Op, p.Path, e)
		}
	}
	body, e = proto.Marshal(msg)
	if e != nil {
		return nil, e
	}
	if len(body) > MaxMessage {
		return nil, fmt.Errorf("patched message exceeds limit")
	}
	if flag == 1 {
		var b bytes.Buffer
		z := gzip.NewWriter(&b)
		if _, e = z.Write(body); e != nil {
			return nil, e
		}
		if e = z.Close(); e != nil {
			return nil, e
		}
		body = b.Bytes()
	}
	if len(body) > MaxMessage {
		return nil, fmt.Errorf("patched frame exceeds limit")
	}
	result := make([]byte, 5, len(body)+5)
	result[0] = flag
	binary.BigEndian.PutUint32(result[1:], uint32(len(body)))
	return append(result, body...), nil
}

// Only seed a controlled under-player fixture when the current View response
// has no competing ad. Unknown Any payloads fail closed.
func (r *Registry) assertNoViewAd(view protoreflect.Message) error {
	cmField := view.Descriptor().Fields().ByJSONName("cm")
	if cmField == nil || cmField.Message() == nil {
		return fmt.Errorf("View CM field is unavailable")
	}
	if !view.Has(cmField) {
		return nil
	}
	cm := view.Get(cmField).Message()
	for _, name := range []string{"cmUnderPlayer", "cmHalfPanel"} {
		f := cm.Descriptor().Fields().ByJSONName(name)
		if f != nil && cm.Has(f) {
			return fmt.Errorf("View already has %s", name)
		}
	}
	if f := cm.Descriptor().Fields().ByJSONName("sourceContent"); f != nil && f.IsList() && cm.Get(f).List().Len() > 0 {
		return fmt.Errorf("View already has legacy sourceContent")
	}
	items := cm.Descriptor().Fields().ByJSONName("sourceContentItem")
	if items == nil || !items.IsList() {
		return fmt.Errorf("View sourceContentItem field is unavailable")
	}
	for i, list := 0, cm.Get(items).List(); i < list.Len(); i++ {
		item := list.Get(i).Message()
		field := item.Descriptor().Fields().ByJSONName("sourceContent")
		if field == nil || !item.Has(field) {
			continue
		}
		any := item.Get(field).Message()
		urlField := any.Descriptor().Fields().ByName("type_url")
		valueField := any.Descriptor().Fields().ByName("value")
		if urlField == nil || valueField == nil {
			return fmt.Errorf("View sourceContent Any cannot be inspected")
		}
		t, e := r.Types.FindMessageByURL(any.Get(urlField).String())
		if e != nil {
			return fmt.Errorf("View sourceContent Any type unavailable: %w", e)
		}
		child := t.New()
		if e = (proto.UnmarshalOptions{Resolver: r.Types}).Unmarshal(any.Get(valueField).Bytes(), child.Interface()); e != nil {
			return fmt.Errorf("View sourceContent Any invalid: %w", e)
		}
		ad := child.Descriptor().Fields().ByJSONName("adContent")
		if ad == nil || child.Has(ad) {
			return fmt.Errorf("View already has an ad or sourceContent type is unsupported")
		}
	}
	return nil
}

func (r *Registry) patchMessage(m protoreflect.Message, parts []string, p PBPatch) error {
	if len(parts) == 0 {
		return fmt.Errorf("missing field")
	}
	if m.Descriptor().FullName() == "google.protobuf.Any" {
		if parts[0] == "@type" {
			return fmt.Errorf("Any type identity cannot be patched")
		}
		fs := m.Descriptor().Fields()
		typeField, valueField := fs.ByNumber(1), fs.ByNumber(2)
		t, e := r.Types.FindMessageByURL(m.Get(typeField).String())
		if e != nil {
			return fmt.Errorf("Any type unavailable: %w", e)
		}
		child := t.New()
		if e = (proto.UnmarshalOptions{Resolver: r.Types}).Unmarshal(m.Get(valueField).Bytes(), child.Interface()); e != nil {
			return e
		}
		if e = r.patchMessage(child, parts, p); e != nil {
			return e
		}
		b, e := proto.Marshal(child.Interface())
		if e != nil {
			return e
		}
		m.Set(valueField, protoreflect.ValueOfBytes(b))
		return nil
	}
	fs := m.Descriptor().Fields()
	f := fs.ByJSONName(parts[0])
	if f == nil {
		f = fs.ByName(protoreflect.Name(parts[0]))
	}
	if f == nil {
		return fmt.Errorf("unknown field %q", parts[0])
	}
	if len(parts) == 1 {
		exists := !f.HasPresence() || m.Has(f)
		if p.Op != "add" && !exists {
			return fmt.Errorf("field absent")
		}
		if p.Op == "remove" {
			m.Clear(f)
			return nil
		}
		value, e := r.fieldValue(m, f, p.Value)
		if e != nil {
			return e
		}
		if p.Op == "test" {
			a := m.New()
			if m.Has(f) || !f.HasPresence() {
				a.Set(f, m.Get(f))
			}
			b := m.New()
			b.Set(f, value)
			if !proto.Equal(a.Interface(), b.Interface()) {
				return fmt.Errorf("patch precondition failed")
			}
			return nil
		}
		if o := f.ContainingOneof(); o != nil {
			if other := m.WhichOneof(o); other != nil && other != f {
				return fmt.Errorf("clear the active oneof member before selecting another")
			}
		}
		m.Set(f, value)
		return nil
	}
	if f.IsList() {
		return r.patchList(m, f, parts[1:], p)
	}
	if f.IsMap() {
		return r.patchMap(m, f, parts[1:], p)
	}
	if f.Message() == nil {
		return fmt.Errorf("field parent is not a message")
	}
	if !m.Has(f) {
		if p.Op != "add" {
			return fmt.Errorf("missing message parent")
		}
		m.Mutable(f)
	}
	return r.patchMessage(m.Mutable(f).Message(), parts[1:], p)
}

// Parse only the explicitly replaced field; never reparse its sibling fields.
func (r *Registry) fieldValue(m protoreflect.Message, f protoreflect.FieldDescriptor, raw json.RawMessage) (protoreflect.Value, error) {
	holder := dynamicpb.NewMessage(m.Descriptor())
	body, e := json.Marshal(map[string]json.RawMessage{f.JSONName(): raw})
	if e != nil {
		return protoreflect.Value{}, e
	}
	if e = (protojson.UnmarshalOptions{Resolver: r.Types, DiscardUnknown: false}).Unmarshal(body, holder); e != nil {
		return protoreflect.Value{}, e
	}
	return holder.Get(f), nil
}

func listIndex(s string, length int, add bool) (int, error) {
	if s == "-" && add {
		return length, nil
	}
	if s == "" || (len(s) > 1 && s[0] == '0') {
		return 0, fmt.Errorf("invalid list index")
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("invalid list index")
		}
	}
	n, e := strconv.Atoi(s)
	if e != nil || n < 0 || n > length || (!add && n == length) {
		return 0, fmt.Errorf("list index out of range")
	}
	return n, nil
}
func (r *Registry) patchList(m protoreflect.Message, f protoreflect.FieldDescriptor, parts []string, p PBPatch) error {
	list := m.Mutable(f).List()
	i, e := listIndex(parts[0], list.Len(), len(parts) == 1 && p.Op == "add")
	if e != nil {
		return e
	}
	if len(parts) > 1 {
		if f.Message() == nil {
			return fmt.Errorf("list item is not a message")
		}
		return r.patchMessage(list.Get(i).Message(), parts[1:], p)
	}
	if p.Op == "remove" {
		for j := i; j < list.Len()-1; j++ {
			list.Set(j, list.Get(j+1))
		}
		list.Truncate(list.Len() - 1)
		return nil
	}
	v, e := r.fieldValue(m, f, append(append([]byte{'['}, p.Value...), ']'))
	if e != nil {
		return e
	}
	item := v.List().Get(0)
	if p.Op == "test" {
		if !list.Get(i).Equal(item) {
			return fmt.Errorf("patch precondition failed")
		}
		return nil
	}
	if p.Op == "add" {
		list.Append(item)
		for j := list.Len() - 1; j > i; j-- {
			list.Set(j, list.Get(j-1))
		}
	}
	list.Set(i, item)
	return nil
}
func (r *Registry) patchMap(m protoreflect.Message, f protoreflect.FieldDescriptor, parts []string, p PBPatch) error {
	key, e := mapKey(f.MapKey(), parts[0])
	if e != nil {
		return e
	}
	target := m.Mutable(f).Map()
	if p.Op != "add" || len(parts) > 1 {
		if !target.Has(key) {
			return fmt.Errorf("map key absent")
		}
	}
	if len(parts) > 1 {
		if f.MapValue().Message() == nil {
			return fmt.Errorf("map value is not a message")
		}
		return r.patchMessage(target.Mutable(key).Message(), parts[1:], p)
	}
	if p.Op == "remove" {
		target.Clear(key)
		return nil
	}
	object, _ := json.Marshal(map[string]json.RawMessage{parts[0]: p.Value})
	v, e := r.fieldValue(m, f, object)
	if e != nil {
		return e
	}
	value := v.Map().Get(key)
	if p.Op == "test" {
		if !target.Get(key).Equal(value) {
			return fmt.Errorf("patch precondition failed")
		}
		return nil
	}
	target.Set(key, value)
	return nil
}

func mapKey(f protoreflect.FieldDescriptor, raw string) (protoreflect.MapKey, error) {
	switch f.Kind() {
	case protoreflect.StringKind:
		return protoreflect.ValueOfString(raw).MapKey(), nil
	case protoreflect.BoolKind:
		if raw == "true" {
			return protoreflect.ValueOfBool(true).MapKey(), nil
		}
		if raw == "false" {
			return protoreflect.ValueOfBool(false).MapKey(), nil
		}
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		if n, e := strconv.ParseInt(raw, 10, 32); e == nil && strconv.FormatInt(n, 10) == raw {
			return protoreflect.ValueOfInt32(int32(n)).MapKey(), nil
		}
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		if n, e := strconv.ParseInt(raw, 10, 64); e == nil && strconv.FormatInt(n, 10) == raw {
			return protoreflect.ValueOfInt64(n).MapKey(), nil
		}
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		if n, e := strconv.ParseUint(raw, 10, 32); e == nil && strconv.FormatUint(n, 10) == raw {
			return protoreflect.ValueOfUint32(uint32(n)).MapKey(), nil
		}
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		if n, e := strconv.ParseUint(raw, 10, 64); e == nil && strconv.FormatUint(n, 10) == raw {
			return protoreflect.ValueOfUint64(n).MapKey(), nil
		}
	}
	return protoreflect.MapKey{}, fmt.Errorf("invalid canonical map key %q", raw)
}

// Verify a live field is unoccupied without creating missing parents or decoding
// unrelated Any values. Scalar defaults do not establish absence.
func (r *Registry) assertUnset(m protoreflect.Message, parts []string) error {
	if len(parts) == 0 {
		return fmt.Errorf("field path required")
	}
	if m.Descriptor().FullName() == "google.protobuf.Any" {
		fs := m.Descriptor().Fields()
		url := m.Get(fs.ByName("type_url")).String()
		if url == "" {
			return fmt.Errorf("cannot traverse untyped Any")
		}
		typ, err := r.Types.FindMessageByURL(url)
		if err != nil {
			return err
		}
		child := typ.New()
		if err = (proto.UnmarshalOptions{Resolver: r.Types}).Unmarshal(m.Get(fs.ByName("value")).Bytes(), child.Interface()); err != nil {
			return err
		}
		return r.assertUnset(child, parts)
	}
	fields := m.Descriptor().Fields()
	f := fields.ByJSONName(parts[0])
	if f == nil {
		f = fields.ByName(protoreflect.Name(parts[0]))
	}
	if f == nil {
		return fmt.Errorf("unknown field %q", parts[0])
	}
	if len(parts) == 1 {
		if f.IsList() {
			if m.Get(f).List().Len() == 0 {
				return nil
			}
			return fmt.Errorf("list occupied")
		}
		if f.IsMap() {
			if m.Get(f).Map().Len() == 0 {
				return nil
			}
			return fmt.Errorf("map occupied")
		}
		if !f.HasPresence() {
			return fmt.Errorf("scalar without presence requires an explicit value test")
		}
		if m.Has(f) {
			return fmt.Errorf("field occupied")
		}
		return nil
	}
	if f.IsList() {
		index, err := strconv.Atoi(parts[1])
		list := m.Get(f).List()
		if err != nil || index < 0 || index >= list.Len() || f.Message() == nil {
			return fmt.Errorf("invalid message-list slot")
		}
		return r.assertUnset(list.Get(index).Message(), parts[2:])
	}
	if f.IsMap() || f.Message() == nil {
		return fmt.Errorf("parent is not a message")
	}
	if !m.Has(f) {
		return r.assertUnset(dynamicpb.NewMessage(f.Message()).ProtoReflect(), parts[1:])
	}
	return r.assertUnset(m.Get(f).Message(), parts[1:])
}
