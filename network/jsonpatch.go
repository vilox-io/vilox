package network

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
)

const exactJSONNumberKey = "__vela_exact_json_number__"

func restoreExactJSONNumbers(value any) (any, error) {
	switch node := value.(type) {
	case map[string]any:
		raw, ok := node[exactJSONNumberKey]
		if ok {
			literal, valid := raw.(string)
			if !valid || len(node) != 1 || len(literal) > 128 || !json.Valid([]byte(literal)) || len(literal) == 0 || !strings.ContainsAny(literal[:1], "-0123456789") {
				return nil, fmt.Errorf("invalid exact JSON number")
			}
			var number any
			decoder := json.NewDecoder(strings.NewReader(literal))
			decoder.UseNumber()
			if err := decoder.Decode(&number); err != nil {
				return nil, err
			}
			if _, valid := number.(json.Number); !valid {
				return nil, fmt.Errorf("exact JSON number is not numeric")
			}
			return number, nil
		}
		for key, child := range node {
			updated, err := restoreExactJSONNumbers(child)
			if err != nil {
				return nil, err
			}
			node[key] = updated
		}
	case []any:
		for i, child := range node {
			updated, err := restoreExactJSONNumbers(child)
			if err != nil {
				return nil, err
			}
			node[i] = updated
		}
	}
	return value, nil
}

func decodeJSONValue(raw []byte) (any, error) {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}

func jsonAt(root any, path []string) (any, error) {
	current := root
	for _, token := range path {
		switch node := current.(type) {
		case map[string]any:
			var ok bool
			current, ok = node[token]
			if !ok {
				return nil, fmt.Errorf("missing JSON field %q", token)
			}
		case []any:
			i, err := listIndex(token, len(node), false)
			if err != nil {
				return nil, err
			}
			current = node[i]
		default:
			return nil, fmt.Errorf("JSON parent is not a container")
		}
	}
	return current, nil
}

func patchJSONValue(root any, parts []string, p PBPatch) (any, error) {
	if len(parts) == 0 {
		return nil, fmt.Errorf("JSON root replacement is unsupported")
	}
	if p.Op == "assert_unset" {
		if len(parts) == 0 {
			return nil, fmt.Errorf("unset guard requires a field")
		}
		current := root
		for _, part := range parts {
			switch node := current.(type) {
			case map[string]any:
				next, exists := node[part]
				if !exists {
					return root, nil
				}
				current = next
			case []any:
				i, err := listIndex(part, len(node), false)
				if err != nil {
					return nil, err
				}
				current = node[i]
			default:
				return nil, fmt.Errorf("guard parent is not a container")
			}
		}
		if current == nil {
			return root, nil
		}
		if list, ok := current.([]any); ok && len(list) == 0 {
			return root, nil
		}
		return nil, fmt.Errorf("field occupied")
	}
	parent, err := jsonAt(root, parts[:len(parts)-1])
	if err != nil {
		return nil, err
	}
	key := parts[len(parts)-1]
	var value any
	if p.Op != "remove" {
		value, err = decodeJSONValue(p.Value)
		if err != nil {
			return nil, err
		}
	}
	switch node := parent.(type) {
	case map[string]any:
		old, exists := node[key]
		if p.Op != "add" && !exists {
			return nil, fmt.Errorf("missing JSON field %q", key)
		}
		switch p.Op {
		case "test":
			if !reflect.DeepEqual(old, value) {
				return nil, fmt.Errorf("JSON patch precondition failed")
			}
		case "remove":
			delete(node, key)
		case "add", "replace":
			node[key] = value
		default:
			return nil, fmt.Errorf("unsupported JSON patch operation")
		}
	case []any:
		i, err := listIndex(key, len(node), p.Op == "add")
		if err != nil {
			return nil, err
		}
		switch p.Op {
		case "test":
			if !reflect.DeepEqual(node[i], value) {
				return nil, fmt.Errorf("JSON patch precondition failed")
			}
		case "replace":
			node[i] = value
		case "add", "remove":
			var updated []any
			if p.Op == "add" {
				updated = append(append(append([]any{}, node[:i]...), value), node[i:]...)
			} else {
				updated = append(append([]any{}, node[:i]...), node[i+1:]...)
			}
			if len(parts) == 1 {
				root = updated
			} else {
				container, err := jsonAt(root, parts[:len(parts)-2])
				if err != nil {
					return nil, err
				}
				previous := parts[len(parts)-2]
				switch c := container.(type) {
				case map[string]any:
					c[previous] = updated
				case []any:
					j, err := listIndex(previous, len(c), false)
					if err != nil {
						return nil, err
					}
					c[j] = updated
				default:
					return nil, fmt.Errorf("JSON list parent is invalid")
				}
			}
		default:
			return nil, fmt.Errorf("unsupported JSON patch operation")
		}
	default:
		return nil, fmt.Errorf("JSON parent is not a container")
	}
	return root, nil
}

func normalizePatchValues(patches []PBPatch) ([]PBPatch, error) {
	result := append([]PBPatch(nil), patches...)
	for i := range result {
		if len(result[i].Value) == 0 {
			continue
		}
		value, err := exactJSONBytes(result[i].Value)
		if err != nil {
			return nil, err
		}
		result[i].Value = value
	}
	return result, nil
}

func patchJSONProfile(raw []byte, patches []PBPatch, profile ProtocolProfile) ([]byte, error) {
	if err := validatePatches(patches, profile); err != nil {
		return nil, err
	}
	var err error
	patches, err = normalizePatchValues(patches)
	if err != nil {
		return nil, err
	}
	patches, err = profile.PrepareJSONPatches(json.RawMessage(raw), patches)
	if err != nil {
		return nil, err
	}
	if err = validatePatches(patches, GenericProtocolProfile{}); err != nil {
		return nil, fmt.Errorf("profile returned invalid JSON patches: %w", err)
	}
	root, err := decodeJSONValue(raw)
	if err != nil {
		return nil, err
	}
	for _, patch := range patches {
		if patch.Op == "assert_unset" {
			parts, _ := pointerTokens(patch.Path)
			if _, err := patchJSONValue(root, parts, patch); err != nil {
				return nil, err
			}
		}
	}
	for _, patch := range patches {
		if patch.Op == "assert_unset" {
			continue
		}
		if patch.Selector != nil {
			return nil, fmt.Errorf("JSON selectors are not supported")
		}
		parts, _ := pointerTokens(patch.Path)
		root, err = patchJSONValue(root, parts, patch)
		if err != nil {
			return nil, fmt.Errorf("%s %s: %w", patch.Op, strings.Join(parts, "/"), err)
		}
	}
	return json.Marshal(root)
}

func patchJSON(raw []byte, patches []PBPatch) ([]byte, error) {
	return patchJSONProfile(raw, patches, GenericProtocolProfile{})
}

// Resolve internal numeric transport tags before JSON or protobuf encoding.
func exactJSONBytes(raw []byte) ([]byte, error) {
	if !json.Valid(raw) {
		return nil, fmt.Errorf("invalid JSON")
	}
	value, err := decodeJSONValue(raw)
	if err != nil {
		return nil, err
	}
	value, err = restoreExactJSONNumbers(value)
	if err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

// PatchJSON applies a validated immutable patch for independent proxy workers.
// It returns new bytes and preserves JSON numeric values without float conversion.
func PatchJSON(raw []byte, patches []PBPatch) ([]byte, error) {
	return patchJSON(raw, patches)
}

func PatchJSONWithProfile(raw []byte, patches []PBPatch, profile ProtocolProfile) ([]byte, error) {
	return patchJSONProfile(raw, patches, profile)
}
