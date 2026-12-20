package api

import (
	"bytes"
	"encoding/json"
)

func str(p map[string]any, k string) string            { v, _ := p[k].(string); return v }
func boolean(p map[string]any, k string) bool          { v, _ := p[k].(bool); return v }
func object(p map[string]any, k string) map[string]any { v, _ := p[k].(map[string]any); return v }
func stringsParam(p map[string]any, k string) []string {
	// In-process callers pass native []string while wire requests decode to
	// []any. Both must reach the handlers; asserting only []any silently
	// dropped filter slices such as context.search kinds on internal calls.
	if native, ok := p[k].([]string); ok {
		return append([]string{}, native...)
	}
	out := []string{}
	v, _ := p[k].([]any)
	for _, x := range v {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
func decodeParams[T any](p any) (T, error) {
	var t T
	b, e := json.Marshal(p)
	if e != nil {
		return t, e
	}
	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.UseNumber()
	e = decoder.Decode(&t)
	return t, e
}
