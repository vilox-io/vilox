package netplane

import (
	"encoding/json"
	"errors"
	"sort"

	"google.golang.org/protobuf/reflect/protoreflect"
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
