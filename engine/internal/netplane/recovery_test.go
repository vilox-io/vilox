package netplane

import (
	"bufio"
	"context"
	"io"
	"net"
	"testing"
)

func TestHostRestartPausesSavedSessionUntilExplicitResume(t *testing.T) {
	n := setupNet(t)
	s := openMock(t, n, "restored")
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	if err := n.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	rows, err := n.Sessions(context.Background(), "w")
	if err != nil || len(rows) != 1 || rows[0].State != "paused" || n.Configured("w", s.SessionID, "device") {
		t.Fatal(rows, err)
	}
	resumed, err := n.Resume(context.Background(), "w", capturedSession(t, n, s.SessionID))
	if err != nil || resumed.State != "active" || resumed.BindingID == s.BindingID {
		t.Fatal(resumed, err)
	}
	conn, err := net.Dial("tcp", resumed.Address)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	io.WriteString(conn, "GET http://upstream.invalid/home HTTP/1.1\r\nHost: upstream.invalid\r\n\r\n")
	if body := readResponse(t, bufio.NewReader(conn)); body != "restored" {
		t.Fatal(body)
	}
}

func TestClosingAnOldSessionCannotCloseItsReplacement(t *testing.T) {
	n := setupNet(t)
	old := openMock(t, n, "old")
	if err := n.CloseSession(context.Background(), "w", old.SessionID); err != nil {
		t.Fatal(err)
	}
	fresh := openMock(t, n, "new")
	if err := n.CloseSession(context.Background(), "w", old.SessionID); err != nil {
		t.Fatal(err)
	}
	conn, err := net.Dial("tcp", fresh.Address)
	if err != nil {
		t.Fatal("old session closed new listener", err)
	}
	defer conn.Close()
	io.WriteString(conn, "GET http://upstream.invalid/home HTTP/1.1\r\nHost: upstream.invalid\r\n\r\n")
	if body := readResponse(t, bufio.NewReader(conn)); body != "new" {
		t.Fatal(body)
	}
}
