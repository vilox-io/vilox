package netplane

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"dev.vilox/engine/internal/contracts"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestClosedWebsocketConnectionsReleaseAdmissionPastListenerLimit(t *testing.T) {
	n := setupNet(t)
	const count = 129
	wire := append(testWSFrame(0x82, []byte("original Token=abc Cookie=xyz"), false), testWSFrame(0x88, nil, false)...)
	acknowledged := make(chan error, count)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			acknowledged <- err
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		sum := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
		if _, err = fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Accept: %s\r\n\r\n", base64.StdEncoding.EncodeToString(sum[:])); err == nil {
			_, err = rw.Write(wire)
		}
		if err == nil {
			err = rw.Flush()
		}
		if err == nil {
			ack := make([]byte, 6)
			_, err = io.ReadFull(rw.Reader, ack)
			if err == nil && !bytes.Equal(ack, testWSFrame(0x88, nil, true)) {
				err = fmt.Errorf("actual peer close changed: %x", ack)
			}
		}
		acknowledged <- err
	}))
	defer origin.Close()
	session, err := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < count; i++ {
		if err := completeWebsocketExchange(session.Address, origin.URL, wire); err != nil {
			t.Fatalf("connection %d of %d: %v", i+1, count, err)
		}
		select {
		case err := <-acknowledged:
			if err != nil {
				t.Fatal("origin did not receive actual close acknowledgement", i+1, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("origin close receipt missing", i+1)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		n.mu.Lock()
		l := n.listeners[session.SessionID]
		connections, bindingErr := len(l.conns), l.current.ctx.Err()
		n.mu.Unlock()
		if bindingErr != nil {
			t.Fatal("completed WebSocket exchanges cancelled their shared binding", bindingErr)
		}
		var closed int
		if err := n.DB.DB.QueryRow(`SELECT count(*) FROM docs WHERE kind='flow' AND workspace='w' AND json_extract(body,'$.lifecycle')='closed' AND coalesce(json_extract(body,'$.incomplete'),0)=0 AND json_extract(body,'$.websocketFrameCount')=3`).Scan(&closed); err != nil {
			t.Fatal(err)
		}
		if connections == 0 && closed == count {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("actual closed exchanges retained admission or lacked complete evidence", connections, closed)
		}
		time.Sleep(time.Millisecond)
	}
	rows, err := n.DB.List(context.Background(), "flow", "w")
	if err != nil || len(rows) != count {
		t.Fatal("WebSocket flow count changed", len(rows), err)
	}
	for _, row := range rows {
		var flow contracts.Flow
		if err := contracts.DecodeJSON(row, &flow); err != nil || flow.Lifecycle != "closed" || flow.Incomplete || flow.Error != "" || flow.WebsocketFrameCount != 3 {
			t.Fatal("transport close was mistaken for an incomplete exchange", flow, err)
		}
	}
}

func completeWebsocketExchange(address, origin string, expected []byte) error {
	conn, err := net.DialTimeout("tcp", address, 5*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := fmt.Fprintf(conn, "GET %s/socket HTTP/1.1\r\nHost: origin\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n", origin); err != nil {
		return err
	}
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodGet})
	if err != nil {
		return err
	}
	if response.StatusCode != http.StatusSwitchingProtocols {
		return fmt.Errorf("upgrade status %d", response.StatusCode)
	}
	actual := make([]byte, len(expected))
	if _, err := io.ReadFull(reader, actual); err != nil {
		return err
	}
	if !bytes.Equal(actual, expected) {
		return fmt.Errorf("original WebSocket frames changed: %x", actual)
	}
	if _, err := conn.Write(testWSFrame(0x88, nil, true)); err != nil {
		return err
	}
	remaining, err := io.ReadAll(reader)
	if err != nil || len(remaining) != 0 {
		return fmt.Errorf("transport did not close after actual two-sided close: %x: %v", remaining, err)
	}
	return nil
}
