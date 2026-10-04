package network

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func smallFrame(text string, masked bool) []byte {
	p := []byte(text)
	if !masked {
		return append([]byte{0x81, byte(len(p))}, p...)
	}
	mask := []byte{3, 7, 11, 13}
	out := append([]byte{0x81, 0x80 | byte(len(p))}, mask...)
	for i, c := range p {
		out = append(out, c^mask[i%4])
	}
	return out
}

func TestFrameObserverChunkingAndMask(t *testing.T) {
	var frames []WebSocketFrame
	p := frameObserver{callback: func(f WebSocketFrame) { frames = append(frames, f) }}
	wire := append(smallFrame("hello", true), smallFrame("next", false)...)
	for _, b := range wire {
		p.feed([]byte{b})
	}
	p.finish()
	if len(frames) != 2 || frames[0].Text != "hello" || frames[1].Text != "next" {
		t.Fatalf("unexpected frames: %#v", frames)
	}
}

func TestFrameObserverBoundsAndPartialCapture(t *testing.T) {
	var frames []WebSocketFrame
	p := frameObserver{callback: func(f WebSocketFrame) { frames = append(frames, f) }}
	head := make([]byte, 10)
	head[0] = 0x82
	head[1] = 127
	binary.BigEndian.PutUint64(head[2:], maxObservedFrame+1)
	p.feed(head)
	block := make([]byte, 32*1024)
	for n := maxObservedFrame + 1; n > 0; {
		k := min(n, len(block))
		p.feed(block[:k])
		n -= k
	}
	p.feed(smallFrame("after", false))
	if len(frames) != 2 || !frames[0].Truncated || frames[1].Text != "after" {
		t.Fatalf("large frame lost boundary: %#v", frames)
	}
	p.feed([]byte{0x81, 9, 1})
	p.finish()
	if !frames[len(frames)-1].Truncated {
		t.Fatal("partial frame must be explicit")
	}
}

func TestWebSocketProxyKeepsDuplexAndCapturesDirections(t *testing.T) {
	ca, err := LoadCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := NewService(ca)
	s.Proxy.Tr.Proxy = nil
	if err = s.Activate(Scene{ProfileID: "generic", ID: "initial"}); err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, buffer, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		fmt.Fprint(buffer, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
		buffer.Flush()
		wire := make([]byte, len(smallFrame("hello", true)))
		if _, err := io.ReadFull(buffer, wire); err != nil {
			return
		}
		if !bytes.Equal(wire, smallFrame("hello", true)) {
			return
		}
		conn.Write(smallFrame("world", false))
	}))
	defer upstream.Close()
	proxy := httptest.NewServer(s.Proxy)
	defer proxy.Close()
	u, _ := url.Parse(proxy.URL)
	conn, err := net.DialTimeout("tcp", u.Host, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	fmt.Fprintf(conn, "GET %s/ws HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n", upstream.URL, mustHost(upstream.URL))
	reader := bufio.NewReader(conn)
	res, err := http.ReadResponse(reader, &http.Request{Method: "GET"})
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 101 {
		t.Fatalf("upgrade status %d", res.StatusCode)
	}
	if _, err = conn.Write(smallFrame("hello", true)); err != nil {
		t.Fatal(err)
	}
	wire := make([]byte, len(smallFrame("world", false)))
	if _, err = io.ReadFull(reader, wire); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(wire, smallFrame("world", false)) {
		t.Fatal("proxy changed stream bytes")
	}
	for deadline := time.Now().Add(time.Second); ; {
		s.mu.Lock()
		ready := len(s.flows) == 1 && len(s.flows[0].WebSocketFrames) >= 2
		if ready {
			f := s.flows[0]
			if f.Protocol != "websocket" || f.WebSocketFrames[0].Direction != "sent" || f.WebSocketFrames[0].Text != "hello" || f.WebSocketFrames[1].Direction != "received" || f.WebSocketFrames[1].Text != "world" {
				t.Errorf("unexpected stream %#v", f)
			}
		}
		s.mu.Unlock()
		if ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("frames were not captured")
		}
		time.Sleep(time.Millisecond)
	}
	if err = s.Activate(Scene{ProfileID: "generic", ID: "next"}); err != nil {
		t.Fatalf("completed handshake blocked activation: %v", err)
	}
}

func mustHost(raw string) string { u, _ := url.Parse(raw); return u.Host }
