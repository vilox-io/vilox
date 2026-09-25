package network

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
)

func matchScalar(raw json.RawMessage) (any, error) {
	var v any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if e := d.Decode(&v); e != nil {
		return nil, e
	}
	switch n := v.(type) {
	case string, bool:
		return n, nil
	case json.Number:
		f, e := n.Float64()
		if e != nil || math.Abs(f) > 9007199254740991 || math.Trunc(f) != f {
			return nil, fmt.Errorf("numeric request identity must be a safe integer; protobuf int64 uses a string")
		}
		return int64(f), nil
	default:
		return nil, fmt.Errorf("request identity must be a string, boolean or integer")
	}
}
func validateRequestFields(fields map[string]json.RawMessage) error {
	for path, value := range fields {
		if _, e := pointerTokens(path); e != nil {
			return e
		}
		if _, e := matchScalar(value); e != nil {
			return e
		}
	}
	return nil
}
func disjointRequestFields(a, b map[string]json.RawMessage) bool {
	for k, raw := range a {
		if other, ok := b[k]; ok {
			x, _ := matchScalar(raw)
			y, _ := matchScalar(other)
			if !reflect.DeepEqual(x, y) {
				return true
			}
		}
	}
	return false
}
func (r *Registry) matchesRequest(method string, wire []byte, encoding string, fields map[string]json.RawMessage) (bool, error) {
	if _, _, e := unaryPayload(wire, encoding); e != nil {
		return false, e
	}
	raw, e := r.Decode(method, wire, encoding, true)
	if e != nil {
		return false, e
	}
	var root any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if e = d.Decode(&root); e != nil {
		return false, e
	}
	for path, expected := range fields {
		parts, _ := pointerTokens(path)
		value := root
		for _, part := range parts {
			obj, ok := value.(map[string]any)
			if !ok {
				return false, fmt.Errorf("request matcher only traverses message fields")
			}
			value, ok = obj[part]
			if !ok {
				return false, nil
			}
		}
		encoded, _ := json.Marshal(value)
		actual, e := matchScalar(encoded)
		if e != nil {
			return false, e
		}
		want, _ := matchScalar(expected)
		if !reflect.DeepEqual(actual, want) {
			return false, nil
		}
	}
	return true, nil
}

// Match fields use canonical protobuf JSON names, so two aliases cannot conceal
// overlapping predicates when activation checks for ambiguous rules.
func (r *Registry) validateRequestPaths(method string, fields map[string]json.RawMessage) error {
	m, e := r.message(method, true)
	if e != nil {
		return e
	}
	for path := range fields {
		parts, _ := pointerTokens(path)
		desc := m.Descriptor()
		for i, name := range parts {
			f := desc.Fields().ByJSONName(name)
			if f == nil || f.JSONName() != name {
				return fmt.Errorf("request field must use a known canonical JSON name: %s", path)
			}
			if f.IsList() || f.IsMap() {
				return fmt.Errorf("request identity cannot select a collection")
			}
			if i < len(parts)-1 {
				if f.Message() == nil || strings.HasPrefix(string(f.Message().FullName()), "google.protobuf.") {
					return fmt.Errorf("request identity parent must be a typed message")
				}
				desc = f.Message()
			} else if f.Message() != nil {
				return fmt.Errorf("request identity must select a scalar")
			} else {
				value, err := matchScalar(fields[path])
				if err != nil {
					return err
				}
				switch f.Kind() {
				case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind, protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
					if _, ok := value.(string); !ok {
						return fmt.Errorf("64-bit request identity must use a protobuf JSON string: %s", path)
					}
				case protoreflect.StringKind, protoreflect.BytesKind:
					if _, ok := value.(string); !ok {
						return fmt.Errorf("string request identity requires a string: %s", path)
					}
				case protoreflect.BoolKind:
					if _, ok := value.(bool); !ok {
						return fmt.Errorf("boolean request identity requires a boolean: %s", path)
					}
				case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind, protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
					if _, ok := value.(int64); !ok {
						return fmt.Errorf("32-bit request identity requires a JSON integer: %s", path)
					}
				case protoreflect.EnumKind:
					if _, ok := value.(string); !ok {
						return fmt.Errorf("enum request identity requires a JSON name: %s", path)
					}
				}
				if _, err := r.fieldValue(dynamicpb.NewMessage(f.ContainingMessage()), f, fields[path]); err != nil {
					return fmt.Errorf("invalid request identity %s: %w", path, err)
				}
			}
		}
	}
	return nil
}
