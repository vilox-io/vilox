package netplane

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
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

const http2LivePrefixContract = "go_http2_live_request_prefix_v1"

type http2LiveRequestStream struct {
	StreamID         uint32                        `json:"streamId"`
	Origin           string                        `json:"origin"`
	Admission        store.NetworkRequestAdmission `json:"admission"`
	RequestEndStream bool                          `json:"requestEndStream"`
	RequestSHA256    string                        `json:"requestSha256"`
}

type http2LiveRequestPrefixFacts struct {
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
	prefix       captureBuffer
	streams      []http2LiveRequestStream
	tickets      []*requestAdmissionTicket
	failure      string
	nextOrdinal  uint64
	rosterCharge int
	cached       *http2LiveRequestPrefixFacts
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
	c.http2.live = &http2LiveInputOwner{prefix: captureBuffer{pool: pool, workspace: workspace}}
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
		h.prefix.pool.release(h.prefix.workspace, h.rosterCharge)
		h.rosterCharge = 0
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
	live.streams = append(live.streams, http2LiveRequestStream{StreamID: info.StreamID, Origin: "http2_headers", Admission: ticket.facts(), RequestSHA256: hex.EncodeToString(d.Sum(nil))})
	live.tickets = append(live.tickets, ticket)
	return r.Context()
}

// Use the upstream Framer and HPACK decoder on the retained finite original
// prefix. This is an independent frame/stream inventory, not an HTTP parser or
// a guessed association from request metadata. The validated server hook is
// the authority relating an actual Request/ticket to that exact wire stream.
func parseHTTP2FiniteStreams(raw []byte) (map[uint32]bool, error) {
	if len(raw) < len(http2.ClientPreface) || string(raw[:len(http2.ClientPreface)]) != http2.ClientPreface {
		return nil, errors.New("HTTP2_LIVE_PREFACE_INCOMPLETE")
	}
	source := bytes.NewReader(raw[len(http2.ClientPreface):])
	framer := http2.NewFramer(nil, source)
	framer.ReadMetaHeaders = hpack.NewDecoder(4096, nil)
	streams := map[uint32]bool{}
	var highest uint32
	for source.Len() > 0 {
		f, err := framer.ReadFrame()
		if err != nil {
			return nil, err
		}
		switch f := f.(type) {
		case *http2.MetaHeadersFrame:
			if f.Truncated || f.StreamID == 0 || f.StreamID%2 == 0 {
				return nil, errors.New("HTTP2_LIVE_HEADERS_INCOMPLETE")
			}
			ended, exists := streams[f.StreamID]
			if !exists {
				if f.StreamID <= highest || f.PseudoValue("method") == "" {
					return nil, errors.New("HTTP2_LIVE_STREAM_ORDER_UNCONFIRMED")
				}
				highest = f.StreamID
			} else if ended || len(f.PseudoFields()) != 0 || !f.StreamEnded() {
				return nil, errors.New("HTTP2_LIVE_TRAILER_INCOMPLETE")
			}
			streams[f.StreamID] = f.StreamEnded()
		case *http2.DataFrame:
			ended, exists := streams[f.StreamID]
			if !exists || ended {
				return nil, errors.New("HTTP2_LIVE_BODY_UNCONFIRMED")
			}
			if f.StreamEnded() {
				streams[f.StreamID] = true
			}
		case *http2.RSTStreamFrame:
			if !streams[f.StreamID] {
				return nil, errors.New("HTTP2_LIVE_REQUEST_RESET")
			}
		case *http2.PushPromiseFrame:
			return nil, errors.New("HTTP2_LIVE_PUSH_UNCONFIRMED")
		}
	}
	// A complete frame boundary need not end the request body. Keep that
	// original stream active; only a real END_STREAM can change its end flag.
	return streams, nil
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

// Caller holds c.mu and, when h is supplied, h.mu. These are the actual
// rejected observations, carried by the existing operation error receipt;
// no retained bytes, headers, request metadata or credentials are included.
func (c *retiringTunnelHTTPConn) http2CheckpointRejection(cut inputCheckpointCut, family, reason string, h *http2Retirement, tlsAck *tlsApplicationPrefixAck) error {
	detail := fmt.Sprintf("reason=%s checkpoint=%s domain=%s owner=%s parserRead=%d cutBytes=%d applicationBytes=%d protocolBytes=%d closing=%t localClose=%t contextEnded=%t readError=%t hasHTTP2=%t hasHTTP1=%t upgradeReplay=%t ingressGate=%t",
		reason, cut.CheckpointID, cut.SourceID, c.inputDomainID, c.activeParserRead, cut.HostWire.Bytes, c.result.applicationReadBytes, c.result.protocolReadBytes,
		c.closing, c.localCloseStarted, c.ctx.Err() != nil, errors.Join(c.result.applicationReadErr, c.result.httpHijackReadErr) != nil,
		c.http2 != nil, c.http1 != nil, c.http2Replay != nil, c.http2Gate != nil)
	if h != nil {
		detail += fmt.Sprintf(" incomingBytes=%d frames=%d prefaceRemaining=%d frameHeaderBytes=%d framePayloadRemaining=%d continuation=%d framePending=%t frameAck=%t admitted=%d completed=%d accountingIncomplete=%t requestErrors=%d",
			h.incomingBytes, h.incoming.count, h.incoming.preface, h.incoming.used, h.incoming.left, h.incoming.continuation, h.pending, h.readAck, h.admittedRequests, h.completedRequests, h.requestAccountingIncomplete, len(h.requestErrors))
		if live := h.live; live != nil {
			detail += fmt.Sprintf(" retainedBytes=%d hookStreams=%d tickets=%d retentionFailure=%s", live.prefix.Len(), len(live.streams), len(live.tickets), live.failure)
		}
	}
	if tlsAck != nil {
		detail += fmt.Sprintf(" tlsStatus=%s tlsReason=%s tlsParserRead=%d tlsApplicationRead=%d tlsWireRead=%d tlsApplicationBytes=%d tlsWireBytes=%d tlsHeaderDemand=%t tlsTerminal=%t tlsParked=%t",
			tlsAck.Status, tlsAck.Reason, tlsAck.ParserRead, tlsAck.ApplicationRead, tlsAck.WireRead, tlsAck.Application.Bytes, tlsAck.Wire.Bytes, tlsAck.NextHeaderDemand, tlsAck.TerminalInput, tlsAck.Parked)
	}
	return fmt.Errorf("HTTP2_LIVE_PREFIX_%s: %s", family, detail)
}

func (c *retiringTunnelHTTPConn) checkpointHTTP2Admissions(cut inputCheckpointCut, tlsAck *tlsApplicationPrefixAck) (*http2LiveRequestPrefixFacts, []store.NetworkRequestAdmission, []*requestAdmissionTicket, error) {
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
	if len(h.requestErrors) != 0 || h.requestAccountingIncomplete || h.incoming.preface != 0 || h.incoming.used != 0 || h.incoming.left != 0 || h.incoming.continuation != 0 || h.pending || !h.readAck || c.result.applicationReadBytes != h.incomingBytes || c.result.protocolReadBytes != h.incomingBytes {
		return nil, nil, nil, c.http2CheckpointRejection(cut, "FRAME", "acknowledged_frame_frontier", h, tlsAck)
	}
	if len(live.streams) == 0 || int64(len(live.streams)) != h.admittedRequests || len(live.tickets) != len(live.streams) {
		return nil, nil, nil, c.http2CheckpointRejection(cut, "TICKET", "original_hook_inventory", h, tlsAck)
	}
	client := inputCheckpointPrefix{Bytes: h.incomingBytes, SHA256: hex.EncodeToString(h.incomingDigest.Sum(nil))}
	facts := &http2LiveRequestPrefixFacts{Contract: http2LivePrefixContract, CheckpointID: cut.CheckpointID, DomainID: cut.SourceID, Client: client, ParserReadTicket: c.activeParserRead, Frames: frames, RetainedComplete: true, Streams: append([]http2LiveRequestStream{}, live.streams...)}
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
	parsed, err := parseHTTP2FiniteStreams(live.prefix.Bytes())
	if err != nil {
		// Preserve the parser's rejection family without printing its possible
		// header or HPACK payload text into an operation error.
		reason := fmt.Sprintf("finite_framer_rejected_%T", err)
		switch err.Error() {
		case "HTTP2_LIVE_PREFACE_INCOMPLETE", "HTTP2_LIVE_HEADERS_INCOMPLETE", "HTTP2_LIVE_STREAM_ORDER_UNCONFIRMED", "HTTP2_LIVE_TRAILER_INCOMPLETE", "HTTP2_LIVE_BODY_UNCONFIRMED", "HTTP2_LIVE_REQUEST_RESET", "HTTP2_LIVE_PUSH_UNCONFIRMED":
			reason = err.Error()
		}
		return nil, nil, nil, c.http2CheckpointRejection(cut, "FRAME", reason, h, tlsAck)
	}
	if len(parsed) != len(facts.Streams) {
		return nil, nil, nil, c.http2CheckpointRejection(cut, "TICKET", "parsed_stream_inventory", h, tlsAck)
	}
	var admissions []store.NetworkRequestAdmission
	var completed int64
	for i := range facts.Streams {
		s := &facts.Streams[i]
		ended, exists := parsed[s.StreamID]
		if !exists || s.Admission != live.tickets[i].facts() {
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
	if h.completedRequests != completed || frames.CompletedRequestStreams != completed || frames.UnfinishedRequestStreams != len(facts.Streams)-int(completed) {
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
	return reflect.DeepEqual(a, b) && af.ClientBytes == bf.ClientBytes && af.ClientSHA256 == bf.ClientSHA256 && af.ClientFrameBoundary == bf.ClientFrameBoundary && af.LastFrameAcknowledged == bf.LastFrameAcknowledged && af.AdmittedRequestStreams == bf.AdmittedRequestStreams && af.CompletedRequestStreams == bf.CompletedRequestStreams && af.UnfinishedRequestStreams == bf.UnfinishedRequestStreams && reflect.DeepEqual(af.RequestProtocolErrors, bf.RequestProtocolErrors)
}

func verifyHTTP2LivePrefix(cut inputCheckpointCut, live liveInputCheckpointFacts) bool {
	h := live.HTTP2
	if h == nil || live.Status != "acknowledged" || live.Reason != "" || live.DomainID != cut.SourceID || live.HTTP1 != nil || live.HTTP2Unstarted != nil || live.EmptyApplicationPrefix || live.TerminalInput || h.Contract != http2LivePrefixContract || h.CheckpointID != cut.CheckpointID || h.DomainID != cut.SourceID || h.ParserReadTicket == 0 || !h.RetainedComplete || h.Client.Bytes <= int64(len(http2.ClientPreface)) || !validLowerSHA256(h.Client.SHA256) || len(h.Streams) == 0 || len(h.Streams) != len(live.Admissions) {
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
	return verifyHTTP2RequestInventory(h.DomainID, h.Client, h.Frames, h.Streams, h.ParsedSHA256, h.AcknowledgedSHA256, live.Admissions)
}

func verifyHTTP2RequestInventory(domain string, client inputCheckpointPrefix, f http2RequestPrefixFacts, streams []http2LiveRequestStream, parsedSHA, acknowledgedSHA string, admissions []store.NetworkRequestAdmission) bool {
	if len(streams) == 0 || len(streams) != len(admissions) {
		return false
	}
	if f.Producer != "go_http2_client_request_prefix_v2" || f.ClientBytes != client.Bytes || f.ClientSHA256 != client.SHA256 || f.ClientPrefaceBytes != len(http2.ClientPreface) || f.IncomingFrames == 0 || !f.ClientFrameBoundary || !f.LastFrameAcknowledged || !f.StreamFactsComplete || len(f.RequestProtocolErrors) != 0 || f.UpgradeRequest != nil || f.AdmittedRequestStreams != int64(len(streams)) {
		return false
	}
	seen := map[string]bool{}
	streamEnds := map[uint32]bool{}
	var completed int64
	var last uint32
	for i, s := range streams {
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

func (c *retiringTunnelHTTPConn) retiredHTTP2Prefix() (*http2RetiredRequestPrefixFacts, []*requestAdmissionTicket) {
	_, terminal, _ := c.http2.terminal()
	frames := terminal["requestPrefix"].(http2RequestPrefixFacts)
	h := c.http2
	h.mu.Lock()
	defer h.mu.Unlock()
	live := h.live
	if live == nil || live.failure != "" || h.upgrade != nil || c.http1 != nil || c.http2Replay != nil || c.http2Gate != nil || h.requestAccountingIncomplete || len(h.requestErrors) != 0 || h.incomingBytes != int64(live.prefix.Len()) || h.incomingBytes != c.result.protocolReadBytes || h.incomingBytes != c.result.applicationReadBytes {
		return nil, nil
	}
	p := &http2RetiredRequestPrefixFacts{Contract: "go_http2_retired_request_prefix_v1", DomainID: c.inputDomainID, Client: checkpointPrefix(h.incomingBytes, h.incomingDigest), Frames: frames, RetainedComplete: true, Streams: append([]http2LiveRequestStream{}, live.streams...)}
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
	parsed, err := parseHTTP2FiniteStreams(live.prefix.Bytes())
	if err != nil || len(parsed) != len(p.Streams) {
		return nil, nil
	}
	admissions := make([]store.NetworkRequestAdmission, 0, len(p.Streams))
	for i := range p.Streams {
		s := &p.Streams[i]
		ended, ok := parsed[s.StreamID]
		if !ok || s.Admission != live.tickets[i].facts() {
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
	if p == nil || p.Contract != "go_http2_retired_request_prefix_v1" || p.DomainID == "" || !p.RetainedComplete {
		return false
	}
	if p.PrefaceUnstarted {
		f := p.Frames
		return p.Client == (inputCheckpointPrefix{Bytes: 0, SHA256: hex.EncodeToString(sha256.New().Sum(nil))}) && f.Producer == "go_http2_client_request_prefix_v2" && f.ClientBytes == 0 && f.ClientSHA256 == p.Client.SHA256 && f.ClientPrefaceBytes == 0 && f.IncomingFrames == 0 && f.AdmittedRequestStreams == 0 && f.CompletedRequestStreams == 0 && f.UnfinishedRequestStreams == 0 && f.UnfinishedResponseStreams == 0 && f.LastAdmittedStreamID == 0 && f.StreamFactsComplete && len(f.RequestProtocolErrors) == 0 && f.UpgradeRequest == nil && len(f.UnfinishedStreams) == 0 && len(p.Streams) == 0 && len(admissions) == 0
	}
	if p.Client.Bytes <= int64(len(http2.ClientPreface)) || !validLowerSHA256(p.Client.SHA256) {
		return false
	}
	return verifyHTTP2RequestInventory(p.DomainID, p.Client, p.Frames, p.Streams, p.ParsedSHA256, p.AcknowledgedSHA256, admissions)
}
