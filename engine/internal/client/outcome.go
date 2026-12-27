package client

import "encoding/json"

// NativeFailed marks negative RPC results for CLI exit status and MCP isError.
func NativeFailed(method string, raw json.RawMessage) bool {
	switch method {
	case "device.prepare", "device.act":
		var result struct {
			OK bool `json:"ok"`
		}
		return json.Unmarshal(raw, &result) != nil || !result.OK
	case "case.record.stop":
		var result struct {
			Saved *bool  `json:"saved"`
			Path  string `json:"path"`
		}
		return json.Unmarshal(raw, &result) != nil || result.Saved == nil || *result.Saved && result.Path == ""
	}
	return false
}
