package webui

import (
	"bufio"
	"context"
	"dev.vilox/engine/internal/client"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func TestBridgeRequiresExactLoopbackOrigin(t *testing.T) {
	for _, raw := range []string{"http://example.com:5123", "http://192.168.1.2:5123", "https://127.0.0.1:5123", "http://user@127.0.0.1:5123", "http://127.0.0.1:5123/path", "http://127.0.0.1:5123?extra=1", "http://127.0.0.1:5123#fragment"} {
		if _, err := ParseOrigin(raw); err == nil {
			t.Fatal("non-exact origin accepted", raw)
		}
	}
	raw := "http://127.0.0.1:5123"
	origin, err := ParseOrigin(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		method, origin, fetchSite, host string
		allowed                         bool
	}{
		{"POST", raw, "same-origin", "127.0.0.1:5123", true},
		{"POST", "http://attacker.example", "cross-site", "127.0.0.1:5123", false},
		{"POST", "", "same-origin", "127.0.0.1:5123", false},
		{"POST", raw, "same-origin", "attacker.example:5123", false},
		{"GET", "", "same-origin", "127.0.0.1:5123", true},
		{"GET", "", "cross-site", "127.0.0.1:5123", false},
		{"GET", "", "same-origin", "attacker.example:5123", false},
	} {
		request := httptest.NewRequest(test.method, "http://"+test.host+"/rpc", nil)
		request.Header.Set("Origin", test.origin)
		request.Header.Set("Sec-Fetch-Site", test.fetchSite)
		if AllowsRequest(raw, origin, request) != test.allowed {
			t.Fatal("unexpected origin decision", test)
		}
	}
}

// Exercise the real Unix HTTP transport, not a device or a substitute native executor.
func unixEngine(t *testing.T, handler http.Handler) *client.Client {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "vilox-web-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	socket := filepath.Join(root, "engine.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: handler}
	go server.Serve(ln)
	c := client.New(socket, "test-desktop-control-token")
	t.Cleanup(func() { c.HTTP.CloseIdleConnections(); server.Close() })
	return c
}
func browser(t *testing.T, c *client.Client) *httptest.Server {
	t.Helper()
	server := httptest.NewUnstartedServer(nil)
	origin := "http://" + server.Listener.Addr().String()
	assets := fstest.MapFS{
		"index.html":    &fstest.MapFile{Data: []byte("<!doctype html><main>Studio</main>")},
		"assets/app.js": &fstest.MapFile{Data: []byte("console.log('studio')")},
	}
	handler, err := Handler(c, origin, "/__vilox", assets)
	if err != nil {
		t.Fatal(err)
	}
	server.Config.Handler = handler
	server.Start()
	t.Cleanup(server.Close)
	return server
}
func responseBody(t *testing.T, response *http.Response) string {
	t.Helper()
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}
func TestProductionBrowserServesUIAndForwardsExactRPCOverEngineSocket(t *testing.T) {
	forwarded := make(chan string, 1)
	c := unixEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rpc" || r.Header.Get("Authorization") != "Bearer test-desktop-control-token" {
			t.Error("incorrect Engine request")
		}
		body, _ := io.ReadAll(r.Body)
		forwarded <- string(body)
		w.Header().Set("Authorization", "Bearer test-desktop-control-token")
		io.WriteString(w, `{"result":{"connected":true}}`)
	}))
	server := browser(t, c)
	for _, item := range []struct {
		path, content string
		status        int
	}{
		{"/", "Studio", 200}, {"/runs/current", "Studio", 200},
		{"/assets/app.js", "console.log", 200}, {"/assets/missing.js", "", 404},
		{"/__vilox/missing", "", 404}, {"/missing.json", "", 404},
		{"/__viloxish", "Studio", 200},
	} {
		response, err := server.Client().Get(server.URL + item.path)
		if err != nil {
			t.Fatal(err)
		}
		body := responseBody(t, response)
		if response.StatusCode != item.status || !strings.Contains(body, item.content) {
			t.Fatalf("%s status %d body %s", item.path, response.StatusCode, body)
		}
	}
	body := `{"method":"studio.status","requestId":"browser-request","params":{"large":9007199254740993}}`
	request, _ := http.NewRequest("POST", server.URL+"/__vilox/rpc", strings.NewReader(body))
	request.Header.Set("Origin", server.URL)
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	result := responseBody(t, response)
	if response.StatusCode != 200 || !json.Valid([]byte(result)) || strings.Contains(result, c.Token) || response.Header.Get("Authorization") != "" {
		t.Fatalf("invalid browser reply %d %s", response.StatusCode, result)
	}
	if got := <-forwarded; got != body {
		t.Fatalf("RPC body changed: %s", got)
	}
}
func TestProductionBrowserRejectsCrossSiteRebindingAndAttemptCalls(t *testing.T) {
	c := unixEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("rejected call reached Engine")
		w.WriteHeader(500)
	}))
	server := browser(t, c)
	for _, item := range []struct {
		origin, host, method string
		status               int
	}{
		{"http://attacker.example", "", "studio.status", 403},
		{"", "", "studio.status", 403},
		{server.URL, "attacker.example:5123", "studio.status", 403},
		{server.URL, "", "attempt.op", 400},
		{server.URL, "", "unknown.method", 400},
	} {
		request, _ := http.NewRequest("POST", server.URL+"/__vilox/rpc", strings.NewReader(`{"method":"`+item.method+`","params":{}}`))
		request.Header.Set("Origin", item.origin)
		if item.host != "" {
			request.Host = item.host
		}
		response, err := server.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		responseBody(t, response)
		if response.StatusCode != item.status {
			t.Fatalf("%+v returned %d", item, response.StatusCode)
		}
	}
}
func TestProductionBrowserEventsResumeAndCancelSameEngineStream(t *testing.T) {
	canceled := make(chan struct{})
	c := unixEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/events" || r.URL.Query().Get("workspace") != "workspace_test" || r.URL.Query().Get("after") != "41" || r.Header.Get("Last-Event-ID") != "41" || r.Header.Get("Authorization") != "Bearer test-desktop-control-token" {
			t.Error("event cursor or authorization not forwarded")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "id: 42\ndata: {\"eventId\":\"42\"}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(canceled)
	}))
	server := browser(t, c)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request, _ := http.NewRequestWithContext(ctx, "GET", server.URL+"/__vilox/events?workspace=workspace_test&after=41", nil)
	request.Header.Set("Sec-Fetch-Site", "same-origin")
	request.Header.Set("Last-Event-ID", "41")
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != 200 || response.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatal("event stream unavailable", response.StatusCode)
	}
	line, err := bufio.NewReader(response.Body).ReadString('\n')
	if err != nil || line != "id: 42\n" {
		t.Fatal("event did not stream", line, err)
	}
	cancel()
	response.Body.Close()
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("browser cancellation did not release Engine stream")
	}
}
func TestProductionBrowserRequiresRegularIndexAndReportsEventFailure(t *testing.T) {
	for _, assets := range []fstest.MapFS{{}, {"index.html": &fstest.MapFile{Mode: os.ModeDir}}} {
		if _, err := Handler(nil, "http://127.0.0.1:5123", "/__vilox", assets); err == nil {
			t.Fatal("invalid web assets accepted")
		}
	}
	c := unixEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	server := browser(t, c)
	request, _ := http.NewRequest("GET", server.URL+"/__vilox/events", nil)
	request.Header.Set("Sec-Fetch-Site", "same-origin")
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	responseBody(t, response)
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Fatal("upstream failure concealed", response.StatusCode)
	}
}
