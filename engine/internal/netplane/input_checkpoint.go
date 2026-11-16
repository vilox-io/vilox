package netplane

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"hash"
	"net"
	"runtime"
	"sync"
	"time"
)

// This control-flow proof was reviewed against this exact crypto/tls version.
// Unknown toolchains can collect observations but cannot acknowledge a cut.
const tlsApplicationCheckpointToolchain = "go1.27.4"

type inputCheckpointPrefix struct {
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// The caller supplies the actual producer hold and host association receipts.
// These prefixes must be in this owner's input domain, not a child's plaintext
// offsets substituted for physical source bytes. This owner does not establish
// the native roster, producer hold, or parent/child domain mapping itself.
type inputCheckpointCut struct {
	CheckpointID string                `json:"checkpointId"`
	SourceID     string                `json:"sourceId"`
	Observed     inputCheckpointPrefix `json:"observed"`
	Sent         inputCheckpointPrefix `json:"sent"`
	HostWire     inputCheckpointPrefix `json:"hostWire"`
}

type inputCheckpointReadResult struct {
	Ticket uint64 `json:"ticket"`
	Bytes  int    `json:"bytes"`
	Error  string `json:"error,omitempty"`
}

type tlsApplicationPrefixAck struct {
	Contract            string                    `json:"contract"`
	Status              string                    `json:"status"`
	Reason              string                    `json:"reason,omitempty"`
	CheckpointID        string                    `json:"checkpointId"`
	SourceID            string                    `json:"sourceId"`
	Toolchain           string                    `json:"toolchain"`
	HandshakeVerified   bool                      `json:"handshakeVerified"`
	Wire                inputCheckpointPrefix     `json:"wire"`
	Application         inputCheckpointPrefix     `json:"application"`
	ApplicationRead     uint64                    `json:"applicationReadTicket"`
	WireRead            uint64                    `json:"wireReadTicket"`
	RecordSequence      uint64                    `json:"recordSequence"`
	NextHeaderDemand    bool                      `json:"nextHeaderDemand"`
	Parked              bool                      `json:"parked"`
	WireReadError       string                    `json:"wireReadError,omitempty"`
	ApplicationError    string                    `json:"applicationReadError,omitempty"`
	OwnerError          string                    `json:"ownerError,omitempty"`
	LastWireRead        inputCheckpointReadResult `json:"lastWireRead"`
	LastApplicationRead inputCheckpointReadResult `json:"lastApplicationRead"`
}

// tlsInputCheckpoint owns observations at the record adapter and immediately
// around tls.Conn.Read. It proves application-prefix exhaustion, not completion
// of TLS control messages: a fragmented post-handshake message may remain in
// crypto/tls's hand buffer and cannot contain HTTP plaintext.
type tlsInputCheckpoint struct {
	mu                        sync.Mutex
	sourceID                  string
	toolchain                 string
	handshakeVerified         bool
	wire, application         hash.Hash
	wireBytes, appBytes       int64
	nextApp, nextWire         uint64
	activeApp                 uint64
	activeWire                uint64
	newHeader                 bool
	parked                    bool
	recordSequence            uint64
	wireErr, appErr           error
	closed                    bool
	readDeadline              time.Time
	lease                     *tlsInputCheckpointLease
	ctx                       context.Context
	lastWireRead, lastAppRead inputCheckpointReadResult
	stopContext               func() bool
	deadlineChanges           int
	ownerErr                  error
}

type tlsInputCheckpointLease struct {
	owner    *tlsInputCheckpoint
	cut      inputCheckpointCut
	ready    chan struct{}
	release  chan struct{}
	notified bool
	released bool
	failure  string
}

func newTLSInputCheckpoint(sourceID string) *tlsInputCheckpoint {
	return &tlsInputCheckpoint{sourceID: sourceID, toolchain: runtime.Version(), wire: sha256.New(), application: sha256.New()}
}

func checkpointPrefix(size int64, digest hash.Hash) inputCheckpointPrefix {
	return inputCheckpointPrefix{Bytes: size, SHA256: hex.EncodeToString(digest.Sum(nil))}
}

func (o *tlsInputCheckpoint) verifiedHandshake(ctx context.Context) {
	o.mu.Lock()
	o.ctx = ctx
	o.handshakeVerified = true
	o.mu.Unlock()
}

func (o *tlsInputCheckpoint) beginApplicationRead() uint64 {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.nextApp++
	o.activeApp = o.nextApp
	return o.activeApp
}

func (o *tlsInputCheckpoint) endApplicationRead(ticket uint64, b []byte, err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.appBytes += int64(len(b))
	_, _ = o.application.Write(b)
	if o.appErr == nil {
		o.appErr = err
	}
	o.lastAppRead = checkpointReadResult(ticket, len(b), err)
	if o.activeApp == ticket {
		o.activeApp = 0
	}
	o.notifyLocked()
}

// Called only by the actual record reader, before its original underlying
// Read. There is no coordinator-owned socket read or interrupted TLS call.
func (o *tlsInputCheckpoint) beginWireRead(newHeader bool) (uint64, *tlsInputCheckpointLease, time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.nextWire++
	o.activeWire, o.newHeader = o.nextWire, newHeader
	var gate *tlsInputCheckpointLease
	if o.lease != nil && o.ackLocked(o.lease).Status == "acknowledged" {
		gate = o.lease
		o.parked = true
	}
	o.notifyLocked()
	return o.activeWire, gate, o.readDeadline
}

func (o *tlsInputCheckpoint) endWireRead(ticket uint64, b []byte, err error, recordComplete bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.wireBytes += int64(len(b))
	_, _ = o.wire.Write(b)
	if o.wireErr == nil {
		o.wireErr = err
	}
	o.lastWireRead = checkpointReadResult(ticket, len(b), err)
	if recordComplete {
		o.recordSequence++
	}
	if o.activeWire == ticket {
		o.activeWire, o.newHeader, o.parked = 0, false, false
	}
	o.notifyLocked()
}

func checkpointReadResult(ticket uint64, size int, err error) inputCheckpointReadResult {
	r := inputCheckpointReadResult{Ticket: ticket, Bytes: size}
	if err != nil {
		r.Error = err.Error()
	}
	return r
}

func (o *tlsInputCheckpoint) armVerifiedCut(cut inputCheckpointCut) (*tlsInputCheckpointLease, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.lease != nil {
		return nil, errors.New("TLS_CHECKPOINT_ALREADY_ARMED")
	}
	if cut.CheckpointID == "" || cut.SourceID == "" || cut.SourceID != o.sourceID || cut.Observed.Bytes < 0 ||
		cut.Observed != cut.Sent || cut.Sent != cut.HostWire {
		return nil, errors.New("TLS_CHECKPOINT_SOURCE_PREFIX_MISMATCH")
	}
	decoded, err := hex.DecodeString(cut.HostWire.SHA256)
	if err != nil || len(decoded) != sha256.Size {
		return nil, errors.New("TLS_CHECKPOINT_DIGEST_INVALID")
	}
	l := &tlsInputCheckpointLease{owner: o, cut: cut, ready: make(chan struct{}), release: make(chan struct{})}
	o.lease = l
	o.notifyLocked()
	return l, nil
}

func (o *tlsInputCheckpoint) ackLocked(l *tlsInputCheckpointLease) tlsApplicationPrefixAck {
	a := tlsApplicationPrefixAck{Contract: "go_tls_application_prefix_checkpoint_v1", Status: "unresolved", CheckpointID: l.cut.CheckpointID, SourceID: o.sourceID,
		Toolchain: o.toolchain, HandshakeVerified: o.handshakeVerified,
		Wire: checkpointPrefix(o.wireBytes, o.wire), Application: checkpointPrefix(o.appBytes, o.application),
		ApplicationRead: o.activeApp, WireRead: o.activeWire, RecordSequence: o.recordSequence,
		NextHeaderDemand: o.newHeader && o.activeWire != 0, Parked: o.parked,
		LastWireRead: o.lastWireRead, LastApplicationRead: o.lastAppRead}
	if o.wireErr != nil {
		a.WireReadError = o.wireErr.Error()
	}
	if o.appErr != nil {
		a.ApplicationError = o.appErr.Error()
	}
	if o.ownerErr != nil {
		a.OwnerError = o.ownerErr.Error()
	}
	switch {
	case l.failure != "":
		a.Reason = l.failure
	case l.released || o.lease != l:
		a.Reason = "TLS_CHECKPOINT_RELEASED"
	case o.toolchain != tlsApplicationCheckpointToolchain:
		a.Reason = "TLS_CHECKPOINT_TOOLCHAIN_UNVERIFIED"
	case o.closed:
		a.Reason = "TLS_CHECKPOINT_SOURCE_CLOSED"
	case o.ctx != nil && o.ctx.Err() != nil:
		a.Reason = "TLS_CHECKPOINT_SOURCE_CONTEXT_ENDED"
	case o.ownerErr != nil:
		a.Reason = "TLS_CHECKPOINT_OWNER_ERROR"
	case o.deadlineChanges != 0:
		a.Reason = "TLS_CHECKPOINT_READ_DEADLINE_CHANGING"
	case o.wireErr != nil || o.appErr != nil:
		a.Reason = "TLS_CHECKPOINT_READ_ERROR"
	case !o.handshakeVerified:
		a.Reason = "TLS_CHECKPOINT_HANDSHAKE_UNVERIFIED"
	case a.Wire.Bytes > l.cut.HostWire.Bytes:
		a.Reason = "TLS_CHECKPOINT_WIRE_PASSED_CUT"
	case a.Wire.Bytes == l.cut.HostWire.Bytes && a.Wire.SHA256 != l.cut.HostWire.SHA256:
		a.Reason = "TLS_CHECKPOINT_WIRE_DIGEST_MISMATCH"
	case a.Wire != l.cut.HostWire:
		a.Reason = "TLS_CHECKPOINT_AWAITING_WIRE"
	case o.activeApp == 0 || !a.NextHeaderDemand:
		a.Reason = "TLS_CHECKPOINT_AWAITING_OWNED_HEADER_DEMAND"
	default:
		a.Status = "acknowledged"
	}
	return a
}

func (o *tlsInputCheckpoint) notifyLocked() {
	l := o.lease
	if l == nil || l.notified {
		return
	}
	a := o.ackLocked(l)
	if a.Reason == "TLS_CHECKPOINT_AWAITING_WIRE" || a.Reason == "TLS_CHECKPOINT_AWAITING_OWNED_HEADER_DEMAND" {
		return
	}
	l.notified = true
	close(l.ready)
}

func (l *tlsInputCheckpointLease) snapshot() tlsApplicationPrefixAck {
	l.owner.mu.Lock()
	defer l.owner.mu.Unlock()
	return l.owner.ackLocked(l)
}

// Cancellation releases this checkpoint's gate, not the connection or Read.
// A returned acknowledgment must still be checked under the producer's hold
// before publication: a later real IO error can invalidate this live receipt.
func (l *tlsInputCheckpointLease) await(ctx context.Context) tlsApplicationPrefixAck {
	select {
	case <-l.ready:
		if err := ctx.Err(); err != nil {
			l.releaseWithReason(err.Error())
		}
		return l.snapshot()
	case <-ctx.Done():
		l.releaseWithReason(ctx.Err().Error())
		return l.snapshot()
	}
}

func (l *tlsInputCheckpointLease) releaseWithReason(reason string) {
	l.owner.mu.Lock()
	defer l.owner.mu.Unlock()
	if l.released {
		return
	}
	l.failure, l.released = reason, true
	close(l.release)
	l.owner.notifyLocked()
	if l.owner.lease == l {
		l.owner.lease = nil
	}
}

func (l *tlsInputCheckpointLease) releaseCut() { l.releaseWithReason("TLS_CHECKPOINT_RELEASED") }

func (o *tlsInputCheckpoint) invalidate(reason string, closed bool) {
	o.mu.Lock()
	o.closed = o.closed || closed
	if l := o.lease; l != nil {
		l.failure = reason
		if !l.released {
			l.released = true
			close(l.release)
		}
		o.notifyLocked()
		o.lease = nil
	}
	var stop func() bool
	if closed {
		stop, o.stopContext = o.stopContext, nil
	}
	o.mu.Unlock()
	// Stop does not join its callback; never wait for a source callback while
	// holding a checkpoint or TLS/application lock.
	if stop != nil {
		stop()
	}
}

func (o *tlsInputCheckpoint) changeReadDeadline(deadline time.Time, set func() error) error {
	o.mu.Lock()
	o.deadlineChanges++
	o.mu.Unlock()
	o.invalidate("TLS_CHECKPOINT_READ_DEADLINE_CHANGED", false)
	err := set()
	o.mu.Lock()
	o.deadlineChanges--
	if err == nil {
		o.readDeadline = deadline
	} else if o.ownerErr == nil {
		o.ownerErr = err
	}
	o.notifyLocked()
	o.mu.Unlock()
	return err
}

func waitTLSInputGate(l *tlsInputCheckpointLease, deadline time.Time) {
	if l == nil {
		return
	}
	if deadline.IsZero() {
		<-l.release
		return
	}
	// Honor the original source deadline while parked. On expiry resume the
	// same underlying Read; only that real Read returns its actual IO error.
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case <-l.release:
	case <-timer.C:
		l.releaseWithReason("TLS_CHECKPOINT_SOURCE_READ_DEADLINE")
	}
}

type tlsApplicationConn struct {
	*tls.Conn
	checkpoint *tlsInputCheckpoint
	readMu     sync.Mutex
}

// Call only after the explicit original handshake owner returned success.
func newTLSApplicationConn(ctx context.Context, conn *tls.Conn, checkpoint *tlsInputCheckpoint) *tlsApplicationConn {
	checkpoint.verifiedHandshake(ctx)
	// Existing cancellation can close a socket below the record adapter,
	// including while a protocol probe owns Read. Observe that owner ending
	// so a parked checkpoint cannot hide the original close from its reader.
	stop := context.AfterFunc(ctx, func() {
		checkpoint.invalidate("TLS_CHECKPOINT_SOURCE_CONTEXT_ENDED", true)
	})
	checkpoint.mu.Lock()
	ended := checkpoint.closed
	if !ended {
		checkpoint.stopContext = stop
	}
	checkpoint.mu.Unlock()
	if ended {
		stop()
	}
	return &tlsApplicationConn{Conn: conn, checkpoint: checkpoint}
}

func (c *tlsApplicationConn) Read(b []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	ticket := c.checkpoint.beginApplicationRead()
	n, err := c.Conn.Read(b)
	c.checkpoint.endApplicationRead(ticket, b[:n], err)
	return n, err
}

func (c *tlsApplicationConn) Close() error {
	c.checkpoint.invalidate("TLS_CHECKPOINT_SOURCE_CLOSED", true)
	return c.Conn.Close()
}

func tlsCheckpointOwner(conn net.Conn) *tlsInputCheckpoint {
	for {
		switch c := conn.(type) {
		case *tlsApplicationConn:
			return c.checkpoint
		case *tlsRecordBoundaryConn:
			return c.checkpoint
		case *retiringTunnelHTTPConn:
			conn = c.Conn
		case *bufferedConn:
			conn = c.Conn
		case *protocolReplayConn:
			conn = c.Conn
		default:
			return nil
		}
	}
}
