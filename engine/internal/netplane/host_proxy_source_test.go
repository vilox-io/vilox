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

func TestCloseDeviceLessHostProxySessionRetiresSourceRows(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	workspace := "workspace_host_proxy_source"
	if err := db.Put(ctx, "workspace", workspace, workspace, contracts.Workspace{WorkspaceID: workspace}); err != nil {
		t.Fatal(err)
	}
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	n := New(db, ev)
	if _, err := EnsureHostCA(db); err != nil {
		t.Fatal(err)
	}
	ca, err := ReadHostCA(db)
	if err != nil {
		t.Fatal(err)
	}
	certificate, err := ca.Leaf("127.0.0.1")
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
	upstream.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{*certificate}}
	upstream.StartTLS()
	t.Cleanup(upstream.Close)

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
	if session.DeviceID != "" {
		t.Fatalf("host proxy session device = %q, want empty", session.DeviceID)
	}
	closed := false
	t.Cleanup(func() {
		if closed {
			return
		}
		closeCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = n.CloseSession(closeCtx, workspace, session.SessionID)
	})

	proxyURL, err := url.Parse("http://" + session.Address)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca.Cert)
	client := &http.Client{
		Transport: &http.Transport{
			Proxy:           http.ProxyURL(proxyURL),
			TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots},
		},
		Timeout: 10 * time.Second,
	}
	response, err := client.Get(upstream.URL + "/source")
	if err != nil {
		t.Fatal(err)
	}
	_, readErr := io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if readErr != nil {
		t.Fatal(readErr)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("upstream status = %d, want 200", response.StatusCode)
	}

	bindingID := ""
	deadline := time.Now().Add(5 * time.Second)
	for bindingID == "" {
		page, pageErr := n.FlowPage(ctx, workspace, session.SessionID, "", "", 10)
		if pageErr != nil {
			t.Fatal(pageErr)
		}
		if len(page.Flows) == 1 {
			bindingID = page.Flows[0].BindingID
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("stored flows = %d, want 1", len(page.Flows))
		}
		time.Sleep(20 * time.Millisecond)
	}

	rows, err := n.DB.NetworkBindingSources(ctx, workspace, bindingID)
	if err != nil {
		t.Fatalf("read host-proxy source rows: %v", err)
	}
	if len(rows) == 0 {
		t.Fatal("source rows = 0, want an active ingress row")
	}
	for _, row := range rows {
		if row.DeviceID != "" || row.State != "active" {
			t.Fatalf("source row = %#v", row)
		}
	}

	if err := n.CloseSession(ctx, workspace, session.SessionID); err != nil {
		t.Fatalf("close host-proxy session: %v", err)
	}
	closed = true

	rows, err = n.DB.NetworkBindingSources(ctx, workspace, bindingID)
	if err != nil {
		t.Fatalf("read retired source rows: %v", err)
	}
	if len(rows) == 0 {
		t.Fatal("source rows = 0 after close, want retired rows")
	}
	for _, row := range rows {
		if row.State != "retired" || row.RetiredAt == "" {
			t.Fatalf("source row after close = %#v", row)
		}
	}
}
