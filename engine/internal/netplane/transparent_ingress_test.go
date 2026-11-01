package netplane

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"golang.org/x/net/http2"
)

func transparentSession(t *testing.T, n *Netplane) (Session, *runtimeBinding, *CA) {
	t.Helper()
	s, err := n.Open(t.Context(), Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{}})
	if err != nil {
		t.Fatal(err)
	}
	prepareTestRoute(t, n, s)
	s = capturedSession(t, n, s.SessionID)
	n.mu.Lock()
	l := n.listeners[s.SessionID]
	binding, ca := l.current, l.CA
	n.mu.Unlock()
	roots := x509.NewCertPool()
	roots.AddCert(ca.Cert)
	binding.Transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}
	return s, binding, ca
}

func transparentConnect(t *testing.T, address, destination, protocol string) net.Conn {
	t.Helper()
	conn, err := net.DialTimeout("tcp", address, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n%s: %s\r\n\r\n", destination, destination, transparentProtocolHeader, protocol); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatal(err)
	}
	values := response.Header.Values(transparentProtocolHeader)
	if response.StatusCode != 200 || len(values) != 1 || values[0] != protocol {
		t.Fatal("transparent handshake not echoed", response.Status, values)
	}
	return &bufferedConn{Conn: conn, reader: reader}
}

func transparentGET(t *testing.T, conn net.Conn, authority, path string) (int, string) {
	t.Helper()
	request, err := http.NewRequest("GET", "http://"+authority+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := request.Write(conn); err != nil {
		t.Fatal(err)
	}
	response, err := http.ReadResponse(bufio.NewReader(conn), request)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, string(body)
}

func transparentFlows(t *testing.T, n *Netplane, binding string, count int) []contracts.Flow {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		wake := n.DB.Wake()
		flows, err := n.BindingFlows(ctx, "w", binding)
		if err != nil {
			t.Fatal(err)
		}
		closed := len(flows) == count
		for _, flow := range flows {
			closed = closed && (flow.Lifecycle == "closed" || flow.Lifecycle == "interrupted")
		}
		if closed {
			return flows
		}
		select {
		case <-wake:
		case <-ctx.Done():
			t.Fatal("transparent flows not complete", flows, ctx.Err())
		}
	}
}

func TestTransparentHTTPPreservesOriginalPortsAuthorityAndConnectionPools(t *testing.T) {
	n := setupNet(t)
	s, binding, _ := transparentSession(t, n)
	servers := make([]*httptest.Server, 0, 2)
	for _, name := range []string{"first", "second"} {
		name := name
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Host != "no-dns.transparent.invalid:49876" {
				t.Error("HTTP authority was replaced", r.Host)
			}
			if r.Header.Get(transparentProtocolHeader) != "" {
				t.Error("ingress control header leaked upstream")
			}
			io.WriteString(w, name)
		}))
		defer server.Close()
		servers = append(servers, server)
	}
	first := transparentConnect(t, s.Address, servers[0].Listener.Addr().String(), "http")
	second := transparentConnect(t, s.Address, servers[1].Listener.Addr().String(), "http")
	for _, item := range []struct {
		conn net.Conn
		want string
	}{{first, "first"}, {second, "second"}, {first, "first"}} {
		status, body := transparentGET(t, item.conn, "no-dns.transparent.invalid:49876", "/actual")
		if status != 200 || body != item.want {
			t.Fatal("original destination crossed tunnel", status, body, item.want)
		}
	}
	flows := transparentFlows(t, n, binding.Info.BindingID, 3)
	tunnels := map[string]string{}
	for _, flow := range flows {
		f := flow.TransportFacts
		if f == nil || f.Protocol != "http" || f.HttpAuthority != "no-dns.transparent.invalid:49876" || f.OriginalDestination != f.DialDestination || f.ServerName != "" || flow.URL != "http://no-dns.transparent.invalid:49876/actual" {
			t.Fatal("actual transport facts lost", flow)
		}
		tunnels[f.TunnelID] = f.OriginalDestination
	}
	if len(tunnels) != 2 {
		t.Fatal("CONNECT did not retain separate owners", tunnels)
	}
}

func transparentTLSOrigin(t *testing.T, ca *CA, certName string, listener net.Listener, h2 bool, name string, observed chan<- string) *httptest.Server {
	t.Helper()
	leaf, err := ca.Leaf(certName)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, name+"|"+r.Host)
	}))
	if listener != nil {
		server.Listener.Close()
		server.Listener = listener
	}
	server.EnableHTTP2 = h2
	server.TLS = &tls.Config{Certificates: []tls.Certificate{*leaf}, MinVersion: tls.VersionTLS12,
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			if observed != nil {
				observed <- hello.ServerName
			}
			return nil, nil
		}}
	server.StartTLS()
	t.Cleanup(server.Close)
	return server
}

func transparentTLSClient(t *testing.T, n *Netplane, s Session, target, serverName string, h2 bool) net.Conn {
	t.Helper()
	raw := transparentConnect(t, s.Address, target, "tls")
	n.mu.Lock()
	ca := n.listeners[s.SessionID].CA
	n.mu.Unlock()
	roots := x509.NewCertPool()
	roots.AddCert(ca.Cert)
	alpn := []string{"http/1.1"}
	if h2 {
		alpn = []string{"h2"}
	}
	conn := tls.Client(raw, &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots, ServerName: serverName, NextProtos: alpn})
	if err := conn.HandshakeContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if h2 && conn.ConnectionState().NegotiatedProtocol != "h2" {
		t.Fatal("h2 not negotiated")
	}
	return conn
}

func TestTransparentTLSSNIOriginalIPAndHTTP2(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		t.Run(fmt.Sprintf("h2=%t", h2), func(t *testing.T) {
			n := setupNet(t)
			s, binding, ca := transparentSession(t, n)
			v4, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			_, port, _ := net.SplitHostPort(v4.Addr().String())
			v6, err := net.Listen("tcp6", net.JoinHostPort("::1", port))
			if err != nil {
				v4.Close()
				t.Fatal(err)
			}
			observed := make(chan string, 4)
			a := transparentTLSOrigin(t, ca, "same-sni.transparent.invalid", v4, h2, "ipv4", observed)
			b := transparentTLSOrigin(t, ca, "same-sni.transparent.invalid", v6, h2, "ipv6", observed)
			for _, item := range []struct {
				server *httptest.Server
				want   string
			}{{a, "ipv4"}, {b, "ipv6"}} {
				conn := transparentTLSClient(t, n, s, item.server.Listener.Addr().String(), "same-sni.transparent.invalid", h2)
				request, _ := http.NewRequestWithContext(t.Context(), "GET", "https://actual-authority.transparent.invalid/read", nil)
				var status int
				var body string
				if h2 {
					transport := &http2.Transport{}
					client, err := transport.NewClientConn(conn)
					if err != nil {
						t.Fatal(err)
					}
					response, err := client.RoundTrip(request)
					if err != nil {
						t.Fatal(err)
					}
					raw, err := io.ReadAll(response.Body)
					response.Body.Close()
					if err != nil {
						t.Fatal(err)
					}
					status, body = response.StatusCode, string(raw)
					t.Cleanup(func() { client.Close() })
				} else {
					status, body = transparentGET(t, conn, "actual-authority.transparent.invalid", "/read")
				}
				if status != 200 || body != item.want+"|actual-authority.transparent.invalid" {
					t.Fatal("SNI DNS or pool replaced original target/authority", status, body)
				}
				if sni := <-observed; sni != "same-sni.transparent.invalid" {
					t.Fatal("upstream SNI changed", sni)
				}
			}
			flows := transparentFlows(t, n, binding.Info.BindingID, 2)
			if flows[0].TransportFacts == nil || flows[1].TransportFacts == nil || flows[0].TransportFacts.OriginalDestination == flows[1].TransportFacts.OriginalDestination || flows[0].TransportFacts.TunnelID == flows[1].TransportFacts.TunnelID {
				t.Fatal("different original IPs shared an owner", flows)
			}
			for _, flow := range flows {
				f := flow.TransportFacts
				if f.ServerName != "same-sni.transparent.invalid" || f.HttpAuthority != "actual-authority.transparent.invalid" || f.DialDestination != f.OriginalDestination || flow.SourceLevel != "L3" {
					t.Fatal(f, flow.SourceLevel)
				}
			}
		})
	}
}

func TestTransparentTLSNoSNIUsesIPCertificate(t *testing.T) {
	n := setupNet(t)
	s, binding, ca := transparentSession(t, n)
	origin := transparentTLSOrigin(t, ca, "127.0.0.1", nil, false, "ip", nil)
	conn := transparentTLSClient(t, n, s, origin.Listener.Addr().String(), "127.0.0.1", false)
	status, body := transparentGET(t, conn, "ip-authority.invalid", "/read")
	if status != 200 || body != "ip|ip-authority.invalid" {
		t.Fatal(status, body)
	}
	flow := transparentFlows(t, n, binding.Info.BindingID, 1)[0]
	if flow.TransportFacts.ServerName != "" {
		t.Fatal("invented SNI", flow.TransportFacts)
	}
}

func TestTransparentTLSRejectsWrongUpstreamCAAndHostname(t *testing.T) {
	for _, wrongCA := range []bool{true, false} {
		t.Run(fmt.Sprintf("wrongCA=%t", wrongCA), func(t *testing.T) {
			n := setupNet(t)
			s, binding, ca := transparentSession(t, n)
			var origin *httptest.Server
			if wrongCA {
				origin = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("untrusted TLS request reached handler") }))
				defer origin.Close()
			} else {
				origin = transparentTLSOrigin(t, ca, "wrong-host.invalid", nil, false, "wrong", nil)
			}
			conn := transparentTLSClient(t, n, s, origin.Listener.Addr().String(), "verified-host.transparent.invalid", false)
			status, _ := transparentGET(t, conn, "actual.invalid", "/read")
			if status != 502 {
				t.Fatal("upstream verification bypassed", status)
			}
			flow := transparentFlows(t, n, binding.Info.BindingID, 1)[0]
			if flow.Error != "upstream_error" || !flow.Incomplete || flow.TransportFacts.ServerName != "verified-host.transparent.invalid" {
				t.Fatal(flow)
			}
		})
	}
}

func TestTransparentRejectsMalformedNegotiationBeforeTunnel(t *testing.T) {
	for _, item := range []struct{ target, headers string }{
		{"domain.invalid:443", transparentProtocolHeader + ": tls\r\n"},
		{"127.0.0.1:0", transparentProtocolHeader + ": http\r\n"},
		{"127.0.0.1:443", transparentProtocolHeader + ": tls\r\n" + transparentProtocolHeader + ": http\r\n"},
		{"127.0.0.1:443", transparentProtocolHeader + ": TLS\r\n"},
		{"127.0.0.1:443", transparentProtocolHeader + ": \r\n"},
	} {
		t.Run(item.target+strings.ReplaceAll(item.headers, "\r\n", "/"), func(t *testing.T) {
			n := setupNet(t)
			s, _, _ := transparentSession(t, n)
			conn, err := net.DialTimeout("tcp", s.Address, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(3 * time.Second))
			fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n%s\r\n", item.target, item.target, item.headers)
			response, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				t.Fatal(err)
			}
			response.Body.Close()
			if response.StatusCode != 400 || response.Header.Get(transparentProtocolHeader) != "" {
				t.Fatal(response.Status, response.Header)
			}
		})
	}
}

func transparentEvent(t *testing.T, n *Netplane, binding, kind string) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		wake := n.DB.Wake()
		events, err := n.DB.Events(ctx, 0, "w", 1000)
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range events {
			if event.SubjectID == binding && event.Kind == kind {
				raw, _ := json.Marshal(event.Data)
				var data map[string]any
				json.Unmarshal(raw, &data)
				return data
			}
		}
		select {
		case <-wake:
		case <-ctx.Done():
			t.Fatal("missing durable tunnel event", kind, ctx.Err())
		}
	}
}

func TestTransparentOpaqueByteStreamAndGapWithoutHTTPFlow(t *testing.T) {
	n := setupNet(t)
	s, binding, _ := transparentSession(t, n)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	done := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			done <- err
			return
		}
		defer conn.Close()
		_, err = io.Copy(conn, conn)
		done <- err
	}()
	conn := transparentConnect(t, s.Address, listener.Addr().String(), "opaque")
	liveGap := transparentEvent(t, n, binding.Info.BindingID, "network.capture_gap")
	if liveGap["reason"] != "transparent_opaque_undecoded" {
		t.Fatal("live opaque tunnel has no capture gap", liveGap)
	}
	payload := []byte{0, 255, 1, 10, 13, 128, 0, 42}
	if _, err := conn.Write(payload); err != nil {
		t.Fatal(err)
	}
	actual := make([]byte, len(payload))
	if _, err := io.ReadFull(conn, actual); err != nil || string(actual) != string(payload) {
		t.Fatal(actual, err)
	}
	conn.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	gap := transparentEvent(t, n, binding.Info.BindingID, "network.capture_gap")
	terminal := transparentEvent(t, n, binding.Info.BindingID, "network.tunnel_closed")
	if gap["reason"] != "transparent_opaque_undecoded" || terminal["httpDecoded"] != false || terminal["decodedRequests"] != float64(0) || terminal["lifecycle"] != "closed" {
		t.Fatal(gap, terminal)
	}
	events, err := n.DB.Events(t.Context(), 0, "w", 1000)
	if err != nil {
		t.Fatal(err)
	}
	gaps := 0
	for _, event := range events {
		if event.Kind == "network.capture_gap" && event.SubjectID == binding.Info.BindingID {
			gaps++
		}
	}
	if gaps != 1 || terminal["producersRetired"] != true {
		t.Fatal("opaque gap repeated or producer retirement unproved", gaps, terminal)
	}
	flows, err := n.BindingFlows(t.Context(), "w", binding.Info.BindingID)
	if err != nil || len(flows) != 0 {
		t.Fatal("opaque invented HTTP facts", flows, err)
	}
}

func TestTransparentFrozenHostsOverrideOnlyIPUsingActualName(t *testing.T) {
	for _, protocol := range []string{"http", "tls"} {
		t.Run(protocol, func(t *testing.T) {
			n := setupNet(t)
			s, _, ca := transparentSession(t, n)
			v4, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			_, port, _ := net.SplitHostPort(v4.Addr().String())
			v6, err := net.Listen("tcp6", net.JoinHostPort("::1", port))
			if err != nil {
				v4.Close()
				t.Fatal(err)
			}
			if protocol == "tls" {
				transparentTLSOrigin(t, ca, "override-sni.invalid", v4, false, "original", nil)
				transparentTLSOrigin(t, ca, "override-sni.invalid", v6, false, "override", nil)
			} else {
				for _, item := range []struct {
					listener net.Listener
					name     string
				}{{v4, "original"}, {v6, "override"}} {
					name := item.name
					server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, name+"|"+r.Host) }))
					server.Listener.Close()
					server.Listener = item.listener
					server.Start()
					defer server.Close()
				}
			}
			hostname := "override-authority.invalid"
			if protocol == "tls" {
				hostname = "override-sni.invalid"
			}
			config := contracts.NetworkEnvironment{HostsOverrides: map[string]string{hostname: "::1"}}
			if protocol == "tls" {
				config.HostsOverrides["override-authority.invalid"] = "127.0.0.1"
			}
			plan, err := compileNetworkEnvironment(config)
			if err != nil {
				t.Fatal(err)
			}
			binding, err := n.activate(t.Context(), "w", s.DeviceID, s.SessionID, "manual", s.SessionID, s.Generation, "", []Rule{}, &s, nil, nil, plan)
			if err != nil {
				t.Fatal(err)
			}
			// Mutation of author configuration cannot change the frozen route.
			config.HostsOverrides[hostname] = "127.0.0.1"
			n.mu.Lock()
			current := n.listeners[s.SessionID].current
			n.mu.Unlock()
			roots := x509.NewCertPool()
			roots.AddCert(ca.Cert)
			current.Transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}
			var conn net.Conn
			if protocol == "tls" {
				conn = transparentTLSClient(t, n, s, v4.Addr().String(), "override-sni.invalid", false)
			} else {
				conn = transparentConnect(t, s.Address, v4.Addr().String(), protocol)
			}
			status, body := transparentGET(t, conn, "override-authority.invalid:1", "/read")
			if status != 200 || body != "override|override-authority.invalid:1" {
				t.Fatal("frozen override changed port/authority or selected wrong name", status, body)
			}
			flow := transparentFlows(t, n, binding.BindingID, 1)[0]
			facts := flow.TransportFacts
			if facts == nil || facts.OriginalDestination != v4.Addr().String() || facts.DialDestination != v6.Addr().String() || facts.OverrideHost != hostname || facts.HttpAuthority != "override-authority.invalid:1" {
				t.Fatal(facts)
			}
			dial := transparentEvent(t, n, binding.BindingID, "network.tunnel_dial")
			if dial["dialDestination"] != v6.Addr().String() || dial["connected"] != true {
				t.Fatal("configured route was not actually dialed", dial)
			}
		})
	}
}

func TestTransparentSessionCloseCancelsOnlyOwnedOpaqueUpstream(t *testing.T) {
	n := setupNet(t)
	s, binding, _ := transparentSession(t, n)
	neighbor, err := n.Open(t.Context(), Session{WorkspaceID: "w", DeviceID: "neighbor", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{{ID: "neighbor", Action: "mock", Status: 200, Body: "neighbor"}}})
	if err != nil {
		t.Fatal(err)
	}
	prepareTestRoute(t, n, neighbor)
	neighbor = capturedSession(t, n, neighbor.SessionID)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	entered, retired := make(chan struct{}), make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			retired <- err
			return
		}
		defer conn.Close()
		one := make([]byte, 1)
		if _, err = io.ReadFull(conn, one); err != nil {
			retired <- err
			return
		}
		close(entered)
		_, err = conn.Read(one)
		retired <- err
	}()
	conn := transparentConnect(t, s.Address, listener.Addr().String(), "opaque")
	if _, err := conn.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("owned upstream did not receive bytes")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := n.CloseSession(ctx, "w", s.SessionID); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-retired:
		if err != io.EOF {
			t.Fatal("upstream not cleanly retired", err)
		}
	case <-ctx.Done():
		t.Fatal("upstream leaked", ctx.Err())
	}
	terminal := transparentEvent(t, n, binding.Info.BindingID, "network.tunnel_closed")
	if terminal["lifecycle"] != "closed" || terminal["producersRetired"] != true || terminal["error"] == "" {
		t.Fatal("cancelled capture falsely complete", terminal)
	}
	if binding.Active.Load() != 0 {
		t.Fatal("CONNECT producer not settled", binding.Active.Load())
	}
	other := transparentConnect(t, neighbor.Address, "127.0.0.1:1", "http")
	status, body := transparentGET(t, other, "neighbor.invalid", "/still-live")
	if status != 200 || body != "neighbor" {
		t.Fatal("closing owner affected neighbor", status, body)
	}
}

func TestTransparentCloseRetiresActiveTLSHTTP1AndHTTP2(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		t.Run(fmt.Sprintf("h2=%t", h2), func(t *testing.T) {
			n := setupNet(t)
			s, binding, ca := transparentSession(t, n)
			leaf, err := ca.Leaf("close.transparent.invalid")
			if err != nil {
				t.Fatal(err)
			}
			entered, retired := make(chan struct{}), make(chan struct{})
			origin := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.WriteString(w, "started")
				w.(http.Flusher).Flush()
				close(entered)
				<-r.Context().Done()
				close(retired)
			}))
			origin.EnableHTTP2 = h2
			origin.TLS = &tls.Config{Certificates: []tls.Certificate{*leaf}}
			origin.StartTLS()
			defer origin.Close()
			conn := transparentTLSClient(t, n, s, origin.Listener.Addr().String(), "close.transparent.invalid", h2)
			request, _ := http.NewRequestWithContext(t.Context(), "GET", "https://actual.invalid/blocked", nil)
			var response *http.Response
			if h2 {
				client, err := (&http2.Transport{}).NewClientConn(conn)
				if err != nil {
					t.Fatal(err)
				}
				defer client.Close()
				response, err = client.RoundTrip(request)
				if err != nil {
					t.Fatal(err)
				}
			} else {
				if err := request.Write(conn); err != nil {
					t.Fatal(err)
				}
				response, err = http.ReadResponse(bufio.NewReader(conn), request)
				if err != nil {
					t.Fatal(err)
				}
			}
			defer response.Body.Close()
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("TLS upstream not active")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if err := n.CloseSession(ctx, "w", s.SessionID); err != nil {
				t.Fatal(err)
			}
			select {
			case <-retired:
			case <-ctx.Done():
				t.Fatal("private upstream transport retained active request")
			}
			if _, err := io.ReadAll(response.Body); err == nil {
				t.Fatal("cancelled response presented as complete")
			}
			flow := transparentFlows(t, n, binding.Info.BindingID, 1)[0]
			if !flow.Incomplete || flow.Lifecycle != "interrupted" {
				t.Fatal("cancelled flow falsely closed", flow)
			}
			terminal := transparentEvent(t, n, binding.Info.BindingID, "network.tunnel_closed")
			if terminal["lifecycle"] != "closed" || terminal["producersRetired"] != true {
				t.Fatal(terminal)
			}
		})
	}
}

func TestTransparentTLSNoSNIOverrideUsesHTTPAuthorityAndKeepsIPValidation(t *testing.T) {
	n := setupNet(t)
	s, _, ca := transparentSession(t, n)
	v4, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(v4.Addr().String())
	v6, err := net.Listen("tcp6", net.JoinHostPort("::1", port))
	if err != nil {
		v4.Close()
		t.Fatal(err)
	}
	transparentTLSOrigin(t, ca, "127.0.0.1", v4, false, "original", nil)
	transparentTLSOrigin(t, ca, "127.0.0.1", v6, false, "override", nil)
	plan, err := compileNetworkEnvironment(contracts.NetworkEnvironment{HostsOverrides: map[string]string{"no-sni-authority.invalid": "::1"}})
	if err != nil {
		t.Fatal(err)
	}
	binding, err := n.activate(t.Context(), "w", s.DeviceID, s.SessionID, "manual", s.SessionID, s.Generation, "", []Rule{}, &s, nil, nil, plan)
	if err != nil {
		t.Fatal(err)
	}
	n.mu.Lock()
	current := n.listeners[s.SessionID].current
	n.mu.Unlock()
	roots := x509.NewCertPool()
	roots.AddCert(ca.Cert)
	current.Transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}
	conn := transparentTLSClient(t, n, s, v4.Addr().String(), "127.0.0.1", false)
	status, body := transparentGET(t, conn, "no-sni-authority.invalid:1", "/read")
	if status != 200 || body != "override|no-sni-authority.invalid:1" {
		t.Fatal(status, body)
	}
	facts := transparentFlows(t, n, binding.BindingID, 1)[0].TransportFacts
	if facts == nil || facts.ServerName != "" || facts.OverrideHost != "no-sni-authority.invalid" || facts.OriginalDestination != v4.Addr().String() || facts.DialDestination != v6.Addr().String() {
		t.Fatal(facts)
	}
}

func TestTransparentH2CExplicitlyUnavailableWithoutInventingHTTPFlow(t *testing.T) {
	for _, wire := range []string{"PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n", "GET / HTTP/1.1\r\nHost: h2c.invalid\r\nConnection: Upgrade\r\nUpgrade: h2c\r\n\r\n"} {
		t.Run(strings.SplitN(wire, " ", 2)[0], func(t *testing.T) {
			n := setupNet(t)
			s, binding, _ := transparentSession(t, n)
			conn := transparentConnect(t, s.Address, "127.0.0.1:1", "http")
			if _, err := io.WriteString(conn, wire); err != nil {
				t.Fatal(err)
			}
			response, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				t.Fatal(err)
			}
			io.Copy(io.Discard, response.Body)
			response.Body.Close()
			if response.StatusCode != http.StatusHTTPVersionNotSupported || response.Header.Get("X-Vilox-Error") != "TRANSPARENT_H2C_UNSUPPORTED" {
				t.Fatal(response.Status, response.Header)
			}
			gap := transparentEvent(t, n, binding.Info.BindingID, "network.capture_gap")
			if gap["reason"] != "transparent_h2c_unsupported" {
				t.Fatal(gap)
			}
			flows, err := n.BindingFlows(t.Context(), "w", binding.Info.BindingID)
			if err != nil || len(flows) != 0 {
				t.Fatal("undecoded preface invented HTTP flow", flows, err)
			}
		})
	}
}
