// Package bilibili contains company-specific conventions, not proxy transport.
package bilibili

import "fmt"

var HeaderTypes = map[string]string{
	"x-bili-locale-bin":       "bilibili.metadata.locale.Locale",
	"x-bili-metadata-bin":     "bilibili.metadata.Metadata",
	"x-bili-fawkes-req-bin":   "bilibili.metadata.fawkes.FawkesReq",
	"x-bili-fawkes-resp-bin":  "bilibili.metadata.fawkes.FawkesReply",
	"x-bili-restriction-bin":  "bilibili.metadata.restriction.Restriction",
	"x-bili-exps-bin":         "bilibili.metadata.parabox.Exps",
	"x-bili-device-bin":       "bilibili.metadata.device.Device",
	"x-bili-network-bin":      "bilibili.metadata.network.Network",
	"grpc-status-details-bin": "bilibili.rpc.Status",
}

func ErrorStatus(code int64) int {
	switch code {
	case -509:
		return 8
	case -503:
		return 14
	default:
		return 2
	}
}
func ErrorBody(code int64) map[string]any {
	text := fmt.Sprint(code)
	return map[string]any{"code": 2, "message": text, "details": []any{map[string]any{"@type": "type.googleapis.com/bilibili.rpc.Status", "code": code, "message": text, "details": []any{}}}}
}
