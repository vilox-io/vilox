package api

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/netplane"
)

// This is the real RPC, proxy, TLS and evidence path with no device provider or
// Authority installed. It must not acquire a fabricated mobile-device identity.
func TestStandaloneNetworkRPCSupportsHTTPHTTPSMockAndCompleteReads(t *testing.T) {
	for _, kind := range []string{"desktop", "mcp", "program"} {
		t.Run(kind, func(t *testing.T) { testStandaloneNetworkRPC(t, kind) })
	}
}

func testStandaloneNetworkRPC(t *testing.T, kind string) {
	s, token := testAPI(t)
	ctx := context.Background()
	workspace := contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{"mcp": map[string]any{"network": true}, "program": map[string]any{"network": true}}}
	if err := s.Store.Put(ctx, "workspace", "w", "w", workspace); err != nil {
		t.Fatal(err)
	}
	if kind == "mcp" {
		bootstrap, err := s.Auth.Client(ctx, "mcp-network", "mcp-bootstrap", []string{"view", "bootstrap.mcp"})
		if err != nil {
			t.Fatal(err)
		}
		parent, err := s.Auth.Authenticate(ctx, "Bearer "+bootstrap)
		if err != nil {
			t.Fatal(err)
		}
		grant, err := s.Auth.DelegateMCP(ctx, parent, "w")
		if err != nil {
			t.Fatal(err)
		}
		token = grant["token"].(string)
	}
	if kind == "program" {
		parent, err := s.Auth.Operator(ctx)
		if err != nil {
			t.Fatal(err)
		}
		grant, err := s.Auth.DelegateProgram(ctx, parent, "w", []string{"network"})
		if err != nil {
			t.Fatal(err)
		}
		token = grant["token"].(string)
	}
	s.Net = netplane.New(s.Store, s.Evidence)
	t.Cleanup(func() { _ = s.Net.Close() })
	rpc := func(method string, params map[string]any, target any) {
		t.Helper()
		status, response := request(t, s, token, method, "w", client.RequestID(), params)
		if status != 200 || response.Error.Code != "" {
			t.Fatalf("%s: HTTP %d: %+v", method, status, response.Error)
		}
		if target != nil {
			body, _ := json.Marshal(response.Result)
			if err := json.Unmarshal(body, target); err != nil {
				t.Fatal(err)
			}
		}
	}
	var sessions [2]contracts.NetworkSession
	for i := range sessions {
		rpc("network.open", map[string]any{"listenAddress": "127.0.0.1:0", "sourceAddress": "127.0.0.1"}, &sessions[i])
		if sessions[i].DeviceID != "" || sessions[i].SessionID == "" || sessions[i].BindingID == "" {
			t.Fatal(sessions[i])
		}
		if err := contracts.Validate("NetworkSession", sessions[i]); err != nil {
			t.Fatal(err)
		}
	}
	if sessions[0].Address == sessions[1].Address || sessions[0].SessionID == sessions[1].SessionID {
		t.Fatal("standalone listeners share identity", sessions)
	}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Original", "unchanged")
		io.WriteString(w, "original:"+r.URL.Path)
	}))
	defer origin.Close()
	proxyURL, _ := url.Parse("http://" + sessions[0].Address)
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	defer transport.CloseIdleConnections()
	httpClient := &http.Client{Transport: transport, Timeout: 5 * time.Second}
	get := func(target, expected string) {
		t.Helper()
		response, err := httpClient.Get(target)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || string(body) != expected {
			t.Fatal(string(body), err)
		}
	}
	get(origin.URL+"/before", "original:/before")
	var review map[string]any
	rpc("network.rules.save", map[string]any{"rules": []netplane.Rule{{ID: "mock", Action: "mock", Status: 200, Body: "mock-original-token", Headers: map[string][]string{"X-Complete-Metadata": {strings.Repeat("original-", 40000)}}}}}, &review)
	rpc("network.apply", map[string]any{"revision": review["revision"], "sessionIds": []string{sessions[0].SessionID}, "expectedGenerations": map[string]string{sessions[0].SessionID: sessions[0].Generation}}, nil)
	ca, err := netplane.ReadCA(s.Store, "w")
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca.PEM) {
		t.Fatal("missing workspace proxy CA")
	}
	tlsTransport := &http.Transport{Proxy: http.ProxyURL(proxyURL), TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}
	defer tlsTransport.CloseIdleConnections()
	httpClient = &http.Client{Transport: tlsTransport, Timeout: 5 * time.Second}
	get("https://mock.invalid/secure", "mock-original-token")
	var page contracts.NetworkFlowPage
	deadline := time.Now().Add(time.Second)
	for {
		rpc("network.flows", map[string]any{"sessionId": sessions[0].SessionID, "limit": 1}, &page)
		if page.NextCursor != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("captured traffic missing", page)
		}
		time.Sleep(time.Millisecond)
	}
	var second contracts.NetworkFlowPage
	rpc("network.flows", map[string]any{"sessionId": sessions[0].SessionID, "limit": 1, "cursor": page.NextCursor}, &second)
	if len(page.Flows) != 1 || len(second.Flows) != 1 || page.Flows[0].FlowID == second.Flows[0].FlowID {
		t.Fatal(page, second)
	}
	var snapshot contracts.NetworkSnapshotSummary
	rpc("network.snapshot", map[string]any{"sessionId": sessions[0].SessionID}, &snapshot)
	if snapshot.DeviceID != "" || snapshot.SessionID != sessions[0].SessionID {
		t.Fatal(snapshot)
	}
	var captured contracts.NetworkFlowPage
	rpc("network.snapshotFlows", map[string]any{"snapshotId": snapshot.SnapshotID}, &captured)
	if len(captured.Flows) != 1 || captured.Flows[0].BindingID == sessions[0].BindingID {
		t.Fatal(captured)
	}
	foundOriginal, foundMock, foundContinuation := false, false, false
	for _, summary := range append(page.Flows, second.Flows...) {
		snapshotID := ""
		if summary.FlowID == captured.Flows[0].FlowID {
			snapshotID = snapshot.SnapshotID
		}
		var flow contracts.Flow
		cursor := ""
		var metadata []byte
		for {
			var read contracts.NetworkFlowRead
			params := map[string]any{"flowId": summary.FlowID}
			if snapshotID != "" {
				params["snapshotId"] = snapshotID
			}
			if cursor != "" {
				params["cursor"] = cursor
			}
			rpc("network.flowRead", params, &read)
			if read.DeviceID != "" || read.SessionID != sessions[0].SessionID {
				t.Fatal(read)
			}
			body, err := base64.StdEncoding.DecodeString(read.Base64)
			if err != nil {
				t.Fatal(err)
			}
			metadata = append(metadata, body...)
			cursor = read.NextCursor
			foundContinuation = foundContinuation || cursor != ""
			if cursor == "" {
				break
			}
		}
		if err := json.Unmarshal(metadata, &flow); err != nil {
			t.Fatal(err)
		}
		var bodyRead struct {
			Base64 string `json:"base64"`
		}
		rpc("evidence.read", map[string]any{"evidenceId": flow.ResponseBodyRef}, &bodyRead)
		body, err := base64.StdEncoding.DecodeString(bodyRead.Base64)
		if err != nil {
			t.Fatal(err)
		}
		foundOriginal = foundOriginal || string(body) == "original:/before"
		foundMock = foundMock || string(body) == "mock-original-token"
	}
	if !foundOriginal || !foundMock || !foundContinuation {
		t.Fatal("complete original body or chunked metadata lost", foundOriginal, foundMock, foundContinuation)
	}
	// Route association is a separate capability. Reject it without creating any
	// additional listener or consulting an absent device provider.
	status, bad := request(t, s, token, "network.prepareRoute", "w", client.RequestID(), map[string]any{"sessionId": sessions[0].SessionID, "route": map[string]any{"kind": "direct"}})
	if status != 200 || bad.Error.Code != "NETWORK_DEVICE_ASSOCIATION_REQUIRED" {
		t.Fatal(status, bad)
	}
	status, bad = request(t, s, token, "network.open", "w", client.RequestID(), map[string]any{"listenAddress": "127.0.0.1:0", "sourceAddress": "127.0.0.1", "route": map[string]any{"kind": "direct"}})
	if status != 400 || bad.Error.Code == "" {
		t.Fatal("device-free route passed canonical schema", status, bad)
	}
	rpc("network.close", map[string]any{"sessionId": sessions[0].SessionID}, nil)
	rpc("network.close", map[string]any{"sessionId": sessions[0].SessionID}, nil)
	if kind == "mcp" || kind == "program" {
		workspace.Policy[kind].(map[string]any)["network"] = false
		if err := s.Store.Put(ctx, "workspace", "w", "w", workspace); err != nil {
			t.Fatal(err)
		}
		status, denied := request(t, s, token, "network.open", "w", client.RequestID(), map[string]any{"listenAddress": "127.0.0.1:0", "sourceAddress": "127.0.0.1"})
		if status != 403 || denied.Error.Code != strings.ToUpper(kind)+"_ACTION_POLICY_DENIED" {
			t.Fatal("existing credential bypassed domain revocation", status, denied)
		}
	}
	proxyURL, _ = url.Parse("http://" + sessions[1].Address)
	otherTransport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	defer otherTransport.CloseIdleConnections()
	httpClient = &http.Client{Transport: otherTransport, Timeout: 5 * time.Second}
	get(origin.URL+"/neighbor", "original:/neighbor")
	var statusRows []contracts.NetworkSession
	rpc("network.status", map[string]any{}, &statusRows)
	if len(statusRows) != 2 {
		t.Fatal(statusRows)
	}
	for _, session := range statusRows {
		if session.SessionID == sessions[1].SessionID && (!strings.Contains(session.Address, ":") || session.State != "active") {
			t.Fatal("neighbor changed", session)
		}
	}
}
