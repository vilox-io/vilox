package netplane

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func androidCaptureGap(t *testing.T, f *androidCaptureFixture, binding string) bool {
	t.Helper()
	seq, err := f.n.DB.Seq(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	high, _ := strconv.ParseInt(seq, 10, 64)
	gap, err := f.n.DB.NetworkCaptureGap(t.Context(), "w", binding, 0, high)
	if err != nil {
		t.Fatal(err)
	}
	return gap
}

func TestAndroidCaptureClosedResourceRetainsNativeErrorAndReceiptGap(t *testing.T) {
	f := androidCaptureNet(t)
	c := f.running(t)
	f.native.mu.Lock()
	f.native.resultError = "fixture native private failure payload"
	f.native.mu.Unlock()
	c, err := f.n.AndroidCapture.Stop(t.Context(), f.p, "w", c.CaptureID, "stop-with-native-error", 0)
	if err != nil || c.State != "closed" || c.NativeResult.Error != "fixture native private failure payload" || !androidCaptureGap(t, f, c.BindingID) {
		t.Fatal("closure washed away actual capture failure", c, err)
	}
	rows, err := f.n.DB.Events(t.Context(), 0, "w", 100)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, event := range rows {
		data, _ := event.Data.(map[string]any)
		if event.Kind == "network.capture_gap" && data["source"] == "native_receipt" {
			found = event.SubjectID == c.BindingID && data["nativeEventHighWatermark"] == "3" && data["nativeRequestId"] == "stop-with-native-error"
			if _, exists := data["nativeEventSequence"]; exists {
				t.Fatal("receipt invented an event sequence", event)
			}
			encoded, _ := json.Marshal(event.Data)
			if strings.Contains(string(encoded), c.NativeResult.Error) {
				t.Fatal("native error leaked into timeline", event)
			}
		}
	}
	if !found {
		t.Fatal("receipt capture gap absent")
	}
}

func TestAndroidCapturePageCursorAndGapRollbackTogether(t *testing.T) {
	f := androidCaptureNet(t)
	c := f.running(t)
	// Abort the second row in a valid page: bytes, cursor, gap and final
	// closure must roll back together, rather than claiming partial capture.
	_, err := f.n.DB.DB.ExecContext(t.Context(), `CREATE TRIGGER capture_fixture_fail BEFORE INSERT ON docs WHEN NEW.kind='android_capture_event' AND json_extract(NEW.body,'$.sequence')='3' BEGIN SELECT RAISE(ABORT,'capture fixture page failure'); END`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.n.AndroidCapture.Stop(t.Context(), f.p, "w", c.CaptureID, "stop-rollback", 0)
	if err == nil {
		t.Fatal("injected page failure ignored")
	}
	r, _, err := f.n.AndroidCapture.record(t.Context(), "w", c.CaptureID)
	if err != nil || r.Capture.EventAfter != "1" || r.Capture.State == "closed" || r.Capture.ProofRef != "" {
		t.Fatal("cursor/proof outran committed page", r, err)
	}
	var row contracts.NativeNetworkCaptureEvent
	if _, err := f.n.DB.Get(t.Context(), "android_capture_event", c.CaptureID+":2", &row); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("partial page bytes committed", row, err)
	}
	if events := captureSourceRetirements(t, f.n, c.BindingID, c.CaptureID); len(events) != 0 {
		t.Fatal("source retirement escaped rolled-back final page", events)
	}
	if _, err := f.n.DB.DB.ExecContext(t.Context(), "DROP TRIGGER capture_fixture_fail"); err != nil {
		t.Fatal(err)
	}
	// Reopen the quarantined writer; never reset its durability fence.
	f.reopen(t)
	got, err := f.n.AndroidCapture.RecoverReadOnly(t.Context())
	if err != nil || len(got) != 1 || got[0].State != "closed" || f.native.count("stop") != 1 {
		t.Fatal("failed page caused mutation replay", got, err)
	}
	if events := captureSourceRetirements(t, f.n, c.BindingID, c.CaptureID); len(events) != 1 {
		t.Fatal("recovered final page did not publish its one source retirement", events)
	}
}

func TestAndroidCaptureNativeEventKindsAreNotBusinessPayloadAssertions(t *testing.T) {
	for _, raw := range []string{`{"kind":"tcp_observed","destination":{"protocol":"opaque"}}`, `{"kind":"tcp_observed","destination":{"protocol":"h2c"}}`, `{"kind":"udp443_blocked"}`, `{"kind":"udp_unsupported"}`, `{"kind":"udp_failed"}`, `{"kind":"business-request","url":"https://expected.invalid/path"}`, `{"kind":"capture_state","facts":{}}`} {
		if reason := captureNativeGap(raw); reason == "" {
			t.Fatal("unobserved traffic was declared complete", raw)
		}
	}
	for _, raw := range []string{`{"kind":"tcp_observed","destination":{"protocol":"http"}}`, `{"kind":"tcp_observed","destination":{"protocol":"tls"}}`, `{"kind":"capture_state","facts":{"state":"active"}}`} {
		if reason := captureNativeGap(raw); reason != "" {
			t.Fatal("known transport fact rejected", raw, reason)
		}
	}
}
