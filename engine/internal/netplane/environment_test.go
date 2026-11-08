package netplane

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func closedEnvironmentFlow(t *testing.T, n *Netplane, binding string) contracts.Flow {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		wake := n.DB.Wake()
		flows, err := n.BindingFlows(ctx, "w", binding)
		if err != nil {
			t.Fatal(err)
		}
		if len(flows) == 1 && flows[0].Lifecycle == "closed" {
			return flows[0]
		}
		select {
		case <-wake:
		case <-ctx.Done():
			t.Fatal("actual flow did not close", flows, ctx.Err())
		}
	}
}

func TestNetworkEnvironmentActuallyRoutesBindingsAndPreservesOriginalFacts(t *testing.T) {
	n := setupNet(t)
	first, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, err := net.SplitHostPort(first.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	second, err := net.Listen("tcp6", net.JoinHostPort("::1", port))
	if err != nil {
		first.Close()
		t.Fatal(err)
	}
	serve := func(listener net.Listener, name string) *httptest.Server {
		t.Helper()
		server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			if r.URL.Path != "/after" && r.Host != "environment.fixture:"+port {
				t.Error("override changed authority", r.Host)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"server": name, "env": r.Header.Values("X-Env"), "multi": r.Header.Values("X-Multi"), "remove": r.Header.Values("X-Remove")})
		}))
		if err := server.Listener.Close(); err != nil {
			t.Fatal(err)
		}
		server.Listener = listener
		server.Start()
		return server
	}
	a, b := serve(first, "ipv4"), serve(second, "ipv6")
	defer a.Close()
	defer b.Close()
	rules := []Rule{{ID: "original-header", Action: "pass", RequestHeaders: map[string]string{"X-Env": "original"}}}
	environment := contracts.NetworkEnvironment{HostsOverrides: map[string]string{"ENVIRONMENT.FIXTURE": "127.0.0.1"}, RequestHeaderOverrides: map[string][]string{"X-Env": {"injected"}, "X-Multi": {"one", "two"}, "X-Remove": {}}}
	s1, b1 := scopedEnvironmentAttempt(t, n, "environment-one", "run-one", "attempt-one", rules, environment)
	s2, b2 := scopedEnvironmentAttempt(t, n, "environment-two", "run-two", "attempt-two", rules, contracts.NetworkEnvironment{HostsOverrides: map[string]string{"environment.fixture": "::1"}})
	if b1.ScopeHash == b2.ScopeHash || b1.Environment == nil || b1.Environment.HostsOverrides["environment.fixture"] != "127.0.0.1" {
		t.Fatal("effective environment missing from binding identity", b1, b2)
	}
	// Mutating the source config and the returned receipt cannot change either
	// the private dial plan or the binding's later durable closure receipt.
	environment.HostsOverrides["ENVIRONMENT.FIXTURE"] = "::1"
	environment.RequestHeaderOverrides["X-Env"][0] = "changed source"
	b1.Environment.HostsOverrides["environment.fixture"] = "::1"
	b1.Environment.RequestHeaderOverrides["X-Env"][0] = "changed receipt"
	for i, item := range []struct {
		session     Session
		binding     contracts.Binding
		server, env string
	}{{s1, b1, "ipv4", "injected"}, {s2, b2, "ipv6", "original"}} {
		client := proxyClient(t, item.session)
		defer client.CloseIdleConnections()
		request, err := http.NewRequest("POST", "http://environment.fixture:"+port+"/facts", strings.NewReader("original body"))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("X-Env", "original")
		request.Header.Set("X-Remove", "keep unless removed")
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		var value struct {
			Server             string
			Env, Multi, Remove []string
		}
		err = json.NewDecoder(response.Body).Decode(&value)
		response.Body.Close()
		if err != nil || value.Server != item.server || !reflect.DeepEqual(value.Env, []string{item.env}) {
			t.Fatal("wrong binding or original headers reached actual upstream", value, err)
		}
		if i == 0 && (!reflect.DeepEqual(value.Multi, []string{"one", "two"}) || len(value.Remove) != 0) {
			t.Fatal(value)
		}
		if i == 1 && (len(value.Multi) != 0 || !reflect.DeepEqual(value.Remove, []string{"keep unless removed"})) {
			t.Fatal("headers leaked to parallel binding", value)
		}
		flow := closedEnvironmentFlow(t, n, item.binding.BindingID)
		if flow.RuleID != "original-header" || flow.RequestHeaders["X-Env"] != "original" || flow.ForwardedRequestHeaders["X-Env"] != item.env || flow.URL != request.URL.String() {
			t.Fatal("original matching/evidence changed", flow)
		}
		raw, _, release, err := n.Evidence.ReadOwned(t.Context(), flow.ExchangeRef, "w")
		if err != nil {
			t.Fatal(err)
		}
		var exchange contracts.NetworkExchange
		err = contracts.DecodeJSON(raw, &exchange)
		release()
		if err != nil || http.Header(exchange.Request.Headers).Get("X-Env") != "original" || http.Header(exchange.ForwardedRequest.Headers).Get("X-Env") != item.env || exchange.ForwardedRequest.Host != request.URL.Host {
			t.Fatal(exchange, err)
		}
		if _, err := n.BindingRules(t.Context(), "w", item.binding.BindingID); err != nil {
			t.Fatal("environment confused rule revision verification", err)
		}
		if _, _, err := n.FreezeMockSnapshots(t.Context(), "w", []string{item.binding.BindingID}); err != nil {
			t.Fatal(err)
		}
	}
	registration := registerMock(t, n, b1.BindingID, Rule{ID: "dynamic-environment", Path: "/injected-mock", Action: "mock", Status: 200, Body: "env-mock"})
	mockClient := proxyClient(t, s1)
	defer mockClient.CloseIdleConnections()
	if got := proxyText(t, mockClient, "/injected-mock"); got != "env-mock" {
		t.Fatal(got)
	}
	if _, err := n.RemoveAttemptMock(t.Context(), "w", b1.BindingID, contracts.AttemptNetUnmockParams{MockID: registration.MockID}); err != nil {
		t.Fatal(err)
	}
	if versions, err := n.FreezeAttemptRuleSnapshots(t.Context(), "w", []string{b1.BindingID}); err != nil || len(versions) != 2 {
		t.Fatal("environment corrupted immutable application/removal hashes", versions, err)
	}
	if _, snapshots, err := n.FreezeMockSnapshots(t.Context(), "w", []string{b1.BindingID}); err != nil || len(snapshots) != 2 {
		t.Fatal("environment corrupted dynamic rule program snapshots", snapshots, err)
	}
	if err := n.CloseAttempt(t.Context(), "w", s1.SessionID, "environment-one", "run-one", "attempt-one"); err != nil {
		t.Fatal(err)
	}
	var persisted contracts.Binding
	if _, err := n.DB.GetInWorkspace(t.Context(), "binding", b1.BindingID, "w", &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted.Environment.HostsOverrides["environment.fixture"] != "127.0.0.1" || persisted.Environment.RequestHeaderOverrides["X-Env"][0] != "injected" {
		t.Fatal("caller changed immutable receipt", persisted)
	}
	next, err := n.ActivateRun(t.Context(), "w", "environment-one", "run-one", s1.SessionID, "attempt-next", endpointTestClient(), "scope", rules, contracts.NetworkEnvironment{})
	if err != nil {
		t.Fatal(err)
	}
	if err := n.DB.Put(t.Context(), "attempt", "attempt-next", "w", contracts.Attempt{AttemptID: "attempt-next", RunID: "run-one", DeviceID: "environment-one", BindingID: next.BindingID, Lifecycle: "running"}); err != nil {
		t.Fatal(err)
	}
	endpointSession := s1
	endpointSession.Address = runAddress(t, n, next)
	client := proxyClient(t, endpointSession)
	defer client.CloseIdleConnections()
	request, err := http.NewRequest("GET", a.URL+"/after", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("X-Env", "original")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	var after struct{ Env []string }
	err = json.NewDecoder(response.Body).Decode(&after)
	response.Body.Close()
	if err != nil || !reflect.DeepEqual(after.Env, []string{"original"}) || len(next.Environment.HostsOverrides) != 0 || len(next.Environment.RequestHeaderOverrides) != 0 {
		t.Fatal("old environment survived attempt retirement", next, after, err)
	}
}

func TestNetworkEnvironmentTLSKeepsOriginalSNIAndValidationName(t *testing.T) {
	n := setupNet(t)
	fixtureDB, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer fixtureDB.Close()
	ca, err := EnsureHostCA(fixtureDB)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := ca.Leaf("tls-environment.fixture")
	if err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS.ServerName != "tls-environment.fixture" || r.ProtoMajor != 2 {
			t.Error("original TLS/H2 identity lost", r.TLS.ServerName, r.Proto)
		}
		_, _ = io.WriteString(w, r.Header.Get("X-Environment"))
	}))
	upstream.EnableHTTP2 = true
	upstream.TLS = &tls.Config{Certificates: []tls.Certificate{*leaf}, MinVersion: tls.VersionTLS12}
	upstream.StartTLS()
	defer upstream.Close()
	parsed, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	session, binding := scopedEnvironmentAttempt(t, n, "tls-device", "tls-run", "tls-attempt", nil, contracts.NetworkEnvironment{HostsOverrides: map[string]string{"tls-environment.fixture": "127.0.0.1"}, RequestHeaderOverrides: map[string][]string{"X-Environment": {"verified"}}})
	locked, _, err := n.lockAttemptBinding(t.Context(), "w", binding.BindingID)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca.PEM) {
		t.Fatal("fixture CA")
	}
	locked.Transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	locked.admission.Unlock()
	client := proxyClient(t, session)
	defer client.CloseIdleConnections()
	proxyCA, err := ReadHostCA(n.DB)
	if err != nil {
		t.Fatal(err)
	}
	clientRoots := x509.NewCertPool()
	if !clientRoots.AppendCertsFromPEM(proxyCA.PEM) {
		t.Fatal("proxy CA")
	}
	client.Transport.(*http.Transport).TLSClientConfig = &tls.Config{RootCAs: clientRoots, MinVersion: tls.VersionTLS12}
	response, err := client.Get("https://tls-environment.fixture:" + parsed.Port() + "/tls")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || string(body) != "verified" {
		t.Fatal(string(body), err)
	}
	flow := closedEnvironmentFlow(t, n, binding.BindingID)
	if flow.SourceLevel != "L3" || flow.RequestHeaders["X-Environment"] != "" || flow.ForwardedRequestHeaders["X-Environment"] != "verified" {
		t.Fatal(flow)
	}
}

func TestNetworkEnvironmentValidationPrecedesEndpointDispatch(t *testing.T) {
	n := setupNet(t)
	for _, environment := range []contracts.NetworkEnvironment{
		{HostsOverrides: map[string]string{"*.fixture": "127.0.0.1"}},
		{HostsOverrides: map[string]string{"fixture:443": "127.0.0.1"}},
		{HostsOverrides: map[string]string{"fixture": "127.0.0.1:443"}},
		{HostsOverrides: map[string]string{"FIXTURE": "127.0.0.1", "fixture": "::1"}},
		{RequestHeaderOverrides: map[string][]string{"Host": {"changed"}}},
		{RequestHeaderOverrides: map[string][]string{"Content-Length": {"10"}}},
		{RequestHeaderOverrides: map[string][]string{"Transfer-Encoding": {"chunked"}}},
		{RequestHeaderOverrides: map[string][]string{"Connection": {"close"}}},
		{RequestHeaderOverrides: map[string][]string{"Proxy-Authorization": {"hidden"}}},
		{RequestHeaderOverrides: map[string][]string{"X-Color": {"injected\r\nHeader: bad"}}},
		{RequestHeaderOverrides: map[string][]string{"X-Color": {"one"}, "x-color": {"two"}}},
	} {
		if _, err := n.ActivateRun(t.Context(), "w", "device", "run", "unowned", "attempt", endpointTestClient(), "", nil, environment); err == nil || !(strings.HasPrefix(err.Error(), "NETWORK_HOST_OVERRIDE") || strings.HasPrefix(err.Error(), "NETWORK_REQUEST_HEADER_OVERRIDE")) {
			t.Fatal("invalid environment reached endpoint admission", environment, err)
		}
		rows, err := n.DB.List(t.Context(), "network_endpoint", "w")
		if err != nil || len(rows) != 0 {
			t.Fatal("invalid environment reserved an endpoint", rows, err)
		}
	}
}
