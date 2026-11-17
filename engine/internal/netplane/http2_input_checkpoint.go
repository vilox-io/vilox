package netplane

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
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
	for _, end := range streams {
		if !end {
			return nil, errors.New("HTTP2_LIVE_REQUEST_BODY_INCOMPLETE")
		}
	}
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

func (c *retiringTunnelHTTPConn) checkpointHTTP2Admissions(cut inputCheckpointCut, tlsAck *tlsApplicationPrefixAck) (*http2LiveRequestPrefixFacts, []store.NetworkRequestAdmission, []*requestAdmissionTicket, error) {
	invalid := errors.New("HTTP2_LIVE_PREFIX_NOT_OWNED")
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.inputDomainID != cut.SourceID || cut.CheckpointID == "" || c.closing || c.localCloseStarted || c.ctx.Err() != nil || c.http2 == nil || c.http1 != nil || c.http2Replay != nil || c.http2Gate != nil || c.activeParserRead == 0 || errors.Join(c.result.applicationReadErr, c.result.httpHijackReadErr) != nil {
		return nil, nil, nil, invalid
	}
	// terminal snapshots are still actual observations, including response facts.
	// Only request-frontier equality is required by later live revalidation.
	_, terminal, _ := c.http2.terminal()
	frames, ok := terminal["requestPrefix"].(http2RequestPrefixFacts)
	if !ok {
		return nil, nil, nil, invalid
	}
	h := c.http2
	h.mu.Lock()
	defer h.mu.Unlock()
	live := h.live
	if live == nil || live.failure != "" || h.upgrade != nil || len(h.requestErrors) != 0 || h.requestAccountingIncomplete || h.incoming.preface != 0 || h.incoming.used != 0 || h.incoming.left != 0 || h.incoming.continuation != 0 || h.pending || !h.readAck || h.admittedRequests != h.completedRequests || int64(len(live.streams)) != h.admittedRequests || h.incomingBytes != int64(live.prefix.Len()) || c.result.applicationReadBytes != h.incomingBytes || c.result.protocolReadBytes != h.incomingBytes {
		return nil, nil, nil, invalid
	}
	client := inputCheckpointPrefix{Bytes: h.incomingBytes, SHA256: hex.EncodeToString(h.incomingDigest.Sum(nil))}
	facts := &http2LiveRequestPrefixFacts{Contract: http2LivePrefixContract, CheckpointID: cut.CheckpointID, DomainID: cut.SourceID, Client: client, ParserReadTicket: c.activeParserRead, Frames: frames, RetainedComplete: true, Streams: append([]http2LiveRequestStream{}, live.streams...)}
	if tlsAck != nil {
		if !recordingTLSApplicationPrefix(tlsAck, cut) || tlsAck.TerminalInput || tlsAck.ParserRead != c.activeParserRead || tlsAck.Application != client || tlsAck.ApplicationReader != "http" || !tlsAck.Parked {
			return nil, nil, nil, invalid
		}
		facts.TLSApplicationReadTicket, facts.TLSWireReadTicket = tlsAck.ApplicationRead, tlsAck.WireRead
	} else {
		if tlsCheckpointOwner(c.Conn) != nil || client != cut.HostWire {
			return nil, nil, nil, invalid
		}
		facts.PlaintextReadTicket = c.activeParserRead
	}
	parsed, err := parseHTTP2FiniteStreams(live.prefix.Bytes())
	if err != nil {
		return nil, nil, nil, err
	}
	if len(parsed) != len(facts.Streams) {
		return nil, nil, nil, invalid
	}
	var admissions []store.NetworkRequestAdmission
	for i := range facts.Streams {
		s := &facts.Streams[i]
		if !parsed[s.StreamID] || s.Admission != live.tickets[i].facts() {
			return nil, nil, nil, invalid
		}
		s.RequestEndStream = true
		admissions = append(admissions, s.Admission)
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
			return nil, nil, nil, errors.New("HTTP2_LIVE_FRONTIER_CHANGED")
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
		if live.Plaintext != nil || !recordingTLSApplicationPrefix(a, cut) || a.TerminalInput || !a.Parked || a.ApplicationReader != "http" || a.Application != h.Client || a.ParserRead != h.ParserReadTicket || a.ApplicationRead != h.TLSApplicationReadTicket || a.WireRead != h.TLSWireReadTicket || h.PlaintextReadTicket != 0 {
			return false
		}
	} else if live.Plaintext == nil || *live.Plaintext != cut.HostWire || h.Client != cut.HostWire || h.PlaintextReadTicket != h.ParserReadTicket || h.TLSApplicationReadTicket != 0 || h.TLSWireReadTicket != 0 {
		return false
	}
	f := h.Frames
	if f.Producer != "go_http2_client_request_prefix_v2" || f.ClientBytes != h.Client.Bytes || f.ClientSHA256 != h.Client.SHA256 || f.ClientPrefaceBytes != len(http2.ClientPreface) || f.IncomingFrames == 0 || !f.ClientFrameBoundary || !f.LastFrameAcknowledged || !f.StreamFactsComplete || len(f.RequestProtocolErrors) != 0 || f.UpgradeRequest != nil || f.UnfinishedRequestStreams != 0 || f.AdmittedRequestStreams != int64(len(h.Streams)) || f.CompletedRequestStreams != f.AdmittedRequestStreams {
		return false
	}
	seen := map[string]bool{}
	var last uint32
	for i, s := range h.Streams {
		if s.StreamID <= last || s.StreamID%2 == 0 || s.Origin != "http2_headers" || !s.RequestEndStream || !validLowerSHA256(s.RequestSHA256) || s.Admission.DomainID != h.DomainID || s.Admission.Ordinal != uint64(i+1) || s.Admission.FlowID == "" || seen[s.Admission.FlowID] || s.Admission != live.Admissions[i] {
			return false
		}
		last = s.StreamID
		seen[s.Admission.FlowID] = true
	}
	return last == f.LastAdmittedStreamID && validLowerSHA256(h.ParsedSHA256) && h.ParsedSHA256 == http2StreamInventorySHA(h.Streams) && h.AcknowledgedSHA256 == h.ParsedSHA256
}
