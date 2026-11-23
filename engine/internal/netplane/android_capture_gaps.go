package netplane

import (
	"encoding/json"
	"net/netip"

	"dev.vilox/engine/internal/vpntunnel"
)

func captureGap(r androidCaptureRecord, reason string) map[string]any {
	c := r.Capture
	return map[string]any{"reason": reason, "captureSourceId": c.CaptureID, "captureId": c.CaptureID, "sessionId": c.SessionID, "bindingId": c.BindingID, "deviceId": c.Owner.DeviceID, "generation": c.Owner.Generation}
}

// This is the native transport producer's protocol, not an App payload parser.
// Even recognized HTTP/TLS observations do not assert a decoded request; their
// actual host ingress independently owns decoding and any capture gaps.
func captureNativeGap(raw string) string {
	var event struct {
		vpntunnel.Event
		Facts struct {
			State string `json:"state"`
			Error string `json:"error"`
		} `json:"facts"`
	}
	if json.Unmarshal([]byte(raw), &event) != nil {
		return "android_native_event_unrecognized"
	}
	switch event.Kind {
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
	default:
		if reason := nativeTransportGap(event.Event); reason != "" {
			return "android_" + reason
		}
		return ""
	}
}

// Both native journals and host carriers consume the same transport contract.
// A local DNS result excludes only the explicitly advertised service tuple;
// failures and unknown events continue to produce a capture gap.
func nativeTransportGap(event vpntunnel.Event) string {
	if (event.Kind == "tcp_observed" || event.Kind == "tcp_retired" || event.Kind == "tcp_dns_opened") && !nativeCaptureConnectionIDValid(event.Destination.NativeConnectionID) {
		return "native_event_unrecognized"
	}
	switch event.Kind {
	case "udp_opened":
		endpoint, valid := nativeDNSDestination(event.Destination)
		// Only the current TUN-boundary producer makes socket opening pure
		// metadata: every earlier UDP packet was published before stack delivery.
		if valid && event.PacketSource == vpntunnel.PacketIOProducer && event.Destination.Protocol == "udp" &&
			event.Destination.NativeConnectionID == "" && !nativeVirtualDNSAddress(endpoint.Addr()) &&
			event.ActualDestination == event.Destination.OriginalDestination && event.Error == "" &&
			event.Relay == nil && event.TCPInspection == nil && event.Packet == nil {
			return ""
		}
		return "native_event_unrecognized"
	case "tun_packet":
		// Raw immutable bytes, not a kind/port hint, establish exclusion for
		// each packet. Fragments and unknown transports retain their gaps.
		if nativePacketComplete(event) && completeMLDv2Report(event.Packet.Payload) {
			return ""
		}
		return "native_transport_undecoded"
	case "tcp_observed":
		if event.Error == "" && (event.Destination.Protocol == "http" || event.Destination.Protocol == "tls") {
			return ""
		}
		return "native_transport_undecoded"
	case "udp_dns_opened", "tcp_dns_opened":
		if nativeDNSOpenedValid(event) {
			return ""
		}
		return "native_event_unrecognized"
	case "dns_service_refused":
		endpoint, valid := nativeDNSDestination(event.Destination)
		if valid && nativeVirtualDNSAddress(endpoint.Addr()) && endpoint.Port() != 53 &&
			(event.Destination.Protocol == "tcp" || event.Destination.Protocol == "udp") &&
			event.Destination.NativeConnectionID == "" && event.ActualDestination == "" && event.Error == "" && event.Relay == nil {
			return ""
		}
		return "native_event_unrecognized"
	case "tcp_retired":
		// Cancellation suppresses tcp_failed, so this exact retirement is the
		// authoritative directional result. A closed resource alone proves no
		// byte coverage, and locally induced EOF is not a natural stream end.
		if event.Error == "" && nativeTCPRetirementComplete(event.Relay) {
			return ""
		}
		return "native_tcp_retirement_unconfirmed"
	case "tcp_failed", "tun_io_failed", "udp443_blocked", "udp_unsupported", "udp_failed":
		return "native_transport_undecoded"
	default:
		return "native_event_unrecognized"
	}
}

func nativeDNSDestination(destination vpntunnel.TCPDestination) (netip.AddrPort, bool) {
	endpoint, err := netip.ParseAddrPort(destination.OriginalDestination)
	if err != nil || endpoint.Port() == 0 || endpoint.Addr().Zone() != "" || destination.Host != "" || destination.ServerName != "" || len(destination.ALPN) != 0 {
		return netip.AddrPort{}, false
	}
	source, err := netip.ParseAddrPort(destination.Source)
	return endpoint, err == nil && source.Port() != 0 && source.Addr().Zone() == ""
}

func nativeVirtualDNSAddress(address netip.Addr) bool {
	for _, virtual := range vpntunnel.AdvertisedDNSAddresses() {
		if address == virtual {
			return true
		}
	}
	return false
}

func nativeDNSOpenedValid(event vpntunnel.Event) bool {
	endpoint, valid := nativeDNSDestination(event.Destination)
	// A platform-resolver service has no selected raw socket endpoint. Opening
	// it is metadata only; every UDP payload still has its original TUN fact.
	if valid && endpoint.Port() == 53 && nativeVirtualDNSAddress(endpoint.Addr()) &&
		event.ActualDestination == "" && event.PacketSource == vpntunnel.PacketIOProducer && event.Error == "" &&
		event.Relay == nil && event.TCPInspection == nil && event.ClientStream == nil && event.Packet == nil && event.UDPRelay == nil && event.DNSExchange == nil && event.DNSRead == nil {
		return event.Kind == "udp_dns_opened" && event.Destination.Protocol == "udp" && event.Destination.NativeConnectionID == "" ||
			event.Kind == "tcp_dns_opened" && event.Destination.Protocol == "dns" && nativeCaptureConnectionIDValid(event.Destination.NativeConnectionID)
	}
	actual, err := netip.ParseAddrPort(event.ActualDestination)
	if !valid || endpoint.Port() != 53 || err != nil || actual.Port() == 0 || actual.Addr().Zone() != "" || event.Error != "" || event.Relay != nil || event.DNSExchange != nil || event.DNSRead != nil {
		return false
	}
	if event.Kind == "tcp_dns_opened" {
		return event.Destination.Protocol == "dns" && nativeVirtualDNSAddress(endpoint.Addr())
	}
	return event.Destination.Protocol == "udp" && event.Destination.NativeConnectionID == "" &&
		(nativeVirtualDNSAddress(endpoint.Addr()) || actual == endpoint)
}

func nativeCaptureConnectionIDValid(value string) bool {
	if len(value) != 32 {
		return false
	}
	for _, c := range value {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func nativeTCPRetirementComplete(relay *vpntunnel.TCPRelayFacts) bool {
	if relay == nil {
		return false
	}
	switch relay.RetirementReason {
	case "none", "external_stop", "parent_cancelled", "tun_io_failed", "event_publication_failed", "construction_failed", "connection_identity_failed":
	default:
		return false
	}
	if relay.Cancelled && relay.RetirementReason == "none" {
		return false
	}
	for index, direction := range []vpntunnel.TCPRelayDirectionFacts{relay.DeviceToCarrier, relay.CarrierToDevice} {
		want := "device_to_carrier"
		if index == 1 {
			want = "carrier_to_device"
		}
		if direction.Direction != want || direction.Bytes < 0 || !direction.CopyCompletionBeforeRetirement || !direction.EOF || direction.CopyError != "" || !direction.ShutdownAttempted {
			return false
		}
		switch direction.ShutdownDisposition {
		case "completed":
			if direction.ShutdownError != "" {
				return false
			}
		case "peer_already_closed":
			// The producer publishes this only for its strict double-EOF plus
			// errors.Is(ENOTCONN) normalization, retaining the original error.
			if direction.ShutdownError == "" {
				return false
			}
		default:
			return false
		}
	}
	return true
}
