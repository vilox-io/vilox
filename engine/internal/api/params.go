package api

import (
	"bytes"
	"encoding/json"
)

func str(p map[string]any, k string) string            { v, _ := p[k].(string); return v }
func boolean(p map[string]any, k string) bool          { v, _ := p[k].(bool); return v }
func object(p map[string]any, k string) map[string]any { v, _ := p[k].(map[string]any); return v }
func stringsParam(p map[string]any, k string) []string {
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
func contains(ss []string, s string) bool {
	for _, v := range ss {
		if s == v {
			return true
		}
	}
	return false
}
