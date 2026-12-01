package netplane

import (
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestHarmonyCaptureRequiresCA(t *testing.T) {
	harmony := func(kind string) contracts.Device {
		return contracts.Device{Platform: "harmony", Kind: kind}
	}
	apps := Session{Capture: contracts.NetworkSessionCapture{Scope: contracts.NetworkCaptureAuthorityScope{
		Requested: contracts.NetworkCaptureScope{Kind: "apps", AppIDs: []string{"yylx.danmaku.bili"}}}}}
	hostCapture := Session{Capture: contracts.NetworkSessionCapture{
		Scope: contracts.NetworkCaptureAuthorityScope{Requested: contracts.NetworkCaptureScope{Kind: "apps", AppIDs: []string{"yylx.danmaku.bili"}}},
		Facts: contracts.NetworkCaptureFacts{HostCaptureID: "host_capture_1"}}}
	hostRoute := func(transport string) Session {
		return Session{Capture: contracts.NetworkSessionCapture{
			Scope: contracts.NetworkCaptureAuthorityScope{Requested: contracts.NetworkCaptureScope{Kind: "host-route", HostRouteID: "route_1"}},
			Facts: contracts.NetworkCaptureFacts{HostRouteAttachmentID: "host_route_capture_1", HostRouteTransport: transport}}}
	}
	explicitProxy := Session{Capture: contracts.NetworkSessionCapture{Scope: contracts.NetworkCaptureAuthorityScope{
		Requested: contracts.NetworkCaptureScope{Kind: "explicit-proxy"}}}}
	cases := []struct {
		name   string
		s      Session
		device contracts.Device
		want   bool
	}{
		{"agent vpn apps", apps, harmony("physical"), true},
		{"simulator host capture", hostCapture, harmony("simulator"), true},
		{"physical host capture", hostCapture, harmony("physical"), false},
		{"ios host capture", hostCapture, contracts.Device{Platform: "ios", Kind: "simulator"}, false},
		{"https host route", hostRoute("https"), harmony("simulator"), true},
		{"http host route", hostRoute("http"), harmony("simulator"), false},
		{"explicit proxy", explicitProxy, harmony("simulator"), true},
	}
	for _, c := range cases {
		if got := harmonyCaptureRequiresCA(c.s, c.device); got != c.want {
			t.Errorf("%s: harmonyCaptureRequiresCA = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestSameHarmonyCertificateDispatch(t *testing.T) {
	record := func(operation, session, ca string) harmonyCertificateRecord {
		return harmonyCertificateRecord{Device: contracts.Device{DeviceID: "device_1"}, CaptureID: "host_capture_1", ScopeHash: "scope_1",
			Request: contracts.HarmonyCertificateMaterial{OperationID: operation, DeviceID: "device_1", PreparationID: "prep_1",
				NetworkSessionID: session, CaDer: ca, CaSha256: "hash_" + ca}}
	}
	original := record("certificate_1", "net_1", "der")
	if !sameHarmonyCertificateDispatch(original, record("certificate_1", "net_1", "der")) {
		t.Fatal("identical admission must be resent as the same operation")
	}
	// A prepare builds a fresh operation ID; the stored admission still owns the
	// material, so its original operation is resent.
	if !sameHarmonyCertificateDispatch(original, record("certificate_2", "net_1", "der")) {
		t.Fatal("a fresh prepare of the same material must reuse the original operation")
	}
	for name, next := range map[string]harmonyCertificateRecord{
		"new session": record("certificate_1", "net_2", "der"),
		"new ca":      record("certificate_1", "net_1", "other"),
	} {
		if sameHarmonyCertificateDispatch(original, next) {
			t.Errorf("%s: must not reuse another admission", name)
		}
	}
	captureChanged := record("certificate_1", "net_1", "der")
	captureChanged.CaptureID = "host_capture_2"
	if sameHarmonyCertificateDispatch(original, captureChanged) {
		t.Error("another capture must not reuse this admission")
	}
}
