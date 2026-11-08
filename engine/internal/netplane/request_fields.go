package netplane

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"sort"
	"strconv"
	"time"

	"dev.vilox/engine/internal/digest"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
)

type requestField struct {
	tokens   []string
	expected any
}
type requestArray struct {
	tokens   []string
	minItems int64
	fields   []requestField
}
type requestMatcher struct {
	fields      []requestField
	arrays      []requestArray
	message     protoreflect.MessageDescriptor
	specificity int
}

func compileRequestMatcher(rule Rule, schemas *Schemas) (*requestMatcher, error) {
	if rule.RequestBody == nil {
		return nil, nil
	}
	m := &requestMatcher{}
	if rule.RequestBody.MessageType != "" {
		if schemas == nil {
			return nil, errors.New("REQUEST_SCHEMA_REQUIRED")
		}
		desc, err := schemas.Files.FindDescriptorByName(protoreflect.FullName(rule.RequestBody.MessageType))
		if err != nil {
			return nil, err
		}
		var ok bool
		m.message, ok = desc.(protoreflect.MessageDescriptor)
		if !ok {
			return nil, errors.New("REQUEST_MESSAGE_TYPE_REQUIRED")
		}
	}
	if len(rule.RequestBody.Fields) != 0 {
		fields, err := compileRequestFields(rule.RequestBody.Fields)
		if err != nil {
			return nil, err
		}
		if m.message != nil {
			for _, field := range fields {
				if err = validateProtoFieldPath(m.message, field.tokens); err != nil {
					return nil, err
				}
			}
		}
		m.fields = fields
		m.specificity = len(fields) * 2
	}
	for _, array := range rule.RequestBody.Arrays {
		tokens, err := pointerTokens(array.Path)
		if err != nil {
			return nil, err
		}
		fields, err := compileRequestFields(array.Fields)
		if err != nil {
			return nil, err
		}
		if m.message != nil {
			fd, collection, err := protoPathDescriptor(m.message, tokens)
			if err != nil {
				return nil, err
			}
			if fd == nil || !collection || !fd.IsList() || fd.IsMap() {
				return nil, errors.New("REQUEST_FIELD_ARRAY_REQUIRED")
			}
			for _, field := range fields {
				if fd.Message() != nil {
					if err = validateProtoFieldPath(fd.Message(), field.tokens); err != nil {
						return nil, err
					}
				} else if len(field.tokens) != 0 {
					return nil, errors.New("REQUEST_FIELD_NOT_A_MESSAGE")
				}
			}
		}
		m.arrays = append(m.arrays, requestArray{tokens: tokens, minItems: array.MinItems, fields: fields})
		// Specificity describes the declaration, never the observed batch size.
		m.specificity += (1 + len(fields)) * 2
	}
	return m, nil
}

func compileRequestFields(raw json.RawMessage) ([]requestField, error) {
	value, err := strictJSON(raw)
	if err != nil {
		return nil, err
	}
	fields, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("REQUEST_FIELDS_REQUIRED")
	}
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	compiled := make([]requestField, 0, len(fields))
	for _, key := range keys {
		tokens, err := pointerTokens(key)
		if err != nil {
			return nil, err
		}
		compiled = append(compiled, requestField{tokens: tokens, expected: fields[key]})
	}
	return compiled, nil
}

// Paths use canonical protobuf field names. Getter defaults (including an empty
// pagination cursor) come from the descriptor, not guessed business defaults.
func validateProtoFieldPath(md protoreflect.MessageDescriptor, tokens []string) error {
	fd, collection, err := protoPathDescriptor(md, tokens)
	if err != nil {
		return err
	}
	if fd == nil || collection || fd.Message() != nil {
		return errors.New("REQUEST_FIELD_SCALAR_REQUIRED")
	}
	return nil
}

// collection distinguishes a repeated/map field itself from an indexed element.
func protoPathDescriptor(md protoreflect.MessageDescriptor, tokens []string) (protoreflect.FieldDescriptor, bool, error) {
	for len(tokens) > 0 {
		fd := md.Fields().ByName(protoreflect.Name(tokens[0]))
		if fd == nil {
			return nil, false, errors.New("REQUEST_FIELD_UNKNOWN")
		}
		tokens = tokens[1:]
		if len(tokens) == 0 {
			return fd, fd.IsList() || fd.IsMap(), nil
		}
		if fd.IsList() || fd.IsMap() {
			tokens = tokens[1:]
			if fd.IsMap() {
				fd = fd.MapValue()
			}
		}
		if len(tokens) == 0 {
			return fd, false, nil
		}
		md = fd.Message()
		if md == nil {
			return nil, false, errors.New("REQUEST_FIELD_NOT_A_MESSAGE")
		}
	}
	return nil, false, nil
}

func protobufScalar(value protoreflect.Value, fd protoreflect.FieldDescriptor) any {
	switch fd.Kind() {
	case protoreflect.BoolKind:
		return value.Bool()
	case protoreflect.StringKind:
		return value.String()
	case protoreflect.BytesKind:
		return base64.StdEncoding.EncodeToString(value.Bytes())
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		return strconv.FormatInt(value.Int(), 10)
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return strconv.FormatUint(value.Uint(), 10)
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		return json.Number(strconv.FormatInt(value.Int(), 10))
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		return json.Number(strconv.FormatUint(value.Uint(), 10))
	case protoreflect.EnumKind:
		if named := fd.Enum().Values().ByNumber(value.Enum()); named != nil {
			return string(named.Name())
		}
		return json.Number(strconv.FormatInt(int64(value.Enum()), 10))
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		v := value.Float()
		if math.IsNaN(v) {
			return "NaN"
		}
		if math.IsInf(v, 1) {
			return "Infinity"
		}
		if math.IsInf(v, -1) {
			return "-Infinity"
		}
		bits := 64
		if fd.Kind() == protoreflect.FloatKind {
			bits = 32
		}
		return json.Number(strconv.FormatFloat(v, 'g', -1, bits))
	}
	return nil
}

func protobufField(message protoreflect.Message, tokens []string) (any, bool) {
	value, fd, collection, found := protobufPath(message, tokens)
	if !found || collection {
		return nil, false
	}
	return protobufScalar(value, fd), true
}

func protobufPath(message protoreflect.Message, tokens []string) (protoreflect.Value, protoreflect.FieldDescriptor, bool, bool) {
	for len(tokens) > 0 {
		fd := message.Descriptor().Fields().ByName(protoreflect.Name(tokens[0]))
		if fd == nil {
			return protoreflect.Value{}, nil, false, false
		}
		tokens = tokens[1:]
		value := message.Get(fd)
		if len(tokens) == 0 {
			return value, fd, fd.IsList() || fd.IsMap(), true
		}
		if fd.IsList() {
			index, err := arrayIndex(tokens[0], value.List().Len(), false)
			if err != nil {
				return protoreflect.Value{}, nil, false, false
			}
			value = value.List().Get(index)
			tokens = tokens[1:]
		} else if fd.IsMap() {
			key := tokens[0]
			tokens = tokens[1:]
			var mk protoreflect.MapKey
			switch fd.MapKey().Kind() {
			case protoreflect.StringKind:
				mk = protoreflect.ValueOfString(key).MapKey()
			case protoreflect.BoolKind:
				if key != "true" && key != "false" {
					return protoreflect.Value{}, nil, false, false
				}
				mk = protoreflect.ValueOfBool(key == "true").MapKey()
			case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
				n, err := strconv.ParseInt(key, 10, 32)
				if err != nil || strconv.FormatInt(n, 10) != key {
					return protoreflect.Value{}, nil, false, false
				}
				mk = protoreflect.ValueOfInt32(int32(n)).MapKey()
			case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
				n, err := strconv.ParseInt(key, 10, 64)
				if err != nil || strconv.FormatInt(n, 10) != key {
					return protoreflect.Value{}, nil, false, false
				}
				mk = protoreflect.ValueOfInt64(n).MapKey()
			case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
				n, err := strconv.ParseUint(key, 10, 32)
				if err != nil || strconv.FormatUint(n, 10) != key {
					return protoreflect.Value{}, nil, false, false
				}
				mk = protoreflect.ValueOfUint32(uint32(n)).MapKey()
			default:
				n, err := strconv.ParseUint(key, 10, 64)
				if err != nil || strconv.FormatUint(n, 10) != key {
					return protoreflect.Value{}, nil, false, false
				}
				mk = protoreflect.ValueOfUint64(n).MapKey()
			}
			if !value.Map().Has(mk) {
				return protoreflect.Value{}, nil, false, false
			}
			value = value.Map().Get(mk)
			fd = fd.MapValue()
		}
		if len(tokens) == 0 {
			return value, fd, false, true
		}
		if fd.Message() == nil {
			return protoreflect.Value{}, nil, false, false
		}
		message = value.Message()
	}
	return protoreflect.Value{}, nil, false, false
}

func matchRequestFields(fields []requestField, decoded any) (bool, error) {
	for _, field := range fields {
		var actual any
		var found bool
		var err error
		if message, ok := decoded.(protoreflect.Message); ok {
			actual, found = protobufField(message, field.tokens)
		} else {
			actual, found, err = readJSONField(decoded, field.tokens)
		}
		if err != nil {
			return false, err
		}
		if !found {
			return false, nil
		}
		equal, err := jsonEqual(actual, field.expected)
		if err != nil || !equal {
			return false, err
		}
	}
	return true, nil
}

func (array *requestArray) matches(decoded any) (bool, error) {
	if message, ok := decoded.(protoreflect.Message); ok {
		value, fd, collection, found := protobufPath(message, array.tokens)
		if !found || !collection || !fd.IsList() || fd.IsMap() {
			return false, nil
		}
		items := value.List()
		if int64(items.Len()) < array.minItems {
			return false, nil
		}
		for i := 0; i < items.Len(); i++ {
			var item any
			if fd.Message() != nil {
				item = items.Get(i).Message()
			} else {
				item = protobufScalar(items.Get(i), fd)
			}
			matched, err := matchRequestFields(array.fields, item)
			if err != nil || !matched {
				return false, err
			}
		}
		return true, nil
	}
	value, found, err := readJSONField(decoded, array.tokens)
	if err != nil || !found {
		return false, err
	}
	items, ok := value.([]any)
	if !ok || int64(len(items)) < array.minItems {
		return false, nil
	}
	for _, item := range items {
		matched, err := matchRequestFields(array.fields, item)
		if err != nil || !matched {
			return false, err
		}
	}
	return true, nil
}

func (m *requestMatcher) matches(decoded any) (bool, error) {
	matched, err := matchRequestFields(m.fields, decoded)
	if err != nil || !matched {
		return false, err
	}
	for i := range m.arrays {
		matched, err = m.arrays[i].matches(decoded)
		if err != nil || !matched {
			return false, err
		}
	}
	return true, nil
}

func (p *rulePlan) needsRequestBody(match *requestMatch) bool {
	if !p.requestBody {
		return false
	}
	for _, rule := range p.rules {
		if rule.RequestBody != nil || rule.RequestBodySHA256 != "" {
			if matched, _ := ruleMatch(rule, match); matched {
				return true
			}
		}
	}
	return false
}

func (record *flowCapture) originalRequest() io.Reader {
	if record.matchedRequest != nil {
		return record.matchedRequest.replay(record.requestBody)
	}
	return record.requestBody
}

func (record *flowCapture) matchRequest(ctx context.Context, plan *rulePlan, w http.ResponseWriter, match *requestMatch) (*Rule, error) {
	controller := http.NewResponseController(w)
	if err := controller.SetReadDeadline(time.Time{}); err != nil {
		return nil, err
	}
	stopped := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { _ = controller.SetReadDeadline(time.Now()); close(stopped) })
	defer func() {
		if !stop() {
			<-stopped
		}
		_ = controller.SetReadDeadline(time.Time{})
	}()
	input, err := record.scope.read(ctx, record.requestBody)
	record.matchedRequest = input
	if err != nil {
		return nil, err
	}
	return plan.selectBody(ctx, match, record.scope, input.buffer.Bytes())
}

func (p *rulePlan) selectBody(ctx context.Context, match *requestMatch, scope *rewriteScope, raw []byte) (*Rule, error) {
	r := match.request
	var body []byte
	var bodyReady bool
	var wireHash string
	var err error
	decoded := map[protoreflect.MessageDescriptor]any{}
	var selected *Rule
	best := -1
	for i := range p.rules {
		rule := &p.rules[i]
		matched, score := ruleMatch(*rule, match)
		if !matched {
			continue
		}
		if rule.RequestBodySHA256 != "" {
			if wireHash == "" {
				wireHash = digest.Hash(raw)
			}
			if rule.RequestBodySHA256 != wireHash {
				continue
			}
			score += 2
		}
		matcher := p.compiled[rule.ID].request
		if matcher != nil {
			if !bodyReady {
				body, err = scope.decode(ctx, raw, r.Header.Get("Content-Encoding"))
				if err != nil {
					return nil, err
				}
				if grpcMediaType(r.Header.Get("Content-Type")) {
					body, err = scope.decodeUnary(ctx, body, r.Header.Get("Grpc-Encoding"))
					if err != nil {
						return nil, err
					}
				}
				bodyReady = true
			}
			value, ok := decoded[matcher.message]
			if !ok {
				charge := len(body)*32 + 4096
				if matcher.message == nil {
					charge, err = jsonScratchBound(body)
					if err != nil {
						return nil, err
					}
				}
				release, err := scope.scratch(charge)
				if err != nil {
					return nil, err
				}
				defer release()
				if matcher.message != nil {
					message := dynamicpb.NewMessage(matcher.message)
					if err = (proto.UnmarshalOptions{RecursionLimit: 128}).Unmarshal(body, message); err != nil {
						return nil, err
					}
					value = message.ProtoReflect()
				} else {
					value, err = strictJSON(body)
					if err != nil {
						return nil, err
					}
				}
				decoded[matcher.message] = value
			}
			matched, err = matcher.matches(value)
			if err != nil {
				return nil, err
			}
			if !matched {
				continue
			}
			score += matcher.specificity
		}
		if score > best {
			selected, best = rule, score
		}
	}
	return selected, nil
}
