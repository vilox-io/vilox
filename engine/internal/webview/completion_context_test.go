package webview

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestProtocolMutationDrainKeepsOriginalDeadlineWithoutCallerCancellation(t *testing.T) {
	deadline := time.Now().Add(time.Second)
	parent, cancel := context.WithDeadline(context.Background(), deadline)
	mutation, finish := protocolCallContext(parent, true)
	defer finish()
	read, finishRead := protocolCallContext(parent, false)
	defer finishRead()
	cancel()
	if mutation.Err() != nil || read.Err() != context.Canceled {
		t.Fatal("call cancellation and accepted mutation drain were conflated", mutation.Err(), read.Err())
	}
	if actual, ok := mutation.Deadline(); !ok || !actual.Equal(deadline) {
		t.Fatal("mutation cancellation renewed its deadline", actual, deadline)
	}
}

func TestCDPAdmittedMutationRecordsItsLateMatchingReplyAfterCancellation(t *testing.T) {
	received, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		var request struct {
			ID int `json:"id"`
		}
		if conn.ReadJSON(&request) != nil {
			return
		}
		calls.Add(1)
		close(received)
		<-release
		_ = conn.WriteJSON(map[string]any{"id": request.ID, "result": map[string]any{"phase": "completed"}})
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	page, err := NewCDPPage(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/devtools/page/original")
	if err != nil {
		t.Fatal(err)
	}
	defer page.Close()
	type result struct {
		raw json.RawMessage
		err error
	}
	done := make(chan result, 1)
	go func() { raw, err := page.Call(ctx, "Runtime.callFunctionOn", nil, true); done <- result{raw, err} }()
	<-received
	cancel()
	select {
	case early := <-done:
		close(release)
		t.Fatal("caller cancellation discarded an admitted command before its reply", early.err)
	default:
	}
	close(release)
	actual := <-done
	var reply struct{ Phase string }
	if actual.err != nil || json.Unmarshal(actual.raw, &reply) != nil || reply.Phase != "completed" || calls.Load() != 1 {
		t.Fatal("late command completion was lost or repeated", string(actual.raw), actual.err, calls.Load())
	}
	if _, err := page.Call(ctx, "Runtime.callFunctionOn", nil, true); err == nil || WasSent(err) || calls.Load() != 1 {
		t.Fatal("cancelled caller admitted another mutation", err, calls.Load())
	}
}
