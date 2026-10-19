package api

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReadyMeansPrivateSocketAcceptsImmediateRequest(t *testing.T) {
	directory, err := os.MkdirTemp("", "vilox-ready-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(directory)
	s := &Server{Socket: filepath.Join(directory, "h.sock")}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan struct{})
	finished := make(chan error, 1)
	go func() {
		finished <- s.Serve(ctx, func() error {
			info, err := os.Stat(s.Socket)
			if err != nil {
				return err
			}
			if info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0600 {
				return errors.New("ready socket is not private")
			}
			close(ready)
			return nil
		})
	}()
	select {
	case <-ready:
	case err := <-finished:
		t.Fatalf("server exited before readiness: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("server never announced readiness")
	}
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", s.Socket)
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: time.Second}
	response, err := client.Get("http://vilox/missing-route")
	if err != nil {
		t.Fatal("immediate request after readiness failed:", err)
	}
	io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusNotFound {
		t.Fatal("request did not reach the configured handler")
	}
	cancel()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("server did not close after cancellation")
	}
}

func TestReadinessIsNotPublishedWhenSocketCannotBeBound(t *testing.T) {
	path := filepath.Join(t.TempDir(), "not-a-socket")
	if err := os.WriteFile(path, []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	called := false
	s := &Server{Socket: path}
	err := s.Serve(context.Background(), func() error { called = true; return nil })
	if err == nil || called {
		t.Fatal("unbound endpoint announced readiness", err)
	}
	bytes, err := os.ReadFile(path)
	if err != nil || string(bytes) != "preserve" {
		t.Fatal("existing non-socket path was changed")
	}
}
