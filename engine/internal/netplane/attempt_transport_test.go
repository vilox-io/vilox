package netplane

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"dev.vilox/engine/internal/contracts"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func TestAttemptEndpointClosesH2AndWebsocketProducers(t *testing.T) {
	for _, protocol := range []string{"h2", "websocket"} {
		t.Run(protocol, func(t *testing.T) {
			n := setupNet(t)
			s := openMock(t, n, "manual")
			ctx := context.Background()
			if _, err := n.Borrow(ctx, "w", s.SessionID, s.DeviceID, "run"); err != nil {
				t.Fatal(err)
			}
			b, err := n.ActivateRun(ctx, "w", s.DeviceID, "run", s.SessionID, "stream", endpointTestClient(), "", nil, contracts.NetworkEnvironment{})
			if err != nil {
				t.Fatal(err)
			}
			endpoint, err := n.ProxyEndpoint(ctx, "w", s.SessionID, s.DeviceID, "run", b.BindingID)
			if err != nil {
				t.Fatal(err)
			}
			upstreamClosed := make(chan struct{})
			var downstream io.ReadCloser
			if protocol == "h2" {
				upstreamProtocol := make(chan int, 1)
				origin := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					upstreamProtocol <- r.ProtoMajor
					io.WriteString(w, "x")
					w.(http.Flusher).Flush()
					<-r.Context().Done()
					close(upstreamClosed)
				}))
				origin.EnableHTTP2 = true
				origin.StartTLS()
				defer origin.Close()
				roots := x509.NewCertPool()
				roots.AddCert(origin.Certificate())
				n.mu.Lock()
				l := n.listeners[s.SessionID]
				l.current.Transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
				clientRoots := x509.NewCertPool()
				clientRoots.AppendCertsFromPEM(l.CA.PEM)
				n.mu.Unlock()
				proxy, _ := url.Parse("http://" + endpoint.ProxyAddress)
				transport := &http.Transport{Proxy: http.ProxyURL(proxy), ForceAttemptHTTP2: true, TLSClientConfig: &tls.Config{RootCAs: clientRoots, MinVersion: tls.VersionTLS12}}
				defer transport.CloseIdleConnections()
				response, err := (&http.Client{Transport: transport, Timeout: 5 * time.Second}).Get(origin.URL)
				if err != nil {
					t.Fatal(err)
				}
				downstream = response.Body
				defer downstream.Close()
				if response.ProtoMajor != 2 || <-upstreamProtocol != 2 {
					t.Fatal("test did not establish H2 on both sides")
				}
				if _, err := io.ReadFull(downstream, make([]byte, 1)); err != nil {
					t.Fatal(err)
				}
			} else {
				origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					conn, writer, err := w.(http.Hijacker).Hijack()
					if err != nil {
						return
					}
					defer conn.Close()
					writer.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
					writer.Write(testWSFrame(0x81, []byte("x"), false))
					writer.Flush()
					io.Copy(io.Discard, conn)
					close(upstreamClosed)
				}))
				defer origin.Close()
				conn, err := net.Dial("tcp", endpoint.ProxyAddress)
				if err != nil {
					t.Fatal(err)
				}
				conn.SetDeadline(time.Now().Add(5 * time.Second))
				defer conn.Close()
				fmt.Fprintf(conn, "GET %s/ws HTTP/1.1\r\nHost: upstream\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n", origin.URL)
				reader := bufio.NewReader(conn)
				response, err := http.ReadResponse(reader, &http.Request{Method: "GET"})
				if err != nil || response.StatusCode != 101 {
					t.Fatal(response, err)
				}
				if _, err := io.ReadFull(reader, make([]byte, 3)); err != nil {
					t.Fatal(err)
				}
				downstream = conn
			}
			if err := n.CloseAttempt(ctx, "w", s.SessionID, s.DeviceID, "run", "stream"); err != nil {
				t.Fatal(err)
			}
			select {
			case <-upstreamClosed:
			case <-time.After(time.Second):
				t.Fatal("upstream producer survived attempt closure")
			}
			if data, _ := io.ReadAll(downstream); len(data) != 0 {
				t.Fatal("retired producer still delivered data")
			}
			flows, err := n.BindingFlows(ctx, "w", b.BindingID)
			if err != nil || len(flows) != 1 || flows[0].Lifecycle == "open" {
				t.Fatal("producer was sealed before its flow", flows, err)
			}
			_, next := startEndpoint(t, n, s, "run", "next", "next")
			if endpoint.ProxyAddress == next.ProxyAddress {
				t.Fatal("stream endpoint reused")
			}
			n.mu.Lock()
			remaining := len(n.listeners[s.SessionID].pending)
			n.mu.Unlock()
			if remaining != 0 {
				t.Fatal("old producer retained", remaining)
			}
			if err := n.CloseAttempt(ctx, "w", s.SessionID, s.DeviceID, "run", "next"); err != nil {
				t.Fatal(err)
			}
			var closed contracts.Binding
			if _, err := n.DB.Get(ctx, "binding", b.BindingID, &closed); err != nil || closed.State != "sealed" {
				t.Fatal(closed, err)
			}
		})
	}
}
