package network

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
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

func TestIdenticalSchemaLoadDoesNotMutateInflightRegistry(t *testing.T) {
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
	if err := s.LoadSchema(file); err == nil {
		t.Fatal("different schema replaced an in-flight registry")
	}
	if s.Registry != registry {
		t.Fatal("failed schema load mutated registry")
	}
}

func TestFullArchiveSurvivesLiveWindowEviction(t *testing.T) {
	s, client := testService(t)
	dir := t.TempDir()
	if err := s.SetArchive(dir); err != nil {
		t.Fatal(err)
	}
	if err := s.Activate(Scene{ProfileID: "core", ID: "capture", Rules: []Rule{{ID: "r", Host: "fixture.invalid", Path: "/items", Method: "GET", Protocol: "json", Body: json.RawMessage(`{"ok":true}`), Status: 200}}}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 270; i++ {
		res, err := client.Get(fmt.Sprintf("http://fixture.invalid/items?index=%d", i))
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
	}
	snap := s.Snapshot()
	if snap["droppedFlows"].(int) != 14 {
		t.Fatal(snap["droppedFlows"])
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 270 {
		t.Fatalf("archive lost requests: %d %v", len(files), err)
	}
	for _, file := range files {
		b, err := os.ReadFile(filepath.Join(dir, file.Name()))
		if err != nil {
			t.Fatal(err)
		}
		var f Flow
		if json.Unmarshal(b, &f) != nil || !f.Complete || f.ScenarioID != "capture" {
			t.Fatalf("incomplete archive %s", file.Name())
		}
	}
	full := s.SnapshotFull()
	if full["droppedFlows"].(int) != 0 || !full["observedRequestsComplete"].(bool) || len(full["flows"].([]Flow)) != 270 {
		t.Fatal("full snapshot must retain every request after eviction")
	}
	if err := os.Remove(filepath.Join(dir, "flow_"+s.flowIDs[0]+".json")); err != nil {
		t.Fatal(err)
	}
	full = s.SnapshotFull()
	if full["droppedFlows"].(int) != 1 || full["observedRequestsComplete"].(bool) {
		t.Fatal("missing archived request must not pass completeness")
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

func TestExactNumericMockOnHTTPAndProtobufWire(t *testing.T) {
	s, client := testService(t)
	scene := Scene{ProfileID: "core", ID: "exact", Rules: []Rule{{ID: "json", Host: "fixture.invalid", Path: "/exact", Method: "GET", Protocol: "json", Body: json.RawMessage(`{"creative_id":{"__vela_exact_json_number__":"9223372036854775807"},"ratio":0.75}`)}}}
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
	scene = Scene{ProfileID: "core", ID: "pb-exact", Rules: []Rule{{ID: "pb", Host: "fixture.invalid", Path: "/patch.View/Get", Method: "POST", Protocol: "grpc", Body: json.RawMessage(`{"aid":{"__vela_exact_json_number__":"9223372036854775807"}}`)}}}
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
	scene.Rules[0].Body = json.RawMessage(`{"aid":{"__vela_exact_json_number__":"1","extra":true}}`)
	if err := s.Activate(scene); err == nil {
		t.Fatal("accepted malformed marker")
	}
}
