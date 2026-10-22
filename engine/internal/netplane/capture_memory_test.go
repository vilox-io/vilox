package netplane

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func nMemoryForTest() *captureMemory {
	return newCaptureMemory(contracts.MaxCaptureMemoryBytes, contracts.MaxWorkspaceCaptureMemoryBytes)
}

func TestCaptureMemoryChargesWorkspaceGlobalAndTransientGrowth(t *testing.T) {
	pool := newCaptureMemory(24, 16)
	a := captureBuffer{pool: pool, workspace: "one"}
	defer a.close()
	b := captureBuffer{pool: pool, workspace: "two"}
	defer b.close()
	if !a.append([]byte("12345678")) || !b.append([]byte("12345678")) {
		t.Fatal("initial capture rejected")
	}
	// The first8 bytes and next16-byte allocation must coexist while copying.
	if a.append([]byte("x")) {
		t.Fatal("transient growth bypassed workspace memory cap")
	}
	if pool.acquire("three", 9) {
		t.Fatal("global memory cap bypassed")
	}
	a.close()
	c := captureBuffer{pool: pool, workspace: "one"}
	defer c.close()
	if !c.append([]byte("1234567890123456")) {
		t.Fatal("released capture allocation was not reusable")
	}
	if string(c.Bytes()) != "1234567890123456" || pool.used != 24 {
		t.Fatal(string(c.Bytes()), pool.used)
	}
}

func TestCaptureBudgetGapNeverChangesForwardedBytesOrCompleteHash(t *testing.T) {
	pool := newCaptureMemory(16, 8)
	body := strings.Repeat("capture-budget-", 100)
	c := newCapture(strings.NewReader(body), pool, "w")
	defer c.prefix.close()
	var forwarded bytes.Buffer
	if _, err := io.Copy(&forwarded, c); err != nil {
		t.Fatal(err)
	}
	if forwarded.String() != body || c.digest() != privacy.Hash([]byte(body)) || c.total != int64(len(body)) || !c.truncated || !c.memoryExhausted {
		t.Fatal("forwarding or evidence gap incorrect", c)
	}
	if pool.used > 16 {
		t.Fatal("aggregate budget exceeded", pool.used)
	}
}

func TestCaptureMemoryConcurrentAdmissionNeverExceedsAggregateLimit(t *testing.T) {
	pool := newCaptureMemory(64, 64)
	release := make(chan struct{})
	admitted := make(chan bool, 20)
	var group sync.WaitGroup
	for i := 0; i < 20; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			ok := pool.acquire("w", 8)
			admitted <- ok
			<-release
			if ok {
				pool.release("w", 8)
			}
		}()
	}
	count := 0
	for i := 0; i < 20; i++ {
		if <-admitted {
			count++
		}
	}
	pool.mu.Lock()
	used := pool.used
	pool.mu.Unlock()
	if count != 8 || used != 64 {
		t.Fatal("concurrent capture admission exceeded or lost budget", count, used)
	}
	close(release)
	group.Wait()
	if pool.used != 0 {
		t.Fatal("capture memory reservation leaked", pool.used)
	}
}

func TestHTTPForwardsWholeBodyWhenCaptureMemoryExhausted(t *testing.T) {
	n := setupNet(t)
	n.captureMemory = newCaptureMemory(64, 64)
	body := strings.Repeat("body-", 1000)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.Copy(io.Discard, r.Body); w.Write([]byte(body)) }))
	defer origin.Close()
	session, err := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	client := proxyClient(t, session)
	defer client.CloseIdleConnections()
	response, err := client.Post(origin.URL, "application/octet-stream", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	actual, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || string(actual) != body {
		t.Fatal("capture pressure changed transport", len(actual), err)
	}
	flow := savedFlow(t, n, "w")
	if !flow.Truncated || !flow.Incomplete || flow.Error != "capture_memory_budget_exhausted" || flow.ResponseHash != privacy.Hash([]byte(body)) || flow.ResponseSize != "5000" {
		t.Fatal(flow)
	}
	n.captureMemory.mu.Lock()
	used := n.captureMemory.used
	n.captureMemory.mu.Unlock()
	if used != 0 {
		t.Fatal("terminal flow kept capture allocations", used)
	}
}
