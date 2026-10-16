package network

import (
	"encoding/binary"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Captured frames are transport evidence. Fragmented/compressed frames are not
// represented as decoded application messages.
type WebSocketFrame struct {
	Sequence   int    `json:"sequence"`
	Direction  string `json:"direction"`
	At         string `json:"at"`
	Opcode     byte   `json:"opcode"`
	Final      bool   `json:"final"`
	Compressed bool   `json:"compressed"`
	Length     uint64 `json:"length"`
	Text       string `json:"text,omitempty"`
	Payload    []byte `json:"payload,omitempty"`
	Truncated  bool   `json:"truncated"`
	Warning    string `json:"warning,omitempty"`
}

const maxObservedFrame = 1 << 20
const maxFramePayload = 16 << 10
const maxSavedFrames = 256

type frameObserver struct {
	mu       sync.Mutex
	buffer   []byte
	skip     uint64
	disabled bool
	callback func(WebSocketFrame)
}

func (p *frameObserver) feed(data []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.disabled {
		return
	}
	for len(data) > 0 {
		if p.skip > 0 {
			n := min(uint64(len(data)), p.skip)
			p.skip -= n
			data = data[n:]
			continue
		}
		// A frame header is at most 14 bytes; retain bounded chunks only.
		n := min(len(data), 32*1024)
		p.buffer = append(p.buffer, data[:n]...)
		data = data[n:]
		for len(p.buffer) >= 2 {
			b := p.buffer
			length, header := uint64(b[1]&127), 2
			if length == 126 {
				if len(b) < 4 {
					break
				}
				length, header = uint64(binary.BigEndian.Uint16(b[2:4])), 4
			} else if length == 127 {
				if len(b) < 10 {
					break
				}
				length, header = binary.BigEndian.Uint64(b[2:10]), 10
				if length>>63 != 0 {
					p.disabled = true
					p.buffer = nil
					p.callback(WebSocketFrame{Warning: "invalid 64-bit frame length; forwarding continues without decoding", Truncated: true})
					return
				}
			}
			masked := b[1]&128 != 0
			if masked {
				header += 4
			}
			if len(b) < header {
				break
			}
			frame := WebSocketFrame{Opcode: b[0] & 15, Final: b[0]&128 != 0, Compressed: b[0]&64 != 0, Length: length}
			if length > maxObservedFrame {
				frame.Truncated = true
				frame.Warning = "frame exceeds decoding budget; raw transport preserved"
				p.callback(frame)
				available := min(uint64(len(b)-header), length)
				p.skip = length - available
				p.buffer = append([]byte(nil), b[header+int(available):]...)
				break
			}
			if uint64(len(b)-header) < length {
				break
			}
			keep := min(int(length), maxFramePayload)
			payload := append([]byte(nil), b[header:header+keep]...)
			if masked {
				for i := range payload {
					payload[i] ^= b[header-4+i%4]
				}
			}
			frame.Payload, frame.Truncated = payload, int(length) > keep
			if frame.Opcode == 1 && frame.Final && !frame.Compressed && !frame.Truncated && utf8.Valid(payload) {
				frame.Text = string(payload)
			}
			p.callback(frame)
			p.buffer = append([]byte(nil), b[header+int(length):]...)
		}
	}
}

func (p *frameObserver) finish() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.buffer) > 0 || p.skip > 0 {
		p.callback(WebSocketFrame{Truncated: true, Warning: "connection ended with a partial frame"})
	}
	p.buffer = nil
	p.skip = 0
	p.disabled = true
}

type observedDuplex struct {
	source      io.ReadWriteCloser
	read, write frameObserver
	once        sync.Once
	onEnd       func(error)
}

func (s *observedDuplex) Read(p []byte) (int, error) {
	n, err := s.source.Read(p)
	if n > 0 {
		s.read.feed(p[:n])
	}
	if err != nil {
		s.end(err)
	}
	return n, err
}
func (s *observedDuplex) Write(p []byte) (int, error) {
	n, err := s.source.Write(p)
	if n > 0 {
		s.write.feed(p[:n])
	}
	if err != nil {
		s.end(err)
	}
	return n, err
}
func (s *observedDuplex) end(err error) {
	s.once.Do(func() { s.read.finish(); s.write.finish(); s.onEnd(err) })
}
func (s *observedDuplex) Close() error { err := s.source.Close(); s.end(err); return err }

func (s *Service) captureWebSocket(res *http.Response, tx *transaction) bool {
	if res.StatusCode != http.StatusSwitchingProtocols || !strings.EqualFold(res.Header.Get("Upgrade"), "websocket") {
		return false
	}
	source, ok := res.Body.(io.ReadWriteCloser)
	if !ok {
		return false
	}
	f := tx.flow
	s.mu.Lock()
	f.Protocol = "websocket"
	f.Status = res.StatusCode
	f.ResponseHeaders = res.Header.Clone()
	f.RequestComplete = true
	f.StreamState = "open"
	// The HTTP handshake has completed. Future rule switches do not alter this
	// existing connection, whose frames retain the original scenario identity.
	s.releaseInflight(tx)
	commit := s.stageFlow(f)
	s.mu.Unlock()
	commit()
	appendFrame := func(direction string) func(WebSocketFrame) {
		return func(frame WebSocketFrame) {
			s.mu.Lock()
			defer func() { commit := s.stageFlow(f); s.mu.Unlock(); commit() }()
			frame.Direction = direction
			frame.At = time.Now().UTC().Format(time.RFC3339Nano)
			frame.Sequence = len(f.WebSocketFrames) + f.DroppedFrames + 1
			if len(f.WebSocketFrames) < maxSavedFrames {
				f.WebSocketFrames = append(f.WebSocketFrames, frame)
			} else {
				f.DroppedFrames++
			}
			if frame.Truncated || f.DroppedFrames > 0 {
				f.Truncated = true
			}
		}
	}
	res.Body = &observedDuplex{source: source, read: frameObserver{callback: appendFrame("received")}, write: frameObserver{callback: appendFrame("sent")}, onEnd: func(err error) {
		s.mu.Lock()
		defer func() {
			commit := s.stageFlow(f)
			if s.evidence != nil {
				for i, item := range s.flows {
					if item == f {
						s.flows = append(s.flows[:i], s.flows[i+1:]...)
						break
					}
				}
			}
			s.mu.Unlock()
			commit()
		}()
		f.StreamState = "closed"
		f.EndedAt = time.Now().UTC().Format(time.RFC3339Nano)
		f.Complete = !f.Truncated
		if err != nil && err != io.EOF {
			f.Error = err.Error()
			f.Complete = false
		}
	}}
	return true
}
