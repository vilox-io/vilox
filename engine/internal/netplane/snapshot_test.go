package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"io"
	"testing"
	"time"
)

func TestBorrowSealsManualHistoryBeforeBindingChangesAndRestore(t *testing.T) {
	n := setupNet(t)
	session := openMock(t, n, "before-borrow")
	ctx := context.Background()
	client := proxyClient(t, session)
	defer client.CloseIdleConnections()
	response, err := client.Get("http://upstream.invalid/home")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || string(body) != "before-borrow" {
		t.Fatal(string(body), err)
	}
	if _, err = n.Borrow(ctx, "w", session.SessionID, session.DeviceID, "run"); err != nil {
		t.Fatal(err)
	}
	snapshots, err := snapshotHistory(t, n, "w", session.SessionID)
	if err != nil || len(snapshots) != 1 {
		t.Fatal(snapshots, err)
	}
	snapshot := snapshots[0]
	if snapshot.State != "sealed" || snapshot.Reason != "borrow" || snapshot.InFlight != 0 || snapshot.BindingID != session.BindingID || len(snapshot.Flows) != 1 {
		t.Fatalf("not a retired complete flow set: %#v", snapshot)
	}
	var original contracts.Binding
	if _, err = n.DB.Get(ctx, "binding", session.BindingID, &original); err != nil || original.State != "sealed" {
		t.Fatal(original, err)
	}
	if _, err = n.ActivateRun(ctx, "w", session.DeviceID, "run", session.SessionID, "run-revision", endpointTestClient(), "", nil, contracts.NetworkEnvironment{}); err != nil {
		t.Fatal(err)
	}
	if _, err = n.CloseRun(ctx, "w", session.SessionID, session.DeviceID, "run"); err != nil {
		t.Fatal(err)
	}
	restored, err := n.Resume(ctx, "w", capturedSession(t, n, session.SessionID))
	if err != nil {
		t.Fatal(err)
	}
	if restored.BindingID == snapshot.BindingID {
		t.Fatal("restore reused retired binding")
	}
	after, err := snapshotHistory(t, n, "w", session.SessionID)
	if err != nil || len(after) != 1 || after[0].Flows[0].FlowID != snapshot.Flows[0].FlowID || after[0].BindingID != session.BindingID {
		t.Fatal("historical snapshot disappeared after restore", after, err)
	}
	if _, err = n.SnapshotPage(ctx, "another-workspace", session.SessionID, "", 100); err == nil {
		t.Fatal("missing/foreign workspace readable")
	}
}

func TestBorrowCannotSealWhileManualCaptureProducerStillActive(t *testing.T) {
	n := setupNet(t)
	session := openMock(t, n, "body")
	n.mu.Lock()
	binding := n.listeners[session.SessionID].current
	binding.Active.Add(1)
	n.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := make(chan error, 1)
	go func() {
		_, err := n.Borrow(ctx, "w", session.SessionID, session.DeviceID, "run")
		finished <- err
	}()
	// Cancel after the durable borrow claim reaches the producer drain. A
	// wall-clock timeout may expire in an earlier SQLite commit under load.
	select {
	case <-binding.ctx.Done():
	case err := <-finished:
		binding.Active.Add(-1)
		t.Fatal("borrow exited before producer drain", err)
	case <-time.After(5 * time.Second):
		binding.Active.Add(-1)
		t.Fatal("borrow never reached producer drain")
	}
	cancel()
	err := <-finished
	binding.Active.Add(-1)
	if err == nil {
		t.Fatal("in-flight producer called sealed")
	}
	snapshots, err := snapshotHistory(t, n, "w", session.SessionID)
	if err != nil || len(snapshots) != 1 || snapshots[0].State != "unresolved" {
		t.Fatal(snapshots, err)
	}
	var current Session
	if _, err = n.DB.Get(context.Background(), "network_session", session.SessionID, &current); err != nil || current.State != "paused" || current.Owner.Kind != "run" || current.Owner.RunID != "run" {
		t.Fatal("borrow failure silently reopened manual session", current, err)
	}
}

func snapshotHistory(t *testing.T, n *Netplane, workspace, session string) ([]Snapshot, error) {
	t.Helper()
	page, err := n.SnapshotPage(context.Background(), workspace, session, "", 100)
	if err != nil {
		return nil, err
	}
	result := []Snapshot{}
	for _, summary := range page.Snapshots {
		var snap Snapshot
		if _, err = n.DB.GetInWorkspace(context.Background(), "manual_network_snapshot", summary.SnapshotID, workspace, &snap); err != nil {
			return nil, err
		}
		result = append(result, snap)
	}
	return result, nil
}
