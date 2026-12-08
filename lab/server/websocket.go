package main

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

// Minimal RFC 6455 server: text echo, ping/pong, close. No extensions,
// no fragmentation across messages beyond reassembling continuation frames.

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

const (
	opContinuation = 0x0
	opText         = 0x1
	opBinary       = 0x2
	opClose        = 0x8
	opPing         = 0x9
	opPong         = 0xA
	maxWSPayload   = 1 << 20
)

func wsAccept(key string) string {
	h := sha1.Sum([]byte(key + wsGUID))
	return base64.StdEncoding.EncodeToString(h[:])
}

func headerHas(h http.Header, name, token string) bool {
	for _, v := range h.Values(name) {
		for _, part := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return true
			}
		}
	}
	return false
}

func (l *Lab) websocket(w http.ResponseWriter, r *http.Request) {
	key := r.Header.Get("Sec-WebSocket-Key")
	if r.ProtoMajor != 1 || !headerHas(r.Header, "Connection", "upgrade") || !headerHas(r.Header, "Upgrade", "websocket") || key == "" || r.Header.Get("Sec-WebSocket-Version") != "13" {
		writeJSON(w, 400, map[string]string{"error": "websocket upgrade required"})
		return
	}
	conn, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "hijack failed"})
		return
	}
	defer conn.Close()
	if sw, ok := w.(*statusWriter); ok {
		sw.hijacked()
	}
	_ = conn.SetDeadline(time.Time{})
	if _, err := rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + wsAccept(key) + "\r\n\r\n"); err != nil || rw.Flush() != nil {
		return
	}
	var message []byte
	var messageOp byte
	for {
		fin, op, payload, err := readWSFrame(rw.Reader)
		if err != nil {
			return
		}
		switch op {
		case opPing:
			if writeWSFrame(rw.Writer, opPong, payload) != nil {
				return
			}
		case opPong:
		case opClose:
			_ = writeWSFrame(rw.Writer, opClose, payload)
			return
		case opText, opBinary, opContinuation:
			if op != opContinuation {
				messageOp, message = op, nil
			}
			if len(message)+len(payload) > maxWSPayload {
				_ = writeWSFrame(rw.Writer, opClose, []byte{0x03, 0xF1}) // 1009 message too big
				return
			}
			message = append(message, payload...)
			if !fin {
				continue
			}
			l.mu.Lock()
			l.wsMessages++
			l.mu.Unlock()
			if writeWSFrame(rw.Writer, messageOp, append([]byte("echo:"), message...)) != nil {
				return
			}
		default:
			_ = writeWSFrame(rw.Writer, opClose, []byte{0x03, 0xEA}) // 1002 protocol error
			return
		}
	}
}

// readWSFrame reads one client frame. Client frames must be masked.
func readWSFrame(r *bufio.Reader) (fin bool, op byte, payload []byte, err error) {
	var head [2]byte
	if _, err = io.ReadFull(r, head[:]); err != nil {
		return
	}
	fin, op = head[0]&0x80 != 0, head[0]&0x0F
	if head[1]&0x80 == 0 {
		return false, 0, nil, errors.New("unmasked client frame")
	}
	n := uint64(head[1] & 0x7F)
	switch n {
	case 126:
		var b [2]byte
		if _, err = io.ReadFull(r, b[:]); err != nil {
			return
		}
		n = uint64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		if _, err = io.ReadFull(r, b[:]); err != nil {
			return
		}
		n = binary.BigEndian.Uint64(b[:])
	}
	if n > maxWSPayload {
		return false, 0, nil, errors.New("frame too large")
	}
	var mask [4]byte
	if _, err = io.ReadFull(r, mask[:]); err != nil {
		return
	}
	payload = make([]byte, n)
	if _, err = io.ReadFull(r, payload); err != nil {
		return
	}
	for i := range payload {
		payload[i] ^= mask[i%4]
	}
	return
}

// writeWSFrame writes one unmasked server frame and flushes it.
func writeWSFrame(w *bufio.Writer, op byte, payload []byte) error {
	head := []byte{0x80 | op}
	switch n := len(payload); {
	case n < 126:
		head = append(head, byte(n))
	case n <= 0xFFFF:
		head = append(head, 126, byte(n>>8), byte(n))
	default:
		head = append(head, 127)
		head = binary.BigEndian.AppendUint64(head, uint64(n))
	}
	if _, err := w.Write(head); err != nil {
		return err
	}
	if _, err := w.Write(payload); err != nil {
		return err
	}
	return w.Flush()
}
