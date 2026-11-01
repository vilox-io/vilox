package netplane

import (
	"io"
	"net"
	"strconv"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func captureSourceSequence(t *testing.T, n *Netplane) int64 {
	t.Helper()
	text, err := n.DB.Seq(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	seq, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return seq
}

func checkCaptureSourceGap(t *testing.T, n *Netplane, binding string, after, through int64, want bool) {
	t.Helper()
	got, err := n.DB.NetworkCaptureGap(t.Context(), "w", binding, after, through)
	if err != nil || got != want {
		t.Fatalf("capture source range(%d,%d] gap=%v want=%v err=%v", after, through, got, want, err)
	}
}

func captureSourceRetirements(t *testing.T, n *Netplane, binding, source string) []contracts.Event {
	t.Helper()
	events, err := n.DB.Events(t.Context(), 0, "w", 1000)
	if err != nil {
		t.Fatal(err)
	}
	var out []contracts.Event
	for _, event := range events {
		data, _ := event.Data.(map[string]any)
		if event.SubjectID == binding && data["bindingId"] == binding && data["captureSourceId"] == source && data["captureSourceRetired"] == true {
			out = append(out, event)
		}
	}
	return out
}

func TestAndroidCaptureSourceRetiresOnlyWithFinalJournalAndClosingGapPage(t *testing.T) {
	f := androidCaptureNet(t)
	c := f.running(t)
	frozenBeforeStop := captureSourceSequence(t, f.n)
	f.native.mu.Lock()
	f.native.badEvents = true
	f.native.mu.Unlock()
	got, err := f.n.AndroidCapture.Stop(t.Context(), f.p, "w", c.CaptureID, "source-stop", 0)
	if err == nil || got.State == "closed" || got.NativeResult.State != "closed" || !got.NativeResult.TunClosed || !got.NativeResult.ProducersRetired {
		t.Fatal("fixture did not separate closed native receipt from uncommitted journal", got, err)
	}
	if events := captureSourceRetirements(t, f.n, c.BindingID, c.CaptureID); len(events) != 0 {
		t.Fatal("native receipt retired source before final event bytes", events)
	}
	high := captureSourceSequence(t, f.n)
	checkCaptureSourceGap(t, f.n, c.BindingID, high, high, true)
	f.native.mu.Lock()
	f.native.badEvents = false
	f.native.mu.Unlock()
	if page, err := f.n.AndroidCapture.Events(t.Context(), f.p, "w", c.CaptureID, 1); err != nil || page.NextAfter != "2" {
		t.Fatal(page, err)
	}
	if events := captureSourceRetirements(t, f.n, c.BindingID, c.CaptureID); len(events) != 0 {
		t.Fatal("partial journal page retired source", events)
	}
	if page, err := f.n.AndroidCapture.Events(t.Context(), f.p, "w", c.CaptureID, 1); err != nil || page.NextAfter != "3" {
		t.Fatal(page, err)
	}
	record, _, err := f.n.AndroidCapture.record(t.Context(), "w", c.CaptureID)
	if err != nil || record.Capture.State != "closed" || record.Capture.EventAfter != "3" || record.Capture.ProofRef == "" {
		t.Fatal(record, err)
	}
	retirements := captureSourceRetirements(t, f.n, c.BindingID, c.CaptureID)
	if len(retirements) != 1 || retirements[0].Kind != "network.capture_gap" {
		t.Fatal("closing gap and source proof did not share their original transaction", retirements)
	}
	data := retirements[0].Data.(map[string]any)
	if data["nativeEventSequence"] != "3" || data["proofRef"] != record.Capture.ProofRef {
		t.Fatal("source retirement was detached from final page/proof", data)
	}
	var resource contracts.ResourceClosure
	if _, err := f.n.DB.GetInWorkspace(t.Context(), "closure", c.ResourceID, "w", &resource); err != nil || resource.Status != "closed" || resource.ProofRef != data["proofRef"] {
		t.Fatal(resource, err)
	}
	var final contracts.NativeNetworkCaptureEvent
	if _, err := f.n.DB.GetInWorkspace(t.Context(), "android_capture_event", c.CaptureID+":3", "w", &final); err != nil || final.Sequence != "3" || final.Sha256 != data["sha256"] {
		t.Fatal("source proof outran exact final bytes", final, err)
	}
	closed, err := strconv.ParseInt(retirements[0].Seq, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	checkCaptureSourceGap(t, f.n, c.BindingID, frozenBeforeStop, closed, true)
	checkCaptureSourceGap(t, f.n, c.BindingID, closed, closed, false)
	f.reopen(t)
	checkCaptureSourceGap(t, f.n, c.BindingID, frozenBeforeStop, closed, true)
	checkCaptureSourceGap(t, f.n, c.BindingID, closed, closed, false)
	if f.native.count("stop") != 1 {
		t.Fatal("journal handoff replayed Stop", f.native.count("stop"))
	}
}

func TestCaptureSourcesOverlapAcrossOpaqueAndSequentialNativeCaptures(t *testing.T) {
	f := androidCaptureNet(t)
	first := f.running(t)
	start := captureSourceSequence(t, f.n)
	upstream, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	served := make(chan error, 1)
	go func() {
		conn, err := upstream.Accept()
		if err != nil {
			served <- err
			return
		}
		defer conn.Close()
		_, err = io.Copy(conn, conn)
		served <- err
	}()
	opaque := transparentConnect(t, f.session.Address, upstream.Addr().String(), "opaque")
	gap := transparentEvent(t, f.n, first.BindingID, "network.capture_gap")
	// Native started first, so select the opaque source from its own opening
	// event rather than assuming the first gap on a shared binding is ours.
	opened := transparentEvent(t, f.n, first.BindingID, "network.tunnel_opened")
	source, _ := opened["captureSourceId"].(string)
	if source == "" || source == first.CaptureID {
		t.Fatal("opaque and native source identities conflated", opened, gap)
	}
	if _, err := f.n.AndroidCapture.Stop(t.Context(), f.p, "w", first.CaptureID, "first-source-stop", 0); err != nil {
		t.Fatal(err)
	}
	firstClosed := captureSourceSequence(t, f.n)
	checkCaptureSourceGap(t, f.n, first.BindingID, firstClosed, firstClosed, true)
	if err := opaque.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-served; err != nil {
		t.Fatal(err)
	}
	terminal := transparentEvent(t, f.n, first.BindingID, "network.tunnel_closed")
	if terminal["captureSourceId"] != source || terminal["captureSourceRetired"] != true {
		t.Fatal("opaque actual retirement not bound to its source", terminal)
	}
	opaqueClosed := captureSourceSequence(t, f.n)
	checkCaptureSourceGap(t, f.n, first.BindingID, opaqueClosed, opaqueClosed, false)
	checkCaptureSourceGap(t, f.n, first.BindingID, start, opaqueClosed, true)
	second := f.prepare(t, "second-source-prepare")
	if second.CaptureID == first.CaptureID || second.BindingID != first.BindingID {
		t.Fatal("fixture did not retain binding across independent captures", first, second)
	}
	if _, err := f.n.AndroidCapture.Consent(t.Context(), f.p, "w", second.CaptureID, "second-source-consent"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.n.AndroidCapture.Start(t.Context(), f.p, "w", second.CaptureID, "second-source-start"); err != nil {
		t.Fatal(err)
	}
	secondStarted := captureSourceSequence(t, f.n)
	checkCaptureSourceGap(t, f.n, first.BindingID, opaqueClosed, secondStarted, true)
	if _, err := f.n.AndroidCapture.Stop(t.Context(), f.p, "w", second.CaptureID, "second-source-stop", 0); err != nil {
		t.Fatal(err)
	}
	secondClosed := captureSourceSequence(t, f.n)
	checkCaptureSourceGap(t, f.n, first.BindingID, secondClosed, secondClosed, false)
	checkCaptureSourceGap(t, f.n, first.BindingID, opaqueClosed, secondClosed, true)
	checkCaptureSourceGap(t, f.n, first.BindingID, start, opaqueClosed, true)
}
