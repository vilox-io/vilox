package netplane

import (
	"encoding/binary"
	"errors"
	"sync"

	"golang.org/x/net/http2"
)

// http2Retirement observes framing at the HTTP/2 server's IO boundary. HPACK,
// validation and stream admission remain owned by x/net/http2 (CountError is
// authoritative). Reads end at a frame boundary: a subsequent Read acknowledges
// the preceding frame, because x/net's readFrames waits for its serve loop
// before reading again. Merely returning bytes to a buffered reader is not a
// parser acknowledgement.
type http2Retirement struct {
	mu        sync.Mutex
	incoming  http2RetirementFrames
	outgoing  http2RetirementFrames
	streams   map[uint32]http2RetirementStream
	failed    bool
	errors    map[string]int
	peerAway  bool
	localAway bool
	cutoff    uint32
	pending   bool
	readAck   bool
}

type http2RetirementStream struct{ requestEnd, responseEnd bool }

type http2RetirementFrames struct {
	preface int
	header  [9]byte
	used    int
	left    uint32
	prefix  [8]byte
	copied  int
	count   int64
	// HEADERS with END_STREAM can span CONTINUATION frames. Only END_HEADERS
	// ends that header block; the HTTP/2 owner validates its HPACK contents.
	continuation uint32
	endStream    bool
}

func newHTTP2Retirement() *http2Retirement {
	return &http2Retirement{incoming: http2RetirementFrames{preface: len(http2.ClientPreface)}, streams: map[uint32]http2RetirementStream{}, errors: map[string]int{}}
}

func (h *http2Retirement) countError(kind string) {
	h.mu.Lock()
	h.failed = true
	h.errors[kind]++
	h.mu.Unlock()
}

func (h *http2Retirement) readLimit(size int) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	f := &h.incoming
	if f.preface != 0 {
		return min(size, f.preface)
	}
	if f.used < len(f.header) {
		if f.used == 0 && h.pending {
			h.pending, h.readAck = false, true
		}
		return min(size, len(f.header)-f.used)
	}
	return min(size, int(f.left))
}

func (h *http2Retirement) observe(bytes []byte, incoming bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	f := &h.outgoing
	if incoming {
		f = &h.incoming
	}
	for len(bytes) != 0 {
		if f.preface != 0 {
			n := min(len(bytes), f.preface)
			start := len(http2.ClientPreface) - f.preface
			if string(bytes[:n]) != http2.ClientPreface[start:start+n] {
				h.failed = true
			}
			f.preface -= n
			bytes = bytes[n:]
			continue
		}
		if f.used < len(f.header) {
			n := copy(f.header[f.used:], bytes)
			f.used += n
			bytes = bytes[n:]
			if f.used != len(f.header) {
				continue
			}
			f.left = uint32(f.header[0])<<16 | uint32(f.header[1])<<8 | uint32(f.header[2])
			f.copied = 0
		}
		n := min(len(bytes), int(f.left))
		if f.copied < len(f.prefix) {
			f.copied += copy(f.prefix[f.copied:], bytes[:n])
		}
		f.left -= uint32(n)
		bytes = bytes[n:]
		if f.left == 0 {
			h.frame(f, incoming)
			f.used = 0
			f.count++
			if incoming {
				h.pending, h.readAck = true, false
			}
		}
	}
}

func (h *http2Retirement) frame(f *http2RetirementFrames, incoming bool) {
	kind, flags := http2.FrameType(f.header[3]), http2.Flags(f.header[4])
	id := binary.BigEndian.Uint32(f.header[5:]) & 0x7fffffff
	if f.continuation != 0 && (kind != http2.FrameContinuation || id != f.continuation) {
		h.failed = true
	}
	switch kind {
	case http2.FrameGoAway:
		if id != 0 || f.copied < 8 || binary.BigEndian.Uint32(f.prefix[4:]) != uint32(http2.ErrCodeNo) {
			h.failed = true
			return
		}
		if incoming {
			h.peerAway = true
		} else {
			h.localAway = true
			h.cutoff = binary.BigEndian.Uint32(f.prefix[:4]) & 0x7fffffff
		}
	case http2.FrameRSTStream, http2.FramePushPromise:
		// A reset is an interrupted stream. Server push requires separate
		// admission accounting and cannot authorize this closure basis.
		h.failed = true
	case http2.FrameHeaders:
		stream, exists := h.streams[id]
		if id == 0 || id%2 == 0 || incoming && h.localAway && (!exists || id > h.cutoff) || !incoming && !exists {
			h.failed = true
			return
		}
		if incoming && !exists {
			// The server caps concurrent streams at 32. Retain unfinished
			// streams only; an unbounded malicious stream list is not admitted.
			if len(h.streams) >= 32 {
				h.failed = true
				return
			}
			h.streams[id] = stream
		}
		if !flags.Has(http2.FlagHeadersEndHeaders) {
			f.continuation, f.endStream = id, flags.Has(http2.FlagHeadersEndStream)
			return
		}
		if flags.Has(http2.FlagHeadersEndStream) {
			h.endStream(id, incoming)
		}
	case http2.FrameContinuation:
		if f.continuation != id || id == 0 {
			h.failed = true
			return
		}
		if flags.Has(http2.FlagContinuationEndHeaders) {
			f.continuation = 0
			if f.endStream {
				h.endStream(id, incoming)
			}
			f.endStream = false
		}
	case http2.FrameData:
		if flags.Has(http2.FlagDataEndStream) {
			h.endStream(id, incoming)
		}
	}
}

func (h *http2Retirement) endStream(id uint32, incoming bool) {
	stream, exists := h.streams[id]
	if !exists {
		h.failed = true
		return
	}
	if incoming {
		stream.requestEnd = true
	} else {
		stream.responseEnd = true
	}
	if stream.requestEnd && stream.responseEnd {
		delete(h.streams, id)
	} else {
		h.streams[id] = stream
	}
}

func (h *http2Retirement) terminal() (bool, map[string]any, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	outgoingBoundary := h.outgoing.used == 0 && h.outgoing.left == 0 && h.outgoing.continuation == 0
	boundary := h.incoming.preface == 0 && h.incoming.used == 0 && h.incoming.left == 0 && h.incoming.continuation == 0 && outgoingBoundary
	// ALPN selects HTTP/2 before the peer sends application bytes. An entirely
	// untouched client preface is not a truncated frame. It authorizes only the
	// transport owner's real close/drain, never graceful protocol completion;
	// that owner must still prove actual EOF, no tail and no read/close errors.
	unstarted := h.incoming.preface == len(http2.ClientPreface) && h.incoming.used == 0 && h.incoming.left == 0 && h.incoming.continuation == 0 && h.incoming.count == 0 && len(h.streams) == 0 && !h.pending && !h.readAck
	// The server's flushed graceful GOAWAY closes admission. A peer GOAWAY
	// is useful evidence but is not required by HTTP/2 for client closure.
	complete := !h.failed && h.localAway && len(h.streams) == 0 && boundary && !h.pending && h.readAck
	var err error
	if h.failed {
		err = errors.New("HTTP2_PROTOCOL_TERMINATION_FAILED")
	}
	if (!boundary || h.pending) && !(unstarted && outgoingBoundary) {
		err = errors.Join(err, errors.New("HTTP2_FRAME_CONSUMPTION_UNCONFIRMED"))
	}
	if len(h.streams) != 0 {
		err = errors.Join(err, errors.New("HTTP2_STREAM_TERMINATION_UNCONFIRMED"))
	}
	protocolErrors := make(map[string]int, len(h.errors))
	for kind, count := range h.errors {
		protocolErrors[kind] = count
	}
	return complete, map[string]any{"peerGoAway": h.peerAway, "localGoAway": h.localAway, "goAwayLastStreamId": h.cutoff,
		"unfinishedStreams": len(h.streams), "frameBoundary": boundary, "lastFrameAcknowledged": !h.pending && h.readAck,
		"clientPrefaceBytes": len(http2.ClientPreface) - h.incoming.preface, "clientPrefaceUnstarted": unstarted,
		"protocolError": h.failed, "protocolErrors": protocolErrors, "incomingFrames": h.incoming.count, "outgoingFrames": h.outgoing.count}, err
}
