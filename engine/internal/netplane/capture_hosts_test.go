package netplane

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/store"
)

func TestCaptureHostsPassThroughUnlistedHostWithoutFlow(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	workspace := "workspace_capture_hosts_test"
	if err := db.Put(ctx, "workspace", workspace, workspace, contracts.Workspace{WorkspaceID: workspace}); err != nil {
		t.Fatal(err)
	}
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
	if err := n.SetCaptureHosts(ctx, workspace, []string{"*.bilibili.co"}); err != nil {
		t.Fatal(err)
	}
	upstream, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = upstream.Close() })
	go func() {
		conn, err := upstream.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buffer := make([]byte, 1024)
		for {
			count, err := conn.Read(buffer)
			if count > 0 {
				_, _ = conn.Write(buffer[:count])
			}
			if err != nil {
				return
			}
		}
	}()
	conn, err := net.Dial("tcp", session.Address)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	target := upstream.Addr().String()
	if _, err := io.WriteString(conn, "CONNECT "+target+" HTTP/1.1\r\nHost: "+target+"\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	response, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT status = %d", response.StatusCode)
	}
	payload := []byte{0x16, 0x03, 0x01, 0x00, 0x01, 0xaa}
	if _, err := conn.Write(payload); err != nil {
		t.Fatal(err)
	}
	echo := make([]byte, len(payload))
	if _, err := io.ReadFull(conn, echo); err != nil {
		t.Fatal(err)
	}
	if string(echo) != string(payload) {
		t.Fatalf("echo = %x", echo)
	}
	page, err := n.FlowPage(ctx, workspace, session.SessionID, "", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Flows) != 0 {
		t.Fatalf("passthrough recorded %d flows", len(page.Flows))
	}
}

func TestCaptureHostWildcardMatchesRootAndSubdomains(t *testing.T) {
	l := &listener{decryptHosts: []string{"*.bilibili.co", "exact.biliapi.net"}}
	for _, host := range []string{"bilibili.co", "api.bilibili.co", "API.BILIBILI.CO.", "exact.biliapi.net"} {
		if !l.decrypts(host) {
			t.Fatalf("%s must be captured", host)
		}
	}
	for _, host := range []string{"other.test", "notexact.biliapi.net", "example.test"} {
		if l.decrypts(host) {
			t.Fatalf("%s must pass through", host)
		}
	}
}
