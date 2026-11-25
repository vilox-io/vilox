package netplane

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash"
	"sort"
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
	mu                          sync.Mutex
	live                        *http2LiveInputOwner
	incoming                    http2RetirementFrames
	outgoing                    http2RetirementFrames
	streams                     map[uint32]http2RetirementStream
	failed                      bool
	errors                      map[string]int
	requestErrors               map[string]int
	responseErrors              map[string]int
	peerAway                    bool
	localAway                   bool
	cutoff                      uint32
	pending                     bool
	readAck                     bool
	framerReadBytes             int64
	serverAckBytes              int64
	incomingBytes               int64
	incomingDigest              hash.Hash
	admittedRequests            int64
	completedRequests           int64
	lastAdmittedStreamID        uint32
	requestAccountingIncomplete bool
	upgrade                     *http2UpgradeRequestFacts
}

type http2RetirementStream struct {
	requestEnd, responseEnd bool
	peerReset, localReset   *http2RequestReset
}

const (
	http2UnfinishedRequestReset = "stream_reset_request_unconfirmed"
	http2ResponseReset          = "stream_reset_after_request_end"
)

// A reset ends a stream, not its request body. The client offset identifies
// the original RST_STREAM frame; a server reset is observed on the writer.
type http2RequestReset struct {
	StreamID  uint32 `json:"streamId"`
	Code      uint32 `json:"code"`
	Direction string `json:"direction"`
	ClientEnd int64  `json:"clientEnd"`
}

// This receipt describes only the original client request prefix consumed at
// the HTTP/2 reader boundary. It does not assert transport/response completion;
// the IO owner must independently prove natural client EOF and no unknown tail.
type http2RequestPrefixFacts struct {
	http1Requests             int64                     // verified H1 portion of a dual Upgrade receipt
	Producer                  string                    `json:"producer"`
	ClientBytes               int64                     `json:"clientBytes"`
	ClientSHA256              string                    `json:"clientSha256"`
	ClientPrefaceBytes        int                       `json:"clientPrefaceBytes"`
	IncomingFrames            int64                     `json:"incomingFrames"`
	ClientFrameBoundary       bool                      `json:"clientFrameBoundary"`
	LastFrameAcknowledged     bool                      `json:"lastFrameAcknowledged"`
	AdmittedRequestStreams    int64                     `json:"admittedRequestStreams"`
	CompletedRequestStreams   int64                     `json:"completedRequestStreams"`
	UnfinishedRequestStreams  int                       `json:"unfinishedRequestStreams"`
	UnfinishedResponseStreams int                       `json:"unfinishedResponseStreams"`
	LastAdmittedStreamID      uint32                    `json:"lastAdmittedStreamId"`
	StreamFactsComplete       bool                      `json:"streamFactsComplete"`
	UnfinishedStreams         []http2RequestStreamFacts `json:"unfinishedStreams"`
	ProtocolError             bool                      `json:"protocolError"`
	ProtocolErrors            map[string]int            `json:"protocolErrors"`
	RequestProtocolErrors     map[string]int            `json:"requestProtocolErrors"`
	RequestResets             []http2RequestReset       `json:"requestResets"`
	ResponseProtocolErrors    map[string]int            `json:"responseProtocolErrors"`
	// The IO owner fills this only after joining its reads, writes and close
	// handoff. Nil is not proof that the framing failure was the only error.
	RequestSourceError *string                   `json:"requestSourceError"`
	UpgradeRequest     *http2UpgradeRequestFacts `json:"upgradeRequest,omitempty"`
}

// Stream 1 is delivered by ServeConn from the fully consumed H1 Upgrade
// request. It has no incoming H2 HEADERS/END_STREAM frame and is deliberately
// excluded from the wire-derived admitted/completed request counters.
type http2UpgradeRequestFacts struct {
	Source                string `json:"source"`
	OriginalRequestSHA256 string `json:"originalRequestSha256"`
	StreamID              uint32 `json:"streamId"`
	BodyComplete          bool   `json:"bodyComplete"`
	HandlerAdmitted       bool   `json:"handlerAdmitted"`
	ResponseEndStream     bool   `json:"responseEndStream"`
}

func (h *http2Retirement) upgradeRequest(originalRequestSHA256 string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.upgrade = &http2UpgradeRequestFacts{Source: "http1_upgrade", OriginalRequestSHA256: originalRequestSHA256, StreamID: 1, BodyComplete: true}
	h.streams[1] = http2RetirementStream{requestEnd: true}
	h.lastAdmittedStreamID = 1
}

func (h *http2Retirement) upgradeHandlerAdmitted() {
	h.mu.Lock()
	h.upgrade.HandlerAdmitted = true
	h.mu.Unlock()
}

type http2RequestStreamFacts struct {
	StreamID          uint32 `json:"streamId"`
	RequestEndStream  bool   `json:"requestEndStream"`
	ResponseEndStream bool   `json:"responseEndStream"`
}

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
	return &http2Retirement{incoming: http2RetirementFrames{preface: len(http2.ClientPreface)}, streams: map[uint32]http2RetirementStream{}, errors: map[string]int{}, requestErrors: map[string]int{}, responseErrors: map[string]int{}, incomingDigest: sha256.New()}
}

func (h *http2Retirement) countError(kind string) {
	h.mu.Lock()
	h.failed = true
	h.errors[kind]++
	// x/net CountError and callers without a known direction cannot prove
	// that the error leaves the original request domain intact.
	h.requestErrors[kind]++
	h.mu.Unlock()
}

func (h *http2Retirement) responseWriteError() {
	h.mu.Lock()
	h.failed = true
	h.errors["write_failed"]++
	h.responseErrors["write_failed"]++
	h.mu.Unlock()
}

// Called under h.mu. The merged transport failure remains unchanged; only
// errors with positively known direction can qualify a request-only receipt.
func (h *http2Retirement) frameError(requestAffected bool, kind string) {
	h.failed = true
	if requestAffected {
		h.requestErrors[kind]++
	} else {
		h.responseErrors[kind]++
	}
}

func (h *http2Retirement) readLimit(size int) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	f := &h.incoming
	if size == 0 {
		return 0
	}
	if f.preface != 0 {
		return min(size, f.preface)
	}
	if f.used < len(f.header) {
		return min(size, len(f.header)-f.used)
	}
	return min(size, int(f.left))
}

func (h *http2Retirement) observe(bytes []byte, incoming bool, readTicket ...uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	f := &h.outgoing
	if incoming {
		f = &h.incoming
		if h.live != nil {
			if f.preface == 0 && f.used == 0 && len(bytes) != 0 && len(readTicket) == 1 {
				if h.live.prefix.pool.acquire(h.live.prefix.workspace, 64) {
					h.live.rosterCharge += 64
					h.live.readOrigins[h.incomingBytes] = readTicket[0]
				} else {
					h.live.failure = "HTTP2_READ_ORIGIN_RETENTION_UNCONFIRMED"
				}
			}
			h.live.observe(bytes)
		}
		if len(bytes) != 0 {
			h.pending, h.readAck = true, false
		}
		h.incomingBytes += int64(len(bytes))
		_, _ = h.incomingDigest.Write(bytes)
	}
	for len(bytes) != 0 {
		if f.preface != 0 {
			n := min(len(bytes), f.preface)
			start := len(http2.ClientPreface) - f.preface
			if string(bytes[:n]) != http2.ClientPreface[start:start+n] {
				h.frameError(true, "client_preface")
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
		h.frameError(incoming, "continuation_order")
	}
	switch kind {
	case http2.FrameGoAway:
		if id != 0 || f.copied < 8 || binary.BigEndian.Uint32(f.prefix[4:]) != uint32(http2.ErrCodeNo) {
			h.frameError(incoming, "goaway")
			return
		}
		if incoming {
			h.peerAway = true
		} else {
			h.localAway = true
			h.cutoff = binary.BigEndian.Uint32(f.prefix[:4]) & 0x7fffffff
		}
	case http2.FrameRSTStream:
		stream, exists := h.streams[id]
		length := uint32(f.header[0])<<16 | uint32(f.header[1])<<8 | uint32(f.header[2])
		if id == 0 || id%2 == 0 || length != 4 || !exists {
			h.frameError(true, "stream_reset_unknown_or_malformed")
			return
		}
		if stream.requestEnd {
			h.frameError(false, http2ResponseReset)
			// RST_STREAM closes the server's stream and releases its slot.
			// Keep the failed response in the error inventory while retaining
			// the completed request in the cumulative counters and parser proof.
			if id != 1 || h.upgrade == nil {
				delete(h.streams, id)
			}
			return
		}
		// Preserve the transport failure. Only recording's matcher may
		// exclude a proved original admission, never general retirement.
		h.frameError(true, http2UnfinishedRequestReset)
		reset := http2RequestReset{StreamID: id, Code: binary.BigEndian.Uint32(f.prefix[:4]), Direction: "server"}
		if incoming {
			reset.Direction, reset.ClientEnd = "client", h.incomingBytes
			stream.peerReset = &reset
		} else {
			stream.localReset = &reset
		}
		h.streams[id] = stream
	case http2.FramePushPromise:
		// Push needs separate admission accounting. Its direction alone does
		// not establish a complete original client request inventory.
		h.frameError(true, "push_admission_unconfirmed")
	case http2.FrameHeaders:
		stream, exists := h.streams[id]
		if id == 0 || id%2 == 0 || incoming && h.localAway && (!exists || id > h.cutoff) || !incoming && !exists {
			// An unknown outgoing stream also lacks request admission proof.
			h.frameError(incoming || !exists, "headers_stream")
			return
		}
		if incoming && !exists {
			// The server caps concurrent streams at 32. Retain unfinished
			// streams only; an unbounded malicious stream list is not admitted.
			if len(h.streams) >= 32 {
				h.frameError(true, "request_stream_limit")
				h.requestAccountingIncomplete = true
				return
			}
			// Closed stream IDs cannot be admitted again. The cumulative summary
			// includes all accepted streams, while the existing active map stays
			// bounded by the server's concurrency limit; this is not a sample.
			if id <= h.lastAdmittedStreamID {
				h.requestAccountingIncomplete = true
			}
			h.lastAdmittedStreamID = id
			h.admittedRequests++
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
			h.frameError(incoming, "continuation_stream")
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
		h.frameError(incoming, "end_stream_unknown")
		return
	}
	if incoming {
		if !stream.requestEnd {
			h.completedRequests++
		} else {
			h.requestAccountingIncomplete = true
		}
		stream.requestEnd = true
	} else {
		stream.responseEnd = true
		if id == 1 && h.upgrade != nil {
			h.upgrade.ResponseEndStream = true
		}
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
	complete := !h.failed && (h.upgrade == nil || h.upgrade.HandlerAdmitted) && h.localAway && len(h.streams) == 0 && boundary && !h.pending && h.readAck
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
	requestErrors := make(map[string]int, len(h.requestErrors))
	for kind, count := range h.requestErrors {
		requestErrors[kind] = count
	}
	responseErrors := make(map[string]int, len(h.responseErrors))
	for kind, count := range h.responseErrors {
		responseErrors[kind] = count
	}
	// Keep the request direction independent of the merged response/transport
	// verdict. Every still-active stream is represented; completed streams are
	// folded into cumulative counts rather than dropped from the request proof.
	requestPrefix := http2RequestPrefixFacts{
		Producer: "go_http2_client_request_prefix_v2", ClientBytes: h.incomingBytes,
		ClientSHA256:           hex.EncodeToString(h.incomingDigest.Sum(nil)),
		ClientPrefaceBytes:     len(http2.ClientPreface) - h.incoming.preface,
		IncomingFrames:         h.incoming.count,
		ClientFrameBoundary:    h.incoming.preface == 0 && h.incoming.used == 0 && h.incoming.left == 0 && h.incoming.continuation == 0,
		LastFrameAcknowledged:  !h.pending && h.readAck,
		AdmittedRequestStreams: h.admittedRequests, CompletedRequestStreams: h.completedRequests,
		LastAdmittedStreamID: h.lastAdmittedStreamID, StreamFactsComplete: !h.requestAccountingIncomplete,
		UnfinishedStreams: []http2RequestStreamFacts{}, ProtocolError: h.failed || h.requestAccountingIncomplete,
		ProtocolErrors:        protocolErrors,
		RequestProtocolErrors: requestErrors, ResponseProtocolErrors: responseErrors,
	}
	if h.upgrade != nil {
		upgrade := *h.upgrade
		requestPrefix.UpgradeRequest = &upgrade
	}
	for id, stream := range h.streams {
		if stream.peerReset != nil {
			requestPrefix.RequestResets = append(requestPrefix.RequestResets, *stream.peerReset)
		}
		if stream.localReset != nil {
			requestPrefix.RequestResets = append(requestPrefix.RequestResets, *stream.localReset)
		}
		if !stream.requestEnd {
			requestPrefix.UnfinishedRequestStreams++
		}
		if !stream.responseEnd {
			requestPrefix.UnfinishedResponseStreams++
		}
		requestPrefix.UnfinishedStreams = append(requestPrefix.UnfinishedStreams,
			http2RequestStreamFacts{StreamID: id, RequestEndStream: stream.requestEnd, ResponseEndStream: stream.responseEnd})
	}
	sort.Slice(requestPrefix.UnfinishedStreams, func(i, j int) bool {
		return requestPrefix.UnfinishedStreams[i].StreamID < requestPrefix.UnfinishedStreams[j].StreamID
	})
	sort.Slice(requestPrefix.RequestResets, func(i, j int) bool {
		a, b := requestPrefix.RequestResets[i], requestPrefix.RequestResets[j]
		return a.StreamID < b.StreamID || a.StreamID == b.StreamID && a.Direction < b.Direction
	})
	if h.admittedRequests-h.completedRequests != int64(requestPrefix.UnfinishedRequestStreams) || h.upgrade != nil && !h.upgrade.HandlerAdmitted {
		requestPrefix.StreamFactsComplete, requestPrefix.ProtocolError = false, true
	}
	return complete, map[string]any{"requestPrefix": requestPrefix, "peerGoAway": h.peerAway, "localGoAway": h.localAway, "goAwayLastStreamId": h.cutoff,
		"unfinishedStreams": len(h.streams), "frameBoundary": boundary, "lastFrameAcknowledged": !h.pending && h.readAck,
		"clientPrefaceBytes": len(http2.ClientPreface) - h.incoming.preface, "clientPrefaceUnstarted": unstarted,
		"protocolError": h.failed, "protocolErrors": protocolErrors, "incomingFrames": h.incoming.count, "outgoingFrames": h.outgoing.count}, err
}

// Framer completion can precede serve-loop acceptance, especially for HEADERS.
func (h *http2Retirement) frameRead(end int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.framerReadBytes = end
}
func (h *http2Retirement) frameProcessed(end int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.serverAckBytes = end
	h.pending = h.serverAckBytes != h.incomingBytes
	h.readAck = h.serverAckBytes == h.incomingBytes
}
