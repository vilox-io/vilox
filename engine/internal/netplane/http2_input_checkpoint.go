package netplane

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"sort"

	"dev.vilox/engine/internal/store"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
	h2server "golang.org/x/net/viloxhttp2server"
)

const http2LivePrefixContract = "go_http2_live_request_prefix_v2"

// A recording can inspect exact resets of admitted streams. No other request
// protocol error can be qualified by a matcher, and the transport verdict
// still retains all of these errors.
func recordingHTTP2ResetInventory(f http2RequestPrefixFacts, acknowledged int64) bool {
	if len(f.RequestProtocolErrors) == 0 {
		return len(f.RequestResets) == 0
	}
	if len(f.RequestProtocolErrors) != 1 || len(f.RequestResets) == 0 || f.RequestProtocolErrors[http2UnfinishedRequestReset] != len(f.RequestResets) {
		return false
	}
	unfinished := map[uint32]bool{}
	for _, stream := range f.UnfinishedStreams {
		unfinished[stream.StreamID] = !stream.RequestEndStream
	}
	seen := map[[2]uint32]bool{}
	for _, reset := range f.RequestResets {
		if reset.StreamID == 0 || reset.StreamID%2 == 0 || !unfinished[reset.StreamID] {
			return false
		}
		key := [2]uint32{reset.StreamID, 0}
		switch reset.Direction {
		case "client":
			key[1] = 1
			if reset.ClientEnd < int64(len(http2.ClientPreface)+13) || reset.ClientEnd > acknowledged {
				return false
			}
		case "server":
			if reset.ClientEnd != 0 {
				return false
			}
		default:
			return false
		}
		if seen[key] {
			return false
		}
		seen[key] = true
	}
	return true
}

func http2PeerResetsMatch(f http2RequestPrefixFacts, parsed map[uint32]http2RequestReset) bool {
	count := 0
	for _, reset := range f.RequestResets {
		if reset.Direction == "client" {
			if parsed[reset.StreamID] != reset {
				return false
			}
			count++
		}
	}
	return count == len(parsed)
}

type http2LiveRequestStream struct {
	HeadersStartOffset int64                         `json:"headersStartOffset"`
	HeadersReadTicket  uint64                        `json:"headersReadTicket"`
	StreamID           uint32                        `json:"streamId"`
	Origin             string                        `json:"origin"`
	Admission          store.NetworkRequestAdmission `json:"admission"`
	RequestEndStream   bool                          `json:"requestEndStream"`
	RequestSHA256      string                        `json:"requestSha256"`
}

type http2PrefixResolution struct {
	CheckpointID    string                `json:"checkpointId"`
	Client          inputCheckpointPrefix `json:"client"`
	Pending         http2PendingPrefix    `json:"pending"`
	ResolvedThrough int64                 `json:"resolvedThrough"`
}

type http2LiveRequestPrefixFacts struct {
	Resolutions              []http2PrefixResolution  `json:"resolutions"`
	Retained                 []byte                   `json:"retained"`
	ServerAckBytes           int64                    `json:"serverAckBytes"`
	FramerReadBytes          int64                    `json:"framerReadBytes"`
	Pending                  *http2PendingPrefix      `json:"pending,omitempty"`
	Contract                 string                   `json:"contract"`
	CheckpointID             string                   `json:"checkpointId"`
	DomainID                 string                   `json:"domainId"`
	Client                   inputCheckpointPrefix    `json:"client"`
	ParserReadTicket         uint64                   `json:"parserReadTicket"`
	TLSApplicationReadTicket uint64                   `json:"tlsApplicationReadTicket"`
	TLSWireReadTicket        uint64                   `json:"tlsWireReadTicket"`
	PlaintextReadTicket      uint64                   `json:"plaintextReadTicket"`
	Frames                   http2RequestPrefixFacts  `json:"frames"`
	RetainedComplete         bool                     `json:"retainedComplete"`
	ParsedSHA256             string                   `json:"parsedSha256"`
	AcknowledgedSHA256       string                   `json:"acknowledgedSha256"`
	Streams                  []http2LiveRequestStream `json:"streams"`
}

// Protected by http2Retirement.mu. The budgeted original byte prefix and
// original server tickets survive completed responses; the active-stream map
// alone deliberately drops those streams and cannot inventory a finite cut.
type http2LiveInputOwner struct {
	resolvedClaims map[string]bool
	claims         []http2PrefixResolution
	readOrigins    map[int64]uint64
	prefix         captureBuffer
	streams        []http2LiveRequestStream
	tickets        []*requestAdmissionTicket
	failure        string
	nextOrdinal    uint64
	rosterCharge   int
	cachedCharge   int
	cached         *http2LiveRequestPrefixFacts
}

func (h *http2LiveInputOwner) observe(raw []byte) {
	if h.failure == "" && !h.prefix.append(raw) {
		h.failure = "HTTP2_PREFIX_RETENTION_UNCONFIRMED"
		h.prefix.close()
	}
}

func (c *retiringTunnelHTTPConn) configureHTTP2Input(pool *captureMemory, workspace string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.http2.mu.Lock()
	defer c.http2.mu.Unlock()
	c.http2.live = &http2LiveInputOwner{resolvedClaims: map[string]bool{}, readOrigins: map[int64]uint64{}, prefix: captureBuffer{pool: pool, workspace: workspace}}
}

func (c *retiringTunnelHTTPConn) closeHTTP2Input() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.http2 == nil {
		return
	}
	c.http2.mu.Lock()
	defer c.http2.mu.Unlock()
	if h := c.http2.live; h != nil {
		h.prefix.close()
		h.prefix.pool.release(h.prefix.workspace, h.rosterCharge+h.cachedCharge)
		h.rosterCharge, h.cachedCharge = 0, 0
		h.failure = "HTTP2_PREFIX_OWNER_RETIRED"
		h.cached = nil
	}
}

// This callback runs in the real server's validated admission path, before
// scheduling. Stream identity never depends on handler arrival order. Upgrade
// stream 1 keeps its original HTTP/1 request context and ticket without a new
// H2 HEADERS admission; pushed/invalid requests never reach this callback.
func (c *retiringTunnelHTTPConn) http2RequestContext(r *http.Request, info h2server.RequestInfo) context.Context {
	if info.Origin == "upgrade" {
		return r.Context()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	h := c.http2
	h.mu.Lock()
	defer h.mu.Unlock()
	live := h.live
	if live == nil || c.inputDomainID == "" {
		return r.Context()
	}
	live.nextOrdinal++
	ordinal := live.nextOrdinal
	r = admitRequestPublication(r, c.inputDomainID, ordinal)
	ticket := requestPublicationAdmission(r)
	if info.Origin != "headers" || info.StreamID == 0 || info.StreamID%2 == 0 || live.failure != "" {
		live.failure = "HTTP2_ORIGINAL_STREAM_ADMISSION_UNCONFIRMED"
		return r.Context()
	}
	// Retention bounds the roster too: every admission needs an original frame
	// already retained. Once retention is lost no further proof roster grows.
	if len(live.streams) > 0 && live.streams[len(live.streams)-1].StreamID >= info.StreamID {
		live.failure = "HTTP2_ORIGINAL_STREAM_ADMISSION_CONFLICT"
		return r.Context()
	}
	if !live.prefix.pool.acquire(live.prefix.workspace, 512) {
		live.failure = "HTTP2_ADMISSION_RETENTION_UNCONFIRMED"
		return r.Context()
	}
	live.rosterCharge += 512
	d := sha256.New()
	if err := http1RequestAcknowledgment(r, d); err != nil {
		live.failure = err.Error()
		return r.Context()
	}
	originTicket := live.readOrigins[info.HeadersStartOffset]
	if info.HeadersStartOffset < int64(len(http2.ClientPreface)) || originTicket == 0 {
		live.failure = "HTTP2_REQUEST_ORIGIN_UNCONFIRMED"
		return r.Context()
	}
	ticket.admission.Protocol = "http2"
	ticket.admission.RequestSHA256 = hex.EncodeToString(d.Sum(nil))
	ticket.admission.HeadersStartOffset, ticket.admission.HeadersReadTicket = info.HeadersStartOffset, originTicket
	live.streams = append(live.streams, http2LiveRequestStream{HeadersStartOffset: info.HeadersStartOffset, HeadersReadTicket: originTicket, StreamID: info.StreamID, Origin: "http2_headers", Admission: ticket.facts(), RequestSHA256: hex.EncodeToString(d.Sum(nil))})
	endOffset, streamID, requestHash := info.HeadersEndOffset, info.StreamID, hex.EncodeToString(d.Sum(nil))
	ticket.http2Resolution = func() (*http2AdmissionResolution, func(), error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		if live.failure != "" || endOffset < info.HeadersStartOffset+9 || endOffset > int64(live.prefix.Len()) {
			return nil, func() {}, errors.New("HTTP2_ADMISSION_RESOLUTION_PREFIX_UNCONFIRMED")
		}
		needed := []http2PrefixResolution{}
		for _, claim := range live.claims {
			if !live.resolvedClaims[claim.CheckpointID] && endOffset >= claim.Pending.EndOffset {
				claim.ResolvedThrough = endOffset
				needed = append(needed, claim)
			}
		}
		if len(needed) == 0 {
			return nil, func() {}, nil
		}
		charge := int(endOffset) + 1024 + len(needed)*256
		if !live.prefix.pool.acquire(live.prefix.workspace, charge) {
			return nil, func() {}, errors.New("HTTP2_ADMISSION_RESOLUTION_MEMORY_BUDGET")
		}
		raw := append([]byte{}, live.prefix.Bytes()[:endOffset]...)
		sum := sha256.Sum256(raw)
		proof := &http2AdmissionResolution{Contract: "go_http2_original_admission_resolution_v1", DomainID: c.inputDomainID, Admission: ticket.facts(), StreamID: streamID, RequestSHA256: requestHash, Client: inputCheckpointPrefix{Bytes: endOffset, SHA256: hex.EncodeToString(sum[:])}, Retained: raw}
		proof.Claims = needed
		ticket.http2ResolutionCommitted = func() {
			h.mu.Lock()
			defer h.mu.Unlock()
			for _, claim := range needed {
				live.resolvedClaims[claim.CheckpointID] = true
			}
		}

		return proof, func() { live.prefix.pool.release(live.prefix.workspace, charge) }, nil
	}
	live.tickets = append(live.tickets, ticket)
	return r.Context()
}

// Both summaries are over stream identity and request END_STREAM only. Request
// metadata SHA belongs to the real server hook; it is never used to pair streams.
func http2StreamInventorySHA(streams []http2LiveRequestStream) string {
	d := sha256.New()
	var b [5]byte
	for _, s := range streams {
		binary.BigEndian.PutUint32(b[:4], s.StreamID)
		b[4] = 0
		if s.RequestEndStream {
			b[4] = 1
		}
		_, _ = d.Write(b[:])
	}
	return hex.EncodeToString(d.Sum(nil))
}

type http2CheckpointError struct {
	code, detail string
}

func (e *http2CheckpointError) Error() string { return e.code }

// Caller holds c.mu and, when h is supplied, h.mu. These are the actual
// rejected observations. Keep them on the error for the source event without
// including any retained bytes, headers, request metadata or credentials.
func (c *retiringTunnelHTTPConn) http2CheckpointRejection(cut inputCheckpointCut, family, reason string, h *http2Retirement, tlsAck *tlsApplicationPrefixAck) error {
	detail := fmt.Sprintf("reason=%s checkpoint=%s domain=%s owner=%s parserRead=%d cutBytes=%d applicationBytes=%d protocolBytes=%d closing=%t localClose=%t contextEnded=%t readError=%t hasHTTP2=%t hasHTTP1=%t upgradeReplay=%t ingressGate=%t",
		reason, cut.CheckpointID, cut.SourceID, c.inputDomainID, c.activeParserRead, cut.HostWire.Bytes, c.result.applicationReadBytes, c.result.protocolReadBytes,
		c.closing, c.localCloseStarted, c.ctx.Err() != nil, errors.Join(c.result.applicationReadErr, c.result.httpHijackReadErr) != nil,
		c.http2 != nil, c.http1 != nil, c.http2Replay != nil, c.http2Gate != nil)
	if h != nil {
		detail += fmt.Sprintf(" incomingBytes=%d frames=%d prefaceRemaining=%d frameHeaderBytes=%d framePayloadRemaining=%d continuation=%d framePending=%t frameAck=%t framerBytes=%d serverAckBytes=%d admitted=%d completed=%d accountingIncomplete=%t requestErrors=%v",
			h.incomingBytes, h.incoming.count, h.incoming.preface, h.incoming.used, h.incoming.left, h.incoming.continuation, h.pending, h.readAck, h.framerReadBytes, h.serverAckBytes, h.admittedRequests, h.completedRequests, h.requestAccountingIncomplete, h.requestErrors)
		if live := h.live; live != nil {
			detail += fmt.Sprintf(" retainedBytes=%d hookStreams=%d tickets=%d retentionFailure=%s", live.prefix.Len(), len(live.streams), len(live.tickets), live.failure)
		}
	}
	if tlsAck != nil {
		detail += fmt.Sprintf(" tlsStatus=%s tlsReason=%s tlsParserRead=%d tlsApplicationRead=%d tlsWireRead=%d tlsApplicationBytes=%d tlsWireBytes=%d tlsHeaderDemand=%t tlsTerminal=%t tlsParked=%t",
			tlsAck.Status, tlsAck.Reason, tlsAck.ParserRead, tlsAck.ApplicationRead, tlsAck.WireRead, tlsAck.Application.Bytes, tlsAck.Wire.Bytes, tlsAck.NextHeaderDemand, tlsAck.TerminalInput, tlsAck.Parked)
	}
	return &http2CheckpointError{code: "HTTP2_LIVE_PREFIX_" + family, detail: detail}
}

func (c *retiringTunnelHTTPConn) checkpointHTTP2Admissions(ctx context.Context, cut inputCheckpointCut, tlsAck *tlsApplicationPrefixAck) (*http2LiveRequestPrefixFacts, []store.NetworkRequestAdmission, []*requestAdmissionTicket, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.inputDomainID != cut.SourceID || cut.CheckpointID == "" || c.closing || c.localCloseStarted || c.ctx.Err() != nil || c.http2 == nil || c.http1 != nil || c.http2Replay != nil || c.http2Gate != nil || c.activeParserRead == 0 || errors.Join(c.result.applicationReadErr, c.result.httpHijackReadErr) != nil {
		return nil, nil, nil, c.http2CheckpointRejection(cut, "OWNER", "original_read_owner", nil, tlsAck)
	}
	// terminal snapshots are still actual observations, including response facts.
	// Only request-frontier equality is required by later live revalidation.
	_, terminal, _ := c.http2.terminal()
	frames, ok := terminal["requestPrefix"].(http2RequestPrefixFacts)
	if !ok {
		return nil, nil, nil, c.http2CheckpointRejection(cut, "FRAME", "request_inventory_missing", nil, tlsAck)
	}
	h := c.http2
	h.mu.Lock()
	defer h.mu.Unlock()
	live := h.live
	if live == nil || live.failure != "" || h.incomingBytes != int64(live.prefix.Len()) {
		family := "RETENTION"
		if live != nil && (live.failure == "HTTP2_ORIGINAL_STREAM_ADMISSION_UNCONFIRMED" || live.failure == "HTTP2_ORIGINAL_STREAM_ADMISSION_CONFLICT") {
			family = "TICKET"
		}
		return nil, nil, nil, c.http2CheckpointRejection(cut, family, "original_retained_prefix", h, tlsAck)
	}
	if h.upgrade != nil {
		return nil, nil, nil, c.http2CheckpointRejection(cut, "OWNER", "upgrade_has_independent_contract", h, tlsAck)
	}
	if !recordingHTTP2ResetInventory(frames, h.serverAckBytes) || h.requestAccountingIncomplete || c.result.applicationReadBytes != h.incomingBytes || c.result.protocolReadBytes != h.incomingBytes {
		return nil, nil, nil, c.http2CheckpointRejection(cut, "FRAME", "acknowledged_frame_frontier", h, tlsAck)
	}
	if len(live.tickets) != len(live.streams) {
		return nil, nil, nil, c.http2CheckpointRejection(cut, "TICKET", "original_hook_inventory", h, tlsAck)
	}
	client := inputCheckpointPrefix{Bytes: h.incomingBytes, SHA256: hex.EncodeToString(h.incomingDigest.Sum(nil))}
	facts := &http2LiveRequestPrefixFacts{Retained: live.prefix.Bytes(), ServerAckBytes: h.serverAckBytes, FramerReadBytes: h.framerReadBytes, Contract: http2LivePrefixContract, CheckpointID: cut.CheckpointID, DomainID: cut.SourceID, Client: client, ParserReadTicket: c.activeParserRead, Frames: frames, RetainedComplete: true, Streams: append([]http2LiveRequestStream{}, live.streams...)}
	if tlsAck != nil {
		// The verified native cut also bounds a header Read already in flight.
		// Parked only describes a later Read entering our local lease gate;
		// it is not required by the TLS owner's acknowledged prefix contract.
		if !recordingTLSApplicationPrefix(tlsAck, cut) || tlsAck.TerminalInput || tlsAck.ParserRead != c.activeParserRead || tlsAck.Application != client || tlsAck.ApplicationReader != "http" {
			return nil, nil, nil, c.http2CheckpointRejection(cut, "TLS", "original_application_demand", h, tlsAck)
		}
		facts.TLSApplicationReadTicket, facts.TLSWireReadTicket = tlsAck.ApplicationRead, tlsAck.WireRead
	} else {
		if tlsCheckpointOwner(c.Conn) != nil || client != cut.HostWire {
			return nil, nil, nil, c.http2CheckpointRejection(cut, "OWNER", "plaintext_input_domain", h, nil)
		}
		facts.PlaintextReadTicket = c.activeParserRead
	}
	pending, parsed, origins, resets, err := parseHTTP2FrozenPrefix(facts.Retained, facts.ServerAckBytes, facts.FramerReadBytes)
	facts.Pending = pending
	for _, claim := range live.claims {
		if h.serverAckBytes >= claim.Pending.EndOffset {
			claim.ResolvedThrough = h.serverAckBytes
			facts.Resolutions = append(facts.Resolutions, claim)
		}
	}
	if err != nil {
		// Preserve the parser's rejection family without printing its possible
		// header or HPACK payload text into an operation error.
		reason := fmt.Sprintf("finite_framer_rejected_%T", err)
		switch err.Error() {
		case "HTTP2_PREFIX_ACK_RANGE", "HTTP2_PREFACE_ACK_RANGE", "HTTP2_ORIGINAL_ACK_NOT_SEMANTIC_BOUNDARY", "HTTP2_FINITE_ORIGINAL_FRAMER_REJECTED",
			"HTTP2_LIVE_PREFACE_INCOMPLETE", "HTTP2_LIVE_HEADERS_INCOMPLETE", "HTTP2_LIVE_STREAM_ORDER_UNCONFIRMED", "HTTP2_LIVE_TRAILER_INCOMPLETE", "HTTP2_LIVE_BODY_UNCONFIRMED", "HTTP2_LIVE_REQUEST_RESET", "HTTP2_LIVE_PUSH_UNCONFIRMED":
			reason = err.Error()
		}
		return nil, nil, nil, c.http2CheckpointRejection(cut, "FRAME", reason, h, tlsAck)
	}
	if !http2PeerResetsMatch(frames, resets) {
		return nil, nil, nil, c.http2CheckpointRejection(cut, "FRAME", "original_reset_inventory", h, tlsAck)
	}
	if len(parsed) != len(facts.Streams) {
		return nil, nil, nil, c.http2CheckpointRejection(cut, "TICKET", "parsed_stream_inventory", h, tlsAck)
	}
	var admissions []store.NetworkRequestAdmission
	var completed int64
	for i := range facts.Streams {
		s := &facts.Streams[i]
		ended, exists := parsed[s.StreamID]
		if !exists || s.HeadersStartOffset != origins[s.StreamID] || s.HeadersReadTicket == 0 || s.Admission != live.tickets[i].facts() {
			return nil, nil, nil, c.http2CheckpointRejection(cut, "TICKET", "original_stream_ticket", h, tlsAck)
		}
		// The IO observer retains unfinished streams even after their response
		// ends. A fully retired pair may leave its active map only after the
		// request's real END_STREAM, never because a snapshot wants completion.
		if active, present := h.streams[s.StreamID]; present && active.requestEnd != ended || !present && !ended {
			return nil, nil, nil, c.http2CheckpointRejection(cut, "FRAME", "stream_end_observer_mismatch", h, tlsAck)
		}
		s.RequestEndStream = ended
		if ended {
			completed++
		}
		admissions = append(admissions, s.Admission)
	}
	if facts.Pending == nil && (h.completedRequests != completed || frames.CompletedRequestStreams != completed || frames.UnfinishedRequestStreams != len(facts.Streams)-int(completed)) {
		return nil, nil, nil, c.http2CheckpointRejection(cut, "FRAME", "stream_end_counts", h, tlsAck)
	}
	parsedStreams := make([]http2LiveRequestStream, 0, len(parsed))
	for id, end := range parsed {
		parsedStreams = append(parsedStreams, http2LiveRequestStream{StreamID: id, RequestEndStream: end})
	}
	sort.Slice(parsedStreams, func(i, j int) bool { return parsedStreams[i].StreamID < parsedStreams[j].StreamID })
	facts.ParsedSHA256 = http2StreamInventorySHA(parsedStreams)
	facts.AcknowledgedSHA256 = http2StreamInventorySHA(facts.Streams)
	if cached := live.cached; cached != nil && cached.CheckpointID == cut.CheckpointID {
		if !sameHTTP2RequestFrontier(*cached, *facts) {
			return nil, nil, nil, c.http2CheckpointRejection(cut, "FRAME", "held_request_frontier_changed", h, tlsAck)
		}
		copy := *cached
		facts = &copy
	} else {
		pages, _ := ctx.Value(hostCaptureReceiptPagesKey{}).(*hostCaptureReceiptPages)
		claimCharge := 0
		if facts.Pending != nil {
			claimCharge = 256
		}
		if !acquireRecordingMemory(live.prefix.pool, live.prefix.workspace, len(facts.Retained)+claimCharge, pages) {
			return nil, nil, nil, errors.New("HTTP2_FROZEN_PREFIX_MEMORY_BUDGET")
		}
		if facts.Pending != nil {
			live.rosterCharge += claimCharge
			live.claims = append(live.claims, http2PrefixResolution{CheckpointID: cut.CheckpointID, Client: facts.Client, Pending: *facts.Pending})
		}
		facts.Retained = append([]byte{}, facts.Retained...)
		live.prefix.pool.release(live.prefix.workspace, live.cachedCharge)
		live.cachedCharge = len(facts.Retained)
		saved := *facts
		live.cached = &saved
	}
	return facts, admissions, append([]*requestAdmissionTicket{}, live.tickets...), nil
}

func sameHTTP2RequestFrontier(a, b http2LiveRequestPrefixFacts) bool {
	// Responses may complete while native input is held. Their original snapshot
	// remains in the receipt; it cannot be relabelled as a later request frontier.
	af, bf := a.Frames, b.Frames
	a.Frames = http2RequestPrefixFacts{}
	b.Frames = http2RequestPrefixFacts{}
	return reflect.DeepEqual(a, b) && af.ClientBytes == bf.ClientBytes && af.ClientSHA256 == bf.ClientSHA256 && af.ClientFrameBoundary == bf.ClientFrameBoundary && af.LastFrameAcknowledged == bf.LastFrameAcknowledged && af.AdmittedRequestStreams == bf.AdmittedRequestStreams && af.CompletedRequestStreams == bf.CompletedRequestStreams && af.UnfinishedRequestStreams == bf.UnfinishedRequestStreams && reflect.DeepEqual(af.RequestProtocolErrors, bf.RequestProtocolErrors) && reflect.DeepEqual(af.RequestResets, bf.RequestResets)
}

func verifyHTTP2LivePrefix(cut inputCheckpointCut, live liveInputCheckpointFacts) bool {
	h := live.HTTP2
	if h == nil || live.Status != "acknowledged" || live.Reason != "" || live.DomainID != cut.SourceID || live.HTTP1 != nil || live.HTTP2Unstarted != nil || live.EmptyApplicationPrefix || live.TerminalInput || h.Contract != http2LivePrefixContract || h.CheckpointID != cut.CheckpointID || h.DomainID != cut.SourceID || h.ParserReadTicket == 0 || !h.RetainedComplete || h.Client.Bytes <= 0 || !validLowerSHA256(h.Client.SHA256) || len(h.Streams) != len(live.Admissions) {
		return false
	}
	if live.TLS != nil {
		a := live.TLS
		if live.Plaintext != nil || !recordingTLSApplicationPrefix(a, cut) || a.TerminalInput || a.ApplicationReader != "http" || a.Application != h.Client || a.ParserRead != h.ParserReadTicket || a.ApplicationRead != h.TLSApplicationReadTicket || a.WireRead != h.TLSWireReadTicket || h.PlaintextReadTicket != 0 {
			return false
		}
	} else if live.Plaintext == nil || *live.Plaintext != cut.HostWire || h.Client != cut.HostWire || h.PlaintextReadTicket != h.ParserReadTicket || h.TLSApplicationReadTicket != 0 || h.TLSWireReadTicket != 0 {
		return false
	}
	return verifyHTTP2FrozenInventory(h, live.Admissions)
}

func verifyHTTP2RequestInventory(domain string, client inputCheckpointPrefix, f http2RequestPrefixFacts, streams []http2LiveRequestStream, parsedSHA, acknowledgedSHA string, admissions []store.NetworkRequestAdmission) bool {
	// A fully parsed preface and control frames may contain no requests.
	// The byte ACK, frame boundary, counts and both inventory digests below
	// are still required; a missing or partially parsed inventory cannot pass.
	if len(streams) != len(admissions) {
		return false
	}
	if f.Producer != "go_http2_client_request_prefix_v2" || f.ClientBytes != client.Bytes || f.ClientSHA256 != client.SHA256 || f.ClientPrefaceBytes != len(http2.ClientPreface) || f.IncomingFrames == 0 || !f.ClientFrameBoundary || !f.LastFrameAcknowledged || !f.StreamFactsComplete || !recordingHTTP2ResetInventory(f, client.Bytes) || f.UpgradeRequest != nil || f.AdmittedRequestStreams != int64(len(streams)) {
		return false
	}
	seen := map[string]bool{}
	streamEnds := map[uint32]bool{}
	var completed int64
	var last uint32
	for i, s := range streams {
		if s.Admission.Protocol != "http2" || s.HeadersStartOffset < int64(len(http2.ClientPreface)) || s.HeadersStartOffset >= client.Bytes || s.HeadersReadTicket == 0 || s.Admission.HeadersStartOffset != s.HeadersStartOffset || s.Admission.HeadersReadTicket != s.HeadersReadTicket || s.Admission.RequestSHA256 != s.RequestSHA256 {
			return false
		}
		if s.StreamID <= last || s.StreamID%2 == 0 || s.Origin != "http2_headers" || !validLowerSHA256(s.RequestSHA256) || s.Admission.DomainID != domain || s.Admission.Ordinal != uint64(i+1) || s.Admission.FlowID == "" || seen[s.Admission.FlowID] || s.Admission != admissions[i] {
			return false
		}
		last = s.StreamID
		seen[s.Admission.FlowID] = true
		streamEnds[s.StreamID] = s.RequestEndStream
		if s.RequestEndStream {
			completed++
		}
	}
	if f.CompletedRequestStreams != completed || f.UnfinishedRequestStreams != len(streams)-int(completed) {
		return false
	}
	unfinishedSeen := map[uint32]bool{}
	unfinishedRequests, unfinishedResponses := 0, 0
	for _, s := range f.UnfinishedStreams {
		ended, exists := streamEnds[s.StreamID]
		if !exists || unfinishedSeen[s.StreamID] || ended != s.RequestEndStream || s.RequestEndStream && s.ResponseEndStream {
			return false
		}
		unfinishedSeen[s.StreamID] = true
		if !s.RequestEndStream {
			unfinishedRequests++
		}
		if !s.ResponseEndStream {
			unfinishedResponses++
		}
	}
	if unfinishedRequests != f.UnfinishedRequestStreams || unfinishedResponses != f.UnfinishedResponseStreams {
		return false
	}
	return last == f.LastAdmittedStreamID && validLowerSHA256(parsedSHA) && parsedSHA == http2StreamInventorySHA(streams) && acknowledgedSHA == parsedSHA
}

// Retired facts retain the real stream inventory without inventing a future
// checkpoint or requiring a still-live parser Read after the owner joined.
type http2RetiredRequestPrefixFacts struct {
	ServerAckBytes     int64                    `json:"serverAckBytes"`
	Resolutions        []http2PrefixResolution  `json:"resolutions"`
	Contract           string                   `json:"contract"`
	DomainID           string                   `json:"domainId"`
	Client             inputCheckpointPrefix    `json:"client"`
	Frames             http2RequestPrefixFacts  `json:"frames"`
	RetainedComplete   bool                     `json:"retainedComplete"`
	PrefaceUnstarted   bool                     `json:"prefaceUnstarted"`
	ParsedSHA256       string                   `json:"parsedSha256"`
	AcknowledgedSHA256 string                   `json:"acknowledgedSha256"`
	Streams            []http2LiveRequestStream `json:"streams"`
}

type http2TerminalContinuation struct {
	CheckpointID string                         `json:"checkpointId"`
	Prior        inputCheckpointPrefix          `json:"prior"`
	Final        http2RetiredRequestPrefixFacts `json:"final"`
}

// The original parser can join its last checkpoint to a complete terminal
// request inventory even when the response side could not retire cleanly.
// This records no claim about TLS or wire delivery; those owners verify it
// independently before using the continuation.
func (c *retiringTunnelHTTPConn) freezeHTTP2TerminalContinuation() *http2TerminalContinuation {
	final, _ := c.retiredHTTP2Prefix()
	if final == nil {
		return nil
	}
	c.http2.mu.Lock()
	defer c.http2.mu.Unlock()
	live := c.http2.live
	prior := live.cached
	if prior == nil || prior.CheckpointID == "" || prior.DomainID != final.DomainID ||
		int64(len(prior.Retained)) != prior.Client.Bytes ||
		len(prior.Retained) > live.prefix.Len() ||
		!bytes.Equal(prior.Retained, live.prefix.Bytes()[:len(prior.Retained)]) {
		return nil
	}
	return &http2TerminalContinuation{CheckpointID: prior.CheckpointID, Prior: prior.Client, Final: *final}
}

func (c *retiringTunnelHTTPConn) retiredHTTP2Prefix() (*http2RetiredRequestPrefixFacts, []*requestAdmissionTicket) {
	_, terminal, _ := c.http2.terminal()
	frames := terminal["requestPrefix"].(http2RequestPrefixFacts)
	h := c.http2
	h.mu.Lock()
	defer h.mu.Unlock()
	live := h.live
	if live == nil || live.failure != "" || h.upgrade != nil || c.http1 != nil || c.http2Replay != nil || c.http2Gate != nil || h.requestAccountingIncomplete || !recordingHTTP2ResetInventory(frames, h.serverAckBytes) || h.incomingBytes != int64(live.prefix.Len()) || h.incomingBytes != c.result.protocolReadBytes || h.incomingBytes != c.result.applicationReadBytes {
		return nil, nil
	}
	p := &http2RetiredRequestPrefixFacts{ServerAckBytes: h.serverAckBytes, Contract: "go_http2_retired_request_prefix_v2", DomainID: c.inputDomainID, Client: checkpointPrefix(h.incomingBytes, h.incomingDigest), Frames: frames, RetainedComplete: true, Streams: append([]http2LiveRequestStream{}, live.streams...)}
	for _, claim := range live.claims {
		if h.serverAckBytes >= claim.Pending.EndOffset {
			claim.ResolvedThrough = h.serverAckBytes
			p.Resolutions = append(p.Resolutions, claim)
		}
	}
	if h.incomingBytes == 0 {
		p.PrefaceUnstarted = h.incoming.preface == len(http2.ClientPreface) && h.incoming.used == 0 && h.incoming.left == 0 && h.incoming.continuation == 0 && h.incoming.count == 0 && !h.pending && !h.readAck && len(h.streams) == 0 && h.admittedRequests == 0 && h.completedRequests == 0 && len(live.streams) == 0 && len(live.tickets) == 0
		if !verifyHTTP2RetiredPrefix(p, nil) {
			return nil, nil
		}
		return p, nil
	}
	if h.incoming.preface != 0 || h.incoming.used != 0 || h.incoming.left != 0 || h.incoming.continuation != 0 || h.pending || !h.readAck || len(live.streams) != len(live.tickets) {
		return nil, nil
	}
	pending, parsed, origins, resets, err := parseHTTP2FrozenPrefix(live.prefix.Bytes(), h.serverAckBytes, h.framerReadBytes)
	if err != nil || pending != nil || !http2PeerResetsMatch(frames, resets) || len(parsed) != len(p.Streams) {
		return nil, nil
	}
	admissions := make([]store.NetworkRequestAdmission, 0, len(p.Streams))
	for i := range p.Streams {
		s := &p.Streams[i]
		ended, ok := parsed[s.StreamID]
		if !ok || s.HeadersStartOffset != origins[s.StreamID] || s.Admission != live.tickets[i].facts() {
			return nil, nil
		}
		if active, present := h.streams[s.StreamID]; present && active.requestEnd != ended || !present && !ended {
			return nil, nil
		}
		s.RequestEndStream = ended
		admissions = append(admissions, s.Admission)
	}
	parsedStreams := make([]http2LiveRequestStream, 0, len(parsed))
	for id, ended := range parsed {
		parsedStreams = append(parsedStreams, http2LiveRequestStream{StreamID: id, RequestEndStream: ended})
	}
	sort.Slice(parsedStreams, func(i, j int) bool { return parsedStreams[i].StreamID < parsedStreams[j].StreamID })
	p.ParsedSHA256, p.AcknowledgedSHA256 = http2StreamInventorySHA(parsedStreams), http2StreamInventorySHA(p.Streams)
	if !verifyHTTP2RetiredPrefix(p, admissions) {
		return nil, nil
	}
	return p, append([]*requestAdmissionTicket{}, live.tickets...)
}

func verifyHTTP2RetiredPrefix(p *http2RetiredRequestPrefixFacts, admissions []store.NetworkRequestAdmission) bool {
	if p == nil || p.Contract != "go_http2_retired_request_prefix_v2" || p.DomainID == "" || !p.RetainedComplete {
		return false
	}
	if p.PrefaceUnstarted {
		f := p.Frames
		return p.Client == (inputCheckpointPrefix{Bytes: 0, SHA256: hex.EncodeToString(sha256.New().Sum(nil))}) && f.Producer == "go_http2_client_request_prefix_v2" && f.ClientBytes == 0 && f.ClientSHA256 == p.Client.SHA256 && f.ClientPrefaceBytes == 0 && f.IncomingFrames == 0 && f.AdmittedRequestStreams == 0 && f.CompletedRequestStreams == 0 && f.UnfinishedRequestStreams == 0 && f.UnfinishedResponseStreams == 0 && f.LastAdmittedStreamID == 0 && f.StreamFactsComplete && len(f.RequestProtocolErrors) == 0 && len(f.RequestResets) == 0 && f.UpgradeRequest == nil && len(f.UnfinishedStreams) == 0 && len(p.Streams) == 0 && len(admissions) == 0
	}
	if p.Client.Bytes <= int64(len(http2.ClientPreface)) || !validLowerSHA256(p.Client.SHA256) {
		return false
	}
	if p.ServerAckBytes != p.Client.Bytes {
		return false
	}
	return verifyHTTP2RequestInventory(p.DomainID, p.Client, p.Frames, p.Streams, p.ParsedSHA256, p.AcknowledgedSHA256, admissions)
}

// This boundary belongs only to retained original bytes, never to source EOF.
var errHTTP2FinitePrefixBoundary = errors.New("HTTP2_RETAINED_PREFIX_BOUNDARY")

type http2FiniteReader struct {
	raw    []byte
	offset int
}

func (r *http2FiniteReader) Read(b []byte) (int, error) {
	if r.offset == len(r.raw) {
		return 0, errHTTP2FinitePrefixBoundary
	}
	n := copy(b, r.raw[r.offset:])
	r.offset += n
	return n, nil
}

type http2PendingPrefix struct {
	Contract               string `json:"contract"`
	State                  string `json:"state"`
	FrameStartOffset       int64  `json:"frameStartOffset"`
	FrameHeaderBytes       int    `json:"frameHeaderBytes"`
	FramePayloadRemaining  uint32 `json:"framePayloadRemaining"`
	ContinuationStreamID   uint32 `json:"continuationStreamId"`
	HeaderBlockStartOffset int64  `json:"headerBlockStartOffset"`
	StartOffset            int64  `json:"startOffset"`
	EndOffset              int64  `json:"endOffset"`
	SHA256                 string `json:"sha256"`
}

// The independent parser receives only retained bytes and the same HPACK
// implementation as the server. The finite reader cannot fetch a future tail.
func parseHTTP2FrozenPrefix(raw []byte, served, framed int64) (*http2PendingPrefix, map[uint32]bool, map[uint32]int64, map[uint32]http2RequestReset, error) {
	streams, origins := map[uint32]bool{}, map[uint32]int64{}
	resets := map[uint32]http2RequestReset{}
	if served < 0 || framed < served || framed > int64(len(raw)) {
		return nil, nil, nil, nil, errors.New("HTTP2_PREFIX_ACK_RANGE")
	}
	preface := []byte(http2.ClientPreface)
	n := min(len(raw), len(preface))
	if !bytes.Equal(raw[:n], preface[:n]) {
		return nil, nil, nil, nil, errors.New("HTTP2_LIVE_PREFACE_INCOMPLETE")
	}
	var pending *http2PendingPrefix
	if served != int64(len(raw)) {
		sum := sha256.Sum256(raw[served:])
		pending = &http2PendingPrefix{Contract: "go_http2_pending_parser_prefix_v1", State: "preface", StartOffset: served, EndOffset: int64(len(raw)), SHA256: hex.EncodeToString(sum[:])}
		if len(raw) >= len(preface) {
			pending.State = "server_ack"
			for offset := len(preface); offset < len(raw); {
				pending.FrameStartOffset = int64(offset)
				pending.FrameHeaderBytes = min(9, len(raw)-offset)
				if pending.FrameHeaderBytes < 9 {
					pending.State = "frame_header"
					break
				}
				header := raw[offset : offset+9]
				length := int(header[0])<<16 | int(header[1])<<8 | int(header[2])
				if length > len(raw)-offset-9 {
					pending.State = "frame_payload"
					pending.FramePayloadRemaining = uint32(length - (len(raw) - offset - 9))
					break
				}
				kind, flags, id := header[3], header[4], binary.BigEndian.Uint32(header[5:])&0x7fffffff
				if kind == 1 && flags&4 == 0 {
					pending.ContinuationStreamID = id
					pending.HeaderBlockStartOffset = int64(offset)
				}
				if kind == 9 && flags&4 != 0 {
					pending.ContinuationStreamID = 0
					pending.HeaderBlockStartOffset = 0
				}
				offset += 9 + length
			}
			if pending.State == "server_ack" && pending.ContinuationStreamID != 0 {
				pending.State = "continuation"
			}
		}
	}
	if len(raw) < len(preface) {
		if served != 0 || framed != 0 {
			return nil, nil, nil, nil, errors.New("HTTP2_PREFACE_ACK_RANGE")
		}
		return pending, streams, origins, resets, nil
	}
	source := &http2FiniteReader{raw: raw[len(preface):]}
	fr := h2server.NewFramer(nil, source)
	fr.ReadMetaHeaders = hpack.NewDecoder(4096, nil)
	fr.SetMaxReadFrameSize(1 << 20)
	var highest uint32
	lastServed, lastFramed := int64(0), int64(0)
	for {
		frame, err := fr.ReadFrame()
		if err != nil {
			if !errors.Is(err, errHTTP2FinitePrefixBoundary) {
				return nil, nil, nil, nil, errors.New("HTTP2_FINITE_ORIGINAL_FRAMER_REJECTED")
			}
			break
		}
		end := int64(len(preface)) + fr.InputOffset()
		if end <= framed {
			lastFramed = end
		}
		if end > served {
			continue
		}
		lastServed = end
		switch f := frame.(type) {
		case *h2server.MetaHeadersFrame:
			if f.Truncated || f.StreamID == 0 || f.StreamID%2 == 0 {
				return nil, nil, nil, nil, errors.New("HTTP2_LIVE_HEADERS_INCOMPLETE")
			}
			ended, exists := streams[f.StreamID]
			if !exists {
				if f.StreamID <= highest || f.PseudoValue("method") == "" {
					return nil, nil, nil, nil, errors.New("HTTP2_LIVE_STREAM_ORDER_UNCONFIRMED")
				}
				highest = f.StreamID
				origins[f.StreamID] = int64(len(preface)) + f.StartOffset
			} else if ended || resets[f.StreamID].StreamID != 0 || len(f.PseudoFields()) != 0 || !f.StreamEnded() {
				return nil, nil, nil, nil, errors.New("HTTP2_LIVE_TRAILER_INCOMPLETE")
			}
			streams[f.StreamID] = f.StreamEnded()
		case *h2server.DataFrame:
			ended, exists := streams[f.StreamID]
			if !exists || ended || resets[f.StreamID].StreamID != 0 {
				return nil, nil, nil, nil, errors.New("HTTP2_LIVE_BODY_UNCONFIRMED")
			}
			if f.StreamEnded() {
				streams[f.StreamID] = true
			}
		case *h2server.RSTStreamFrame:
			ended, exists := streams[f.StreamID]
			if !exists || resets[f.StreamID].StreamID != 0 {
				return nil, nil, nil, nil, errors.New("HTTP2_LIVE_REQUEST_RESET")
			}
			if !ended {
				resets[f.StreamID] = http2RequestReset{StreamID: f.StreamID, Code: uint32(f.ErrCode), Direction: "client", ClientEnd: end}
			}
		case *h2server.PushPromiseFrame:
			return nil, nil, nil, nil, errors.New("HTTP2_LIVE_PUSH_UNCONFIRMED")
		}
	}
	if served != lastServed || framed != lastFramed {
		return nil, nil, nil, nil, errors.New("HTTP2_ORIGINAL_ACK_NOT_SEMANTIC_BOUNDARY")
	}
	return pending, streams, origins, resets, nil
}

func verifyHTTP2FrozenInventory(h *http2LiveRequestPrefixFacts, admissions []store.NetworkRequestAdmission) bool {
	if !verifyHTTP2FrozenFraming(h) {
		return false
	}
	if h.Client.Bytes != int64(len(h.Retained)) {
		return false
	}
	sum := sha256.Sum256(h.Retained)
	if h.Client.SHA256 != hex.EncodeToString(sum[:]) || h.Frames.ClientBytes != h.Client.Bytes || h.Frames.ClientSHA256 != h.Client.SHA256 || !recordingHTTP2ResetInventory(h.Frames, h.ServerAckBytes) || !h.Frames.StreamFactsComplete || h.Frames.UpgradeRequest != nil {
		return false
	}
	pending, parsed, origins, resets, err := parseHTTP2FrozenPrefix(h.Retained, h.ServerAckBytes, h.FramerReadBytes)
	if err != nil || !http2PeerResetsMatch(h.Frames, resets) || !reflect.DeepEqual(pending, h.Pending) || len(parsed) != len(h.Streams) || len(admissions) != len(h.Streams) {
		return false
	}
	var previous uint32
	seen := map[string]bool{}
	for i, s := range h.Streams {
		ended, ok := parsed[s.StreamID]
		if !ok || s.Admission.Protocol != "http2" || s.Admission.RequestSHA256 != s.RequestSHA256 || s.Admission.HeadersStartOffset != s.HeadersStartOffset || s.Admission.HeadersReadTicket != s.HeadersReadTicket || ended != s.RequestEndStream || s.HeadersStartOffset != origins[s.StreamID] || s.HeadersReadTicket == 0 || s.StreamID <= previous || s.Origin != "http2_headers" || s.Admission.DomainID != h.DomainID || s.Admission.Ordinal != uint64(i+1) || s.Admission.FlowID == "" || seen[s.Admission.FlowID] || s.Admission != admissions[i] || !validLowerSHA256(s.RequestSHA256) {
			return false
		}
		previous = s.StreamID
		seen[s.Admission.FlowID] = true
	}
	return h.ParsedSHA256 == http2StreamInventorySHA(h.Streams) && h.AcknowledgedSHA256 == h.ParsedSHA256
}

// A later original validated request publishes this evidence with its immutable
// source. It resolves an old byte obligation without rewriting the old cut.
type http2AdmissionResolution struct {
	Contract      string                        `json:"contract"`
	DomainID      string                        `json:"domainId"`
	Admission     store.NetworkRequestAdmission `json:"admission"`
	StreamID      uint32                        `json:"streamId"`
	RequestSHA256 string                        `json:"requestSha256"`
	Client        inputCheckpointPrefix         `json:"client"`
	Retained      []byte                        `json:"retained"`
	Claims        []http2PrefixResolution       `json:"claims"`
}

func verifyHTTP2AdmissionResolution(proof http2AdmissionResolution, admission store.NetworkRequestAdmission) bool {
	if proof.Contract != "go_http2_original_admission_resolution_v1" || proof.DomainID != admission.DomainID || proof.Admission != admission || admission.Protocol != "http2" || admission.HeadersReadTicket == 0 || proof.RequestSHA256 != admission.RequestSHA256 || !validLowerSHA256(proof.RequestSHA256) || proof.Client.Bytes != int64(len(proof.Retained)) {
		return false
	}
	sum := sha256.Sum256(proof.Retained)
	if proof.Client.SHA256 != hex.EncodeToString(sum[:]) {
		return false
	}
	pending, streams, origins, _, err := parseHTTP2FrozenPrefix(proof.Retained, proof.Client.Bytes, proof.Client.Bytes)
	_, exists := streams[proof.StreamID]
	return err == nil && pending == nil && exists && origins[proof.StreamID] == admission.HeadersStartOffset
}
func (n *Netplane) readHTTP2AdmissionResolution(ctx context.Context, workspace string, source store.NetworkFlowSource) (*http2AdmissionResolution, string, func(), error) {
	if source.Admission == nil || source.HTTP2OriginEvidenceRef == "" {
		return nil, "", func() {}, nil
	}
	raw, item, release, err := n.Evidence.ReadOwned(ctx, source.HTTP2OriginEvidenceRef, workspace)
	if err != nil {
		return nil, "", func() {}, err
	}
	var proof http2AdmissionResolution
	if item.Kind != "network_http2_original_admission_resolution" || json.Unmarshal(raw, &proof) != nil || !verifyHTTP2AdmissionResolution(proof, *source.Admission) {
		release()
		return nil, "", func() {}, errors.New("HTTP2_ORIGINAL_ADMISSION_RESOLUTION_INVALID")
	}
	return &proof, item.EvidenceID, release, nil
}

// Verify physical frame facts independently from semantic server admission.
func verifyHTTP2FrozenFraming(h *http2LiveRequestPrefixFacts) bool {
	raw := h.Retained
	preface := len(http2.ClientPreface)
	if h.Frames.ClientPrefaceBytes != min(len(raw), preface) || h.Frames.LastFrameAcknowledged != (h.ServerAckBytes == int64(len(raw)) && h.ServerAckBytes != 0) {
		return false
	}
	var count int64
	var continuation uint32
	offset := preface
	boundary := len(raw) >= preface
	for offset < len(raw) {
		if len(raw)-offset < 9 {
			boundary = false
			break
		}
		header := raw[offset : offset+9]
		length := int(header[0])<<16 | int(header[1])<<8 | int(header[2])
		if length > len(raw)-offset-9 {
			boundary = false
			break
		}
		if header[3] == 1 && header[4]&4 == 0 {
			continuation = binary.BigEndian.Uint32(header[5:]) & 0x7fffffff
		}
		if header[3] == 9 && header[4]&4 != 0 {
			continuation = 0
		}
		count++
		offset += 9 + length
	}
	return h.Frames.IncomingFrames == count && h.Frames.ClientFrameBoundary == (boundary && continuation == 0)
}
