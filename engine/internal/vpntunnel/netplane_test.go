package vpntunnel_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/vpntunnel"
	"dev.vilox/engine/internal/vpntunnel/testfixture"
	"golang.org/x/net/http2"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
)

func TestRawPacketsThroughTCPHTTPAndVerifiedTLSProduceNetplaneEvidence(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.Put(t.Context(), "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{}, Evidence: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	n := netplane.New(db, ev)
	t.Cleanup(func() {
		if err := n.Close(); err != nil {
			t.Error(err)
		}
	})
	session, err := n.Open(t.Context(), netplane.Session{WorkspaceID: "w", DeviceID: "packet-fixture", Owner: contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: "packet-fixture"}, Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []netplane.Rule{{ID: "capture", Path: "/capture", Action: "mock", Status: 200, Body: "captured through raw TCP"}}})
	if err != nil {
		t.Fatal(err)
	}
	ca, err := netplane.ReadHostCA(db)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca.PEM) {
		t.Fatal("CA parse")
	}
	client, packets := testfixture.ClientPackets(t)
	var dialed atomic.Int64
	tunnel, err := vpntunnel.New(t.Context(), packets, vpntunnel.Config{OpenTCP: vpntunnel.ProxyConnector(session.Address, func(ctx context.Context, network, address string) (net.Conn, error) {
		if network != "tcp" || address != session.Address {
			return nil, errors.New("outside owned loopback proxy")
		}
		dialed.Add(1)
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}), DialContext: (&net.Dialer{}).DialContext, OnEvent: func(event vpntunnel.Event) error {
		raw, _ := json.Marshal(event)
		t.Logf("native transport fact: %s", raw)
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		tunnel.Stop()
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 5*time.Second)
		defer cancel()
		if err := tunnel.Wait(cleanup); err != nil {
			t.Error(err)
		}
	})
	requestBody := []byte{0, 255, 1, 2}
	for _, port := range []uint16{31480, 31443, 31445} {
		t.Logf("raw TCP phase: port=%d dial", port)
		conn, err := gonet.DialContextTCP(t.Context(), client, tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4([4]byte{198, 18, 0, 2}), Port: port}, ipv4.ProtocolNumber)
		if err != nil {
			t.Fatal(err)
		}
		var peer net.Conn = conn
		if port != 31480 {
			tlsConfig := &tls.Config{RootCAs: roots, ServerName: "payload.fixture.invalid", MinVersion: tls.VersionTLS12}
			if port == 31445 {
				tlsConfig.NextProtos = []string{"h2"}
			}
			secure := tls.Client(conn, tlsConfig)
			if err := secure.HandshakeContext(t.Context()); err != nil {
				t.Fatalf("port=%d TLS handshake: %v", port, err)
			}
			peer = secure
		}
		request, err := http.NewRequest("POST", "http://payload.fixture.invalid/capture", bytes.NewReader(requestBody))
		if err != nil {
			t.Fatalf("port=%d construct HTTP request: %v", port, err)
		}
		request.Close = true
		request.Header.Set("Content-Type", "application/octet-stream")
		var response *http.Response
		if port == 31445 {
			secure := peer.(*tls.Conn)
			if secure.ConnectionState().NegotiatedProtocol != "h2" {
				t.Fatal("HTTP/2 was not negotiated")
			}
			cc, connectErr := (&http2.Transport{}).NewClientConn(peer)
			if connectErr != nil {
				t.Fatal(connectErr)
			}
			request.URL.Scheme = "https"
			response, err = cc.RoundTrip(request)
		} else {
			if err := request.Write(peer); err != nil {
				t.Fatal(err)
			}
			response, err = http.ReadResponse(bufio.NewReader(peer), request)
		}
		if err != nil {
			t.Fatalf("port=%d HTTP response headers: %v", port, err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		peer.Close()
		if err != nil || response.StatusCode != 200 || string(body) != "captured through raw TCP" {
			t.Fatalf("port=%d HTTP response body: response=%+v body=%q err=%v", port, response, body, err)
		}
	}
	for {
		wake := db.Wake()
		rows, err := db.List(t.Context(), "flow", "w")
		if err != nil {
			t.Fatal(err)
		}
		closed := 0
		for _, raw := range rows {
			var flow contracts.Flow
			if err := json.Unmarshal(raw, &flow); err != nil {
				t.Fatal(err)
			}
			if flow.Lifecycle != "closed" {
				continue
			}
			if flow.Incomplete || !flow.RequestComplete || flow.RequestHash != digest.Hash(requestBody) || flow.DeliveredResponseBodyRef == "" || flow.ExchangeRef == "" {
				t.Fatal("raw packet request lost real evidence", flow)
			}
			if flow.TransportFacts == nil || flow.TransportFacts.OriginalDestination == "" {
				t.Fatal("no original transport receipt", flow)
			}
			if flow.TransportFacts.OriginalDestination != "198.18.0.2:31480" && flow.TransportFacts.OriginalDestination != "198.18.0.2:31443" && flow.TransportFacts.OriginalDestination != "198.18.0.2:31445" {
				t.Fatal("payload Host replaced original target", flow.TransportFacts)
			}
			if flow.TransportFacts.OriginalDestination != "198.18.0.2:31480" && flow.TransportFacts.ServerName != "payload.fixture.invalid" {
				t.Fatal("actual TLS SNI missing", flow.TransportFacts)
			}
			closed++
		}
		if closed == 3 {
			break
		}
		select {
		case <-wake:
		case <-t.Context().Done():
			t.Fatal(t.Context().Err())
		}
	}
	if packets.SYN.Load() < 3 || packets.SYNACK.Load() < 3 || packets.Frames.Load() < 12 || dialed.Load() != 3 {
		t.Fatal("did not traverse real TCP handshake and owned proxy", packets.SYN.Load(), packets.SYNACK.Load(), packets.Frames.Load(), dialed.Load())
	}
	tunnel.Stop()
	if err := tunnel.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
}
