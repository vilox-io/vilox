package api

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestServeWaitsForActiveHTTPBeforeReturningToResourceCleanup(t *testing.T) {
	dir, err := os.MkdirTemp("", "vilox-shutdown-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	s := &Server{Socket: filepath.Join(dir, "h.sock")}
	entered, cancelled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var once sync.Once
	leave := func() { once.Do(func() { close(release) }) }
	defer leave()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready, finished := make(chan struct{}), make(chan error, 1)
	go func() {
		finished <- s.Serve(ctx, func() error {
			s.server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(entered)
				<-r.Context().Done()
				close(cancelled)
				<-release
				io.WriteString(w, "handler released its owned response")
			})
			close(ready)
			return nil
		})
	}()
	select {
	case <-ready:
	case <-time.After(time.Second):
		t.Fatal("server not ready")
	}
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", s.Socket)
	}}
	defer transport.CloseIdleConnections()
	clientDone := make(chan error, 1)
	go func() {
		response, err := (&http.Client{Transport: transport, Timeout: 3 * time.Second}).Get("http://vilox/block")
		if err == nil {
			_, err = io.Copy(io.Discard, response.Body)
			response.Body.Close()
		}
		clientDone <- err
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("handler not entered")
	}
	cancel()
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("shutdown did not notify active HTTP context")
	}
	select {
	case err := <-finished:
		t.Fatal("Serve released daemon dependencies before HTTP drain", err)
	default:
	}
	leave()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("drained server did not finish")
	}
	if err := <-clientDone; err != nil {
		t.Fatal("draining response lost before handler retired", err)
	}
}

func TestHTTPShutdownTimeoutClosesTransportAndReturnsFailure(t *testing.T) {
	entered, cancelled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	defer close(release)
	s := &Server{server: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
		close(cancelled)
		<-release
	})}}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go s.server.Serve(listener)
	defer s.server.Close()
	clientDone := make(chan error, 1)
	go func() {
		response, err := (&http.Client{Timeout: 2 * time.Second}).Get("http://" + listener.Addr().String())
		if response != nil {
			response.Body.Close()
		}
		clientDone <- err
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("handler not entered")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err = s.shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("shutdown timeout claimed normal completion", err)
	}
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("expired shutdown left active connection open")
	}
	if err = <-clientDone; err == nil {
		t.Fatal("transport cut was reported as a successful response")
	}
}

func TestServeShutdownDrainsEventSubscriptions(t *testing.T) {
	s, token := testAPI(t)
	dir, err := os.MkdirTemp("", "vilox-events-stop-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	s.Socket = filepath.Join(dir, "h.sock")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() { done <- s.Serve(ctx, func() error { close(ready); return nil }) }()
	select {
	case <-ready:
	case <-time.After(time.Second):
		t.Fatal("server not ready")
	}
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", s.Socket)
	}}
	defer transport.CloseIdleConnections()
	request, _ := http.NewRequest("GET", "http://vilox/events", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := (&http.Client{Transport: transport, Timeout: 3 * time.Second}).Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatal(response.Status)
	}
	cancel()
	if _, err = io.Copy(io.Discard, response.Body); err != nil {
		t.Fatal("subscription failed instead of draining", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("event subscription prevented graceful exit")
	}
}
