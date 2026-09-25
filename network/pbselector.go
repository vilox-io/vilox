package network

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/reflect/protoreflect"
)

var ErrPBSelectorNoMatch = errors.New("selector matched no item")

func validatePBSelector(p PBPatch) error {
	s := p.Selector
	collection, err := pointerTokens(s.Collection)
	if err != nil {
		return err
	}
	if _, err = pointerTokens(s.Field); err != nil {
		return err
	}
	if _, err = matchScalar(s.Equals); err != nil {
		return fmt.Errorf("selector equals: %w", err)
	}
	path, _ := pointerTokens(p.Path)
	if len(path) <= len(collection) {
		return fmt.Errorf("selector collection must contain the patch target")
	}
	for i, part := range collection {
		if path[i] != part {
			return fmt.Errorf("selector collection is not a prefix of the patch path")
		}
	}
	index := path[len(collection)]
	if _, err = strconv.Atoi(index); err != nil || index == "" || (len(index) > 1 && index[0] == '0') {
		return fmt.Errorf("selector patch path requires a baseline list index")
	}
	return nil
}

func jsonPointerValue(root any, parts []string) (any, bool) {
	value := root
	for _, part := range parts {
		switch v := value.(type) {
		case map[string]any:
			var ok bool
			value, ok = v[part]
			if !ok {
				return nil, false
			}
		case []any:
			i, e := strconv.Atoi(part)
			if e != nil || i < 0 || i >= len(v) {
				return nil, false
			}
			value = v[i]
		default:
			return nil, false
		}
	}
	return value, true
}

// Resolve a stable business selector against the current response while
// keeping the actual mutation on the original protobuf message.
func (r *Registry) resolvePBSelector(m protoreflect.Message, p PBPatch, parts []string) ([]string, error) {
	s := p.Selector
	encoded, err := (protojson.MarshalOptions{Resolver: r.Types, EmitDefaultValues: true}).Marshal(m.Interface())
	if err != nil {
		return nil, err
	}
	var root any
	d := json.NewDecoder(bytes.NewReader(encoded))
	d.UseNumber()
	if err = d.Decode(&root); err != nil {
		return nil, err
	}
	collection, _ := pointerTokens(s.Collection)
	field, _ := pointerTokens(s.Field)
	value, ok := jsonPointerValue(root, collection)
	if !ok {
		return nil, fmt.Errorf("selector collection absent")
	}
	items, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("selector collection is not a list")
	}
	want, _ := matchScalar(s.Equals)
	selected := -1
	for i, item := range items {
		v, ok := jsonPointerValue(item, field)
		if !ok {
			continue
		}
		raw, e := json.Marshal(v)
		if e != nil {
			continue
		}
		actual, e := matchScalar(raw)
		if e != nil {
			continue
		}
		if reflect.DeepEqual(actual, want) {
			if selected >= 0 {
				return nil, fmt.Errorf("selector matched multiple items")
			}
			selected = i
		}
	}
	if selected < 0 {
		return nil, ErrPBSelectorNoMatch
	}
	out := append([]string(nil), parts...)
	out[len(collection)] = strconv.Itoa(selected)
	return out, nil
}
