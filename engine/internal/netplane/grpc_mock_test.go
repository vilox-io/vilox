package netplane

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"testing"
	"time"
)

func grpcMockShape(value bool) *bool { return &value }
func unaryMockRule() Rule {
	return Rule{ID: "grpc", Method: "POST", Host: "grpc-fixture.invalid", Path: "/fixture.Profile/Get", Action: "mock", Status: 200, Grpc: true,
		Headers: map[string][]string{"content-type": {"application/grpc+proto"}}, Trailers: map[string][]string{"grpc-status": {"0"}}, GrpcTrailersOnly: grpcMockShape(false), BodyBase64: "AAAAAAA="}
}
func copyGRPCMock(t *testing.T, rule Rule) Rule {
	t.Helper()
	raw, err := json.Marshal(rule)
	if err != nil {
		t.Fatal(err)
	}
	var copy Rule
	if err = json.Unmarshal(raw, &copy); err != nil {
		t.Fatal(err)
	}
	return copy
}

func TestGRPCMockRequiresExplicitCoherentTerminalMetadata(t *testing.T) {
	good := unaryMockRule()
	for _, tc := range []struct {
		name   string
		mutate func(*Rule)
	}{
		{"missing status", func(r *Rule) { r.Trailers = map[string][]string{"grpc-message": {"missing"}} }},
		{"missing shape", func(r *Rule) { r.GrpcTrailersOnly = nil }},
		{"duplicate status", func(r *Rule) { r.Trailers["grpc-status"] = []string{"0", "7"} }},
		{"leading zero", func(r *Rule) { r.Trailers["grpc-status"] = []string{"00"} }},
		{"out of range", func(r *Rule) { r.Trailers["grpc-status"] = []string{"17"} }},
		{"negative", func(r *Rule) { r.Trailers["grpc-status"] = []string{"-1"} }},
		{"non POST", func(r *Rule) { r.Method = "GET" }},
		{"HTTP error is not RPC error", func(r *Rule) { r.Status = 503 }},
		{"conflicting initial status", func(r *Rule) { r.Headers["Grpc-Status"] = []string{"7"} }},
		{"conflicting initial message", func(r *Rule) { r.Headers["grpc-message"] = []string{"initial"} }},
		{"declared foreign trailers", func(r *Rule) { r.Headers["Trailer"] = []string{"x-other"} }},
		{"wrong content type", func(r *Rule) { r.Headers["content-type"] = []string{"application/json"} }},
		{"terminal case collision", func(r *Rule) { r.Trailers["Grpc-Status"] = []string{"7"} }},
		{"trailers only overwrites initial metadata", func(r *Rule) {
			r.Trailers["grpc-status"] = []string{"7"}
			r.Trailers["x-both"] = []string{"terminal"}
			r.Headers["X-Both"] = []string{"initial"}
			r.GrpcTrailersOnly = grpcMockShape(true)
			r.BodyBase64 = ""
		}},
		{"non canonical terminal name", func(r *Rule) { r.Trailers["X-Meta"] = []string{"v"} }},
		{"forbidden framing", func(r *Rule) { r.Trailers["content-length"] = []string{"0"} }},
		{"reserved terminal field", func(r *Rule) { r.Trailers["grpc-encoding"] = []string{"gzip"} }},
		{"empty value array", func(r *Rule) { r.Trailers["x-meta"] = []string{} }},
		{"newline", func(r *Rule) { r.Trailers["x-meta"] = []string{"one\r\ntwo"} }},
		{"message escape", func(r *Rule) { r.Trailers["grpc-message"] = []string{"bad%2"} }},
		{"message UTF8", func(r *Rule) { r.Trailers["grpc-message"] = []string{"bad%FF"} }},
		{"binary metadata", func(r *Rule) { r.Trailers["x-meta-bin"] = []string{"not-base64!"} }},
		{"OK rich error", func(r *Rule) { r.Trailers["grpc-status-details-bin"] = []string{"CAc="} }},
		{"conflicting rich error", func(r *Rule) {
			r.Trailers["grpc-status"] = []string{"7"}
			r.Trailers["grpc-status-details-bin"] = []string{"CA4="}
		}},
		{"malformed rich error", func(r *Rule) {
			r.Trailers["grpc-status"] = []string{"7"}
			r.Trailers["grpc-status-details-bin"] = []string{"CA=="}
		}},
		{"duplicate rich code", func(r *Rule) {
			r.Trailers["grpc-status"] = []string{"7"}
			r.Trailers["grpc-status-details-bin"] = []string{"CAcIDg"}
		}},
		{"malformed rich Any envelope", func(r *Rule) {
			r.Trailers["grpc-status"] = []string{"7"}
			r.Trailers["grpc-status-details-bin"] = []string{base64.StdEncoding.EncodeToString([]byte{8, 7, 26, 1, 10})}
		}},
		{"trailers only with wire", func(r *Rule) { r.Trailers["grpc-status"] = []string{"7"}; r.GrpcTrailersOnly = grpcMockShape(true) }},
		{"truncated stream frame", func(r *Rule) { r.BodyBase64 = base64.StdEncoding.EncodeToString(make([]byte, 9)) }},
		{"typed unary without descriptor", func(r *Rule) { r.BodyBase64 = ""; r.MessageType = "fixture.Reply" }},
		{"metadata on pass", func(r *Rule) { r.Action = "pass" }},
		{"metadata on ordinary HTTP", func(r *Rule) { r.Grpc = false }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := copyGRPCMock(t, good)
			tc.mutate(&r)
			if err := ValidateRules(context.Background(), []Rule{r}); err == nil {
				t.Fatal("invalid terminal metadata admitted", r)
			}
		})
	}
	good.Trailers["x-repeat"] = []string{"one", "two"}
	good.Trailers["x-parts-bin"] = []string{"AQI=,AwQ", "BQY="}
	if err := ValidateRules(context.Background(), []Rule{good}); err != nil {
		t.Fatal("valid repeated/binary terminal metadata rejected", err)
	}
	withDetails := copyGRPCMock(t, good)
	withDetails.Trailers["grpc-status"] = []string{"7"}
	// The Any envelope is validated, while its embedded value stays opaque.
	withDetails.Trailers["grpc-status-details-bin"] = []string{base64.StdEncoding.EncodeToString([]byte{8, 7, 26, 3, 18, 1, 255})}
	if err := ValidateRules(context.Background(), []Rule{withDetails}); err != nil {
		t.Fatal("valid rich error Any with opaque details rejected", err)
	}
	raw, _ := json.Marshal(good)
	var value map[string]any
	json.Unmarshal(raw, &value)
	if value["grpcTrailersOnly"] != false {
		t.Fatal("explicit false shape was omitted", string(raw))
	}
	for _, name := range []string{"trailers", "grpcTrailersOnly"} {
		copy := map[string]any{}
		for k, v := range value {
			copy[k] = v
		}
		delete(copy, name)
		if err := contracts.Validate("NetworkRule", copy); err == nil {
			t.Fatal("raw canonical rule schema accepted missing field", name)
		}
	}
}

func TestGRPCMockTLSH2ActualWireMatchesImmutableEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, status     string
		only, body, gzip bool
	}{
		{"success unary", "0", false, true, false}, {"success compressed unary", "0", false, true, true},
		{"success empty stream", "0", false, false, false}, {"success trailers only", "0", true, false, false},
		{"permission denied trailers only", "7", true, false, false}, {"unavailable trailers only", "14", true, false, false},
		{"permission denied terminal no message", "7", false, false, false}, {"unavailable terminal after message", "14", false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := setupNet(t)
			rule := unaryMockRule()
			rule.GrpcTrailersOnly = grpcMockShape(tc.only)
			rule.Trailers = map[string][]string{"grpc-status": {tc.status}, "grpc-message": {"fixture%20message%25"}, "x-repeat": {"first", "second"}, "x-parts-bin": {"AQI=", "AwQ"}}
			if tc.status != "0" {
				code := byte(7)
				if tc.status == "14" {
					code = 14
				}
				rule.Trailers["grpc-status-details-bin"] = []string{base64.StdEncoding.EncodeToString([]byte{8, code})}
			}
			var wire []byte
			if tc.body {
				encoding := ""
				if tc.gzip {
					encoding = "gzip"
					rule.Headers["grpc-encoding"] = []string{"gzip"}
				}
				var err error
				wire, err = EncodeUnary([]byte{0x0a, 0x03, 'r', 'p', 'c'}, encoding)
				if err != nil {
					t.Fatal(err)
				}
				rule.BodyBase64 = base64.StdEncoding.EncodeToString(wire)
			} else {
				rule.BodyBase64 = ""
				rule.Body = ""
			}
			session, err := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{rule}})
			if err != nil {
				t.Fatal(err)
			}
			n.mu.Lock()
			ca := n.listeners[session.SessionID].CA
			n.mu.Unlock()
			roots := x509.NewCertPool()
			if !roots.AppendCertsFromPEM(ca.PEM) {
				t.Fatal("missing proxy CA")
			}
			endpoint, _ := url.Parse("http://" + session.Address)
			transport := &http.Transport{Proxy: http.ProxyURL(endpoint), ForceAttemptHTTP2: true, TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}
			defer transport.CloseIdleConnections()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://grpc-fixture.invalid/fixture.Profile/Get", bytes.NewReader([]byte{0, 0, 0, 0, 0}))
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Content-Type", "application/grpc+proto")
			request.Header.Set("Te", "trailers")
			response, err := transport.RoundTrip(request)
			if err != nil {
				t.Fatal(err)
			}
			actualOnly := response.Body == http.NoBody
			body, err := io.ReadAll(response.Body)
			response.Body.Close()
			if err != nil || response.ProtoMajor != 2 || response.StatusCode != 200 || actualOnly != tc.only || !bytes.Equal(body, wire) {
				t.Fatal("actual TLS/H2 response differs", response.Proto, response.StatusCode, actualOnly, body, err)
			}
			terminal := response.Trailer
			if tc.only {
				terminal = response.Header
			}
			for name, values := range rule.Trailers {
				if !reflect.DeepEqual(terminal.Values(name), values) {
					t.Fatal("actual repeated metadata changed", name, terminal, values)
				}
			}
			if tc.only && len(response.Trailer) != 0 || !tc.only && response.Header.Get("Grpc-Status") != "" {
				t.Fatal("terminal metadata emitted in wrong block", response.Header, response.Trailer)
			}
			flow := savedFlow(t, n, "w")
			if flow.Lifecycle != "closed" || flow.Incomplete || flow.Truncated || flow.GrpcStatus != tc.status || flow.GrpcStatusMessage != "fixture%20message%25" || flow.DeliveredResponseHash != digest.Hash(body) || flow.DeliveredResponseSize != strconv.Itoa(len(body)) {
				t.Fatal("actual wire and Flow disagree", flow)
			}
			exchange := decodedExchange(t, n, flow)
			delivered := exchange.DeliveredResponse
			if exchange.Response.Status != 0 || delivered.Status != 200 || delivered.GrpcTrailersOnly == nil || *delivered.GrpcTrailersOnly != tc.only {
				t.Fatal("Mock invented upstream response or lost actual shape", exchange)
			}
			actual := http.Header(delivered.Trailers)
			if tc.only {
				actual = http.Header(delivered.Headers)
			}
			for name, values := range rule.Trailers {
				if !reflect.DeepEqual(actual.Values(name), values) {
					t.Fatal("immutable raw terminal metadata differs from wire", name, actual)
				}
			}
			if !bytes.Equal(rawEvidence(t, n, flow.DeliveredResponseBodyRef), body) {
				t.Fatal("actual delivered body evidence differs")
			}
		})
	}
}

func TestGRPCErrorMockSharedRevisionHasIndependentDeviceEvidence(t *testing.T) {
	n := setupNet(t)
	ctx := context.Background()
	sessions := []Session{}
	for _, device := range []string{"first", "second", "capture-only"} {
		s, err := n.Open(ctx, Session{WorkspaceID: "w", DeviceID: device, Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{}})
		if err != nil {
			t.Fatal(err)
		}
		sessions = append(sessions, s)
	}
	rule := unaryMockRule()
	rule.Trailers = map[string][]string{"grpc-status": {"14"}, "x-repeat": {"one", "two"}}
	rule.GrpcTrailersOnly = grpcMockShape(true)
	rule.BodyBase64 = ""
	result, err := applyRules(t, n, ctx, "w", []string{sessions[0].SessionID, sessions[1].SessionID}, map[string]string{sessions[0].SessionID: sessions[0].Generation, sessions[1].SessionID: sessions[1].Generation}, []Rule{rule})
	if err != nil || result["state"] != "applied" {
		t.Fatal(result, err)
	}
	current, err := n.Sessions(ctx, "w")
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]Session{}
	for _, s := range current {
		byID[s.SessionID] = s
	}
	if third := byID[sessions[2].SessionID]; third.BindingID != sessions[2].BindingID || third.Generation != sessions[2].Generation || len(third.Rules) != 0 {
		t.Fatal("capture-only binding changed", third)
	}
	ids := map[string]bool{}
	for _, before := range sessions[:2] {
		s := byID[before.SessionID]
		if s.MockSetID != result["mockSetId"] || s.RulesHash != result["rulesHash"] || s.BindingID == before.BindingID {
			t.Fatal("missing independent activated binding", s, result)
		}
		n.mu.Lock()
		ca := n.listeners[s.SessionID].CA
		n.mu.Unlock()
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(ca.PEM) {
			t.Fatal("missing proxy CA")
		}
		endpoint, _ := url.Parse("http://" + s.Address)
		transport := &http.Transport{Proxy: http.ProxyURL(endpoint), ForceAttemptHTTP2: true, TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}
		defer transport.CloseIdleConnections()
		bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		request, _ := http.NewRequestWithContext(bounded, "POST", "https://grpc-fixture.invalid/fixture.Profile/Get", bytes.NewReader([]byte{0, 0, 0, 0, 0}))
		request.Header.Set("Content-Type", "application/grpc+proto")
		request.Header.Set("Te", "trailers")
		response, err := transport.RoundTrip(request)
		if err != nil {
			t.Fatal(err)
		}
		body, readErr := io.ReadAll(response.Body)
		response.Body.Close()
		if readErr != nil || response.ProtoMajor != 2 || response.Header.Get("Grpc-Status") != "14" || len(body) != 0 {
			t.Fatal("gRPC error differs across listeners", response, readErr)
		}
		var flows []contracts.Flow
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			flows, err = n.BindingFlows(ctx, "w", s.BindingID)
			if err == nil && len(flows) == 1 && flows[0].Lifecycle == "closed" {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if err != nil || len(flows) != 1 {
			t.Fatal(flows, err)
		}
		f := flows[0]
		if ids[f.FlowID] || f.BindingID != s.BindingID || f.DeviceID != s.DeviceID || f.GrpcStatus != "14" || f.RuleID != rule.ID || f.DeliveredResponseHash != digest.Hash(nil) || f.Incomplete {
			t.Fatal("cross-device or incomplete evidence", f)
		}
		ids[f.FlowID] = true
		exchange := decodedExchange(t, n, f)
		if exchange.DeliveredResponse.GrpcTrailersOnly == nil || !*exchange.DeliveredResponse.GrpcTrailersOnly || !reflect.DeepEqual(http.Header(exchange.DeliveredResponse.Headers).Values("X-Repeat"), []string{"one", "two"}) {
			t.Fatal("immutable metadata lost after review/apply", exchange)
		}
	}
}
