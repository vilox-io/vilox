package network

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func testService(t *testing.T) (*Service, *http.Client) {
	t.Helper()
	ca, err := LoadCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := NewService(ca)
	proxy := httptest.NewServer(s.Proxy)
	t.Cleanup(proxy.Close)
	roots := x509.NewCertPool()
	cert, e := x509.ParseCertificate(ca.Certificate[0])
	if e != nil {
		t.Fatal(e)
	}
	roots.AddCert(cert)
	u, _ := url.Parse(proxy.URL)
	transport := &http.Transport{Proxy: http.ProxyURL(u), TLSClientConfig: &tls.Config{RootCAs: roots}, ForceAttemptHTTP2: true}
	t.Cleanup(transport.CloseIdleConnections)
	return s, &http.Client{Transport: transport}
}
func TestSceneSelectionAndConflict(t *testing.T) {
	s, client := testService(t)
	scene := Scene{ProfileID: "core", ID: "case-a", Rules: []Rule{{ID: "a", Host: "fixture.invalid", Path: "/items", Method: "GET", Protocol: "json", Body: json.RawMessage(`{"items":[]}`), Status: 200}}}
	if err := s.Activate(scene); err != nil {
		t.Fatal(err)
	}
	res, e := client.Get("http://fixture.invalid/items")
	if e != nil {
		t.Fatal(e)
	}
	body, e := io.ReadAll(res.Body)
	res.Body.Close()
	if e != nil {
		t.Fatal(e)
	}
	if !bytes.Contains(body, []byte(`"items"`)) {
		t.Fatal(string(body))
	}
	snapshot := s.Snapshot()
	flows := snapshot["flows"].([]Flow)
	if len(flows) != 1 || flows[0].RuleID != "a" || flows[0].ScenarioID != "case-a" || !flows[0].Complete {
		t.Fatalf("missing activation provenance: %#v", snapshot)
	}
	scene.Rules = append(scene.Rules, scene.Rules[0])
	scene.Rules[1].ID = "b"
	if e = s.Activate(scene); e == nil {
		t.Fatal("ambiguous rules accepted")
	}
	if s.Snapshot()["scenarioId"] != "case-a" {
		t.Fatal("failed activation changed active scene")
	}
}
func TestHTTPSHTTP2MockTrailers(t *testing.T) {
	s, client := testService(t)
	s.Registry = testRegistry(t)
	scene := Scene{ProfileID: "core", ID: "grpc", Rules: []Rule{{ID: "grpc-rule", Host: "fixture.invalid", Path: "/example.Search/Find", Method: "POST", Protocol: "grpc", Body: json.RawMessage(`{"title":"mock response"}`), Status: 200, Trailers: map[string]string{"grpc-message": "done"}}}}
	if e := s.Activate(scene); e != nil {
		t.Fatal(e)
	}
	request, _ := s.Registry.Encode("/example.Search/Find", json.RawMessage(`{"query":"hello"}`), true)
	req, _ := http.NewRequest("POST", "https://fixture.invalid/example.Search/Find", bytes.NewReader(request))
	req.Header.Set("Content-Type", "application/grpc")
	res, e := client.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	body, e := io.ReadAll(res.Body)
	res.Body.Close()
	if e != nil {
		t.Fatal(e)
	}
	if res.ProtoMajor != 2 {
		t.Fatalf("not HTTP2: %s", res.Proto)
	}
	if res.Trailer.Get("grpc-status") != "0" {
		t.Fatalf("lost trailers: %#v", res.Trailer)
	}
	decoded, e := s.Registry.Decode(req.URL.Path, body, "", false)
	if e != nil || !bytes.Contains(decoded, []byte("mock response")) {
		t.Fatalf("wrong PB %s %v", decoded, e)
	}
	flows := s.Snapshot()["flows"].([]Flow)
	if len(flows) != 1 || flows[0].GRPCStatus != "0" || !flows[0].Complete || !flows[0].RequestComplete || !bytes.Contains(flows[0].RequestJSON, []byte("hello")) || flows[0].SchemaHash == "" {
		t.Fatalf("bad capture: %#v", flows)
	}
}
func TestRequiredHostUnmatched(t *testing.T) {
	s, client := testService(t)
	if e := s.Activate(Scene{ProfileID: "core", ID: "strict", StrictHosts: []string{"fixture.invalid"}}); e != nil {
		t.Fatal(e)
	}
	res, e := client.Get("http://fixture.invalid/missing")
	if e != nil {
		t.Fatal(e)
	}
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
	if res.StatusCode != 502 {
		t.Fatal("unexpected real upstream fallback")
	}
}

func TestPinnedReplacementAndSchemaReloadKeepActiveRulesConsistent(t *testing.T) {
	s, client := testService(t)
	s.Registry = testRegistry(t)
	hash := s.Registry.Hash
	scene := Scene{ProfileID: "core", ID: "pinned", Rules: []Rule{{ID: "pb", Host: "fixture.invalid", Path: "/example.Search/Find", Method: "POST", Protocol: "grpc", Mode: "replace", SchemaHash: hash, Body: json.RawMessage(`{"title":"pinned reply","count":"9223372036854775807"}`)}}}
	if err := s.Activate(scene); err != nil {
		t.Fatal(err)
	}
	wrong := scene
	wrong.Rules = append([]Rule(nil), scene.Rules...)
	wrong.Rules[0].SchemaHash = "stale"
	if err := s.Activate(wrong); err == nil {
		t.Fatal("stale schema accepted")
	}
	if s.Snapshot()["scenarioId"] != "pinned" {
		t.Fatal("failed activation changed active scene")
	}
	file := filepath.Join(t.TempDir(), "changed.proto")
	if err := os.WriteFile(file, []byte(`syntax="proto3";package other;message Msg{string value=1;}service Service{rpc Get(Msg)returns(Msg);}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.LoadSchema(file); err == nil {
		t.Fatal("active PB rules silently rebound to another schema")
	}
	if s.SchemaHash() != hash {
		t.Fatal("rejected schema load changed registry")
	}
	request, err := s.Registry.Encode("/example.Search/Find", json.RawMessage(`{"query":"check"}`), true)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest("POST", "https://fixture.invalid/example.Search/Find", bytes.NewReader(request))
	req.Header.Set("Content-Type", "application/grpc")
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := s.Registry.Decode(req.URL.Path, body, "", false)
	if err != nil || !bytes.Contains(decoded, []byte(`"count":"9223372036854775807"`)) || res.ProtoMajor != 2 || res.Trailer.Get("grpc-status") != "0" {
		t.Fatalf("pinned TLS/H2 replacement failed: %s %v", decoded, err)
	}
	if err := s.Activate(Scene{ProfileID: "core", ID: "empty"}); err != nil {
		t.Fatal(err)
	}
	if err := s.LoadSchema(file); err != nil {
		t.Fatal(err)
	}
	if s.SchemaHash() == hash {
		t.Fatal("schema did not change after deactivation")
	}
}

func TestOversizeMockRequestBodyReleasesInflight(t *testing.T) {
	s, client := testService(t)
	// A rule whose request body is read for matching triggers the capture-limit
	// branch; an oversize body returns 413 before the upstream is contacted.
	scene := Scene{ProfileID: "core", ID: "big", Rules: []Rule{{ID: "r", Host: "fixture.invalid", Path: "/upload", Method: "POST", Protocol: "json", Body: json.RawMessage(`{"ok":true}`), Status: 200}}}
	if e := s.Activate(scene); e != nil {
		t.Fatal(e)
	}
	body := bytes.Repeat([]byte("x"), MaxMessage+1)
	res, e := client.Post("http://fixture.invalid/upload", "application/octet-stream", bytes.NewReader(body))
	if e != nil {
		t.Fatal(e)
	}
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
	if res.StatusCode != 413 {
		t.Fatalf("expected 413, got %d", res.StatusCode)
	}
	// The flow must settle to exactly zero in-flight; a negative value means the
	// slot was released twice and would let Activate/LoadSchema proceed while a
	// genuine request is still active.
	if inflight := s.Snapshot()["inflight"].(int); inflight != 0 {
		t.Fatalf("inflight did not settle to zero after 413: got %d", inflight)
	}
	if e := s.Activate(scene); e != nil {
		t.Fatalf("scene switch refused after settled 413: %v", e)
	}
}

func TestFailedUpstreamRoundTripReleasesInflight(t *testing.T) {
	s, client := testService(t)
	// No rule matches, no strict host: the request is forwarded to a real upstream
	// over MITM TLS. fixture.invalid never resolves, so RoundTrip fails — the path
	// that skips OnResponse entirely and historically leaked the in-flight slot.
	if e := s.Activate(Scene{ProfileID: "core", ID: "passthrough"}); e != nil {
		t.Fatal(e)
	}
	res, e := client.Get("https://fixture.invalid/anything")
	if e == nil {
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
	}
	if inflight := s.Snapshot()["inflight"].(int); inflight != 0 {
		t.Fatalf("inflight leaked after failed upstream round trip: got %d", inflight)
	}
	if e := s.Activate(Scene{ProfileID: "core", ID: "next"}); e != nil {
		t.Fatalf("scene switch blocked by leaked in-flight slot: %v", e)
	}
}

func TestSchemaChangesKeepExistingRequestRegistrySnapshots(t *testing.T) {
	s, _ := testService(t)
	file := filepath.Join(t.TempDir(), "same.proto")
	source := `syntax="proto3";package same;message Msg{string value=1;}service Service{rpc Get(Msg)returns(Msg);}`
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.LoadSchema(file); err != nil {
		t.Fatal(err)
	}
	registry := s.Registry
	s.inflight = 1
	defer func() { s.inflight = 0 }()
	if err := s.LoadSchema(file); err != nil {
		t.Fatal(err)
	}
	if s.Registry != registry {
		t.Fatal("same descriptor replaced an in-use registry")
	}
	if err := os.WriteFile(file, []byte(source+`message Added{string other=1;}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.LoadSchema(file); err != nil {
		t.Fatal(err)
	}
	if s.Registry == registry {
		t.Fatal("new requests kept the old schema")
	}
	if registry.Hash == s.Registry.Hash {
		t.Fatal("old descriptor snapshot was mutated")
	}
}

func TestSnapshotsRetainAllProxyRequests(t *testing.T) {
	for _, archive := range []bool{false, true} {
		t.Run(fmt.Sprintf("archive=%t", archive), func(t *testing.T) {
			s, client := testService(t)
			dir := t.TempDir()
			if archive {
				if err := s.SetArchive(dir); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.Activate(Scene{ProfileID: "core", ID: "capture", Rules: []Rule{{ID: "r", Host: "fixture.invalid", Path: "/items", Method: "GET", Protocol: "json", Body: json.RawMessage(`{"ok":true}`), Status: 200}}}); err != nil {
				t.Fatal(err)
			}
			for peer, scene := range map[string]string{"127.0.0.1": "capture", "192.168.1.7": "other-device"} {
				if err := s.SetClientScenario(peer, scene); err != nil {
					t.Fatal(err)
				}
			}
			const requests = 600
			for i := 0; i < requests; i++ {
				res, err := client.Get(fmt.Sprintf("http://fixture.invalid/items?index=%d", i))
				if err != nil {
					t.Fatal(err)
				}
				_, readErr := io.Copy(io.Discard, res.Body)
				_ = res.Body.Close()
				if readErr != nil || res.StatusCode != http.StatusOK {
					t.Fatalf("request %d failed: status=%d error=%v", i, res.StatusCode, readErr)
				}
			}
			full := s.SnapshotFull()
			scoped, err := s.SnapshotForClient("127.0.0.1", true)
			if err != nil {
				t.Fatal(err)
			}
			for _, snapshot := range []map[string]any{s.Snapshot(), full, scoped} {
				flows := snapshot["flows"].([]Flow)
				if len(flows) != requests || snapshot["droppedFlows"] != 0 || snapshot["inflight"] != 0 || snapshot["archiveError"] != "" {
					t.Fatalf("snapshot lost requests: count=%d dropped=%v inflight=%v archiveError=%v", len(flows), snapshot["droppedFlows"], snapshot["inflight"], snapshot["archiveError"])
				}
				ids := make(map[string]bool, requests)
				for i, flow := range flows {
					if flow.URL != fmt.Sprintf("http://fixture.invalid/items?index=%d", i) || !flow.Complete || !flow.RequestComplete || flow.ClientAddress != "127.0.0.1" || flow.ScenarioID != "capture" || ids[flow.ID] {
						t.Fatalf("request %d was lost, duplicated or reassigned", i)
					}
					ids[flow.ID] = true
				}
			}
			other, err := s.SnapshotForClient("192.168.1.7", true)
			if err != nil || len(other["flows"].([]Flow)) != 0 || !other["observedRequestsComplete"].(bool) || !scoped["observedRequestsComplete"].(bool) || !full["observedRequestsComplete"].(bool) {
				t.Fatal("request volume changed completeness or device isolation")
			}
			if archive {
				files, err := os.ReadDir(dir)
				if err != nil || len(files) != requests {
					t.Fatalf("archive lost requests: %d %v", len(files), err)
				}
				for _, file := range files {
					b, err := os.ReadFile(filepath.Join(dir, file.Name()))
					if err != nil {
						t.Fatal(err)
					}
					var flow Flow
					if json.Unmarshal(b, &flow) != nil || !flow.Complete || flow.ScenarioID != "capture" {
						t.Fatalf("incomplete archive %s", file.Name())
					}
				}
			}
		})
	}
}

func TestFullSnapshotFreezesMembershipAndBody(t *testing.T) {
	s, client := testService(t)
	if err := s.Activate(Scene{ProfileID: "core", ID: "capture", Rules: []Rule{{ID: "r", Host: "fixture.invalid", Path: "/items", Method: "GET", Protocol: "json", Body: json.RawMessage(`{"ok":true}`), Status: 200}}}); err != nil {
		t.Fatal(err)
	}
	request := func() {
		res, err := client.Get("http://fixture.invalid/items")
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
	}
	request()
	before := s.SnapshotFull()
	request()
	after := s.SnapshotFull()
	if len(before["flows"].([]Flow)) != 1 || len(after["flows"].([]Flow)) != 2 || !before["observedRequestsComplete"].(bool) {
		t.Fatal("later requests changed the prior snapshot")
	}
	s.mu.Lock()
	s.flows[0].Complete = false
	s.mu.Unlock()
	if !before["flows"].([]Flow)[0].Complete {
		t.Fatal("snapshot aliased mutable live flow")
	}
}

func TestScopedSnapshotSeparatesConcurrentDevicePeers(t *testing.T) {
	s, _ := testService(t)
	s.mu.Lock()
	s.scene.ID = "shared-scene"
	s.flows = []*Flow{
		{ID: "android", ScenarioID: "android-scenario", ClientAddress: "192.168.1.13", Complete: true},
		{ID: "ios", ScenarioID: "ios-scenario", ClientAddress: "192.168.1.7", Complete: true, active: true},
		{ID: "unattributed", ScenarioID: "shared-scene", ClientAddress: "192.168.1.8", Complete: true},
	}
	s.inflightByClient = map[string]int{"192.168.1.7": 1}
	s.clientScenarios = map[string]string{"192.168.1.13": "android-scenario", "192.168.1.7": "ios-scenario"}
	s.knownClients = map[string]bool{"192.168.1.13": true, "192.168.1.7": true}
	s.interceptionFailures = []InterceptionFailure{
		{ID: "android-failure", ScenarioID: "android-scenario", ClientAddress: "192.168.1.13", Reason: "certificate_rejected", Count: 1},
		{ID: "ios-failure", ScenarioID: "ios-scenario", ClientAddress: "192.168.1.7", Reason: "handshake_failed", Count: 1},
	}
	s.mu.Unlock()

	android, err := s.SnapshotForClient("192.168.1.13", true)
	if err != nil {
		t.Fatal(err)
	}
	androidFlows := android["flows"].([]Flow)
	androidFailures := android["interceptionFailures"].([]InterceptionFailure)
	if len(androidFlows) != 1 || androidFlows[0].ID != "android" || android["scenarioId"].(string) != "android-scenario" || android["inflight"].(int) != 0 || android["droppedFlows"].(int) != 1 || android["unattributedFlows"].(int) != 1 || android["observedRequestsComplete"].(bool) || len(androidFailures) != 1 || androidFailures[0].ID != "android-failure" {
		t.Fatalf("android scope mixed peers: %#v", android)
	}

	ios, err := s.SnapshotForClient("192.168.1.7", true)
	if err != nil {
		t.Fatal(err)
	}
	iosFlows := ios["flows"].([]Flow)
	iosFailures := ios["interceptionFailures"].([]InterceptionFailure)
	if len(iosFlows) != 1 || iosFlows[0].ID != "ios" || ios["scenarioId"].(string) != "ios-scenario" || ios["inflight"].(int) != 1 || ios["droppedFlows"].(int) != 1 || ios["unattributedFlows"].(int) != 1 || ios["observedRequestsComplete"].(bool) || len(iosFailures) != 1 || iosFailures[0].ID != "ios-failure" {
		t.Fatalf("ios scope mixed peers: %#v", ios)
	}
	if _, err := s.SnapshotForClient("not-an-ip", true); err == nil {
		t.Fatal("invalid client scope was accepted")
	}
	if err := s.SetClientScenario("192.168.1.7", "replacement"); err != nil {
		t.Fatal(err)
	}
	next, _ := s.SnapshotForClient("192.168.1.7", true)
	if len(next["flows"].([]Flow)) != 0 || next["inflight"].(int) != 0 {
		t.Fatal("old request leaked into replacement scope")
	}
	history, _ := s.SnapshotHistory("192.168.1.7")
	if len(history["flows"].([]Flow)) != 1 {
		t.Fatal("old scope history was lost")
	}
}

func TestClientScenarioScopeTagsRealProxyTraffic(t *testing.T) {
	s, client := testService(t)
	if err := s.Activate(Scene{ProfileID: "core", ID: "base-scene", Rules: []Rule{{ID: "item", Host: "fixture.invalid", Path: "/item", Method: "GET", Protocol: "json", Body: json.RawMessage(`{"ok":true}`), Status: 200}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetClientScenario("127.0.0.1", "ios-run"); err != nil {
		t.Fatal(err)
	}
	response, err := client.Get("http://fixture.invalid/item")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	_ = response.Body.Close()
	snapshot, err := s.SnapshotForClient("127.0.0.1", true)
	if err != nil {
		t.Fatal(err)
	}
	flows := snapshot["flows"].([]Flow)
	if snapshot["scenarioId"] != "ios-run" || len(flows) != 1 || flows[0].ScenarioID != "ios-run" || flows[0].ClientAddress != "127.0.0.1" {
		t.Fatalf("real proxy traffic lost scoped identity: %#v", snapshot)
	}
	if err := s.SetClientScenario("127.0.0.1", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SetClientScenario("127.0.0.1", "next-run"); err != nil {
		t.Fatal(err)
	}
	reset, err := s.SnapshotForClient("127.0.0.1", true)
	if err != nil || len(reset["flows"].([]Flow)) != 0 || reset["scenarioId"] != "next-run" {
		t.Fatalf("new client scope retained prior run evidence: %#v %v", reset, err)
	}
}

func TestScopeRegistrationResetsItsPriorUnregisteredTraffic(t *testing.T) {
	s, client := testService(t)
	if err := s.Activate(Scene{ProfileID: "core", ID: "shared-scene", Rules: []Rule{{ID: "item", Host: "fixture.invalid", Path: "/item", Method: "GET", Protocol: "json", Body: json.RawMessage(`{"ok":true}`), Status: 200}}}); err != nil {
		t.Fatal(err)
	}
	other := "192.168.1.7"
	if err := s.SetClientScenario(other, "ios-scene"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 257; i++ {
		response, err := client.Get("http://fixture.invalid/item")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, response.Body)
		_ = response.Body.Close()
	}
	before, _ := s.SnapshotForClient(other, true)
	if before["observedRequestsComplete"].(bool) || before["unattributedFlows"] != 257 {
		t.Fatalf("unregistered requests were hidden: %#v", before)
	}
	blocked := filepath.Join(t.TempDir(), "blocked")
	if err := os.WriteFile(blocked, []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	s.archiveDir = blocked
	s.recordInterceptionFailure("fixture.invalid:443", "handshake_failed", "127.0.0.1")
	if err := s.SetClientScenario("127.0.0.1", "new-run"); err != nil {
		t.Fatal(err)
	}
	after, _ := s.SnapshotForClient(other, true)
	if !after["observedRequestsComplete"].(bool) || after["unattributedFlows"] != 0 || after["droppedInterceptionFailures"] != 0 || after["archiveError"] != "" {
		t.Fatalf("first registration retained prior flows or failures: %#v", after)
	}
}

func TestOneListenerServesTwoClientScopesAtTheSameTime(t *testing.T) {
	var lanIP string
	interfaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, iface := range interfaces {
		addresses, _ := iface.Addrs()
		for _, raw := range addresses {
			ip, _, parseErr := net.ParseCIDR(raw.String())
			if parseErr == nil && ip.To4() != nil && !ip.IsLoopback() {
				lanIP = ip.String()
				break
			}
		}
		if lanIP != "" {
			break
		}
	}
	if lanIP == "" {
		t.Skip("host has no non-loopback IPv4 address")
	}
	ca, err := LoadCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := NewService(ca)
	if err := s.Activate(Scene{ProfileID: "core", ID: "base", Rules: []Rule{{ID: "same", Host: "fixture.invalid", Path: "/same", Method: "GET", Protocol: "json", Body: json.RawMessage(`{"ok":true}`), Status: 200, DelayMS: 250}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetClientScenario("127.0.0.1", "android-run"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetClientScenario(lanIP, "ios-run"); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: s.Proxy}
	go server.Serve(listener)
	defer server.Shutdown(context.Background())
	port := listener.Addr().(*net.TCPAddr).Port
	client := func(source, proxyHost string) *http.Client {
		dialer := &net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(source)}}
		proxyURL, _ := url.Parse(fmt.Sprintf("http://%s:%d", proxyHost, port))
		return &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL), DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, address)
		}}}
	}
	done := make(chan error, 2)
	for _, peer := range [][2]string{{"127.0.0.1", "127.0.0.1"}, {lanIP, lanIP}} {
		go func(source, proxyHost string) {
			response, requestErr := client(source, proxyHost).Get("http://fixture.invalid/same")
			if requestErr == nil {
				_, requestErr = io.Copy(io.Discard, response.Body)
				_ = response.Body.Close()
			}
			done <- requestErr
		}(peer[0], peer[1])
	}
	deadline := time.Now().Add(2 * time.Second)
	overlapped := false
	for time.Now().Before(deadline) {
		select {
		case requestErr := <-done:
			if requestErr != nil {
				t.Fatal(requestErr)
			}
			t.Fatal("request finished before concurrent scope observation")
		default:
		}
		android, _ := s.SnapshotForClient("127.0.0.1", false)
		ios, _ := s.SnapshotForClient(lanIP, false)
		if android["inflight"].(int) == 1 && ios["inflight"].(int) == 1 {
			overlapped = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !overlapped {
		t.Fatalf("two client scopes never overlapped on the shared listener: %#v", s.Snapshot())
	}
	for range 2 {
		if requestErr := <-done; requestErr != nil {
			t.Fatal(requestErr)
		}
	}
	android, _ := s.SnapshotForClient("127.0.0.1", true)
	ios, _ := s.SnapshotForClient(lanIP, true)
	if len(android["flows"].([]Flow)) != 1 || android["flows"].([]Flow)[0].ScenarioID != "android-run" || len(ios["flows"].([]Flow)) != 1 || ios["flows"].([]Flow)[0].ScenarioID != "ios-run" {
		t.Fatalf("concurrent scopes mixed: %#v %#v", android, ios)
	}
}

func TestExactNumericMockOnHTTPAndProtobufWire(t *testing.T) {
	s, client := testService(t)
	scene := Scene{ProfileID: "core", ID: "exact", Rules: []Rule{{ID: "json", Host: "fixture.invalid", Path: "/exact", Method: "GET", Protocol: "json", Body: json.RawMessage(`{"creative_id":{"__vilox_exact_json_number__":"9223372036854775807"},"ratio":0.75}`)}}}
	if err := s.Activate(scene); err != nil {
		t.Fatal(err)
	}
	response, err := client.Get("http://fixture.invalid/exact")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != `{"creative_id":9223372036854775807,"ratio":0.75}` {
		t.Fatalf("changed wire JSON: %s", body)
	}
	s.Registry = patchRegistry(t)
	scene = Scene{ProfileID: "core", ID: "pb-exact", Rules: []Rule{{ID: "pb", Host: "fixture.invalid", Path: "/patch.View/Get", Method: "POST", Protocol: "grpc", Body: json.RawMessage(`{"aid":{"__vilox_exact_json_number__":"9223372036854775807"}}`)}}}
	if err := s.Activate(scene); err != nil {
		t.Fatal(err)
	}
	request, _ := s.Registry.Encode("/patch.View/Get", json.RawMessage(`{"aid":"7"}`), true)
	req, _ := http.NewRequest("POST", "https://fixture.invalid/patch.View/Get", bytes.NewReader(request))
	req.Header.Set("Content-Type", "application/grpc")
	response, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, err = io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := s.Registry.Decode("/patch.View/Get", body, "", false)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(decoded)
	if !bytes.Contains(encoded, []byte(`9223372036854775807`)) {
		t.Fatalf("changed PB int64: %s", encoded)
	}
	scene.Rules[0].Body = json.RawMessage(`{"aid":{"__vilox_exact_json_number__":"1","extra":true}}`)
	if err := s.Activate(scene); err == nil {
		t.Fatal("accepted malformed marker")
	}
}
