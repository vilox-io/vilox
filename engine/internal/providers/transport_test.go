package providers

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestFenceTransportIndependentOfBlockedInputAndReads(t *testing.T) {
	block := make(chan struct{})
	started := make(chan string, 3)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/input" || r.URL.Path == "/v1/observe" {
			started <- r.URL.Path
			<-block
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{}`))
	}))
	defer server.Close()
	certificate := server.TLS.Certificates[0]
	var certPEM []byte
	for _, der := range certificate.Certificate {
		certPEM = append(certPEM, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})...)
	}
	private, e := x509.MarshalPKCS8PrivateKey(certificate.PrivateKey)
	if e != nil {
		t.Fatal(e)
	}
	agent, e := NewAgent(server.URL, certPEM, certPEM, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private}), "")
	if e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	for _, operation := range []string{"input", "observe", "observe"} {
		wg.Add(1)
		go func(op string) {
			defer wg.Done()
			var result map[string]any
			_ = agent.Call(context.Background(), op, map[string]any{}, &result)
		}(operation)
	}
	for i := 0; i < 3; i++ {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			close(block)
			t.Fatal("blocked lanes did not start")
		}
	}
	start := time.Now()
	var result map[string]any
	e = agent.Call(context.Background(), "fence", map[string]any{}, &result)
	if e != nil || time.Since(start) > 500*time.Millisecond {
		close(block)
		t.Fatal("fence queued behind blocked IO", e)
	}
	close(block)
	wg.Wait()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if e = agent.Close(ctx); e != nil {
		t.Fatal(e)
	}
	if e = agent.Call(ctx, "journal", map[string]any{}, &result); e == nil || !strings.Contains(e.Error(), "CLOSED") {
		t.Fatal(e)
	}
}
