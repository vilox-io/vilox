package providers

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAgentStreamMJPEG(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary=vilox")
		_, _ = io.WriteString(w, "--vilox\r\nContent-Type: image/jpeg\r\nContent-Length: 2\r\n\r\nok\r\n")
	}))
	defer server.Close()
	agent, err := NewAgent(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := agent.Stream(context.Background(), "mjpeg", map[string]int{"fps": 10, "maxSide": 1280})
	if err != nil {
		t.Fatal(err)
	}
	frame, err := io.ReadAll(stream)
	if err != nil || string(frame) != "--vilox\r\nContent-Type: image/jpeg\r\nContent-Length: 2\r\n\r\nok\r\n" {
		t.Fatalf("stream = %q, %v", frame, err)
	}
	if err = stream.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err = agent.Close(ctx); err != nil {
		t.Fatal(err)
	}
}
