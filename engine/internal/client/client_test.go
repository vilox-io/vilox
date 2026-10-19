package client

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEventChannelOutlivesRPCBudgetAndClosesWithCaller(t *testing.T) {
	directory, err := os.MkdirTemp("", "vilox-events-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(directory)
	socket := filepath.Join(directory, "h.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/events" || r.Header.Get("Authorization") != "Bearer isolated-token" {
			http.Error(w, "denied", 403)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, ": ready\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-time.After(50 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
		fmt.Fprint(w, "data: {\"seq\":\"1\"}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})}
	go server.Serve(listener)
	defer server.Close()
	c := New(socket, "isolated-token")
	c.HTTP.Timeout = 5 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	response, err := c.OpenEvents(ctx, "workspace=isolated&after=0", "")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	first := make([]byte, len(": ready\n\n"))
	if _, err = io.ReadFull(response.Body, first); err != nil {
		t.Fatal(err)
	}
	second := make([]byte, len("data: {\"seq\":\"1\"}\n\n"))
	if _, err = io.ReadFull(response.Body, second); err != nil || !strings.Contains(string(second), "seq") {
		t.Fatal(string(second), err)
	}
	cancel()
	if _, err = response.Body.Read(make([]byte, 1)); err == nil {
		t.Fatal("cancelled event channel remained readable")
	}
}

func TestRPCAllowsNativePreparationToReturnItsDurableResult(t *testing.T) {
	directory, err := os.MkdirTemp("", "vilox-preparation-rpc-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(directory)
	socket := filepath.Join(directory, "h.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The previous 5-second response-header cutoff cancelled a successful setup
		// while its owned platform operation was still producing a durable receipt.
		select {
		case <-time.After(5100 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"result":{"state":"completed"}}`)
	})}
	go server.Serve(listener)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	result, err := New(socket, "scoped-token").Call(ctx, "device.prepare", "w", map[string]any{"deviceId": "d"})
	if err != nil || !strings.Contains(string(result), "completed") {
		t.Fatal("client discarded slow durable native result", string(result), err)
	}
}
