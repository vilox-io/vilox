package netplane

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"testing"
	"time"
)

func TestPatchedUnaryGRPCPreservesTerminalTrailers(t *testing.T) {
	n := setupNet(t)
	wire, err := EncodeUnary([]byte{0x0a, 0x03, 'o', 'l', 'd'}, "")
	if err != nil {
		t.Fatal(err)
	}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/grpc+proto")
		w.Header().Add("Trailer", "Grpc-Status")
		w.Write(wire)
		w.Header().Set("Grpc-Status", "0")
	}))
	defer origin.Close()
	session, err := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{{ID: "patch", Action: "patch", MessageType: "test.Value", SchemaRoots: []string{"value.proto"}, SchemaSources: map[string]string{"value.proto": `syntax="proto3"; package test; message Value { string label = 1; }`}, Grpc: true, Patches: []Patch{{Path: []string{"label"}, Op: "set", Value: json.RawMessage(`"new"`)}}}}})
	if err != nil {
		t.Fatal(err)
	}
	proxy, _ := url.Parse("http://" + session.Address)
	transport := &http.Transport{Proxy: http.ProxyURL(proxy)}
	defer transport.CloseIdleConnections()
	response, err := (&http.Client{Transport: transport}).Post(origin.URL, "application/grpc+proto", bytes.NewReader(wire))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeUnary(body, "")
	if err != nil || !bytes.Equal(decoded, []byte{0x0a, 0x03, 'n', 'e', 'w'}) {
		t.Fatal(decoded, err)
	}
	if response.Trailer.Get("Grpc-Status") != "0" {
		t.Fatal("terminal grpc-status was dropped", response.Trailer, response.Header)
	}
	flow := savedFlow(t, n, "w")
	if flow.Lifecycle != "closed" || flow.Incomplete || flow.Truncated || !flow.Grpc || flow.GrpcFrameCount != 1 || flow.GrpcStatus != "0" || flow.ResponseTrailers["Grpc-Status"] != "0" {
		t.Fatal("patched response lost its original frame count or terminal metadata", flow)
	}
	if flow.ResponseBodyRef == "" || flow.DeliveredResponseBodyRef == "" || flow.ResponseBodyRef == flow.DeliveredResponseBodyRef {
		t.Fatal("patched response did not preserve distinct original and delivered evidence", flow)
	}
	if !bytes.Equal(rawEvidence(t, n, flow.ResponseBodyRef), wire) || !bytes.Equal(rawEvidence(t, n, flow.DeliveredResponseBodyRef), body) {
		t.Fatal("patched response evidence differs from the original or delivered wire")
	}
	exchange := decodedExchange(t, n, flow)
	if http.Header(exchange.Response.Trailers).Get("Grpc-Status") != "0" || http.Header(exchange.DeliveredResponse.Trailers).Get("Grpc-Status") != "0" {
		t.Fatal("original or delivered exchange lost terminal metadata", exchange)
	}
}

func TestRequestHopHeadersPreserveOnlyAdvertisedTrailers(t *testing.T) {
	for _, test := range []struct {
		name   string
		values []string
		want   string
	}{
		{name: "trailers", values: []string{"trailers"}, want: "trailers"},
		{name: "case and lists", values: []string{"gzip, TrAiLeRs", "deflate"}, want: "trailers"},
		{name: "other encoding", values: []string{"gzip, deflate"}},
		{name: "not a token", values: []string{"trailers-extra, xtrailers"}},
		{name: "parameter is not token", values: []string{"trailers;q=1"}},
		{name: "absent"},
	} {
		t.Run(test.name, func(t *testing.T) {
			incoming := http.Header{"Te": test.values, "Connection": {"TE, X-Hop"}, "X-Hop": {"remove"}}
			outgoing := incoming.Clone()
			removeRequestHop(outgoing, incoming)
			if outgoing.Get("Te") != test.want || outgoing.Get("Connection") != "" || outgoing.Get("X-Hop") != "" {
				t.Fatal("request hop filtering changed protocol negotiation", outgoing)
			}
			if !reflect.DeepEqual(incoming["Te"], test.values) || incoming.Get("X-Hop") != "remove" {
				t.Fatal("request filtering mutated its inbound facts", incoming)
			}
			response := incoming.Clone()
			removeHop(response)
			if response.Get("Te") != "" {
				t.Fatal("request exception escaped into response hop filtering", response)
			}
		})
	}
}

func TestGRPCH2TerminalMetadataMatchesActualHeaderBlock(t *testing.T) {
	wire, err := EncodeUnary([]byte{0x0a, 0x03, 'r', 'p', 'c'}, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name            string
		trailersOnly    bool
		emptyBody       bool
		headerStatus    string
		headerMessage   string
		terminalStatus  string
		terminalMessage string
	}{
		{name: "trailers-only permission denied", trailersOnly: true, emptyBody: true, headerStatus: "7", headerMessage: "permission%20denied%25"},
		{name: "trailers-only unavailable", trailersOnly: true, emptyBody: true, headerStatus: "14", headerMessage: "try%20again%2Flater"},
		{name: "terminal success ignores initial message", headerStatus: "14", headerMessage: "initial%20only", terminalStatus: "0"},
		{name: "terminal error wins over initial status", headerStatus: "0", headerMessage: "initial%20only", terminalStatus: "7", terminalMessage: "terminal%20denied%25"},
		{name: "terminal missing status stays absent", headerStatus: "0", headerMessage: "initial%20only", terminalMessage: "missing%20status"},
		{name: "body without terminal status stays absent", headerStatus: "7", headerMessage: "initial%20only"},
		{name: "empty separate terminal block stays authoritative", emptyBody: true, headerStatus: "7", headerMessage: "initial%20only", terminalMessage: "empty%20terminal"},
		{name: "trailers-only missing status stays absent", trailersOnly: true, emptyBody: true, headerMessage: "missing%20status"},
	} {
		t.Run(test.name, func(t *testing.T) {
			n := setupNet(t)
			type receivedRequest struct {
				protocol int
				te       []string
				body     []byte
				err      error
			}
			received := make(chan receivedRequest, 1)
			origin := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, readErr := io.ReadAll(r.Body)
				received <- receivedRequest{r.ProtoMajor, r.Header.Values("Te"), body, readErr}
				if r.ProtoMajor != 2 || !reflect.DeepEqual(r.Header.Values("Te"), []string{"trailers"}) {
					http.Error(w, "HTTP/2 gRPC requires TE: trailers", http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "application/grpc+proto")
				if test.headerStatus != "" {
					w.Header().Set("Grpc-Status", test.headerStatus)
				}
				if test.headerMessage != "" {
					w.Header().Set("Grpc-Message", test.headerMessage)
				}
				w.WriteHeader(http.StatusOK)
				if test.trailersOnly {
					// No Flush or DATA: this HEADERS block itself ends the stream.
					return
				}
				if !test.emptyBody {
					_, _ = w.Write(wire)
				}
				w.(http.Flusher).Flush()
				// Set trailers after the initial HEADERS, allowing deliberately
				// different initial metadata to prove we do not mix two blocks.
				if test.terminalStatus != "" {
					w.Header().Set(http.TrailerPrefix+"Grpc-Status", test.terminalStatus)
				}
				if test.terminalMessage != "" {
					w.Header().Set(http.TrailerPrefix+"Grpc-Message", test.terminalMessage)
				}
			}))
			origin.EnableHTTP2 = true
			origin.StartTLS()
			defer origin.Close()
			session, openErr := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
			if openErr != nil {
				t.Fatal(openErr)
			}
			originRoots := x509.NewCertPool()
			originRoots.AddCert(origin.Certificate())
			n.mu.Lock()
			n.listeners[session.SessionID].current.Transport.TLSClientConfig = &tls.Config{RootCAs: originRoots, MinVersion: tls.VersionTLS12}
			ca := n.listeners[session.SessionID].CA
			n.mu.Unlock()
			proxyRoots := x509.NewCertPool()
			if !proxyRoots.AppendCertsFromPEM(ca.PEM) {
				t.Fatal("proxy test CA missing")
			}
			proxyURL, parseErr := url.Parse("http://" + session.Address)
			if parseErr != nil {
				t.Fatal(parseErr)
			}
			transport := &http.Transport{Proxy: http.ProxyURL(proxyURL), ForceAttemptHTTP2: true, TLSClientConfig: &tls.Config{RootCAs: proxyRoots, MinVersion: tls.VersionTLS12}}
			defer transport.CloseIdleConnections()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			request, requestErr := http.NewRequestWithContext(ctx, http.MethodPost, origin.URL+"/test.Service/Call", bytes.NewReader(wire))
			if requestErr != nil {
				t.Fatal(requestErr)
			}
			request.Header.Set("Content-Type", "application/grpc+proto")
			request.Header.Set("Te", "trailers")
			// Use the actual transport response: Client.Timeout would wrap NoBody
			// in a timer body and hide whether initial HEADERS ended the stream.
			response, doErr := transport.RoundTrip(request)
			if doErr != nil {
				t.Fatal(doErr)
			}
			initialEndStream := response.Body == http.NoBody
			body, readErr := io.ReadAll(response.Body)
			response.Body.Close()
			if readErr != nil || response.StatusCode != http.StatusOK || response.ProtoMajor != 2 {
				t.Fatal("gRPC TLS/H2 failed", response.Status, response.Proto, string(body), readErr)
			}
			select {
			case actual := <-received:
				if actual.err != nil || actual.protocol != 2 || !reflect.DeepEqual(actual.te, []string{"trailers"}) || !bytes.Equal(actual.body, wire) {
					t.Fatal("upstream did not receive the actual H2 request", actual)
				}
			default:
				t.Fatal("strict upstream was not reached")
			}
			wantBody := wire
			if test.emptyBody {
				wantBody = nil
			}
			if !bytes.Equal(body, wantBody) || initialEndStream != test.trailersOnly {
				t.Fatal("response body or single-block termination changed", body, initialEndStream, test.trailersOnly)
			}
			wantStatus, wantMessage := test.terminalStatus, test.terminalMessage
			terminal := response.Trailer
			if test.trailersOnly {
				wantStatus, wantMessage = test.headerStatus, test.headerMessage
				terminal = response.Header
			}
			if terminal.Get("Grpc-Status") != wantStatus || terminal.Get("Grpc-Message") != wantMessage {
				t.Fatal("downstream terminal metadata changed", response.Header, response.Trailer)
			}
			flow := savedFlow(t, n, "w")
			if !flow.Grpc || flow.GrpcStatus != wantStatus || flow.GrpcStatusMessage != wantMessage || flow.Lifecycle != "closed" || flow.Incomplete || flow.Truncated {
				t.Fatal("saved Flow did not use the actual terminal block", flow)
			}
			if flow.ResponseHeaders["Grpc-Status"] != test.headerStatus || flow.ResponseHeaders["Grpc-Message"] != test.headerMessage || flow.ResponseTrailers["Grpc-Status"] != test.terminalStatus || flow.ResponseTrailers["Grpc-Message"] != test.terminalMessage {
				t.Fatal("saved Flow merged or changed raw header blocks", flow.ResponseHeaders, flow.ResponseTrailers)
			}
			exchange := decodedExchange(t, n, flow)
			if exchange.Response.GrpcTrailersOnly == nil || *exchange.Response.GrpcTrailersOnly != test.trailersOnly || exchange.DeliveredResponse.GrpcTrailersOnly == nil || *exchange.DeliveredResponse.GrpcTrailersOnly != test.trailersOnly {
				t.Fatal("raw Exchange did not preserve the actual initial END_STREAM shape", exchange)
			}
			if got := http.Header(exchange.ForwardedRequest.Headers).Values("Te"); !reflect.DeepEqual(got, []string{"trailers"}) {
				t.Fatal("raw Exchange did not preserve forwarded negotiation", got)
			}
			for _, metadata := range []struct {
				protocol string
				headers  http.Header
				trailers http.Header
			}{
				{exchange.Response.Protocol, http.Header(exchange.Response.Headers), http.Header(exchange.Response.Trailers)},
				{exchange.DeliveredResponse.Protocol, http.Header(exchange.DeliveredResponse.Headers), http.Header(exchange.DeliveredResponse.Trailers)},
			} {
				if metadata.protocol != "HTTP/2.0" || metadata.headers.Get("Grpc-Status") != test.headerStatus || metadata.headers.Get("Grpc-Message") != test.headerMessage || metadata.trailers.Get("Grpc-Status") != test.terminalStatus || metadata.trailers.Get("Grpc-Message") != test.terminalMessage {
					t.Fatal("raw Exchange lost or combined terminal metadata", metadata)
				}
			}
			if len(wantBody) > 0 && !bytes.Equal(rawEvidence(t, n, flow.ResponseBodyRef), wantBody) {
				t.Fatal("saved raw gRPC body changed")
			}
		})
	}
}
