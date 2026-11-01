package netplane

import (
	"io"
	"net"
	"strconv"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestLiveOpaqueTunnelCannotProveRequestAbsenceOrCompleteRecording(t *testing.T) {
	n := setupNet(t)
	session, binding := scopedAttempt(t, n, "gap-device", "gap-run", "gap-attempt", nil)
	recording, err := n.StartAttemptRecording(t.Context(), "w", binding.BindingID, contracts.AttemptNetRecordStartParams{})
	if err != nil {
		t.Fatal(err)
	}
	upstream, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	finished := make(chan error, 1)
	go func() {
		conn, err := upstream.Accept()
		if err != nil {
			finished <- err
			return
		}
		defer conn.Close()
		_, err = io.Copy(conn, conn)
		finished <- err
	}()
	conn := transparentConnect(t, session.Address, upstream.Addr().String(), "opaque")
	if _, err = conn.Write([]byte{0, 255, 0, 42}); err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 4)
	if _, err = io.ReadFull(conn, data); err != nil {
		t.Fatal(err)
	}
	facts, err := n.RequestAttempt(t.Context(), "w", binding.BindingID, contracts.AttemptNetRequestParams{Match: contracts.NetworkRequestMatch{Path: "/not-observable"}, Times: networkNumber(0), TimeoutMs: networkNumber(0)})
	if err != nil || facts.Count != 0 || facts.Complete {
		t.Fatalf("live opaque tunnel proved absence: %+v %v", facts, err)
	}
	observed, err := n.ObserveAttempt(t.Context(), "w", binding.BindingID, contracts.AttemptNetObserveParams{TimeoutMs: networkNumber(0)})
	if err != nil || observed.Complete {
		t.Fatal("live gap omitted from observation", observed, err)
	}
	stopped, err := n.StopAttemptRecording(t.Context(), "w", binding.BindingID, contracts.AttemptNetRecordStopParams{RecordingID: recording.RecordingID})
	if err != nil || stopped.State != "incomplete" || stopped.ArchiveEvidenceID != "" {
		t.Fatal("live gap produced replayable archive", stopped, err)
	}
	if err = conn.Close(); err != nil {
		t.Fatal(err)
	}
	if err = <-finished; err != nil {
		t.Fatal(err)
	}
	terminal := transparentEvent(t, n, binding.BindingID, "network.tunnel_closed")
	if terminal["producersRetired"] != true {
		t.Fatal("retirement is not proved", terminal)
	}
	text, err := n.DB.Seq(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	after, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	observed, err = n.ObserveAttempt(t.Context(), "w", binding.BindingID, contracts.AttemptNetObserveParams{AfterSeq: &after, TimeoutMs: networkNumber(0)})
	if err != nil || !observed.Complete {
		t.Fatal("retired gap poisoned later independent window", observed, err)
	}
	facts, err = n.RequestAttempt(t.Context(), "w", binding.BindingID, contracts.AttemptNetRequestParams{Times: networkNumber(0), TimeoutMs: networkNumber(0)})
	if err != nil || facts.Complete {
		t.Fatal("retirement rewrote historical loss", facts, err)
	}
	_, neighbor := scopedAttempt(t, n, "clean-device", "clean-run", "clean-attempt", nil)
	facts, err = n.RequestAttempt(t.Context(), "w", neighbor.BindingID, contracts.AttemptNetRequestParams{Times: networkNumber(0), TimeoutMs: networkNumber(0)})
	if err != nil || !facts.Complete {
		t.Fatal("gap crossed attempt boundary", facts, err)
	}
}
