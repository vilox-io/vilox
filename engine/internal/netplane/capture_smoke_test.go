package netplane

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"golang.org/x/net/http2"
)

func TestCaptureSmoke(t *testing.T) {
	root := t.TempDir()
	workspaceRoot := filepath.Join(root, "workspace")
	if err := os.MkdirAll(workspaceRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(root, "state"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	workspace := "workspace_capture_smoke"
	if err := db.Put(context.Background(), "workspace", workspace, workspace, contracts.Workspace{
		WorkspaceID: workspace,
		Root:        workspaceRoot,
		NetworkEnvironment: &contracts.NetworkEnvironment{
			HostsOverrides:         map[string]string{"upstream.test": "127.0.0.1"},
			RequestHeaderOverrides: map[string][]string{"X-Color": {"blue"}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	seenHeader := make(chan string, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		seenHeader <- r.Header.Get("X-Color")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer upstream.Close()

	n := New(db, nil)
	defer n.Close()
	if err := n.SetWorkspace(context.Background(), workspace); err != nil {
		t.Fatal(err)
	}
	device := contracts.Device{DeviceID: "device_smoke", Platform: "test", Kind: "device", PlatformIdentityRef: "test:smoke"}
	proxy, err := n.EnsureDevice(context.Background(), device)
	if err != nil {
		t.Fatal(err)
	}
	proxyURL, _ := url.Parse("http://" + proxy)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)}}
	upstreamURL, _ := url.Parse(upstream.URL)
	response, err := client.Get(upstream.URL + "/hello")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	response.Body.Close()
	flows := n.FlowsSince("device_smoke", 0)
	if len(flows) != 1 || flows[0].Status != 200 {
		t.Fatalf("flows = %#v", flows)
	}
	if got := <-seenHeader; got != "blue" {
		t.Fatalf("X-Color = %q", got)
	}
	overrideResponse, err := client.Get("http://upstream.test:" + upstreamURL.Port() + "/hello")
	if err != nil {
		t.Fatal(err)
	}
	overrideBody, _ := io.ReadAll(overrideResponse.Body)
	overrideResponse.Body.Close()
	if overrideResponse.StatusCode != 200 || string(overrideBody) != `{"ok":true}` {
		t.Fatalf("host override = %d %q", overrideResponse.StatusCode, overrideBody)
	}
	if got := <-seenHeader; got != "blue" {
		t.Fatalf("override X-Color = %q", got)
	}
	flow, err := n.Flow(flows[0].FlowID)
	if err != nil || flow.ResponseBody != `{"ok":true}` {
		t.Fatalf("flow = %#v, %v", flow, err)
	}

	host := upstreamURL.Hostname()
	n.SetAttemptMocks("device_smoke", "", []Rule{{ID: "mock_smoke", Method: "GET", Host: host, Path: "/hello", Action: "mock", Status: 201, Headers: map[string][]string{"Content-Type": {"text/plain"}}, Body: "mocked"}})
	response, err = client.Get(upstream.URL + "/hello")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != 201 || string(body) != "mocked" {
		t.Fatalf("mock response = %d %q", response.StatusCode, body)
	}

	n.SetAttemptMocks("device_smoke", "", []Rule{{ID: "mock_tls", Method: "GET", Host: "example.test", Path: "/tls", Action: "mock", Status: 200, Body: "secure"}})
	ca, err := HostCA(db)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.Dial("tcp", proxy)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := fmt.Fprintf(conn, "CONNECT example.test:443 HTTP/1.1\r\nHost: example.test:443\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	connectResponse, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil || connectResponse.StatusCode != 200 {
		t.Fatalf("CONNECT = %v, %v", connectResponse, err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca.Cert)
	tunnel := tls.Client(&bufferedConn{Conn: conn, reader: reader}, &tls.Config{RootCAs: roots, ServerName: "example.test", NextProtos: []string{"http/1.1"}})
	if err := tunnel.Handshake(); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(tunnel, "GET /tls HTTP/1.1\r\nHost: example.test\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	tlsResponse, err := http.ReadResponse(bufio.NewReader(tunnel), &http.Request{Method: http.MethodGet})
	if err != nil {
		t.Fatal(err)
	}
	secureBody, _ := io.ReadAll(tlsResponse.Body)
	tlsResponse.Body.Close()
	if tlsResponse.StatusCode != 200 || !strings.Contains(string(secureBody), "secure") {
		t.Fatalf("tls mock = %d %q", tlsResponse.StatusCode, secureBody)
	}

	h2Transport := &http2.Transport{
		TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: "example.test", NextProtos: []string{"h2"}},
		DialTLSContext: func(ctx context.Context, network, addr string, cfg *tls.Config) (net.Conn, error) {
			conn, err := net.Dial("tcp", proxy)
			if err != nil {
				return nil, err
			}
			if _, err := fmt.Fprintf(conn, "CONNECT example.test:443 HTTP/1.1\r\nHost: example.test:443\r\n\r\n"); err != nil {
				conn.Close()
				return nil, err
			}
			reader := bufio.NewReader(conn)
			response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
			if err != nil || response.StatusCode != 200 {
				conn.Close()
				return nil, fmt.Errorf("CONNECT failed: %v %v", response, err)
			}
			tunnel := tls.Client(&bufferedConn{Conn: conn, reader: reader}, cfg)
			if err := tunnel.HandshakeContext(ctx); err != nil {
				conn.Close()
				return nil, err
			}
			return tunnel, nil
		},
	}
	h2Response, err := (&http.Client{Transport: h2Transport}).Get("https://example.test/tls")
	if err != nil {
		t.Fatal(err)
	}
	h2Body, _ := io.ReadAll(h2Response.Body)
	h2Response.Body.Close()
	if h2Response.StatusCode != 200 || !strings.Contains(string(h2Body), "secure") {
		t.Fatalf("h2 mock = %d %q", h2Response.StatusCode, h2Body)
	}
}
