package workersup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// SnapshotHash shares the canonical JSON format implemented in worker/snapshot:
// UTF-16 key order, JSON strings and ECMAScript numbers; only root hash is omitted.
func SnapshotHash(raw []byte) (string, error) {
	if err := validateSnapshotUnicode(raw); err != nil {
		return "", err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value map[string]any
	if err := decoder.Decode(&value); err != nil {
		return "", err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return "", errors.New("INVALID_CANONICAL_JSON")
	}
	if value == nil {
		return "", errors.New("INVALID_CANONICAL_JSON")
	}
	delete(value, "hash")
	canonical, err := canonicalJSON(value)
	if err != nil {
		return "", err
	}
	return Hash([]byte(canonical)), nil
}

func canonicalJSON(value any) (string, error) {
	switch v := value.(type) {
	case nil:
		return "null", nil
	case bool:
		return strconv.FormatBool(v), nil
	case string:
		var b strings.Builder
		b.WriteByte('"')
		for _, char := range v {
			switch char {
			case '"':
				b.WriteString(`\"`)
			case '\\':
				b.WriteString(`\\`)
			case '\b':
				b.WriteString(`\b`)
			case '\t':
				b.WriteString(`\t`)
			case '\n':
				b.WriteString(`\n`)
			case '\f':
				b.WriteString(`\f`)
			case '\r':
				b.WriteString(`\r`)
			default:
				if char < 0x20 {
					fmt.Fprintf(&b, `\u%04x`, char)
				} else {
					b.WriteRune(char)
				}
			}
		}
		b.WriteByte('"')
		return b.String(), nil
	case json.Number:
		n, err := strconv.ParseFloat(string(v), 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || (math.Trunc(n) == n && math.Abs(n) > 9007199254740991) {
			return "", errors.New("UNSAFE_JSON_INTEGER")
		}
		if n == 0 {
			return "0", nil
		}
		format := byte('e')
		if math.Abs(n) >= 1e-6 && math.Abs(n) < 1e21 {
			format = 'f'
		}
		text := strconv.FormatFloat(n, format, -1, 64)
		if at := strings.IndexByte(text, 'e'); at >= 0 {
			exponent, _ := strconv.Atoi(text[at+1:])
			text = text[:at] + "e"
			if exponent >= 0 {
				text += "+"
			}
			text += strconv.Itoa(exponent)
		}
		return text, nil
	case []any:
		parts := make([]string, len(v))
		for i, item := range v {
			text, err := canonicalJSON(item)
			if err != nil {
				return "", err
			}
			parts[i] = text
		}
		return "[" + strings.Join(parts, ",") + "]", nil
	case map[string]any:
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		sort.Slice(keys, func(i, j int) bool {
			a, b := utf16.Encode([]rune(keys[i])), utf16.Encode([]rune(keys[j]))
			for k := 0; k < len(a) && k < len(b); k++ {
				if a[k] != b[k] {
					return a[k] < b[k]
				}
			}
			return len(a) < len(b)
		})
		parts := make([]string, 0, len(keys))
		for _, key := range keys {
			name, err := canonicalJSON(key)
			if err != nil {
				return "", err
			}
			item, err := canonicalJSON(v[key])
			if err != nil {
				return "", err
			}
			parts = append(parts, name+":"+item)
		}
		return "{" + strings.Join(parts, ",") + "}", nil
	default:
		return "", errors.New("INVALID_CANONICAL_JSON")
	}
}

func validateSnapshotUnicode(raw []byte) error {
	if !utf8.Valid(raw) {
		return errors.New("INVALID_JSON_UNICODE")
	}
	// encoding/json substitutes invalid surrogate escapes; reject them at the
	// input boundary before they can change the value being hashed.
	for i := 0; i < len(raw); i++ {
		if raw[i] != '"' {
			continue
		}
		for i++; i < len(raw) && raw[i] != '"'; i++ {
			if raw[i] != '\\' {
				continue
			}
			i++
			if i >= len(raw) || raw[i] != 'u' {
				continue
			}
			if i+4 >= len(raw) {
				return errors.New("INVALID_JSON_UNICODE")
			}
			code, err := strconv.ParseUint(string(raw[i+1:i+5]), 16, 16)
			if err != nil {
				return errors.New("INVALID_JSON_UNICODE")
			}
			i += 4
			if code >= 0xdc00 && code <= 0xdfff {
				return errors.New("INVALID_JSON_UNICODE")
			}
			if code < 0xd800 || code > 0xdbff {
				continue
			}
			if i+6 >= len(raw) || raw[i+1] != '\\' || raw[i+2] != 'u' {
				return errors.New("INVALID_JSON_UNICODE")
			}
			low, err := strconv.ParseUint(string(raw[i+3:i+7]), 16, 16)
			if err != nil || low < 0xdc00 || low > 0xdfff {
				return errors.New("INVALID_JSON_UNICODE")
			}
			i += 6
		}
	}
	return nil
}
