package network

import (
	"encoding/base64"
	"fmt"
	"sort"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"
)

// Describe exposes the pinned protocol, without opening a proxy or contacting a registry.
func (r *Registry) Describe(symbol string, offset, limit int, filters ...string) (map[string]any, error) {
	if r == nil || offset < 0 || limit < 1 || limit > 100 {
		return nil, fmt.Errorf("invalid schema query")
	}
	result := map[string]any{"schemaHash": r.Hash, "note": "Protocol structure and presence; not business behavior or evidence of the installed App schema."}
	if symbol == "" {
		var names []string
		var messages func(protoreflect.MessageDescriptors)
		messages = func(list protoreflect.MessageDescriptors) {
			for i := 0; i < list.Len(); i++ {
				m := list.Get(i)
				names = append(names, string(m.FullName()))
				messages(m.Messages())
			}
		}
		r.Files.RangeFiles(func(f protoreflect.FileDescriptor) bool {
			messages(f.Messages())
			for i := 0; i < f.Services().Len(); i++ {
				s := f.Services().Get(i)
				for j := 0; j < s.Methods().Len(); j++ {
					names = append(names, "/"+string(s.FullName())+"/"+string(s.Methods().Get(j).Name()))
				}
			}
			return true
		})
		if len(filters) > 0 && filters[0] != "" {
			query := strings.ToLower(filters[0])
			filtered := []string{}
			for _, name := range names {
				if strings.Contains(strings.ToLower(name), query) {
					filtered = append(filtered, name)
				}
			}
			names = filtered
		}
		sort.Strings(names)
		start := min(offset, len(names))
		end := min(start+limit, len(names))
		result["symbols"], result["total"] = names[start:end], len(names)
		if end < len(names) {
			result["nextOffset"] = end
		}
		return result, nil
	}
	name := strings.Replace(strings.TrimPrefix(symbol, "/"), "/", ".", 1)
	descriptor, err := r.Files.FindDescriptorByName(protoreflect.FullName(name))
	if err != nil {
		return nil, err
	}
	result["name"], result["file"] = descriptor.FullName(), descriptor.ParentFile().Path()
	switch d := descriptor.(type) {
	case protoreflect.MethodDescriptor:
		result["kind"], result["request"], result["response"] = "rpc", d.Input().FullName(), d.Output().FullName()
		result["clientStreaming"], result["serverStreaming"] = d.IsStreamingClient(), d.IsStreamingServer()
	case protoreflect.MessageDescriptor:
		result["kind"], result["total"] = "message", d.Fields().Len()
		fields := []map[string]any{}
		end := min(offset+limit, d.Fields().Len())
		for i := min(offset, d.Fields().Len()); i < end; i++ {
			f := d.Fields().Get(i)
			field := map[string]any{"protoName": f.Name(), "jsonName": f.JSONName(), "number": f.Number(), "type": f.Kind().String(), "list": f.IsList(), "map": f.IsMap(), "hasPresence": f.HasPresence(), "required": f.Cardinality() == protoreflect.Required}
			if f.Message() != nil {
				field["message"] = f.Message().FullName()
			}
			if f.ContainingOneof() != nil {
				field["oneof"] = f.ContainingOneof().Name()
			}
			if f.Enum() != nil {
				values := map[string]int32{}
				for j := 0; j < f.Enum().Values().Len(); j++ {
					e := f.Enum().Values().Get(j)
					values[string(e.Name())] = int32(e.Number())
				}
				field["enumValues"] = values
			}
			if !f.HasPresence() && !f.IsList() && !f.IsMap() && f.Message() == nil {
				value := f.Default().Interface()
				if f.Kind() == protoreflect.BytesKind {
					value = base64.StdEncoding.EncodeToString(f.Default().Bytes())
				}
				if f.Kind() == protoreflect.Int64Kind || f.Kind() == protoreflect.Uint64Kind || f.Kind() == protoreflect.Sint64Kind || f.Kind() == protoreflect.Fixed64Kind || f.Kind() == protoreflect.Sfixed64Kind {
					value = fmt.Sprint(value)
				}
				field["implicitDefault"] = value
			}
			fields = append(fields, field)
		}
		result["fields"] = fields
		if end < d.Fields().Len() {
			result["nextOffset"] = end
		}
	default:
		return nil, fmt.Errorf("select an RPC method or message type")
	}
	return result, nil
}
