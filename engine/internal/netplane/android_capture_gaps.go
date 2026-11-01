package netplane

import "encoding/json"

func captureGap(r androidCaptureRecord, reason string) map[string]any {
	c := r.Capture
	return map[string]any{"reason": reason, "captureSourceId": c.CaptureID, "captureId": c.CaptureID, "sessionId": c.SessionID, "bindingId": c.BindingID, "deviceId": c.Owner.DeviceID, "generation": c.Owner.Generation}
}

// This is the native transport producer's protocol, not an App payload parser.
// Even recognized HTTP/TLS observations do not assert a decoded request; their
// actual host ingress independently owns decoding and any capture gaps.
func captureNativeGap(raw string) string {
	var event struct {
		Kind        string `json:"kind"`
		Destination struct {
			Protocol string `json:"protocol"`
		} `json:"destination"`
		Facts struct {
			State string `json:"state"`
			Error string `json:"error"`
		} `json:"facts"`
	}
	if json.Unmarshal([]byte(raw), &event) != nil {
		return "android_native_event_unrecognized"
	}
	switch event.Kind {
	case "tcp_observed":
		if event.Destination.Protocol == "http" || event.Destination.Protocol == "tls" {
			return ""
		}
		return "android_native_transport_undecoded"
	case "udp_dns_opened":
		return ""
	case "capture_state":
		switch event.Facts.State {
		case "prepared", "consent_required", "consent_denied", "starting", "active", "stopping", "retiring", "closed":
			if event.Facts.Error == "" {
				return ""
			}
		case "failed", "unresolved":
		default:
			return "android_native_event_unrecognized"
		}
		if event.Facts.Error != "" || event.Facts.State == "failed" || event.Facts.State == "unresolved" {
			return "android_native_capture_unconfirmed"
		}
		return "android_native_event_unrecognized"
	case "tcp_failed", "tun_io_failed", "udp443_blocked", "udp_unsupported", "udp_failed":
		return "android_native_transport_undecoded"
	default:
		return "android_native_event_unrecognized"
	}
}
