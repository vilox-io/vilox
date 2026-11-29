package netplane

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/store"
)

const connectProtocolContract = "go_connect_protocol_retirement_v1"
const connectProtocolLayer = "http_connect_tunnel"

// This is a protocol scope inside the original TCP source. PhysicalSource's
// wire and native journal remain owned by the outer ingress; Input never
// claims to be another TCP stream or another offset-zero native observation.
type connectProtocolRetirement struct {
	Contract             string                         `json:"contract"`
	PhysicalSource       store.NetworkTransportIdentity `json:"physicalSource"`
	ParentTunnelID       string                         `json:"parentTunnelId"`
	TunnelID             string                         `json:"tunnelId"`
	Layer                string                         `json:"layer"`
	Protocol             string                         `json:"protocol"`
	Authority            string                         `json:"authority"`
	Handoff              connectProtocolHandoff         `json:"handoff"`
	Input                connectProtocolInputFacts      `json:"input"`
	TLSHandshakeComplete bool                           `json:"tlsHandshakeComplete"`
	TLSRecordBoundaries  bool                           `json:"tlsRecordBoundaries"`
	TLSHandshakeRetired  bool                           `json:"tlsHandshakeRetired,omitempty"`
	HTTPRetirement       json.RawMessage                `json:"httpRetirement"`
	DecodedRequests      int64                          `json:"decodedRequests"`
	Cancelled            bool                           `json:"cancelled"`
	Terminal             string                         `json:"terminal"`
	UpstreamCloseError   string                         `json:"upstreamCloseError"`
	ProtocolReadError    string                         `json:"protocolReadError"`
}

type connectProtocolHandoff struct {
	OwnerTransferred   bool   `json:"ownerTransferred"`
	ParentReadBytes    int64  `json:"parentReadBytes"`
	HeaderBytes        int64  `json:"headerBytes"`
	HeaderSHA256       string `json:"headerSha256"`
	ReadAheadBytes     int64  `json:"readAheadBytes"`
	ReadAheadSHA256    string `json:"readAheadSha256"`
	ParsedRequests     int64  `json:"parsedRequests"`
	AcknowledgedSHA256 string `json:"acknowledgedSha256"`
	ParsedSHA256       string `json:"parsedSha256"`
	Error              string `json:"error"`
}

type connectProtocolInputFacts struct {
	Producer                string `json:"producer"`
	ReadBytes               int64  `json:"readBytes"`
	ReadSHA256              string `json:"readSha256"`
	CombinedBytes           int64  `json:"combinedBytes"`
	CombinedSHA256          string `json:"combinedSha256"`
	ReadEOF                 bool   `json:"readEOF"`
	ReadEOFBeforeLocalClose bool   `json:"readEOFBeforeLocalClose"`
	ReadError               string `json:"readError"`
	LocalCloseStarted       bool   `json:"localCloseStarted"`
	SourceClosed            bool   `json:"sourceClosed"`
	SourceCloseError        string `json:"sourceCloseError"`
}

// A child's raw read failures belong to that child. The parent's independent
// Hijack interruption cannot explain this input reader, even when both errors
// have the same diagnostic text on the same physical socket.
func verifyRetiredConnectReadErrors(p *retiredProtocolInputFacts) bool {
	c := p.Connect
	if !hasRetiredReadInterrupts(p) {
		return true
	}
	_, childErrors := retiredReadInterruptErrorText(c.Child)
	if c.Input.ReadError != childErrors {
		return false
	}
	if c.Child.ReadEnd == "http1_background_abort" && (!c.Input.ReadEOF || !c.Input.ReadEOFBeforeLocalClose) {
		return false
	}
	return true
}

// The existing request-prefix owner retains the exact bytes read by net/http.
// Hijack has joined its background reader. Parse only the header side of the
// actual handoff, leaving every buffered tunnel byte for the child reader.
func (c *retiringTunnelHTTPConn) connectHandoff(prefix []byte, authority string, parent *transparentIngress) (connectProtocolHandoff, []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	f := connectProtocolHandoff{OwnerTransferred: true, ReadAheadBytes: int64(len(prefix)), ReadAheadSHA256: digest.Hash(prefix)}
	h := c.http1
	if h == nil || h.failure != "" || h.prefix.Len() < len(prefix) || !bytes.Equal(h.prefix.Bytes()[h.prefix.Len()-len(prefix):], prefix) || parent.wire == nil {
		f.Error = "CONNECT_HEADER_BOUNDARY_UNCONFIRMED"
		return f, nil
	}
	header := bytes.Clone(h.prefix.Bytes()[:h.prefix.Len()-len(prefix)])
	f.ParentReadBytes = parent.wire.Snapshot().ReadBytes
	f.HeaderBytes, f.HeaderSHA256 = int64(len(header)), digest.Hash(header)
	f.AcknowledgedSHA256 = hex.EncodeToString(h.acknowledgments.Sum(nil))
	parsed := sha256.New()
	reader := bufio.NewReader(bytes.NewReader(header))
	var last *http.Request
	for {
		if _, err := reader.Peek(1); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			f.Error = err.Error()
			break
		}
		request, err := http.ReadRequest(reader)
		if err != nil {
			f.Error = err.Error()
			break
		}
		_, readErr := io.Copy(io.Discard, request.Body)
		closeErr := request.Body.Close()
		if err = errors.Join(readErr, closeErr, http1RequestAcknowledgment(request, parsed)); err != nil {
			f.Error = err.Error()
			break
		}
		f.ParsedRequests++
		last = request
	}
	f.ParsedSHA256 = hex.EncodeToString(parsed.Sum(nil))
	if f.Error == "" && (last == nil || last.Method != http.MethodConnect || last.Host != authority || f.ParsedRequests != h.admitted || f.ParsedSHA256 != f.AcknowledgedSHA256 || h.bytes != f.ParentReadBytes || f.ParentReadBytes != f.HeaderBytes+f.ReadAheadBytes) {
		f.Error = "CONNECT_HEADER_ACK_UNCONFIRMED"
	}
	return f, header
}

// Input observes the CONNECT tunnel exactly once, after replaying Hijack's
// read-ahead. Seeding Combined with the actual parent headers permits a final
// digest comparison with the one original TCP wire, without concatenating
// hashes or retaining the whole connection.
type connectInputReadObservation struct {
	Read            inputCheckpointReadResult
	Input, Combined inputCheckpointPrefix
	original        error
}
type connectInputQualifiedRead struct {
	Read       inputCheckpointReadResult `json:"read"`
	Input      inputCheckpointPrefix     `json:"input"`
	Combined   inputCheckpointPrefix     `json:"combined"`
	ChildIndex int                       `json:"childIndex"`
}
type connectInputReadQualification struct {
	Contract       string                      `json:"contract"`
	CheckpointID   string                      `json:"checkpointId"`
	ParentTunnelID string                      `json:"parentTunnelId"`
	TunnelID       string                      `json:"tunnelId"`
	Cut            inputCheckpointPrefix       `json:"cut"`
	ReadError      string                      `json:"readError"`
	Reads          []connectInputQualifiedRead `json:"reads"`
}

func (q *connectInputReadQualification) UnmarshalJSON(raw []byte) error {
	if !requiredJSONFields(raw, "contract", "checkpointId", "parentTunnelId", "tunnelId", "cut", "readError", "reads") {
		return errors.New("CONNECT_INPUT_READ_QUALIFICATION_FIELDS_MISSING")
	}
	type current connectInputReadQualification
	var v current
	if err := contracts.DecodeJSON(raw, &v); err != nil {
		return err
	}
	*q = connectInputReadQualification(v)
	return nil
}

type connectProtocolInputConn struct {
	pool                     *captureMemory
	workspace                string
	readErrors               []connectInputReadObservation
	readErrorCharge          int
	readProvenanceIncomplete bool
	net.Conn
	readMu               sync.Mutex
	nextRead, activeRead uint64
	parked               bool
	readDeadline         time.Time
	wake                 chan struct{}
	lease                *connectInputCheckpointLease
	ctx                  context.Context
	mu                   sync.Mutex
	facts                connectProtocolInputFacts
	input, combined      hash.Hash
	headerBytes          int64
}

func newConnectProtocolInput(conn net.Conn, ctx context.Context, header []byte, pool *captureMemory, workspace string) *connectProtocolInputConn {
	c := &connectProtocolInputConn{pool: pool, workspace: workspace, Conn: conn, ctx: ctx, input: sha256.New(), combined: sha256.New(), headerBytes: int64(len(header)), wake: make(chan struct{})}
	c.facts.Producer = "go_connect_tunnel_input_v1"
	_, _ = c.combined.Write(header)
	return c
}
func (c *connectProtocolInputConn) Read(raw []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	c.mu.Lock()
	c.nextRead++
	c.activeRead = c.nextRead
	gate, deadline := c.lease, c.readDeadline
	if gate != nil {
		c.parked = true
	}
	c.mu.Unlock()
	c.waitCheckpointGate(gate, deadline)
	n, err := c.Conn.Read(raw)
	// A read already in flight when the cut was armed keeps this original
	// buffer/ticket until release. No future octet enters TLS/parser early.
	c.mu.Lock()
	if err != nil && c.lease != nil {
		// A real source result invalidates the held live proof immediately, even
		// when its original Read cannot yet deliver the future buffer to TLS.
		c.releaseCheckpointLocked(c.lease, "CONNECT_INPUT_SOURCE_READ_ENDED")
	}
	gate, deadline = c.lease, c.readDeadline
	if gate != nil {
		c.parked = true
	}
	c.mu.Unlock()
	c.waitCheckpointGate(gate, deadline)
	c.mu.Lock()
	defer c.mu.Unlock()
	// A lease can be armed between the read's first result observation and
	// this final return. That new lease must reject the same original error.
	if err != nil && c.lease != nil {
		c.releaseCheckpointLocked(c.lease, "CONNECT_INPUT_SOURCE_READ_ENDED")
	}
	c.activeRead, c.parked = 0, false
	defer c.notifyCheckpointLocked()
	c.facts.ReadBytes += int64(n)
	_, _ = c.input.Write(raw[:n])
	_, _ = c.combined.Write(raw[:n])
	if errors.Is(err, io.EOF) {
		c.facts.ReadEOF = true
		c.facts.ReadEOFBeforeLocalClose = c.facts.ReadEOFBeforeLocalClose || !c.facts.LocalCloseStarted && c.ctx.Err() == nil
	} else if err != nil {
		c.facts.ReadError = errors.Join(stringError(c.facts.ReadError), err).Error()
		charge := 256 + len(err.Error())
		if c.facts.LocalCloseStarted || c.facts.SourceClosed || !c.pool.acquire(c.workspace, charge) {
			c.readProvenanceIncomplete = true
		} else {
			c.readErrorCharge += charge
			c.readErrors = append(c.readErrors, connectInputReadObservation{Read: checkpointReadResult(c.nextRead, n, err), Input: checkpointPrefix(c.facts.ReadBytes, c.input), Combined: checkpointPrefix(c.headerBytes+c.facts.ReadBytes, c.combined), original: err})
		}
	}
	return n, err
}
func (c *connectProtocolInputConn) Close() error {
	c.mu.Lock()
	c.facts.LocalCloseStarted = true
	if c.lease != nil {
		c.releaseCheckpointLocked(c.lease, "CONNECT_INPUT_SOURCE_CLOSED")
	}
	c.notifyCheckpointLocked()
	c.mu.Unlock()
	err := c.Conn.Close()
	c.mu.Lock()
	c.facts.SourceClosed = true
	c.pool.release(c.workspace, c.readErrorCharge)
	c.readErrorCharge = 0
	c.readErrors = nil
	if err != nil && !errors.Is(err, net.ErrClosed) {
		c.facts.SourceCloseError = errors.Join(stringError(c.facts.SourceCloseError), err).Error()
	}
	c.mu.Unlock()
	return err
}
func (c *connectProtocolInputConn) CloseWrite() error {
	w, err := tunnelHTTPWriteCloser(c.Conn)
	if err != nil {
		return err
	}
	return w.CloseWrite()
}
func (c *connectProtocolInputConn) snapshot() connectProtocolInputFacts {
	c.mu.Lock()
	defer c.mu.Unlock()
	f := c.facts
	f.ReadSHA256 = hex.EncodeToString(c.input.Sum(nil))
	f.CombinedSHA256 = hex.EncodeToString(c.combined.Sum(nil))
	f.CombinedBytes = c.headerBytes + f.ReadBytes
	return f
}

// This prefix belongs only to the child protocol input. Combined is seeded
// with the original parent headers; it is not a second physical TCP observer.
type connectInputPrefixAck struct {
	ReadQualification *connectInputReadQualification `json:"readQualification"`
	Contract          string                         `json:"contract"`
	CheckpointID      string                         `json:"checkpointId"`
	ParentTunnelID    string                         `json:"parentTunnelId"`
	TunnelID          string                         `json:"tunnelId"`
	Input             inputCheckpointPrefix          `json:"input"`
	Combined          inputCheckpointPrefix          `json:"combined"`
	ActiveReadTicket  uint64                         `json:"activeReadTicket"`
	Parked            bool                           `json:"parked"`
}

type connectInputCheckpointLease struct {
	qualification                   connectInputReadQualification
	originalErrors                  []error
	owner                           *connectProtocolInputConn
	checkpointID, parentID, childID string
	combined                        inputCheckpointPrefix
	release                         chan struct{}
	released                        bool
	failure                         string
}

func (c *connectProtocolInputConn) notifyCheckpointLocked() {
	close(c.wake)
	c.wake = make(chan struct{})
}
func (c *connectProtocolInputConn) releaseCheckpointLocked(l *connectInputCheckpointLease, failure string) {
	if l.released {
		return
	}
	l.released, l.failure = true, failure
	if c.lease == l {
		c.lease = nil
	}
	close(l.release)
}
func (l *connectInputCheckpointLease) releaseCut() {
	l.owner.mu.Lock()
	defer l.owner.mu.Unlock()
	l.owner.releaseCheckpointLocked(l, "")
}
func (c *connectProtocolInputConn) waitCheckpointGate(l *connectInputCheckpointLease, deadline time.Time) {
	if l == nil {
		return
	}
	var timer *time.Timer
	var expired <-chan time.Time
	if !deadline.IsZero() {
		timer = time.NewTimer(time.Until(deadline))
		expired = timer.C
		defer timer.Stop()
	}
	var failure string
	select {
	case <-l.release:
	case <-c.ctx.Done():
		failure = "CONNECT_INPUT_SOURCE_CONTEXT_ENDED"
	case <-expired:
		failure = "CONNECT_INPUT_SOURCE_READ_DEADLINE"
	}
	c.mu.Lock()
	if failure != "" {
		c.releaseCheckpointLocked(l, failure)
	}
	c.parked = false
	c.mu.Unlock()
}
func (c *connectProtocolInputConn) SetReadDeadline(deadline time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	err := c.Conn.SetReadDeadline(deadline)
	if err == nil {
		c.readDeadline = deadline
		if c.lease != nil {
			c.releaseCheckpointLocked(c.lease, "CONNECT_INPUT_READ_DEADLINE_CHANGED")
		}
	}
	return err
}
func (c *connectProtocolInputConn) SetDeadline(deadline time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	err := c.Conn.SetDeadline(deadline)
	if err == nil {
		c.readDeadline = deadline
		if c.lease != nil {
			c.releaseCheckpointLocked(c.lease, "CONNECT_INPUT_READ_DEADLINE_CHANGED")
		}
	}
	return err
}
func (l *connectInputCheckpointLease) snapshot() (connectInputPrefixAck, error) {
	c := l.owner
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.checkpointSnapshotLocked(l)
}
func (c *connectProtocolInputConn) checkpointFailureLocked(code, reason string, combined inputCheckpointPrefix, qualified int) error {
	current := checkpointPrefix(c.headerBytes+c.facts.ReadBytes, c.combined)
	return &connectCheckpointError{Code: code, Reason: reason, Details: fmt.Sprintf("currentBytes=%d cutBytes=%d sameDigest=%t headerBytes=%d inputBytes=%d actualErrors=%d qualifiedErrors=%d provenanceIncomplete=%t activeRead=%d parked=%t hasLease=%t contextEnded=%t localClose=%t sourceClosed=%t sourceEOF=%t readError=%t", current.Bytes, combined.Bytes, current.SHA256 == combined.SHA256, c.headerBytes, c.facts.ReadBytes, len(c.readErrors), qualified, c.readProvenanceIncomplete, c.activeRead, c.parked, c.lease != nil, c.ctx.Err() != nil, c.facts.LocalCloseStarted, c.facts.SourceClosed, c.facts.ReadEOF, c.facts.ReadError != "")}
}

// Only already observed zero-byte reads may be explained by the original
// child owner. This returns a frozen mapping, never a source error rewrite.
func (c *connectProtocolInputConn) qualifyCheckpointReadsLocked(checkpointID, parentID, childID string, combined inputCheckpointPrefix, partition *connectReadErrorPartition) (connectInputReadQualification, []error, string) {
	q := connectInputReadQualification{Contract: "go_connect_original_input_read_qualification_v1", CheckpointID: checkpointID, ParentTunnelID: parentID, TunnelID: childID, Cut: combined, ReadError: c.facts.ReadError, Reads: []connectInputQualifiedRead{}}
	if partition == nil || partition.Contract != "go_connect_original_read_partition_v1" || partition.ParentDomainID != parentID || partition.ChildDomainID != childID || len(partition.childErrors) != partition.ChildCount {
		return q, nil, "child_partition_unavailable"
	}
	if c.readProvenanceIncomplete || len(c.readErrors) != partition.ChildCount {
		return q, nil, "original_error_inventory_unconfirmed"
	}
	originals := make([]error, 0, len(c.readErrors))
	var joined []error
	var ticket uint64
	for index, observation := range c.readErrors {
		if observation.Read.Ticket <= ticket || observation.Read.Bytes != 0 || observation.Read.Error == "" || observation.original == nil || observation.Read.Error != observation.original.Error() || observation.Input.Bytes > combined.Bytes-c.headerBytes || observation.Combined.Bytes != c.headerBytes+observation.Input.Bytes || observation.Combined.Bytes > combined.Bytes || observation.Combined.Bytes == combined.Bytes && observation.Combined.SHA256 != combined.SHA256 {
			return q, nil, "original_read_not_zero_or_outside_cut"
		}
		matches, childIndex := 0, -1
		for i, owned := range partition.childErrors {
			if errors.Is(observation.original, owned) {
				matches++
				childIndex = i
			}
		}
		if matches != 1 || childIndex != index {
			return q, nil, "original_read_child_identity_unconfirmed"
		}
		if partition.ChildTLS != nil {
			if index >= len(partition.ChildTLS.Entries) || observation.Input != partition.ChildTLS.Entries[index].Wire {
				return q, nil, "original_read_child_tls_prefix_changed"
			}
		} else if index >= len(partition.Child) || observation.Input != partition.Child[index].Client {
			return q, nil, "original_read_child_plain_prefix_changed"
		}
		ticket = observation.Read.Ticket
		q.Reads = append(q.Reads, connectInputQualifiedRead{Read: observation.Read, Input: observation.Input, Combined: observation.Combined, ChildIndex: childIndex})
		originals = append(originals, observation.original)
		joined = append(joined, observation.original)
	}
	text := ""
	if err := errors.Join(joined...); err != nil {
		text = err.Error()
	}
	if text != c.facts.ReadError {
		return q, nil, "original_error_text_inventory_changed"
	}
	return q, originals, ""
}
func (c *connectProtocolInputConn) checkpointSnapshotLocked(l *connectInputCheckpointLease) (connectInputPrefixAck, error) {
	q := l.qualification
	q.Reads = append([]connectInputQualifiedRead{}, q.Reads...)
	ack := connectInputPrefixAck{ReadQualification: &q, Contract: "go_connect_live_input_prefix_v2", CheckpointID: l.checkpointID, ParentTunnelID: l.parentID, TunnelID: l.childID, Input: checkpointPrefix(c.facts.ReadBytes, c.input), Combined: checkpointPrefix(c.headerBytes+c.facts.ReadBytes, c.combined), ActiveReadTicket: c.activeRead, Parked: c.parked}
	reject := func(reason string) (connectInputPrefixAck, error) {
		return ack, c.checkpointFailureLocked("CONNECT_INPUT_PREFIX_NOT_HELD", reason, l.combined, len(l.originalErrors))
	}
	switch {
	case l.released || c.lease != l || l.failure != "":
		return reject("lease_invalidated_" + l.failure)
	case c.ctx.Err() != nil || c.facts.LocalCloseStarted || c.facts.SourceClosed:
		return reject("original_source_ended")
	case c.readProvenanceIncomplete || len(c.readErrors) != len(l.originalErrors) || c.facts.ReadError != l.qualification.ReadError:
		return reject("original_error_inventory_changed")
	case c.facts.ReadEOF:
		return reject("original_source_eof")
	case ack.Combined != l.combined:
		return reject("original_prefix_changed")
	}
	for i, observation := range c.readErrors {
		saved := l.qualification.Reads[i]
		if observation.original != l.originalErrors[i] || observation.Read != saved.Read || observation.Input != saved.Input || observation.Combined != saved.Combined {
			return reject("original_read_provenance_changed")
		}
	}
	return ack, nil
}
func (c *connectProtocolInputConn) armCheckpoint(ctx context.Context, checkpointID, parentID, childID string, combined inputCheckpointPrefix, partition *connectReadErrorPartition) (*connectInputCheckpointLease, error) {
	for {
		c.mu.Lock()
		current := checkpointPrefix(c.headerBytes+c.facts.ReadBytes, c.combined)
		reason := ""
		switch {
		case c.lease != nil:
			reason = "input_lease_already_owned"
		case c.ctx.Err() != nil || c.facts.LocalCloseStarted || c.facts.SourceClosed:
			reason = "original_source_ended"
		case c.facts.ReadEOF:
			reason = "original_source_eof"
		case current.Bytes > combined.Bytes:
			reason = "input_passed_cut"
		case current.Bytes == combined.Bytes && current.SHA256 != combined.SHA256:
			reason = "input_cut_digest_mismatch"
		}
		var qualification connectInputReadQualification
		var originals []error
		if reason == "" {
			qualification, originals, reason = c.qualifyCheckpointReadsLocked(checkpointID, parentID, childID, combined, partition)
		}
		if reason != "" {
			qualifiedCount := 0
			if partition != nil {
				qualifiedCount = len(partition.childErrors)
			}
			err := c.checkpointFailureLocked("CONNECT_INPUT_PREFIX_UNRESOLVED", reason, combined, qualifiedCount)
			c.mu.Unlock()
			return nil, err
		}
		if current == combined {
			l := &connectInputCheckpointLease{owner: c, checkpointID: checkpointID, parentID: parentID, childID: childID, combined: combined, release: make(chan struct{}), qualification: qualification, originalErrors: originals}
			c.lease = l
			c.mu.Unlock()
			return l, nil
		}
		wake := c.wake
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-wake:
		}
	}
}

func stringError(s string) error {
	if s == "" {
		return nil
	}
	return errors.New(s)
}

// Framing consumes protocol input, while Flow source attribution consumes the
// physical source. Keeping these separate prevents a child tunnel ID from
// being substituted into a real TCP receipt.
type requestInputFrontier struct {
	ReadBytes             int64
	ReadSHA256, ReadError string
}
type requestProtocolScope struct {
	TunnelID, Protocol, OriginalDestination, ApplicationEndpoint string
	HTTPRetirement                                               json.RawMessage
	DecodedRequests                                              int64
	Input                                                        requestInputFrontier
}

func (r *tcpHostReceipt) requestScope() requestProtocolScope {
	return requestProtocolScope{TunnelID: r.TunnelID, Protocol: r.Protocol, OriginalDestination: r.OriginalDestination, ApplicationEndpoint: r.ApplicationEndpoint, HTTPRetirement: r.HTTPRetirement, DecodedRequests: r.DecodedRequests, Input: requestInputFrontier{r.Wire.ReadBytes, r.Wire.ReadSHA256, r.Wire.ReadError}}
}

func requiredJSONFields(raw json.RawMessage, names ...string) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return false
	}
	for _, name := range names {
		if len(fields[name]) == 0 || bytes.Equal(fields[name], []byte("null")) {
			return false
		}
	}
	return true
}

// Absence of the current contract is unproven. No old nested-map reader or
// manufactured EOF/frontier is used to promote retained historical gaps.
func (r *tcpHostReceipt) connectProtocol() *connectProtocolRetirement {
	var envelope struct {
		Connect json.RawMessage `json:"httpConnectRetirement"`
	}
	if json.Unmarshal(r.HTTPRetirement, &envelope) != nil {
		return nil
	}
	raw := envelope.Connect
	if !requiredJSONFields(raw, "contract", "physicalSource", "parentTunnelId", "tunnelId", "layer", "protocol", "authority", "handoff", "input", "tlsHandshakeComplete", "tlsRecordBoundaries", "decodedRequests", "cancelled", "terminal", "upstreamCloseError", "protocolReadError") {
		return nil
	}
	var f connectProtocolRetirement
	if contracts.DecodeJSON(raw, &f) != nil || f.Contract != connectProtocolContract {
		return nil
	}
	var nested map[string]json.RawMessage
	_ = json.Unmarshal(raw, &nested)
	if len(f.HTTPRetirement) == 0 || bytes.Equal(f.HTTPRetirement, []byte("null")) != f.TLSHandshakeRetired {
		return nil
	}
	if !requiredJSONFields(nested["handoff"], "ownerTransferred", "parentReadBytes", "headerBytes", "headerSha256", "readAheadBytes", "readAheadSha256", "parsedRequests", "acknowledgedSha256", "parsedSha256", "error") || !requiredJSONFields(nested["input"], "producer", "readBytes", "readSha256", "combinedBytes", "combinedSha256", "readEOF", "readEOFBeforeLocalClose", "readError", "localCloseStarted", "sourceClosed", "sourceCloseError") {
		return nil
	}
	if f.PhysicalSource != r.NetworkTransportIdentity || f.ParentTunnelID != r.TunnelID || f.TunnelID == "" || f.TunnelID == r.TunnelID || f.Layer != connectProtocolLayer || f.Authority == "" || (f.Protocol != "http" && f.Protocol != "tls") || r.Protocol != "http" || r.Connect != nil {
		return nil
	}
	return &f
}

// A joined CONNECT can be historical without proving a clean request EOF.
// Callers must still join its native terminal and the original ingress
// retirement before the recording's opening boundary.
func (r *tcpHostReceipt) closedCONNECTBeforeRecording() bool {
	child := r.connectProtocol()
	if child == nil || r.Wire == nil {
		return false
	}
	handoff, input := child.Handoff, child.Input
	if !handoff.OwnerTransferred || handoff.Error != "" || handoff.HeaderBytes <= 0 ||
		handoff.ParsedRequests != r.DecodedRequests || input.Producer != "go_connect_tunnel_input_v1" ||
		!input.LocalCloseStarted || !input.SourceClosed || input.SourceCloseError != "" ||
		input.CombinedBytes != handoff.HeaderBytes+input.ReadBytes ||
		input.CombinedBytes != r.Wire.ReadBytes || input.CombinedSHA256 != r.Wire.ReadSHA256 {
		return false
	}
	// The TLS handshake owner can retire before an HTTP owner exists. This
	// only proves retirement for an earlier window, never a clean request EOF.
	if child.TLSHandshakeRetired && child.Protocol == "tls" &&
		child.TLSRecordBoundaries && !child.TLSHandshakeComplete &&
		child.Terminal == "transparent_tls_handshake_failed" &&
		child.DecodedRequests == 0 && bytes.Equal(child.HTTPRetirement, []byte("null")) &&
		child.UpstreamCloseError == "" {
		return true
	}
	var closed struct {
		IOFenced     bool `json:"sourceIOFenced"`
		SocketClosed bool `json:"sourceCloseCompleted"`
		Cancelled    bool `json:"sourceCancellationRetired"`
		Joined       bool `json:"sourceHandlersRetired"`
	}
	return json.Unmarshal(child.HTTPRetirement, &closed) == nil &&
		closed.IOFenced && closed.SocketClosed && closed.Cancelled && closed.Joined
}

func (f *connectProtocolRetirement) requestScope(r *tcpHostReceipt) (requestProtocolScope, bool) {
	h, i := f.Handoff, f.Input
	if !h.OwnerTransferred || h.Error != "" || h.HeaderBytes <= 0 || h.ReadAheadBytes < 0 || h.ParentReadBytes != h.HeaderBytes+h.ReadAheadBytes || h.ParsedRequests <= 0 || h.ParsedRequests != r.DecodedRequests || !validLowerSHA256(h.HeaderSHA256) || !validLowerSHA256(h.ReadAheadSHA256) || !validLowerSHA256(h.AcknowledgedSHA256) || h.ParsedSHA256 != h.AcknowledgedSHA256 ||
		i.Producer != "go_connect_tunnel_input_v1" || i.ReadBytes <= 0 || !validLowerSHA256(i.ReadSHA256) || i.CombinedBytes != h.HeaderBytes+i.ReadBytes || i.CombinedBytes != r.Wire.ReadBytes || i.CombinedSHA256 != r.Wire.ReadSHA256 || !i.ReadEOF || !i.ReadEOFBeforeLocalClose || i.ReadError != "" || !i.LocalCloseStarted || !i.SourceClosed || i.SourceCloseError != "" || f.UpstreamCloseError != "" || f.ProtocolReadError != "" || f.Protocol == "tls" && (!f.TLSHandshakeComplete || !f.TLSRecordBoundaries) {
		return requestProtocolScope{}, false
	}
	var application struct {
		SourceIOFenced            bool   `json:"sourceIOFenced"`
		SourceCloseAttempted      bool   `json:"sourceCloseAttempted"`
		SourceCloseCompleted      bool   `json:"sourceCloseCompleted"`
		SourceCancellationRetired bool   `json:"sourceCancellationRetired"`
		SourceHandlersRetired     bool   `json:"sourceHandlersRetired"`
		ProtocolEOF               bool   `json:"protocolReadEOF"`
		NaturalEOF                bool   `json:"protocolReadEOFBeforeLocalClose"`
		Bytes                     int64  `json:"applicationReadBytes"`
		SHA256                    string `json:"http1ApplicationReadSha256"`
	}
	if contracts.DecodeJSON(f.HTTPRetirement, &application) != nil || !application.ProtocolEOF || !application.NaturalEOF || !application.SourceIOFenced || !application.SourceCloseAttempted || !application.SourceCloseCompleted || !application.SourceCancellationRetired || !application.SourceHandlersRetired {
		return requestProtocolScope{}, false
	}
	return requestProtocolScope{TunnelID: f.TunnelID, Protocol: f.Protocol, OriginalDestination: r.OriginalDestination, ApplicationEndpoint: r.ApplicationEndpoint, HTTPRetirement: f.HTTPRetirement, DecodedRequests: f.DecodedRequests, Input: requestInputFrontier{ReadBytes: application.Bytes, ReadSHA256: application.SHA256}}, true
}

// Both the parent CONNECT requests and all child requests must be proved
// nonmatches. A missing child, incomplete source frontier, cancellation EOF or
// unconsumed protocol prefix remains a gap even when one selected Flow closed.
func (n *Netplane) verifyConnectProtocolRequestDomain(ctx context.Context, workspace string, binding contracts.Binding, parent *tcpHostReceipt, source requestSourceGap, protocol *connectProtocolRetirement, plan *rulePlan) (bool, []string, error) {
	if protocol == nil || source.Generation != parent.Generation || source.NativeConnectionID != parent.NativeConnectionID || source.CaptureSourceID != source.TunnelID {
		return false, nil, nil
	}
	parentGap := source.TunnelID == parent.TunnelID && source.Protocol == parent.Protocol && source.ParentTunnelID == "" && source.ProtocolLayer == ""
	childGap := source.TunnelID == protocol.TunnelID && source.Protocol == protocol.Protocol && source.ParentTunnelID == parent.TunnelID && source.ProtocolLayer == protocol.Layer
	if !parentGap && !childGap {
		return false, nil, nil
	}
	scope, complete := protocol.requestScope(parent)
	if !complete || parent.CloseError != "" || !parent.Wire.ReadEOF || parent.Wire.ReadError != "" {
		return false, nil, nil
	}
	// Preserve the child owner's original terminal; only known response-side
	// termination may be separated from its independently proved request EOF.
	if protocol.Cancelled && protocol.Terminal != "tunnel_cancelled" || !protocol.Cancelled && protocol.Terminal != "" && protocol.Terminal != "transparent_http_drain_failed" {
		return false, nil, nil
	}
	var admitted int64
	if prefix := scope.http2RequestPrefix(protocol.Cancelled); prefix != nil {
		admitted = prefix.http1Requests + prefix.AdmittedRequestStreams
	} else if prefix := scope.http1RequestPrefix(protocol.Cancelled, nil); prefix != nil {
		if prefix.ClientBytes != scope.Input.ReadBytes || prefix.ClientSHA256 != scope.Input.ReadSHA256 {
			return false, nil, nil
		}
		admitted = prefix.AdmittedRequests
	} else {
		return false, nil, nil
	}
	valid, parentRefs, err := n.verifyPublishedProtocolRequestDomain(ctx, workspace, binding, parent.NetworkTransportIdentity, parent.requestScope(), protocol.Handoff.ParsedRequests, plan, true)
	if err != nil || !valid {
		return false, nil, err
	}
	valid, childRefs, err := n.verifyPublishedProtocolRequestDomain(ctx, workspace, binding, parent.NetworkTransportIdentity, scope, admitted, plan, true)
	if err != nil || !valid {
		return false, nil, err
	}
	return true, append(parentRefs, childRefs...), nil
}
