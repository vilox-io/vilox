package netplane

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
)

func tunnelClient(t *testing.T, n *Netplane, s Session, h2 bool) *http.Client {
	t.Helper()
	n.mu.Lock()
	ca := n.listeners[s.SessionID].CA
	n.mu.Unlock()
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(ca.PEM)
	proxy, _ := url.Parse("http://" + s.Address)
	transport := &http.Transport{Proxy: http.ProxyURL(proxy), ForceAttemptHTTP2: h2, TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport, Timeout: 5 * time.Second}
}

func TestIdleTLSKeepaliveSwitchDoesNotConsumeDefaultDrain(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		t.Run(fmt.Sprintf("h2=%t", h2), func(t *testing.T) {
			n := setupNet(t)
			n.drain = 5 * time.Second
			s := openMock(t, n, "old")
			client := tunnelClient(t, n, s, h2)
			response, err := client.Get("https://mock.invalid/home")
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(response.Body)
			response.Body.Close()
			if err != nil || string(body) != "old" || h2 != (response.ProtoMajor == 2) {
				t.Fatal(string(body), response.Proto, err)
			}
			n.mu.Lock()
			old := n.listeners[s.SessionID].current
			n.mu.Unlock()
			started := time.Now()
			next, err := n.edit(context.Background(), "w", s.SessionID, s.Generation, []Rule{{ID: "next", Action: "mock", Status: 200, Body: "next"}}, "", workspaceRevision(t, n))
			elapsed := time.Since(started)
			if err != nil || elapsed >= 2*time.Second {
				t.Fatal("idle TLS consumed drain deadline", elapsed, err)
			}
			var receipt contracts.Binding
			if _, err = n.DB.Get(context.Background(), "binding", next.BindingID, &receipt); err != nil || receipt.Terminated != 0 || !receipt.Ready {
				t.Fatal(receipt, err)
			}
			if old.Active.Load() != 0 || old.Info.State != "sealed" || old.plan.compiled != nil {
				t.Fatal("CONNECT producer or compiled plan not retired", old.Info)
			}
			t.Logf("idle %s switch=%s, terminated=%d", response.Proto, elapsed, receipt.Terminated)
		})
	}
}

func TestActiveTLSStreamDrainKeepsRealCompletionAndTimeout(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		for _, finish := range []bool{true, false} {
			t.Run(fmt.Sprintf("h2=%t/finish=%t", h2, finish), func(t *testing.T) {
				n := setupNet(t)
				n.drain = time.Second
				if !finish {
					n.drain = 100 * time.Millisecond
				}
				entered, release := make(chan struct{}), make(chan struct{})
				origin := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					io.WriteString(w, "begin")
					w.(http.Flusher).Flush()
					close(entered)
					select {
					case <-release:
						io.WriteString(w, "end")
					case <-r.Context().Done():
					}
				}))
				origin.EnableHTTP2 = h2
				origin.StartTLS()
				defer origin.Close()
				s, err := n.Open(context.Background(), Session{WorkspaceID: "w", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
				if err != nil {
					t.Fatal(err)
				}
				roots := x509.NewCertPool()
				roots.AddCert(origin.Certificate())
				n.mu.Lock()
				old := n.listeners[s.SessionID].current
				old.Transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
				n.mu.Unlock()
				client := tunnelClient(t, n, s, h2)
				type delivered struct {
					body string
					err  error
				}
				responseDone := make(chan delivered, 1)
				go func() {
					response, err := client.Get(origin.URL)
					if err != nil {
						responseDone <- delivered{err: err}
						return
					}
					body, err := io.ReadAll(response.Body)
					response.Body.Close()
					responseDone <- delivered{string(body), err}
				}()
				select {
				case <-entered:
				case <-time.After(3 * time.Second):
					t.Fatal("stream not active")
				}
				type switched struct {
					session Session
					err     error
				}
				switchDone := make(chan switched, 1)
				go func() {
					next, err := n.edit(context.Background(), "w", s.SessionID, s.Generation, []Rule{{ID: "next", Action: "mock", Status: 200, Body: "new"}}, "", workspaceRevision(t, n))
					switchDone <- switched{next, err}
				}()
				select {
				case result := <-switchDone:
					t.Fatal("active stream retired before its terminal", result)
				case <-time.After(30 * time.Millisecond):
				}
				if finish {
					close(release)
				}
				var next switched
				select {
				case next = <-switchDone:
				case <-time.After(3 * time.Second):
					t.Fatal("drain did not finish")
				}
				if next.err != nil {
					t.Fatal(next.err)
				}
				response := <-responseDone
				var receipt contracts.Binding
				if _, err = n.DB.Get(context.Background(), "binding", next.session.BindingID, &receipt); err != nil {
					t.Fatal(err)
				}
				if finish {
					if response.err != nil || response.body != "beginend" || receipt.Terminated != 0 {
						t.Fatal(response, receipt)
					}
				} else {
					if receipt.Terminated != 1 {
						t.Fatal("active timeout not recorded", receipt)
					}
				}
				if old.Active.Load() != 0 || old.Info.State != "sealed" {
					t.Fatal("sealed before CONNECT and stream producer completion", old.Info)
				}
				flows, err := n.BindingFlows(context.Background(), "w", s.BindingID)
				if err != nil || len(flows) != 1 || finish == flows[0].Incomplete {
					t.Fatal("flow terminal evidence differs from drain", flows, err)
				}
			})
		}
	}
}

func TestAttemptTLSKeepaliveBindingDrain(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		t.Run(fmt.Sprintf("h2=%t", h2), func(t *testing.T) {
			n := setupNet(t)
			n.drain = 5 * time.Second
			s := openMock(t, n, "manual")
			id, err := n.Borrow(context.Background(), "w", s.SessionID, "device", "run")
			if err != nil {
				t.Fatal(err)
			}
			rules := []Rule{{ID: "run", Action: "mock", Status: 200, Body: "run"}}
			binding, err := n.ActivateRun(context.Background(), "w", "device", "run", id, "attempt", endpointTestClient(), "", rules, contracts.NetworkEnvironment{})
			if err != nil {
				t.Fatal(err)
			}
			runSession := s
			runSession.Address = runAddress(t, n, binding)
			client := tunnelClient(t, n, runSession, h2)
			response, err := client.Get("https://mock.invalid/home")
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(response.Body)
			response.Body.Close()
			if err != nil || string(body) != "run" {
				t.Fatal(string(body), err)
			}
			started := time.Now()
			next, err := n.ActivateRun(context.Background(), "w", "device", "run", id, "attempt", endpointTestClient(), "", rules, contracts.NetworkEnvironment{})
			elapsed := time.Since(started)
			if err != nil || !next.Ready || next.Terminated != 0 || elapsed >= 2*time.Second {
				t.Fatal("attempt TLS drain", elapsed, next, err)
			}
			var prior contracts.Binding
			if _, err = n.DB.Get(context.Background(), "binding", binding.BindingID, &prior); err != nil || prior.State != "sealed" {
				t.Fatal(prior, err)
			}
			t.Logf("attempt idle %s switch=%s, terminated=%d", response.Proto, elapsed, next.Terminated)
		})
	}
}
