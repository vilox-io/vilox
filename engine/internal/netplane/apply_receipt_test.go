package netplane

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"
)

func TestCanceledApplyStoresCommittedOutcomeAndDoesNotStartNextTarget(t *testing.T) {
	n := setupNet(t)
	n.drain = 10 * time.Second
	entered, release := make(chan struct{}), make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
		io.WriteString(w, "old")
	}))
	defer upstream.Close()
	defer close(release)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s, err := n.Open(ctx, Session{WorkspaceID: "w", DeviceID: "first", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{}})
	if err != nil {
		t.Fatal(err)
	}
	second, err := n.Open(ctx, Session{WorkspaceID: "w", DeviceID: "second", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{}})
	if err != nil {
		t.Fatal(err)
	}
	client := proxyClient(t, s)
	defer client.CloseIdleConnections()
	flowDone := make(chan struct{})
	go func() {
		defer close(flowDone)
		if response, err := client.Get(upstream.URL); err == nil {
			io.Copy(io.Discard, response.Body)
			response.Body.Close()
		}
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("real proxy request never entered upstream")
	}
	rules := []Rule{{ID: "new", Action: "mock", Status: 200, Body: "new"}}
	review, err := n.Review(ctx, "w", "actor", rules, nil)
	if err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		result map[string]any
		err    error
	}
	finished := make(chan outcome, 1)
	go func() {
		result, err := n.ApplyReview(ctx, "w", "actor", review.ReviewID, []string{s.SessionID, second.SessionID}, map[string]string{s.SessionID: s.Generation, second.SessionID: second.Generation})
		finished <- outcome{result, err}
	}()
	deadline := time.After(5 * time.Second)
	for {
		wake := n.DB.Wake()
		current := capturedSession(t, n, s.SessionID)
		n.mu.Lock()
		planned := n.listeners[s.DeviceID].current.Info.State == "prepared"
		n.mu.Unlock()
		if current.Generation == "2" && planned {
			break
		}
		select {
		case <-wake:
		case <-deadline:
			t.Fatal("apply never reached committed edit with a draining real request")
		}
	}
	cancel()
	var got outcome
	select {
	case got = <-finished:
	case <-time.After(6 * time.Second):
		t.Fatal("cancellation discarded or blocked final receipt")
	}
	if got.err != nil || got.result["state"] != "partial" {
		t.Fatal(got)
	}
	results := got.result["results"].([]map[string]any)
	if len(results) != 2 || results[0]["state"] != "pending_unbound" || results[0]["generation"] != "2" || results[1]["state"] != "not_started" {
		t.Fatal("committed edit or unstarted target was misreported", results)
	}
	if current := capturedSession(t, n, second.SessionID); !reflect.DeepEqual(current, second) {
		t.Fatal("canceled apply edited a later target", current)
	}
	var stored struct {
		State   string           `json:"state"`
		Results []map[string]any `json:"results"`
	}
	if _, err := n.DB.Get(context.Background(), "mock_set", got.result["mockSetId"].(string), &stored); err != nil || stored.State != "partial" || !reflect.DeepEqual(stored.Results, results) {
		t.Fatal("receipt was lost with request cancellation", stored, err)
	}
	select {
	case <-flowDone:
	case <-time.After(5 * time.Second):
		t.Fatal("canceled activation did not release the original proxy request")
	}
}

func TestApplyReceiptWriteFailureRetainsKnownAppliedRevision(t *testing.T) {
	n := setupNet(t)
	ctx := context.Background()
	s := openMock(t, n, "old")
	if _, err := n.DB.DB.ExecContext(ctx, `CREATE TRIGGER fail_mock_receipt BEFORE UPDATE ON docs WHEN NEW.kind='mock_set' BEGIN SELECT RAISE(ABORT,'receipt store unavailable'); END;`); err != nil {
		t.Fatal(err)
	}
	result, err := applyRules(t, n, ctx, "w", []string{s.SessionID}, map[string]string{s.SessionID: s.Generation}, []Rule{{ID: "new", Action: "mock", Status: 200, Body: "new"}})
	var failure *ApplyError
	if result != nil || !errors.As(err, &failure) || failure.Error() != "NETWORK_APPLY_RECEIPT_NOT_DURABLE" || failure.Receipt["mockSetId"] == "" {
		t.Fatal("known receipt was reduced to a generic storage error", result, err)
	}
	current := capturedSession(t, n, s.SessionID)
	rows := failure.Receipt["results"].([]map[string]any)
	if current.Generation != "2" || current.State != "active" || current.MockSetID != failure.Receipt["mockSetId"] || len(rows) != 1 || rows[0]["state"] != "applied" || rows[0]["generation"] != "2" || rows[0]["bindingId"] != current.BindingID {
		t.Fatal("receipt does not identify the already applied revision", current, rows)
	}
	var pending map[string]any
	if _, err := n.DB.Get(ctx, "mock_set", current.MockSetID, &pending); err != nil || pending["state"] != "pending" {
		t.Fatal("failed receipt was advertised durable", pending, err)
	}
	if n.DB.DispatchError() == nil {
		t.Fatal("actual store failure did not block new external dispatch")
	}
}
