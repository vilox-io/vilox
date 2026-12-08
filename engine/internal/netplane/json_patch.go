package netplane

import (
	"bytes"
	"github.com/vilox-io/vilox/engine/contracts"
	"encoding/json"
	"errors"
	jsonpatch "github.com/evanphx/json-patch/v5"
	"io"
	"math/big"
	"strconv"
	"strings"
	"unicode/utf8"
)

const jsonRewriteDepth = 128

func pointerTokens(path string) ([]string, error) {
	if path == "" {
		return nil, nil
	}
	if !strings.HasPrefix(path, "/") {
		return nil, errors.New("JSON_POINTER_INVALID")
	}
	parts := strings.Split(path[1:], "/")
	if len(parts) > jsonRewriteDepth {
		return nil, errRewriteSize
	}
	for index, part := range parts {
		for i := 0; i < len(part); i++ {
			if part[i] == '~' {
				if i+1 >= len(part) || part[i+1] != '0' && part[i+1] != '1' {
					return nil, errors.New("JSON_POINTER_ESCAPE_INVALID")
				}
				i++
			}
		}
		parts[index] = strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
	}
	return parts, nil
}
func validateJSONPatchRule(rule Rule) error {
	if len(rule.JsonPatches) == 0 || len(rule.JsonPatches) > 256 || rule.Grpc || rule.MessageType != "" || len(rule.Patches) > 0 || (len(rule.SchemaSources) > 0 || len(rule.SchemaRoots) > 0 || rule.SchemaDescriptorBase64 != "") && (rule.RequestBody == nil || rule.RequestBody.MessageType == "") {
		return errors.New("JSON_PATCH_RULE_INVALID")
	}
	total := 0
	for _, operation := range rule.JsonPatches {
		if err := contracts.Validate("JSONPatchOperation", operation); err != nil {
			return errors.New("JSON_PATCH_OPERATION_INVALID")
		}
		if _, err := pointerTokens(operation.Path); err != nil {
			return err
		}
		if operation.From != nil {
			if _, err := pointerTokens(*operation.From); err != nil {
				return err
			}
		}
		if operation.Op == "add" || operation.Op == "replace" || operation.Op == "test" {
			if _, err := strictJSON(operation.Value); err != nil {
				return errors.New("JSON_PATCH_VALUE_REQUIRED")
			}
		}
		total += len(operation.Value) + len(operation.Path)
		if operation.From != nil {
			total += len(*operation.From)
		}
		if total > maxCapturedBody {
			return errRewriteSize
		}
	}
	return nil
}

func jsonScratchBound(raw []byte) (int, error) {
	nodes, depth := 1, 0
	quoted, escaped := false, false
	for _, value := range raw {
		if quoted {
			if escaped {
				escaped = false
			} else if value == '\\' {
				escaped = true
			} else if value == '"' {
				quoted = false
			}
			continue
		}
		switch value {
		case '"':
			quoted = true
		case '{', '[':
			depth++
			nodes++
			if depth > jsonRewriteDepth {
				return 0, errRewriteSize
			}
		case '}', ']':
			depth--
		case ',', ':':
			nodes++
		}
	}
	// This covers decoded key/value nodes, the library's lazy nodes, and their
	// pointer arrays; it is a reservation, not a second body allocation.
	return len(raw)*4 + nodes*256, nil
}
func strictJSON(raw []byte) (any, error) {
	if !utf8.Valid(raw) {
		return nil, errors.New("JSON_UTF8_INVALID")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var read func(int) (any, error)
	read = func(depth int) (any, error) {
		if depth > jsonRewriteDepth {
			return nil, errRewriteSize
		}
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		if delimiter, ok := token.(json.Delim); ok {
			switch delimiter {
			case '{':
				object := map[string]any{}
				for decoder.More() {
					keyToken, err := decoder.Token()
					if err != nil {
						return nil, err
					}
					key, ok := keyToken.(string)
					if !ok {
						return nil, errors.New("JSON_KEY_INVALID")
					}
					if _, exists := object[key]; exists {
						return nil, errors.New("JSON_DUPLICATE_KEY")
					}
					value, err := read(depth + 1)
					if err != nil {
						return nil, err
					}
					object[key] = value
				}
				_, err := decoder.Token()
				return object, err
			case '[':
				array := []any{}
				for decoder.More() {
					value, err := read(depth + 1)
					if err != nil {
						return nil, err
					}
					array = append(array, value)
				}
				_, err := decoder.Token()
				return array, err
			default:
				return nil, errors.New("JSON_DELIMITER_INVALID")
			}
		}
		return token, nil
	}
	value, err := read(0)
	if err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errors.New("JSON_TRAILING_DATA")
	}
	return value, nil
}

var (
	errJSONPointerMissing = errors.New("JSON_POINTER_MISSING")
	errJSONArrayMissing   = errors.New("JSON_ARRAY_INDEX_MISSING")
	errJSONParentInvalid  = errors.New("JSON_POINTER_PARENT_INVALID")
)

func arrayIndex(token string, length int, addition bool) (int, error) {
	if addition && token == "-" {
		return length, nil
	}
	if token == "" || len(token) > 1 && token[0] == '0' {
		return 0, errors.New("JSON_ARRAY_INDEX_INVALID")
	}
	for _, value := range token {
		if value < '0' || value > '9' {
			return 0, errors.New("JSON_ARRAY_INDEX_INVALID")
		}
	}
	number, err := strconv.ParseUint(token, 10, 64)
	if err != nil || number > uint64(length) || !addition && number == uint64(length) {
		return 0, errJSONArrayMissing
	}
	return int(number), nil
}
func lookupJSON(root any, tokens []string, addition bool) (any, bool, error) {
	if len(tokens) == 0 {
		return root, true, nil
	}
	current := root
	for i, token := range tokens {
		last := i == len(tokens)-1
		switch value := current.(type) {
		case map[string]any:
			next, exists := value[token]
			if !exists {
				if last && addition {
					return nil, false, nil
				}
				return nil, false, errJSONPointerMissing
			}
			current = next
		case []any:
			index, err := arrayIndex(token, len(value), last && addition)
			if err != nil {
				return nil, false, err
			}
			if index == len(value) {
				return nil, false, nil
			}
			current = value[index]
		default:
			return nil, false, errJSONParentInvalid
		}
	}
	return current, true, nil
}

// A read distinguishes absent paths from null. Patch operations retain their
// stricter parent/existence errors; those errors must not turn a missing fact
// into a fabricated value or make the entire field read fail.
func readJSONField(root any, tokens []string) (any, bool, error) {
	value, present, err := lookupJSON(root, tokens, false)
	if errors.Is(err, errJSONPointerMissing) || errors.Is(err, errJSONArrayMissing) || errors.Is(err, errJSONParentInvalid) {
		return nil, false, nil
	}
	return value, present, err
}

func removeValidationValue(root any, tokens []string) (any, error) {
	if len(tokens) == 0 {
		return nil, nil
	}
	token := tokens[0]
	switch value := root.(type) {
	case map[string]any:
		if len(tokens) == 1 {
			delete(value, token)
			return value, nil
		}
		next, err := removeValidationValue(value[token], tokens[1:])
		if err != nil {
			return nil, err
		}
		value[token] = next
		return value, nil
	case []any:
		index, err := arrayIndex(token, len(value), false)
		if err != nil {
			return nil, err
		}
		if len(tokens) == 1 {
			return append(value[:index], value[index+1:]...), nil
		}
		next, err := removeValidationValue(value[index], tokens[1:])
		if err != nil {
			return nil, err
		}
		value[index] = next
		return value, nil
	default:
		return nil, errors.New("JSON_POINTER_PARENT_INVALID")
	}
}
func decimalKey(number json.Number) (string, error) {
	raw := number.String()
	sign := ""
	if strings.HasPrefix(raw, "-") {
		sign = "-"
		raw = raw[1:]
	}
	exponent := new(big.Int)
	if index := strings.IndexAny(raw, "eE"); index >= 0 {
		suffix := raw[index+1:]
		if len(suffix) > 1024 {
			return "", errRewriteSize
		}
		if _, ok := exponent.SetString(suffix, 10); !ok {
			return "", errors.New("JSON_NUMBER_INVALID")
		}
		raw = raw[:index]
	}
	fraction := 0
	if index := strings.IndexByte(raw, '.'); index >= 0 {
		fraction = len(raw) - index - 1
		raw = raw[:index] + raw[index+1:]
	}
	raw = strings.TrimLeft(raw, "0")
	if raw == "" {
		return "0", nil
	}
	trimmed := strings.TrimRight(raw, "0")
	exponent.Add(exponent, big.NewInt(int64(len(raw)-len(trimmed)-fraction)))
	return sign + trimmed + ":" + exponent.String(), nil
}
func jsonEqual(left, right any) (bool, error) {
	switch a := left.(type) {
	case json.Number:
		b, ok := right.(json.Number)
		if !ok {
			return false, nil
		}
		x, err := decimalKey(a)
		if err != nil {
			return false, err
		}
		y, err := decimalKey(b)
		return x == y, err
	case map[string]any:
		b, ok := right.(map[string]any)
		if !ok || len(a) != len(b) {
			return false, nil
		}
		for key, value := range a {
			other, exists := b[key]
			if !exists {
				return false, nil
			}
			equal, err := jsonEqual(value, other)
			if err != nil || !equal {
				return equal, err
			}
		}
		return true, nil
	case []any:
		b, ok := right.([]any)
		if !ok || len(a) != len(b) {
			return false, nil
		}
		for i, value := range a {
			equal, err := jsonEqual(value, b[i])
			if err != nil || !equal {
				return equal, err
			}
		}
		return true, nil
	case string:
		b, ok := right.(string)
		return ok && a == b, nil
	case bool:
		b, ok := right.(bool)
		return ok && a == b, nil
	case nil:
		return right == nil, nil
	default:
		return false, errors.New("JSON_VALUE_INVALID")
	}
}
func applyJSONOperation(scope *rewriteScope, current []byte, operation contracts.JSONPatchOperation, owner **captureBuffer) ([]byte, error) {
	bound, err := jsonScratchBound(current)
	if err != nil {
		return nil, err
	}
	valueBound, err := jsonScratchBound(operation.Value)
	if err != nil {
		return nil, err
	}
	release, err := scope.scratch(bound + valueBound)
	if err != nil {
		return nil, err
	}
	defer release()
	exists := len(current) > 0
	var root any
	if exists {
		root, err = strictJSON(current)
		if err != nil {
			return nil, err
		}
	}
	tokens, err := pointerTokens(operation.Path)
	if err != nil {
		return nil, err
	}
	addition := operation.Op == "add" || operation.Op == "move" || operation.Op == "copy"
	var source any
	if operation.Op == "copy" || operation.Op == "move" {
		if !exists || operation.From == nil {
			return nil, errors.New("JSON_PATCH_FROM_MISSING")
		}
		from, err := pointerTokens(*operation.From)
		if err != nil {
			return nil, err
		}
		source, _, err = lookupJSON(root, from, false)
		if err != nil {
			return nil, err
		}
		if operation.Op == "move" {
			prefix := len(from) < len(tokens)
			for i := 0; prefix && i < len(from); i++ {
				prefix = from[i] == tokens[i]
			}
			if prefix {
				return nil, errors.New("JSON_MOVE_INTO_CHILD")
			}
			if *operation.From == operation.Path {
				return current, nil
			}
			root, err = removeValidationValue(root, from)
			if err != nil {
				return nil, err
			}
		}
	}
	if !exists && (operation.Op != "add" || operation.Path != "") {
		return nil, errors.New("JSON_DOCUMENT_MISSING")
	}
	selected, _, err := lookupJSON(root, tokens, addition)
	if err != nil {
		return nil, err
	}
	if operation.Op == "test" {
		expected, err := strictJSON(operation.Value)
		if err != nil {
			return nil, err
		}
		equal, err := jsonEqual(selected, expected)
		if err != nil {
			return nil, err
		}
		if !equal {
			return nil, errors.New("JSON_PATCH_TEST_FAILED")
		}
		return current, nil
	}
	if operation.Path == "" {
		if operation.Op == "remove" {
			*owner = nil
			return []byte{}, nil
		}
		if operation.Op == "copy" || operation.Op == "move" {
			output, err := scope.allocated(len(current)*6+16, func() ([]byte, error) { return json.Marshal(source) })
			if err != nil {
				return nil, err
			}
			*owner = output
			return output.Bytes(), nil
		}
		output, err := scope.copy(operation.Value)
		if err != nil {
			return nil, err
		}
		*owner = output
		return output.Bytes(), nil
	}
	wrapped := scope.buffer()
	if !wrapped.reserve(len(current) + 2) {
		return nil, errRewriteMemory
	}
	wrapped.data = append(wrapped.data, '[')
	wrapped.data = append(wrapped.data, current...)
	wrapped.data = append(wrapped.data, ']')
	defer wrapped.close()
	opRaw, _ := json.Marshal(operation.Op)
	pathRaw, _ := json.Marshal("/0" + operation.Path)
	opValue := operation.Value
	native := jsonpatch.Operation{"op": (*json.RawMessage)(&opRaw), "path": (*json.RawMessage)(&pathRaw)}
	if len(opValue) > 0 {
		native["value"] = &opValue
	}
	if operation.From != nil {
		fromRaw, _ := json.Marshal("/0" + *operation.From)
		native["from"] = (*json.RawMessage)(&fromRaw)
	}
	outputBound := len(current)*6 + len(operation.Value) + len(operation.Path)*6 + 64
	if operation.Op == "copy" {
		outputBound += len(current)
	}
	output, err := scope.allocated(outputBound+2, func() ([]byte, error) {
		return (jsonpatch.Patch{native}).ApplyWithOptions(wrapped.Bytes(), &jsonpatch.ApplyOptions{SupportNegativeIndices: false, AccumulatedCopySizeLimit: maxCapturedBody, AllowMissingPathOnRemove: false, EnsurePathExistsOnAdd: false, EscapeHTML: false})
	})
	if err != nil {
		return nil, err
	}
	if len(output.data) < 2 || output.data[0] != '[' || output.data[len(output.data)-1] != ']' {
		return nil, errors.New("JSON_PATCH_RESULT_INVALID")
	}
	*owner = output
	return output.data[1 : len(output.data)-1], nil
}
func patchJSON(scope *rewriteScope, rule Rule, raw []byte) ([]byte, error) {
	current := raw
	var owner *captureBuffer
	for _, operation := range rule.JsonPatches {
		previous := owner
		next, err := applyJSONOperation(scope, current, operation, &owner)
		if err != nil {
			return nil, err
		}
		if previous != nil && previous != owner {
			previous.close()
		}
		current = next
		if len(current) > maxCapturedBody {
			return nil, errRewriteSize
		}
	}
	return current, nil
}
