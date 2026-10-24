package webview

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestCDPMutationIsSentOnceAndDisconnectRemainsUnknown(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		var request map[string]any
		if conn.ReadJSON(&request) == nil {
			calls.Add(1)
		}
		// Deliberately lose the reply after consuming the mutation command.
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	page, err := NewCDPPage(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/devtools/page/test")
	if err != nil {
		t.Fatal(err)
	}
	defer page.Close()
	_, err = page.Call(ctx, "Runtime.callFunctionOn", map[string]any{}, true)
	if err == nil || !WasSent(err) {
		t.Fatalf("dispatched mutation lost uncertainty: %v", err)
	}
	_, err = page.Call(ctx, "Runtime.callFunctionOn", map[string]any{}, true)
	if err == nil || WasSent(err) || calls.Load() != 1 {
		t.Fatalf("closed protocol connection resent input: calls=%d err=%v", calls.Load(), err)
	}
}

func TestCDPRepliesMustMatchTheCurrentCommand(t *testing.T) {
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
		_ = conn.WriteJSON(map[string]any{"id": request.ID + 100, "result": map[string]any{"wrong": true}})
		_ = conn.WriteJSON(map[string]any{"method": "Runtime.executionContextCreated", "params": map[string]any{}})
		_ = conn.WriteJSON(map[string]any{"id": request.ID, "result": map[string]any{"correct": true}})
	}))
	defer server.Close()
	page, err := NewCDPPage(context.Background(), "ws"+strings.TrimPrefix(server.URL, "http")+"/devtools/page/test")
	if err != nil {
		t.Fatal(err)
	}
	defer page.Close()
	raw, err := page.Call(context.Background(), "Runtime.evaluate", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]bool
	if json.Unmarshal(raw, &result) != nil || !result["correct"] || result["wrong"] {
		t.Fatal(string(raw))
	}
}

func TestCDPDiscoveryRefusesOwnerChangeDuringRead(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`[{"id":"page","type":"page","title":"fixture","url":"http://fixture.invalid/","webSocketDebuggerUrl":"ws://untrusted.example/devtools/page/page"}]`))
	}))
	defer server.Close()
	var reads atomic.Int64
	browser, err := NewCDPBrowser(server.URL, "dev.vilox.demo", func(context.Context) (Owner, error) {
		generation := "one"
		if reads.Add(1) > 1 {
			generation = "two"
		}
		return Owner{App: "dev.vilox.demo", ProcessID: "10", ProcessStart: generation, Proof: generation}, nil
	}, func(context.Context) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	if targets, err := browser.Targets(context.Background()); err == nil || len(targets.Targets) > 0 {
		t.Fatalf("read crossed App process generation: %+v %v", targets, err)
	}
}

func TestProtocolCannotConnectToAuthorSuppliedRemoteEndpoint(t *testing.T) {
	for _, endpoint := range []string{"ws://192.0.2.1:9222/devtools/page/a", "wss://127.0.0.1:9222/devtools/page/a", "ws://user:password@127.0.0.1:9222/devtools/page/a", "ws://127.0.0.1:9222/arbitrary", "ws://127.0.0.1:9222/devtools/page/a?token=raw"} {
		if _, err := NewCDPPage(context.Background(), endpoint); err == nil {
			t.Fatalf("endpoint was accepted: %s", endpoint)
		}
	}
}

func TestBrowserClosureFailureCannotBecomeSuccessfulOnRepeatedClose(t *testing.T) {
	calls := 0
	browser, err := NewCDPBrowser("http://127.0.0.1:12345", "dev.vilox.demo", func(context.Context) (Owner, error) { return Owner{}, nil }, func(context.Context) error { calls++; return errors.New("route still owned elsewhere") })
	if err != nil {
		t.Fatal(err)
	}
	if browser.Close() == nil || browser.Close() == nil || calls != 1 {
		t.Fatal("a previous unconfirmed route closure was erased", calls)
	}
}
