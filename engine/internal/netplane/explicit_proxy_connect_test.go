package netplane

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/store"
)

func TestExplicitProxyCONNECTTerminatesTLSAndStoresFlow(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	workspace := "workspace_explicit_proxy_test"
	if err := db.Put(ctx, "workspace", workspace, workspace, contracts.Workspace{WorkspaceID: workspace}); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureHostCA(db); err != nil {
		t.Fatal(err)
	}
	ca, err := ReadHostCA(db)
	if err != nil {
		t.Fatal(err)
	}
	upstreamCertificate, err := ca.Leaf("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	upstream := &httptest.Server{
		Listener: listener,
		Config: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "ok")
		})},
	}
	upstream.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{*upstreamCertificate}}
	upstream.StartTLS()
	t.Cleanup(upstream.Close)

	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	n := New(db, ev)
	session, err := n.Open(ctx, Session{
		WorkspaceID:   workspace,
		Owner:         contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: "operator_test"},
		Address:       "127.0.0.1:0",
		SourceAddress: "127.0.0.1",
		Rules:         []Rule{},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = n.CloseSession(closeCtx, workspace, session.SessionID)
	})

	roots := x509.NewCertPool()
	roots.AddCert(ca.Cert)
	proxyURL, err := url.Parse("http://" + session.Address)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{
		Transport: &http.Transport{
			Proxy:           http.ProxyURL(proxyURL),
			TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots},
		},
		Timeout: 10 * time.Second,
	}
	response, err := client.Get(upstream.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || string(body) != "ok" {
		t.Fatalf("upstream response = %d %q", response.StatusCode, body)
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		page, err := n.FlowPage(ctx, workspace, session.SessionID, "", "", 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Flows) == 1 {
			if page.Flows[0].MethodPreview != http.MethodGet || page.Flows[0].URLPreview != upstream.URL+"/healthz" || page.Flows[0].Status != http.StatusOK {
				t.Fatalf("stored flow = %#v", page.Flows[0])
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("stored flows = %d, want 1", len(page.Flows))
		}
		time.Sleep(20 * time.Millisecond)
	}
}
