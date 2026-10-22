package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func savedFlow(t *testing.T, n *Netplane, workspace string) contracts.Flow {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		rows, err := n.DB.List(context.Background(), "flow", workspace)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			var flow contracts.Flow
			if err = json.Unmarshal(row, &flow); err != nil {
				t.Fatal(err)
			}
			if flow.Lifecycle != "open" {
				return flow
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("proxy did not persist its terminal capture")
		}
		time.Sleep(time.Millisecond * 10)
	}
}
func proxyClient(t *testing.T, session Session) *http.Client {
	t.Helper()
	u, err := url.Parse("http://" + session.Address)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(u)}, Timeout: 5 * time.Second}
}
func TestCurrentWorkspacePrivacyProtectsHeadersAndSecretsBeforeAnyInput(t *testing.T) {
	n := setupNet(t)
	ctx := context.Background()
	fake := "isolated-secret-before-device-input"
	if err := n.Privacy.Keys.Set("secret/network", []byte(fake)); err != nil {
		t.Fatal(err)
	}
	w := contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{"secretRefs": []any{"keychain:vilox/network"}}, Privacy: map[string]any{"sensitiveHeaders": []any{"X-Private"}}}
	if err := n.DB.Put(ctx, "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	session := openMock(t, n, "ok")
	request, err := http.NewRequest("GET", "http://upstream.invalid/home?token="+fake, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("x-private", "private-header-fake")
	request.Header.Set("X-Token", fake)
	response, err := proxyClient(t, session).Do(request)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, response.Body)
	response.Body.Close()
	flow := savedFlow(t, n, "w")
	raw, _ := json.Marshal(flow)
	if flow.RequestHeaders["X-Private"] != "[redacted]" || strings.Contains(string(raw), fake) || strings.Contains(string(raw), "private-header-fake") {
		t.Fatal("workspace privacy was not applied before capture", flow)
	}
}
func TestResponsePersistenceReloadsChangedHeaderPolicy(t *testing.T) {
	n := setupNet(t)
	ctx := context.Background()
	entered, release := make(chan struct{}), make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
		w.Header().Set("X-Response-Private", "response-fake")
		io.WriteString(w, "ok")
	}))
	defer upstream.Close()
	session, err := n.Open(ctx, Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	client := proxyClient(t, session)
	go func() {
		r, _ := http.NewRequest("GET", upstream.URL, nil)
		r.Header.Set("X-Request-Private", "request-fake")
		response, err := client.Do(r)
		if err == nil {
			io.Copy(io.Discard, response.Body)
			response.Body.Close()
		}
		done <- err
	}()
	<-entered
	w := contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{}, Privacy: map[string]any{"sensitiveHeaders": []string{"x-request-private", "x-response-private"}}}
	if err = n.DB.Put(ctx, "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	flow := savedFlow(t, n, "w")
	if flow.RequestHeaders["X-Request-Private"] != "[redacted]" || flow.ResponseHeaders["X-Response-Private"] != "[redacted]" {
		t.Fatal("capture retained stale privacy policy", flow)
	}
}
func TestUnavailableWorkspaceSecretRejectsBeforeUpstreamEffect(t *testing.T) {
	n := setupNet(t)
	ctx := context.Background()
	var called atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called.Add(1); io.WriteString(w, "should not run") }))
	defer upstream.Close()
	session, err := n.Open(ctx, Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	w := contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{"secretRefs": []string{"keychain:vilox/not-present"}}, Privacy: map[string]any{}}
	if err = n.DB.Put(ctx, "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	response, err := proxyClient(t, session).Get(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if response.StatusCode != 503 || called.Load() != 0 {
		t.Fatal("privacy failure allowed unprotected upstream effect", response.StatusCode, called.Load())
	}
}
