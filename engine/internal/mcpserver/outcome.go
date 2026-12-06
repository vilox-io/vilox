package mcpserver

import (
	"encoding/json"
)

// NativeFailed marks an explicit negative result as a tool failure.
func NativeFailed(method string, raw json.RawMessage) bool {
	switch method {
	case "device.prepare", "device.act":
		var result struct {
			OK     bool   `json:"ok"`
			Reason string `json:"reason"`
		}
		return json.Unmarshal(raw, &result) != nil || !result.OK
	case "run.step":
		var result struct {
			RunID  string `json:"runId"`
			Paused bool   `json:"paused"`
		}
		return json.Unmarshal(raw, &result) != nil || result.RunID == ""
	case "case.record.stop":
		var result struct {
			Path string `json:"path"`
		}
		return json.Unmarshal(raw, &result) != nil || result.Path == ""
	}
	return false
}
