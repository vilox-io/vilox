package netplane

import (
	"bufio"
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestWebsocketActualHandshakeMetadataAndFramesAreRetained(t *testing.T) {
	testWebsocketCloseReceipt(t, true)
}

func TestWebsocketMissingPeerCloseRemainsIncomplete(t *testing.T) {
	testWebsocketCloseReceipt(t, false)
}

func testWebsocketCloseReceipt(t *testing.T, acknowledge bool) {
	t.Helper()
	n := setupNet(t)
	wire := append(testWSFrame(0x81, []byte("message"), false), testWSFrame(0x88, nil, false)...)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, writer, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		writer.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSet-Cookie: one=1\r\nSet-Cookie: two=2\r\nX-Handshake: source\r\n\r\n")
		writer.Write(wire)
		writer.Flush()
		ack := make([]byte, 6)
		if _, err := io.ReadFull(writer.Reader, ack); acknowledge && (err != nil || ack[0] != 0x88 || ack[1] != 0x80) {
			t.Errorf("client close was not forwarded before shutdown: %x: %v", ack, err)
		}
	}))
	defer origin.Close()
	session, err := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.Dial("tcp", session.Address)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := fmt.Fprintf(conn, "GET %s/socket HTTP/1.1\r\nHost: upstream\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n", origin.URL); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodGet})
	if err != nil || response.StatusCode != 101 || len(response.Header.Values("Set-Cookie")) != 2 {
		t.Fatal(response, err)
	}
	actual := make([]byte, len(wire))
	_, err = io.ReadFull(reader, actual)
	if err != nil || !bytes.Equal(actual, wire) {
		t.Fatal("WebSocket tunnel changed frame bytes", actual, err)
	}
	if acknowledge {
		if _, err := conn.Write(testWSFrame(0x88, nil, true)); err != nil {
			t.Fatal(err)
		}
	}
	if remaining, err := io.ReadAll(reader); err != nil || len(remaining) != 0 {
		t.Fatal(remaining, err)
	}
	flow := savedFlow(t, n, "w")
	exchange := decodedExchange(t, n, flow)
	if flow.Incomplete != !acknowledge || exchange.DeliveredResponse.Status != 101 || exchange.DeliveredResponse.Headers["X-Handshake"][0] != "source" || len(exchange.DeliveredResponse.Headers["Set-Cookie"]) != 2 {
		t.Fatal("hijacked handshake was recorded from unrelated ResponseWriter headers", flow, exchange)
	}
	if acknowledge && (flow.Lifecycle != "closed" || flow.WebsocketFrameCount != 3) || !acknowledge && (flow.Lifecycle != "interrupted" || flow.WebsocketFrameCount != 2) {
		t.Fatal("flow completion did not follow the two peers' actual close receipts", flow)
	}
	stream, err := n.StreamState(context.Background(), "w", flow.FlowID, "", 100)
	if err != nil || !stream.Drained || len(stream.Chunks) == 0 || stream.Complete != acknowledge {
		t.Fatal("WebSocket tail completeness did not follow actual producer retirement", stream, err)
	}
}

func testWSFrame(first byte, payload []byte, masked bool) []byte {
	header := []byte{first, byte(len(payload))}
	if !masked {
		return append(header, payload...)
	}
	header[1] |= 128
	key := []byte{1, 2, 3, 4}
	wire := append(header, key...)
	for i, value := range payload {
		wire = append(wire, value^key[i%4])
	}
	return wire
}

func TestWebsocketEvidenceRetainsFragmentCompressionAndMaskFacts(t *testing.T) {
	n := setupNet(t)
	wire := append(testWSFrame(0x41, []byte("first"), true), testWSFrame(0x80, []byte("last"), false)...)
	wire = append(wire, testWSFrame(0x88, nil, true)...)
	capture := testFrameCapture(t, n, "frame-flow")
	defer capture.close()
	var forwarded bytes.Buffer
	if err := n.pumpWS(&listener{workspaceID: "w"}, "frame-flow", "request", &forwarded, bytes.NewReader(wire), capture); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(forwarded.Bytes(), wire) {
		t.Fatal("WS forwarding changed original wire bytes")
	}
	truncated, exhausted, total := capture.snapshot()
	if err := capture.stream.close(); err != nil {
		t.Fatal(err)
	}
	frames := committedFrames(t, n, "frame-flow")
	if truncated || exhausted || total != 3 || len(frames) != 3 || frames[0].Fin || !frames[0].RSV1 || frames[0].RSV2 || frames[0].RSV3 || !frames[0].Masked || string(frames[0].Payload) != "first" || !frames[1].Fin || frames[1].Opcode != 0 {
		t.Fatal(truncated, exhausted, total)
	}
	raw, err := json.Marshal(frames)
	if err != nil {
		t.Fatal(err)
	}
	var stored []map[string]any
	if err = json.Unmarshal(raw, &stored); err != nil || stored[2]["payloadBase64"] != "" {
		t.Fatal("empty frame payload ceased to be a base64 string", string(raw), err)
	}
}

func TestWebsocketCaptureBudgetDoesNotCloseNormalTransport(t *testing.T) {
	n := setupNet(t)
	pool := newCaptureMemory(4, 4)
	wire := append(testWSFrame(0x81, []byte("full-message"), true), testWSFrame(0x88, nil, false)...)
	capture := &websocketCapture{pool: pool, workspace: "w"}
	defer capture.close()
	var forwarded bytes.Buffer
	if err := n.pumpWS(&listener{workspaceID: "w"}, "budget-flow", "request", &forwarded, bytes.NewReader(wire), capture); err != nil {
		t.Fatal(err)
	}
	truncated, exhausted, total := capture.snapshot()
	if !bytes.Equal(forwarded.Bytes(), wire) || !truncated || !exhausted || total != 2 {
		t.Fatal("budget exhaustion changed forwarding or hid evidence gap", truncated, exhausted, total)
	}
	rows, err := n.DB.Events(context.Background(), 0, "w", 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range rows {
		if event.Kind == "network.websocket_frame" {
			t.Fatal("uncommitted frame event advertised payload progress", event)
		}
	}
}

func TestEmptyWebsocketFramesConsumeAggregateMetadataBudget(t *testing.T) {
	n := setupNet(t)
	pool := newCaptureMemory(websocketFrameMemory+streamBatchMemory, websocketFrameMemory+streamBatchMemory)
	n.captureMemory = pool
	wire := append(testWSFrame(0x89, nil, false), testWSFrame(0x88, nil, false)...)
	capture := testFrameCapture(t, n, "empty-frames")
	defer capture.close()
	var forwarded bytes.Buffer
	if err := n.pumpWS(&listener{workspaceID: "w"}, "empty-frames", "response", &forwarded, bytes.NewReader(wire), capture); err != nil {
		t.Fatal(err)
	}
	truncated, exhausted, total := capture.snapshot()
	if !bytes.Equal(forwarded.Bytes(), wire) || !truncated || !exhausted || total != 2 || pool.used != websocketFrameMemory+streamBatchMemory {
		t.Fatal(truncated, exhausted, total, pool.used)
	}
}

func testFrameCapture(t *testing.T, n *Netplane, id string) *websocketCapture {
	t.Helper()
	session := openMock(t, n, "unused")
	n.mu.Lock()
	l := n.listeners[session.SessionID]
	binding := l.current
	n.mu.Unlock()
	flow := contracts.Flow{FlowID: id, SessionID: session.SessionID, BindingID: session.BindingID, DeviceID: session.DeviceID, Generation: binding.Info.Revision, Method: "GET", URL: "http://example.invalid/ws", SourceLevel: "L2", At: store.Now(), Lifecycle: "open", Incomplete: true}
	if err := n.DB.Put(context.Background(), "flow", id, "w", flow); err != nil {
		t.Fatal(err)
	}
	record := &flowCapture{n: n, l: l, binding: binding, flow: flow}
	stream := newStreamCapture(record)
	t.Cleanup(func() {
		stream.close()
		for _, release := range record.pins {
			release()
		}
	})
	return &websocketCapture{pool: n.captureMemory, workspace: "w", stream: stream}
}
func committedFrames(t *testing.T, n *Netplane, id string) []websocketFrame {
	t.Helper()
	page, err := n.StreamPage(context.Background(), "w", id, "", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	frames := []websocketFrame{}
	for _, chunk := range page.Chunks {
		body, _, err := evidenceRead(t, n.Evidence, context.Background(), chunk.EvidenceID, "w", "reader", true)
		if err != nil {
			t.Fatal(err)
		}
		var batch struct {
			Frames []websocketFrame `json:"frames"`
		}
		if err = json.Unmarshal(body, &batch); err != nil {
			t.Fatal(err)
		}
		frames = append(frames, batch.Frames...)
	}
	return frames
}
