package netplane

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"golang.org/x/net/http2"
)

type transparentCloseReceiptError struct {
	net.Conn
	calls atomic.Int64
}

func (c *transparentCloseReceiptError) Close() error {
	c.calls.Add(1)
	_ = c.Conn.Close()
	return errors.New("INJECTED_CLOSE_RECEIPT_UNKNOWN")
}

func transparentSocketPair(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := net.DialTimeout("tcp4", listener.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	server, err := listener.Accept()
	if err != nil {
		client.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close(); server.Close() })
	return client, server
}

func TestTransparentUnknownCloseNeverSealsBindingOrReplaysClose(t *testing.T) {
	for _, fault := range []string{"source", "upstream"} {
		t.Run(fault, func(t *testing.T) {
			n := setupNet(t)
			s, binding, _ := transparentSession(t, n)
			n.mu.Lock()
			l := n.listeners[s.SessionID]
			n.mu.Unlock()
			source, peer := transparentSocketPair(t)
			raw := &boundConn{Conn: source, owner: n, listener: l, binding: binding}
			n.mu.Lock()
			l.conns[raw] = true
			n.mu.Unlock()
			tunnel := newTransparentIngress(n, l, raw, "http", netip.MustParseAddrPort("127.0.0.1:12345"))
			var bad *transparentCloseReceiptError
			if fault == "source" {
				bad = &transparentCloseReceiptError{Conn: source}
				raw.Conn = bad
			} else {
				upstream, _ := transparentSocketPair(t)
				bad = &transparentCloseReceiptError{Conn: upstream}
				tracked := &transparentUpstreamConn{Conn: bad, owner: tunnel}
				tunnel.upstream[tracked] = true
			}
			tunnel.requests.Add(1)
			if !binding.enter() {
				t.Fatal("binding admission failed")
			}
			if err := tunnel.event("network.tunnel_opened", "open", ""); err != nil {
				t.Fatal(err)
			}
			// The real production retirement path sees a failed close receipt;
			// actual sockets exist, and their close operation must run only once.
			tunnel.retire(raw, "", false)
			binding.Active.Add(-1)
			peer.SetReadDeadline(time.Now().Add(time.Second))
			if _, err := peer.Read(make([]byte, 1)); err == nil {
				t.Fatal("real source socket still live")
			}
			unknown := transparentEvent(t, n, binding.Info.BindingID, "network.tunnel_retirement_unknown")
			if unknown["producersRetired"] != false || unknown["lifecycle"] != "unknown" || unknown["captureSourceId"] != tunnel.id || unknown["captureSourceRetired"] == true {
				t.Fatal(unknown)
			}
			events, err := n.DB.Events(t.Context(), 0, "w", 1000)
			if err != nil {
				t.Fatal(err)
			}
			for _, event := range events {
				if event.Kind == "network.tunnel_closed" && event.SubjectID == binding.Info.BindingID {
					t.Fatal("unknown close wrote confirmed retirement", event)
				}
			}
			if binding.Active.Load() != 0 || binding.cleanupResult() == nil {
				t.Fatal("zero active incorrectly erased cleanup failure", binding.Active.Load(), binding.cleanupResult())
			}
			if _, err := n.edit(t.Context(), "w", s.SessionID, s.Generation, []Rule{{ID: "next", Action: "mock", Status: 200, Body: "must not dispatch"}}, "", workspaceRevision(t, n)); err == nil {
				var previous contracts.Binding
				_, _ = n.DB.Get(t.Context(), "binding", binding.Info.BindingID, &previous)
				t.Fatal("activation sealed producer with an unknown socket close", previous.State)
			}
			var saved contracts.Binding
			if _, err := n.DB.Get(t.Context(), "binding", binding.Info.BindingID, &saved); err != nil || saved.State != "unresolved" {
				t.Fatal(saved, err)
			}
			var closure contracts.ResourceClosure
			if _, err := n.DB.Get(t.Context(), "closure", bindingResource(saved).ResourceID, &closure); err != nil || closure.Status != "unresolved" || closure.ProofRef != "" {
				t.Fatal(closure, err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			if err := n.CloseSession(ctx, "w", s.SessionID); err == nil {
				t.Fatal("formal session close discarded unknown resource")
			}
			if bad.calls.Load() != 1 {
				t.Fatal("unknown close was repeated", bad.calls.Load())
			}
			neighbor, err := n.Open(t.Context(), Session{WorkspaceID: "w", DeviceID: "neighbor", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{{ID: "neighbor", Action: "mock", Status: http.StatusOK, Body: "neighbor"}}})
			if err != nil {
				t.Fatal(err)
			}
			prepareTestRoute(t, n, neighbor)
			neighbor = capturedSession(t, n, neighbor.SessionID)
			other := transparentConnect(t, neighbor.Address, "127.0.0.1:1", "http")
			status, body := transparentGET(t, other, "neighbor.invalid", "/still-live")
			if status != 200 || body != "neighbor" {
				t.Fatal("failed cleanup contaminated another binding", status, body)
			}
		})
	}
}

func TestTransparentTLSReceiptFailureNeverAdmitsHTTP(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		t.Run(map[bool]string{false: "http1", true: "h2"}[h2], func(t *testing.T) {
			n := setupNet(t)
			s, binding, _ := transparentSession(t, n)
			if _, err := n.DB.DB.ExecContext(t.Context(), `CREATE TRIGGER reject_transparent_tls_receipt BEFORE INSERT ON events WHEN NEW.kind='network.tls_completed' BEGIN SELECT RAISE(ABORT,'injected TLS receipt failure'); END`); err != nil {
				t.Fatal(err)
			}
			conn := transparentTLSClient(t, n, s, "127.0.0.1:1", "receipt.transparent.invalid", h2)
			conn.SetDeadline(time.Now().Add(time.Second))
			request, _ := http.NewRequestWithContext(t.Context(), "GET", "https://receipt.transparent.invalid/never", nil)
			if h2 {
				client, err := (&http2.Transport{}).NewClientConn(conn)
				if err == nil {
					defer client.Close()
					response, err := client.RoundTrip(request)
					if response != nil {
						response.Body.Close()
					}
					if err == nil {
						t.Fatal("h2 admitted without durable TLS receipt")
					}
				}
			} else {
				_ = request.Write(conn)
				response, err := http.ReadResponse(bufio.NewReader(conn), request)
				if response != nil {
					response.Body.Close()
				}
				if err == nil {
					t.Fatal("HTTP admitted without durable TLS receipt")
				}
			}
			if binding.ctx.Err() == nil {
				t.Fatal("failed receipt did not seal binding")
			}
			flows, err := n.BindingFlows(context.Background(), "w", binding.Info.BindingID)
			if err != nil || len(flows) != 0 {
				t.Fatal(flows, err)
			}
		})
	}
}
