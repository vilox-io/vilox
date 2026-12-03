package mcpserver

import (
	"encoding/json"
)

// NativeFailed marks an explicit negative device result as a tool failure.
func NativeFailed(method string, raw json.RawMessage) bool {
	switch method {
	case "device.prepare", "device.act", "run.step":
		var result struct {
			OK     bool   `json:"ok"`
			Reason string `json:"reason"`
		}
		return json.Unmarshal(raw, &result) != nil || !result.OK
	case "case.record.stop":
		var result struct {
			Path string `json:"path"`
		}
		return json.Unmarshal(raw, &result) != nil || result.Path == ""
	}
	return false
}
