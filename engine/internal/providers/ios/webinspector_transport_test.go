package ios

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/providers"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"howett.net/plist"
)

type inspectorRecordSink struct {
	bytes.Buffer
	writes  int
	failure error
	zero    bool
	limit   int
}

func (s *inspectorRecordSink) Close() error { return nil }
func (s *inspectorRecordSink) Write(message []byte) (int, error) {
	if s.limit > 0 && len(message) > s.limit {
		message = message[:s.limit]
	}
	s.writes++
	if s.zero {
		return 0, nil
	}
	if s.failure != nil {
		s.Buffer.Write(message[:1])
		return 1, s.failure
	}
	return s.Buffer.Write(message)
}

func TestPairedInspectorFlushDoesNotRepeatOrRewriteTheCommand(t *testing.T) {
	body, err := plist.Marshal(map[string]any{"__selector": "_rpc_forwardSocketData:", "__argument": map[string]any{"WIRSocketDataKey": bytes.Repeat([]byte("production DOM script payload"), 1000)}}, plist.XMLFormat)
	if err != nil {
		t.Fatal(err)
	}
	frame := make([]byte, 4+len(body))
	binary.BigEndian.PutUint32(frame, uint32(len(body)))
	copy(frame[4:], body)
	sink := &inspectorRecordSink{}
	connection := &pairedInspectorConnection{ReadWriteCloser: sink}
	n, err := connection.Write(frame)
	if err != nil || n != len(frame) || sink.writes != 1 || !bytes.Equal(sink.Bytes(), frame) {
		t.Fatal("ordinary stream write changed the RPC frame", n, err, sink.writes)
	}
	if err := connection.FlushMessage(); err != nil {
		t.Fatal(err)
	}
	stream := sink.Bytes()
	if !bytes.Equal(stream[:len(frame)], frame) || sink.writes != 2 {
		t.Fatal("flush resent or modified the command")
	}
	trailer := stream[len(frame):]
	var empty string
	if len(trailer) < 4 || int(binary.BigEndian.Uint32(trailer)) != len(trailer)-4 {
		t.Fatal("flush is not exactly one complete service frame")
	}
	if _, err := plist.Unmarshal(trailer[4:], &empty); err != nil || empty != " " {
		t.Fatal("flush added an inspector command instead of an empty service message", err)
	}
}

func TestPairedInspectorFlushPreservesPartialWritesAndErrors(t *testing.T) {
	whole := &inspectorRecordSink{}
	if err := (&pairedInspectorConnection{ReadWriteCloser: whole}).FlushMessage(); err != nil {
		t.Fatal(err)
	}
	partial := &inspectorRecordSink{limit: 7}
	if err := (&pairedInspectorConnection{ReadWriteCloser: partial}).FlushMessage(); err != nil || partial.writes < 2 || !bytes.Equal(partial.Bytes(), whole.Bytes()) {
		t.Fatal("partial writes repeated or dropped flush bytes", err)
	}
	failure := errors.New("controlled transport failure")
	sink := &inspectorRecordSink{failure: failure}
	connection := &pairedInspectorConnection{ReadWriteCloser: sink}
	if err := connection.FlushMessage(); !errors.Is(err, failure) || sink.writes != 1 || sink.Len() != 1 {
		t.Fatal("failed flush was retried", err, sink.writes)
	}
	sink = &inspectorRecordSink{zero: true}
	connection = &pairedInspectorConnection{ReadWriteCloser: sink}
	if err := connection.FlushMessage(); !errors.Is(err, io.ErrShortWrite) || sink.writes != 1 {
		t.Fatal("zero-byte flush became success or was retried", err, sink.writes)
	}
}

func inspectorMuxFixture(t *testing.T) net.Listener {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	t.Setenv("USBMUXD_SOCKET_ADDRESS", "tcp://"+listener.Addr().String())
	return listener
}

func TestInspectorHandshakeCancellationClosesBlockedSocket(t *testing.T) {
	listener := inspectorMuxFixture(t)
	accepted := make(chan net.Conn, 1)
	go func() {
		connection, err := listener.Accept()
		if err == nil {
			accepted <- connection
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mux, raw, stop, err := providers.OpenIOSMux(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	defer stop()
	server := <-accepted
	defer server.Close()
	result := make(chan error, 1)
	go func() { _, err := mux.ReadMessage(); result <- err }()
	cancel()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("cancelled handshake manufactured a response")
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled handshake kept its read/socket")
	}
}

func TestInspectorMissingHardwareNeverReadsAnotherPairRecord(t *testing.T) {
	listener := inspectorMuxFixture(t)
	done := make(chan error, 1)
	go func() {
		connection, err := listener.Accept()
		if err != nil {
			done <- err
			return
		}
		defer connection.Close()
		connection.SetDeadline(time.Now().Add(2 * time.Second))
		header := make([]byte, 16)
		if _, err = io.ReadFull(connection, header); err != nil {
			done <- err
			return
		}
		body := make([]byte, binary.LittleEndian.Uint32(header)-16)
		if _, err = io.ReadFull(connection, body); err != nil {
			done <- err
			return
		}
		var request map[string]any
		if _, err = plist.Unmarshal(body, &request); err != nil || request["MessageType"] != "ListDevices" {
			done <- io.ErrUnexpectedEOF
			return
		}
		body, _ = plist.Marshal(map[string]any{"DeviceList": []any{map[string]any{
			"DeviceID": 9, "Properties": map[string]any{"SerialNumber": "another-phone"},
		}}}, plist.XMLFormat)
		binary.LittleEndian.PutUint32(header, uint32(16+len(body)))
		if _, err = connection.Write(append(header, body...)); err != nil {
			done <- err
			return
		}
		_, err = connection.Read(make([]byte, 1))
		done <- err
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	connection, err := openPairedInspector(ctx, "selected-phone", "")
	if connection != nil || err == nil || err.Error() != "IOS_WEBINSPECTOR_NATIVE_HELPER_NOT_CONFIGURED" {
		t.Fatal(connection, err)
	}
	if err := <-done; err != io.EOF {
		t.Fatal("missing hardware should close before requesting any pair record", err)
	}
}
