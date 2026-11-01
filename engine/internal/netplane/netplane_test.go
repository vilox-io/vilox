package netplane

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/proxyroute"
	"dev.vilox/engine/internal/store"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func setupNet(t *testing.T) *Netplane {
	t.Helper()
	s, e := store.Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.Put(context.Background(), "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{}, Evidence: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	ev, e := evidence.New(s)
	if e != nil {
		t.Fatal(e)
	}
	n := New(s, ev)
	n.Routes = proxyroute.New(n.DB, map[string]proxyroute.Adapter{"ios": &directRouteProbe{}}, "test-studio", n.ClaimProxyRoute, n.VerifyProxyListener)
	n.drain = 50 * time.Millisecond
	t.Cleanup(func() { n.Close() })
	return n
}
func openMock(t *testing.T, n *Netplane, body string) Session {
	t.Helper()
	s, e := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{{ID: "home", Path: "/home", Action: "mock", Status: 200, Body: body}}})
	if e != nil {
		t.Fatal(e)
	}
	prepareTestRoute(t, n, s)
	return capturedSession(t, n, s.SessionID)
}
func endpointTestClient() contracts.NetworkEndpointClient {
	return contracts.NetworkEndpointClient{AppID: "app", DefinitionHash: "definition", ClientGeneration: "1"}
}
func prepareTestRoute(t *testing.T, n *Netplane, s Session) {
	t.Helper()
	if s.RouteID != "" {
		return
	}
	d := contracts.Device{DeviceID: s.DeviceID, Platform: "ios", Kind: "simulator", PlatformIdentityRef: "test:" + s.DeviceID, DebugTarget: "test"}
	if _, err := n.PrepareProxyRoute(context.Background(), s.WorkspaceID, s.SessionID, d, contracts.ProxyRouteRequest{Kind: "direct"}); err != nil {
		t.Fatal(err)
	}
}
func readResponse(t *testing.T, reader *bufio.Reader) string {
	t.Helper()
	response, e := http.ReadResponse(reader, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer response.Body.Close()
	b, e := io.ReadAll(response.Body)
	if e != nil {
		t.Fatal(e)
	}
	return string(b)
}
func TestConnectionPinnedAndSwitchSealsOld(t *testing.T) {
	n := setupNet(t)
	s := openMock(t, n, "old")
	conn, e := net.Dial("tcp", s.Address)
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	reader := bufio.NewReader(conn)
	request := "GET http://upstream.invalid/home HTTP/1.1\r\nHost: upstream.invalid\r\n\r\n"
	if _, e = io.WriteString(conn, request); e != nil {
		t.Fatal(e)
	}
	if got := readResponse(t, reader); got != "old" {
		t.Fatal(got)
	}
	admitted, e := n.Borrow(context.Background(), "w", s.SessionID, "device", "run")
	if e != nil {
		t.Fatal(e)
	}
	binding, e := n.ActivateRun(context.Background(), "w", "device", "run", admitted, "v2", endpointTestClient(), "", []Rule{{ID: "new", Path: "/home", Action: "mock", Status: 200, Body: "new"}}, contracts.NetworkEnvironment{})
	if e != nil || !binding.Ready {
		t.Fatal(binding, e)
	}
	conn.SetReadDeadline(time.Now().Add(time.Second))
	if _, e = reader.ReadByte(); e == nil {
		t.Fatal("old keepalive survived switch")
	}
	fresh, e := net.Dial("tcp", runAddress(t, n, binding))
	if e != nil {
		t.Fatal(e)
	}
	defer fresh.Close()
	io.WriteString(fresh, request)
	if got := readResponse(t, bufio.NewReader(fresh)); got != "new" {
		t.Fatal(got)
	}
	flows, e := sessionFlows(t, n, s.SessionID)
	if e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(time.Second)
	for len(flows) < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		flows, _ = sessionFlows(t, n, s.SessionID)
	}
	if len(flows) != 2 || flows[0].BindingID == flows[1].BindingID {
		t.Fatalf("ownership lost: %+v", flows)
	}
}
func TestManualBorrowAndLatestRevisionCAS(t *testing.T) {
	n := setupNet(t)
	s := openMock(t, n, "old")
	if _, e := n.Borrow(context.Background(), "w", "", "device", "run"); e == nil {
		t.Fatal("silent manual borrow")
	}
	id, e := n.Borrow(context.Background(), "w", s.SessionID, "device", "run")
	if e != nil || id != s.SessionID {
		t.Fatal(e)
	}
	updated, e := n.edit(context.Background(), "w", id, "1", []Rule{{ID: "new", Action: "mock", Status: 200, Body: "latest"}}, "", workspaceRevision(t, n))
	if e != nil || updated.Generation != "2" || updated.State != "paused" {
		t.Fatal(updated, e)
	}
	if _, e = n.Resume(context.Background(), "w", s); e == nil {
		t.Fatal("stale restore accepted")
	}
	restored, e := n.Resume(context.Background(), "w", updated)
	if e != nil || restored.State != "active" || restored.Rules[0].Body != "latest" {
		t.Fatal(restored, e)
	}
}

func TestApplyPublishesOneMockRevisionAcrossIndependentSessions(t *testing.T) {
	n := setupNet(t)
	first, err := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "device-one", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "device-two", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	result, err := applyRules(t, n, context.Background(), "w", []string{first.SessionID, second.SessionID}, map[string]string{first.SessionID: first.Generation, second.SessionID: second.Generation}, []Rule{{ID: "shared", Action: "mock", Status: 200, Body: "same"}})
	if err != nil || result["state"] != "applied" {
		t.Fatal(result, err)
	}
	sessions, err := n.Sessions(context.Background(), "w")
	if err != nil || len(sessions) != 2 || sessions[0].MockSetID == "" || sessions[0].MockSetID != sessions[1].MockSetID || sessions[0].MockRevision != sessions[1].MockRevision {
		t.Fatalf("shared revision missing: %+v", sessions)
	}
}

func TestRuleMatchingPrefersSpecificRequestAndQueryHeaders(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "http://example.test/search?q=vilox", strings.NewReader(""))
	r.Header.Set("X-Variant", "new")
	rules := []Rule{
		{ID: "fallback", Action: "mock", Status: 200, Body: "fallback"},
		{ID: "path", Path: "/search", Action: "mock", Status: 200, Body: "path"},
		{ID: "exact", Method: "GET", Host: "example.test", Path: "/search", Query: map[string]string{"q": "vilox"}, RequestHeaders: map[string]string{"X-Variant": "new"}, Action: "mock", Status: 200, Body: "exact"},
	}
	if got := selectRule(rules, &requestMatch{request: r}); got == nil || got.ID != "exact" {
		t.Fatalf("selected %+v", got)
	}
}

func TestFlowRetainsBodyRefsAndProtocolMetadata(t *testing.T) {
	n := setupNet(t)
	s, err := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{{ID: "grpc", Method: "POST", Path: "/rpc", Action: "mock", Status: 200, Grpc: true, Trailers: map[string][]string{"grpc-status": {"0"}}, GrpcTrailersOnly: grpcMockShape(false), Headers: map[string][]string{"Content-Type": {"application/grpc+proto"}}, BodyBase64: "AAAAAAA="}}})
	if err != nil {
		t.Fatal(err)
	}
	proxy, _ := url.Parse("http://" + s.Address)
	transport := &http.Transport{Proxy: http.ProxyURL(proxy)}
	defer transport.CloseIdleConnections()
	requestBody := []byte("request-payload")
	response, err := (&http.Client{Transport: transport}).Post("http://upstream.invalid/rpc", "application/grpc+proto", bytes.NewReader(requestBody))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(response.Body)
	response.Body.Close()
	var flow contracts.Flow
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		flows, listErr := n.BindingFlows(context.Background(), "w", s.BindingID)
		if listErr == nil && len(flows) == 1 {
			flow = flows[0]
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if flow.RequestContentType != "application/grpc+proto" || !flow.Grpc || flow.GrpcFrameCount != 1 || flow.RequestBodyRef == "" || flow.ResponseBodyRef == "" {
		t.Fatalf("incomplete flow metadata: %+v", flow)
	}
	if body, _, readErr := evidenceRead(t, n.Evidence, context.Background(), flow.ResponseBodyRef, "w", "test", true); readErr != nil || len(body) != 5 {
		t.Fatalf("response evidence unavailable: %v", readErr)
	}
}

func TestHTTPSMITMAndH2(t *testing.T) {
	n := setupNet(t)
	origin := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Origin-Protocol", r.Proto)
		io.WriteString(w, "origin")
	}))
	origin.EnableHTTP2 = true
	origin.StartTLS()
	defer origin.Close()
	s, e := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
	if e != nil {
		t.Fatal(e)
	}
	roots := x509.NewCertPool()
	roots.AddCert(origin.Certificate())
	n.mu.Lock()
	n.listeners[s.SessionID].current.Transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	ca := n.listeners[s.SessionID].CA
	n.mu.Unlock()
	clientRoots := x509.NewCertPool()
	clientRoots.AppendCertsFromPEM(ca.PEM)
	proxy, _ := url.Parse("http://" + s.Address)
	transport := &http.Transport{Proxy: http.ProxyURL(proxy), ForceAttemptHTTP2: true, TLSClientConfig: &tls.Config{RootCAs: clientRoots, MinVersion: tls.VersionTLS12}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 3 * time.Second}
	response, e := client.Get(origin.URL + "/home")
	if e != nil {
		t.Fatal(e)
	}
	body, e := io.ReadAll(response.Body)
	response.Body.Close()
	if e != nil || string(body) != "origin" || response.ProtoMajor != 2 || response.Header.Get("X-Origin-Protocol") != "HTTP/2.0" {
		t.Fatal(string(body), response.Proto, response.Header, e)
	}
	prepareTestRoute(t, n, s)
	admitted, e := n.Borrow(context.Background(), "w", s.SessionID, "device", "run")
	if e != nil {
		t.Fatal(e)
	}
	next, e := n.ActivateRun(context.Background(), "w", "device", "run", admitted, "v2", endpointTestClient(), "", []Rule{{ID: "override", Action: "mock", Status: 200, Body: "next"}}, contracts.NetworkEnvironment{})
	if e != nil || !next.Ready {
		t.Fatal(next, e)
	}
	newProxy, _ := url.Parse("http://" + runAddress(t, n, next))
	nextTransport := &http.Transport{Proxy: http.ProxyURL(newProxy), ForceAttemptHTTP2: true, TLSClientConfig: &tls.Config{RootCAs: clientRoots, MinVersion: tls.VersionTLS12}}
	defer nextTransport.CloseIdleConnections()
	client = &http.Client{Transport: nextTransport, Timeout: 3 * time.Second}
	response, e = client.Get(origin.URL + "/home")
	if e != nil {
		t.Fatal(e)
	}
	body, _ = io.ReadAll(response.Body)
	response.Body.Close()
	if string(body) != "next" {
		t.Fatal(string(body))
	}
}
func TestTypedProtoPreservesPresenceUnknownAndOneof(t *testing.T) {
	source := `syntax="proto3"; package fixture; message Profile { optional string name=1; oneof status { string email=2; string phone=3; } }`
	schemas, e := CompileProto(context.Background(), map[string]string{"fixture.proto": source}, []string{"fixture.proto"})
	if e != nil {
		t.Fatal(e)
	}
	d, e := schemas.Files.FindDescriptorByName("fixture.Profile")
	if e != nil {
		t.Fatal(e)
	}
	md := d.(protoreflect.MessageDescriptor)
	m := dynamicpb.NewMessage(md)
	email := md.Fields().ByName("email")
	name := md.Fields().ByName("name")
	m.Set(email, protoreflect.ValueOfString("old"))
	m.Set(name, protoreflect.ValueOfString(""))
	unknown := []byte{0x98, 0x06, 0x07}
	m.SetUnknown(unknown)
	raw, e := proto.Marshal(m)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = schemas.Patch("fixture.Profile", raw, []Patch{{Path: []string{"phone"}, Op: "set", Value: json.RawMessage(`"new"`)}}); e == nil {
		t.Fatal("implicit oneof switch")
	}
	patched, e := schemas.Patch("fixture.Profile", raw, []Patch{{Path: []string{"phone"}, Op: "switchOneof", Value: json.RawMessage(`"new"`)}})
	if e != nil {
		t.Fatal(e)
	}
	got := dynamicpb.NewMessage(md)
	if e = proto.Unmarshal(patched, got); e != nil {
		t.Fatal(e)
	}
	if !got.Has(name) || got.Has(email) || got.Get(md.Fields().ByName("phone")).String() != "new" || !bytes.Equal(got.GetUnknown(), unknown) {
		t.Fatal(got)
	}
	if _, e = CompileProto(context.Background(), map[string]string{"../escape.proto": source}, []string{"../escape.proto"}); e == nil {
		t.Fatal("import escaped snapshot")
	}
}
func TestUnaryCompressionAndBoundedCapture(t *testing.T) {
	raw := bytes.Repeat([]byte("hello"), 100)
	framed, e := EncodeUnary(raw, "gzip")
	if e != nil {
		t.Fatal(e)
	}
	decoded, e := DecodeUnary(framed, "gzip")
	if e != nil || !bytes.Equal(decoded, raw) {
		t.Fatal(e)
	}
	if _, e = DecodeUnary(append(framed, framed...), "gzip"); e == nil {
		t.Fatal("stream rewrite accepted")
	}
	body := strings.Repeat("x", maxCapturedBody+1)
	c := newCapture(strings.NewReader(body), nMemoryForTest(), "w")
	defer c.prefix.close()
	io.Copy(io.Discard, c)
	if c.total != int64(len(body)) || c.prefix.Len() != maxCapturedBody || !c.truncated || c.digest() != digest.Hash([]byte(body)) {
		t.Fatal("capture did not hash full body")
	}
}

func capturedSession(t *testing.T, n *Netplane, id string) Session {
	t.Helper()
	var s Session
	if _, err := n.DB.Get(context.Background(), "network_session", id, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func workspaceRevision(t *testing.T, n *Netplane) int64 {
	t.Helper()
	var w contracts.Workspace
	revision, err := n.DB.GetScoped(context.Background(), "workspace", "w", "w", &w)
	if err != nil {
		t.Fatal(err)
	}
	return revision
}
func applyRules(t *testing.T, n *Netplane, ctx context.Context, workspace string, sessions []string, expected map[string]string, rules []Rule) (map[string]any, error) {
	t.Helper()
	review, err := n.SaveRules(ctx, workspace, rules)
	if err != nil {
		return nil, err
	}
	return n.ApplyRevision(ctx, workspace, review.Revision, sessions, expected)
}

func sessionFlows(t *testing.T, n *Netplane, session string) ([]contracts.Flow, error) {
	t.Helper()
	result := []contracts.Flow{}
	cursor := ""
	for {
		page, err := n.FlowPage(context.Background(), "w", session, "", cursor, 100)
		if err != nil {
			return nil, err
		}
		for _, summary := range page.Flows {
			read, err := n.FlowRead(context.Background(), "w", summary.FlowID, "", "")
			if err != nil {
				return nil, err
			}
			if read.NextCursor != "" {
				return nil, fmt.Errorf("test fixture unexpectedly requires multiple metadata chunks")
			}
			raw, err := base64.StdEncoding.DecodeString(read.Base64)
			if err != nil {
				return nil, err
			}
			var flow contracts.Flow
			if err = json.Unmarshal(raw, &flow); err != nil {
				return nil, err
			}
			result = append(result, flow)
		}
		cursor = page.NextCursor
		if cursor == "" {
			return result, nil
		}
	}
}

func runAddress(t *testing.T, n *Netplane, b contracts.Binding) string {
	t.Helper()
	n.mu.Lock()
	defer n.mu.Unlock()
	l := n.listeners[b.SessionID]
	if l == nil {
		t.Fatal("missing parent listener")
	}
	e := l.endpoints[b.AttemptID]
	if e == nil {
		t.Fatal("missing attempt endpoint")
	}
	return e.info.HostAddress
}
