package netplane

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net"
	"net/http"
	"os"
	"reflect"
	"sync"
	"syscall"
	"time"

	"dev.vilox/engine/internal/store"
	"golang.org/x/net/http2"
)

// Produced only by the HTTP/1 server's idle reader, after StateIdle and its
// successful deadline installation, with no intervening application octets.
type http1IdleReadFacts struct {
	Producer      string `json:"producer"`
	ProtocolBytes int64  `json:"protocolBytes"`
	Error         string `json:"error"`
}

type tunnelHTTPRetirement struct {
	drainErr, actualCloseErr        error
	sourceIOFenced                  bool
	sourceCloseAttempted            bool
	sourceCloseCompleted            bool
	sourceCancellationRetired       bool
	sourceHandlersRetired           bool
	carrierRetirementErr            error
	protocolTerminalBasis           string
	protocolTerminalFacts           map[string]any
	httpHijackReadErr               error
	httpHijackReadInterrupted       bool
	httpHijackCompleted             bool
	http1ReadInterruptCount         int64
	http1ReadInterruptErr           error
	http1IdleRead                   *http1IdleReadFacts
	http1IdleReadErr                error
	http1IdleQualification          *http1IdleReadQualification
	httpConnectRetirement           *connectProtocolRetirement
	applicationReadBytes            int64
	applicationReadEOF              bool
	applicationReadErr              error
	protocolReadBytes               int64
	protocolReadEOF                 bool
	protocolReadEOFBeforeLocalClose bool
	readInterruptDeadlineSet        bool
	readDeadlineWasClear            bool
	applicationTailBytes            int64
	rawTailBytes                    int64
	applicationHandoffBytes         int64
	applicationHandoffErr           error
	applicationDrainBytes           int64
	applicationDrainAttempted       bool
	applicationDrainEOF             bool
	rawDrainAttempted               bool
	rawDrainEOF                     bool
	drainFailureStage               string
	closeContextErr                 error
	applicationTailSHA256           string
	rawTailSHA256                   string
	http1ApplicationReadSHA256      string
	http1RequestPrefix              *http1RequestPrefixFacts
	h2cUpgrade                      *httpH2CUpgradeFacts
	retiredInput                    *retiredProtocolInputFacts
	readInterrupts                  []retiredReadInterrupt
	readInterruptOriginals          []error
	retiredHTTP1                    *http1RequestPrefixFacts
	retiredConnectChild             *retiredProtocolInputFacts
	lastOriginalRead                inputCheckpointReadResult
	lastOriginalReadErr             error
	http1TLSInterrupts              *tlsHTTP1InterruptInventory
	http2TerminalContinuation       *http2TerminalContinuation
}

// These are retirement observations, not a claim that HTTP parsed the bytes.
// Keep the same facts on the source's gap and close events so a completed
// exchange cannot hide an unconfirmed connection tail.
func (r tunnelHTTPRetirement) facts() map[string]any {
	facts := map[string]any{
		"sourceIOFenced": r.sourceIOFenced, "sourceCloseAttempted": r.sourceCloseAttempted,
		"sourceCloseCompleted": r.sourceCloseCompleted, "sourceCancellationRetired": r.sourceCancellationRetired,
		"sourceHandlersRetired": r.sourceHandlersRetired,
		"applicationReadBytes":  r.applicationReadBytes, "applicationReadEOF": r.applicationReadEOF,
		"protocolReadBytes": r.protocolReadBytes, "protocolReadEOF": r.protocolReadEOF,
		"protocolReadEOFBeforeLocalClose":  r.protocolReadEOFBeforeLocalClose,
		"protocolReadInterruptDeadlineSet": r.readInterruptDeadlineSet, "protocolReadDeadlineWasClear": r.readDeadlineWasClear,
		"applicationTailBytes": r.applicationTailBytes, "rawTailBytes": r.rawTailBytes,
		"applicationHandoffBytes": r.applicationHandoffBytes,
		"applicationDrainBytes":   r.applicationDrainBytes, "applicationDrainAttempted": r.applicationDrainAttempted,
		"applicationDrainEOF": r.applicationDrainEOF, "rawDrainAttempted": r.rawDrainAttempted, "rawDrainEOF": r.rawDrainEOF,
		"httpHijackReadInterrupted": r.httpHijackReadInterrupted, "httpHijackCompleted": r.httpHijackCompleted,
		"http1ReadInterruptCount": r.http1ReadInterruptCount,
	}
	for key, err := range map[string]error{
		"applicationReadError": r.applicationReadErr, "applicationHandoffError": r.applicationHandoffErr,
		"drainError": r.drainErr, "actualCloseError": r.actualCloseErr, "closeContextError": r.closeContextErr,
		"carrierRetirementError":  r.carrierRetirementErr,
		"httpHijackReadError":     r.httpHijackReadErr,
		"http1ReadInterruptError": r.http1ReadInterruptErr,
	} {
		if err != nil {
			facts[key] = err.Error()
		}
	}
	if r.http1IdleRead != nil {
		facts["http1IdleRead"] = r.http1IdleRead
	}
	if r.h2cUpgrade != nil {
		facts["h2cUpgrade"] = r.h2cUpgrade
	}
	if r.http1ApplicationReadSHA256 != "" {
		facts["http1ApplicationReadSha256"] = r.http1ApplicationReadSHA256
	}
	if r.http1RequestPrefix != nil {
		facts["http1RequestPrefix"] = r.http1RequestPrefix
	}
	if r.protocolTerminalBasis != "" {
		facts["protocolTerminalBasis"] = r.protocolTerminalBasis
	}
	if r.protocolTerminalFacts != nil {
		facts["protocolTerminalFacts"] = r.protocolTerminalFacts
	}
	if r.httpConnectRetirement != nil {
		facts["httpConnectRetirement"] = r.httpConnectRetirement
	}
	if r.retiredInput != nil {
		facts["retiredInput"] = r.retiredInput
	}
	if r.http2TerminalContinuation != nil {
		facts["http2TerminalContinuation"] = r.http2TerminalContinuation
	}
	if r.http1TLSInterrupts != nil {
		facts["http1TLSInterrupts"] = r.http1TLSInterrupts
	}
	if r.drainFailureStage != "" {
		facts["drainFailureStage"] = r.drainFailureStage
	}
	if r.applicationTailSHA256 != "" {
		facts["applicationTailSHA256"] = r.applicationTailSHA256
	}
	if r.rawTailSHA256 != "" {
		facts["rawTailSHA256"] = r.rawTailSHA256
	}
	return facts
}

// A client with no server-initiated streams can acknowledge graceful shutdown
// with GOAWAY(NO_ERROR, lastStreamID=0), with no debug data. Match the entire
// drained plaintext frame, never its length alone.
var http2PeerGoAway = func() inputCheckpointPrefix {
	var frame bytes.Buffer
	_ = http2.NewFramer(&frame, nil).WriteGoAway(0, http2.ErrCodeNo, nil)
	hash := sha256.Sum256(frame.Bytes())
	return inputCheckpointPrefix{Bytes: int64(frame.Len()), SHA256: hex.EncodeToString(hash[:])}
}()

func (r tunnelHTTPRetirement) drainedHTTP2PeerGoAway(wireErrors []error) bool {
	if r.protocolTerminalBasis != "http2_graceful_goaway" || !r.sourceRetired() || r.http1RequestPrefix != nil ||
		r.applicationHandoffBytes != 0 || !r.readDeadlineWasClear || !r.readInterruptDeadlineSet ||
		!r.applicationDrainAttempted || !r.applicationDrainEOF || !r.rawDrainAttempted || !r.rawDrainEOF || r.rawTailBytes != 0 ||
		r.applicationReadErr != nil || r.closeContextErr != nil || r.carrierRetirementErr != nil || r.drainFailureStage != "" ||
		r.applicationDrainBytes != r.applicationTailBytes || r.applicationReadBytes-r.protocolReadBytes != r.applicationTailBytes ||
		(inputCheckpointPrefix{Bytes: r.applicationTailBytes, SHA256: r.applicationTailSHA256}) != http2PeerGoAway {
		return false
	}
	// Only the temporary deadline set by this close can explain a wire error.
	// Compare the original error identity before the receipt serializes it.
	if len(wireErrors) == 0 {
		return r.applicationHandoffErr == nil || errors.Is(r.applicationHandoffErr, io.EOF)
	}
	return len(wireErrors) == 1 && errors.Is(wireErrors[0], os.ErrDeadlineExceeded) &&
		errors.Is(r.applicationHandoffErr, wireErrors[0])
}

// Retirement ends this source's influence on future windows. It does not
// repair its failed protocol, unread tail or any window that included them.
func (r tunnelHTTPRetirement) sourceRetired() bool {
	return r.sourceIOFenced && r.sourceCloseAttempted && r.sourceCloseCompleted &&
		r.actualCloseErr == nil && r.sourceCancellationRetired && r.sourceHandlersRetired
}

// TLS handshake records have already been consumed before this owner is
// created. Only a fully drained, actually closed stream with no decrypted
// application data proves an empty HTTP connection.
func (r tunnelHTTPRetirement) cleanEmpty() bool {
	return r.applicationReadBytes == 0 && r.applicationReadEOF && r.applicationReadErr == nil && r.drainErr == nil && r.actualCloseErr == nil
}

// HTTP owns protocol reads until Close begins. Close then joins that reader,
// sends the protocol/TCP write-side terminators, and drains the peer before
// retiring the socket. A successful socket Close alone cannot prove a clean
// capture: unread application data and failed drains remain separate facts.
type retiringTunnelHTTPConn struct {
	net.Conn
	ctx                              context.Context
	physical                         net.Conn
	readMu                           sync.Mutex
	writeMu                          sync.Mutex
	mu                               sync.Mutex
	closing                          bool
	localCloseStarted                bool
	readDeadline                     time.Time
	httpHijacking                    bool
	httpHijackAbort                  bool
	httpHijackReadErr                error
	httpConnectDone                  chan struct{}
	inputDomainID                    string
	inputPhysicalID                  string
	connectLive                      *connectLiveInputOwner
	nextParserRead, activeParserRead uint64
	activeWireOwner                  *transparentIngress
	activeWireErrorStart             int
	http1HandlerEnded                bool
	http1ReadAbort                   bool
	http1ReadAbortErr                error
	http1Idle                        bool
	http1IdleDeadline                bool
	http1IdleBytes                   int64
	result                           tunnelHTTPRetirement
	applicationTail                  hash.Hash
	http2                            *http2Retirement
	http2Gate                        *http2IngressGate
	http1                            *http1Retirement
	http1Upgraded                    bool
	http2Replay                      *captureBuffer
	http2ReplayOffset                int
	http2ReplayDigest                hash.Hash
	once                             sync.Once
	closeOnce                        sync.Once
	stopCancellation                 func() bool
	cancelled                        chan struct{}

	http1ApplicationDigest hash.Hash
	readInterruptCharge    int
}

func newRetiringTunnelHTTPConn(ctx context.Context, conn net.Conn) *retiringTunnelHTTPConn {
	physical := conn
	if secure := tunnelHTTPUnderlyingTLS(conn); secure != nil {
		physical = secure.NetConn()
	}
	c := &retiringTunnelHTTPConn{Conn: conn, ctx: ctx, physical: physical, cancelled: make(chan struct{}), applicationTail: sha256.New(), http1ApplicationDigest: sha256.New()}
	inputOwner, _ := ctx.Value(tunnelHTTPInputOwnerKey{}).(tunnelHTTPInputOwner)
	c.inputDomainID = inputOwner.domainID
	c.inputPhysicalID = c.inputDomainID
	if inputOwner.ingress != nil && inputOwner.ingress.parentTunnelID != "" {
		c.inputPhysicalID = inputOwner.ingress.parentTunnelID
	}
	c.stopCancellation = context.AfterFunc(ctx, func() {
		defer close(c.cancelled)
		c.closeSocket()
	})
	return c
}

// A protocol probe may replay already decrypted application bytes. Keep TLS
// close_notify and the underlying TCP FIN in the same retirement owner.
func tunnelHTTPUnderlyingTLS(conn net.Conn) *tls.Conn {
	for {
		switch typed := conn.(type) {
		case *protocolReplayConn:
			conn = typed.Conn
		case *bufferedConn:
			conn = typed.Conn
		case *tls.Conn:
			return typed
		case *tlsApplicationConn:
			return typed.Conn
		default:
			return nil
		}
	}
}

func (c *retiringTunnelHTTPConn) Read(b []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	c.mu.Lock()
	closing := c.closing
	if !closing {
		c.result.http1IdleQualification = nil
	}
	c.nextParserRead++
	parserTicket := c.nextParserRead
	c.activeParserRead = parserTicket
	c.beginOriginalWireReadLocked()
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		if c.activeParserRead == parserTicket {
			c.activeParserRead = 0
			c.activeWireOwner = nil
		}
		c.signalOriginalWireLocked()
		c.mu.Unlock()
	}()
	if closing {
		return 0, io.EOF
	}
	if tlsOwner := tlsCheckpointOwner(c.Conn); tlsOwner != nil {
		tlsOwner.setParserRead(parserTicket)
		defer tlsOwner.setParserRead(0)
	}
	if c.http2 != nil {

		b = b[:c.http2.readLimit(len(b))]
		if c.http2Gate != nil {
			return c.readGatedHTTP2(b)
		}
		if c.http2Replay != nil && c.http2ReplayOffset < c.http2Replay.Len() {
			n := copy(b, c.http2Replay.Bytes()[c.http2ReplayOffset:])
			c.http2ReplayOffset += n
			c.http2.observe(b[:n], true, parserTicket)
			c.mu.Lock()
			c.result.h2cUpgrade.ReplayedBytes += int64(n)
			_, _ = c.http2ReplayDigest.Write(b[:n])
			c.result.h2cUpgrade.ReplayedSHA256 = hex.EncodeToString(c.http2ReplayDigest.Sum(nil))
			c.mu.Unlock()
			// These exact bytes already passed the application/source reader.
			// Only their H2 parser delivery is new, not another socket read.
			return n, nil
		}
	}
	n, err := c.Conn.Read(b)
	if c.http2 != nil && n != 0 {
		c.http2.observe(b[:n], true, parserTicket)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.result.lastOriginalRead = checkpointReadResult(parserTicket, n, err)
	c.result.lastOriginalReadErr = err
	c.result.applicationReadBytes += int64(n)
	if errors.Is(err, io.EOF) {
		c.result.applicationReadEOF = true
	}
	if c.closing {
		c.result.applicationTailBytes += int64(n)
		c.result.applicationHandoffBytes += int64(n)
		_, _ = c.applicationTail.Write(b[:n])
		c.result.applicationHandoffErr = err
		// Close owns classification after joining this reader. The temporary
		// deadline itself is not a failed peer drain; other errors and every
		// intercepted byte remain in its retirement receipt.
		return 0, io.EOF
	}
	if err != nil && !errors.Is(err, io.EOF) {
		var timeout net.Error
		if n == 0 && len(b) == 1 && c.http1ReadAbort && errors.As(err, &timeout) && timeout.Timeout() {
			// finishRequest joins its speculative one-byte reader before
			// restoring the deadline. Keep this candidate separate until
			// that actual restoration confirms the server-owned handoff.
			c.http1ReadAbortErr = errors.Join(c.http1ReadAbortErr, err)
			c.signalOriginalWireLocked()
		} else if n == 0 && c.httpHijacking && c.httpHijackAbort && errors.As(err, &timeout) && timeout.Timeout() {
			// net/http joins its speculative reader before handing the socket
			// to Hijack. Keep the observed abort separate until Hijack succeeds
			// and confirms that its forced deadline was restored.
			c.httpHijackReadErr = errors.Join(c.httpHijackReadErr, err)
			c.httpHijackAbort = false
			c.result.httpHijackReadInterrupted = true
			c.signalOriginalWireLocked()
		} else {
			if c.http1 != nil && !c.http1Upgraded && c.http2 == nil && c.http1Idle && c.http1IdleDeadline &&
				n == 0 && c.result.protocolReadBytes == c.http1IdleBytes && c.result.applicationReadErr == nil &&
				!c.httpHijacking && c.ctx.Err() == nil && !c.readDeadline.IsZero() && !time.Now().Before(c.readDeadline) &&
				errors.As(err, &timeout) && timeout.Timeout() && timeout.Temporary() && errors.Is(err, os.ErrDeadlineExceeded) {
				c.result.http1IdleRead = &http1IdleReadFacts{Producer: "go_http1_idle_reader_v1", ProtocolBytes: c.http1IdleBytes, Error: err.Error()}
				c.result.http1IdleReadErr = err
				c.observeHTTP1IdleRead(time.Now().UnixNano())
			}
			c.result.applicationReadErr = errors.Join(c.result.applicationReadErr, err)
		}
	}
	if c.http1 != nil && !c.http1Upgraded {
		_, _ = c.http1ApplicationDigest.Write(b[:n])
		c.http1.observe(b[:n])
	}
	c.result.protocolReadBytes += int64(n)
	c.result.protocolReadEOF = c.result.protocolReadEOF || errors.Is(err, io.EOF)
	// Only an actual protocol Read observed before this owner's close fence
	// and cancellation qualifies. Close's synthetic EOF and joined handoff do
	// not establish a naturally exhausted client prefix.
	c.result.protocolReadEOFBeforeLocalClose = c.result.protocolReadEOFBeforeLocalClose ||
		errors.Is(err, io.EOF) && !c.localCloseStarted && c.ctx.Err() == nil
	return n, err
}

type tunnelHTTPRetirementKey struct{}

// Only the explicit Hijack owner may identify net/http's background-read abort.
// An ordinary read timeout, or an already expired deadline, is still a failure.
func tunnelHTTPHijack(ctx context.Context, hijacker http.Hijacker) (net.Conn, *bufio.ReadWriter, error) {
	c, ok := ctx.Value(tunnelHTTPRetirementKey{}).(*retiringTunnelHTTPConn)
	if !ok {
		return hijacker.Hijack()
	}
	c.mu.Lock()
	c.httpHijacking = true
	c.mu.Unlock()
	conn, buffered, err := hijacker.Hijack()
	c.mu.Lock()
	c.httpHijacking = false
	c.result.httpHijackCompleted = err == nil
	c.result.httpHijackReadErr = errors.Join(c.result.httpHijackReadErr, c.httpHijackReadErr)
	if err != nil || !c.readDeadline.IsZero() || ctx.Err() != nil || c.ctx.Err() != nil {
		c.result.applicationReadErr = errors.Join(c.result.applicationReadErr, c.httpHijackReadErr)
	} else {
		c.recordPlainReadInterrupt("hijack", c.httpHijackReadErr)
	}
	c.httpHijackReadErr = nil
	c.httpHijackAbort = false
	c.signalOriginalWireLocked()
	c.mu.Unlock()
	return conn, buffered, err
}

func (c *retiringTunnelHTTPConn) SetReadDeadline(deadline time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	err := c.Conn.SetReadDeadline(deadline)
	if err == nil {
		c.observeReadDeadline(deadline)
	} else {
		c.result.http1IdleQualification = nil
		if c.http1ReadAbort {
			c.result.applicationReadErr = errors.Join(c.result.applicationReadErr, err)
		}
		c.settleHTTP1ReadAbortLocked(false)
	}
	return err
}

func (c *retiringTunnelHTTPConn) SetDeadline(deadline time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	err := c.Conn.SetDeadline(deadline)
	if err == nil {
		c.observeReadDeadline(deadline)
	} else {
		c.result.http1IdleQualification = nil
		if c.http1ReadAbort {
			c.result.applicationReadErr = errors.Join(c.result.applicationReadErr, err)
		}
		c.settleHTTP1ReadAbortLocked(false)
	}
	return err
}

// Called under mu after the actual deadline setter succeeds. No particular
// net/http sentinel timestamp is assumed; the owned interruption must change
// a cleared read deadline into an immediately expired one while the explicit
// Hijack or HTTP/1 response owner joins its background reader.
func (c *retiringTunnelHTTPConn) observeReadDeadline(deadline time.Time) {
	now := time.Now()
	c.result.http1IdleQualification = nil
	if c.http1Idle {
		// StateIdle precedes exactly the idle deadline. A later deadline is
		// the header/body reader's and cannot inherit this qualification.
		if c.http1IdleDeadline || deadline.IsZero() || !deadline.After(now) {
			c.http1Idle, c.http1IdleDeadline = false, false
		} else {
			c.http1IdleDeadline = true
		}
	}
	if c.httpHijacking && !deadline.IsZero() && deadline.Before(now) && c.readDeadline.IsZero() {
		c.httpHijackAbort = true
	}
	if c.http1ReadAbort {
		c.settleHTTP1ReadAbortLocked(deadline.IsZero() && !c.closing && c.ctx.Err() == nil)
	}
	// The HTTP/1 adapter owns protocol cleanup after a returned or explicitly
	// aborted handler. Header/idle/body deadlines and Hijack have different
	// owners; a past deadline alone never identifies this background abort.
	if c.http1HandlerEnded && !c.closing && !c.httpHijacking && c.ctx.Err() == nil &&
		c.readDeadline.IsZero() && !deadline.IsZero() && deadline.Before(now) {
		c.http1ReadAbort = true
	}
	if !deadline.IsZero() && !deadline.Before(now) {
		c.http1HandlerEnded = false
	}
	c.readDeadline = deadline
}

func (c *retiringTunnelHTTPConn) settleHTTP1ReadAbortLocked(confirmed bool) {
	if err := c.http1ReadAbortErr; err != nil {
		if confirmed {
			if owner := tlsCheckpointOwner(c.Conn); owner != nil && c.http1 != nil && c.http1.failure == "" {
				owner.qualifyHTTP1ReadInterrupt(c.result.lastOriginalRead.Ticket, err, c.http1.admitted, c.http1.prefix.pool, c.http1.prefix.workspace)
			}
			c.result.http1ReadInterruptCount++
			c.result.http1ReadInterruptErr = errors.Join(c.result.http1ReadInterruptErr, err)
			c.recordPlainReadInterrupt("http1_background_abort", err)
		} else {
			c.result.applicationReadErr = errors.Join(c.result.applicationReadErr, err)
		}
	}
	c.http1ReadAbort, c.http1ReadAbortErr = false, nil
	c.http1HandlerEnded = false
	c.signalOriginalWireLocked()
}

// net/http publishes StateIdle only after finishRequest has joined the
// background reader and flushed the response. Header parsing has a separate
// deadline even before the next handler is admitted.
func (c *retiringTunnelHTTPConn) http1ConnectionState(state http.ConnState) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if state == http.StateIdle && c.http1 != nil && !c.http1Upgraded && !c.closing && c.ctx.Err() == nil {
		c.http1Idle = true
		c.http1IdleDeadline = false
		c.http1IdleBytes = c.result.protocolReadBytes
	} else if state == http.StateActive {
		c.http1Idle, c.http1IdleDeadline = false, false
	}
}

func (c *retiringTunnelHTTPConn) http1HandlerStarted(request *http.Request) *http.Request {
	c.mu.Lock()
	c.settleHTTP1ReadAbortLocked(false)
	c.http1HandlerEnded = false
	c.http1Idle, c.http1IdleDeadline = false, false
	if c.http1 != nil {
		request = c.http1.admittedRequest(request)
	}
	c.mu.Unlock()
	return request
}

func (c *retiringTunnelHTTPConn) snapshotHTTP1Checkpoint() (*http1CheckpointSnapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.http1CheckpointOwnerError(); err != nil {
		return nil, err
	}
	return c.http1.checkpointSnapshot(), nil
}

// Caller holds mu. These are live-prefix checks, not the terminal finish path.
func (c *retiringTunnelHTTPConn) http1CheckpointOwnerError() error {
	if c.closing || c.localCloseStarted || c.ctx.Err() != nil || c.http1 == nil || c.http1Upgraded || c.httpHijacking || c.result.httpHijackCompleted || c.http2 != nil {
		return errors.New("HTTP1_CHECKPOINT_OWNER_UNAVAILABLE")
	}
	if err := errors.Join(c.result.applicationReadErr, c.http1ReadAbortErr, c.httpHijackReadErr); err != nil {
		return errors.Join(errors.New("HTTP1_CHECKPOINT_READ_ERROR"), err)
	}
	return nil
}

// Raw wire errors remain evidence. Only the same live HTTP/1 response owner
// can acknowledge its joined one-byte reader after restoring the deadline.
func (c *retiringTunnelHTTPConn) checkpointHTTP1WireReadErrors(readErrors []error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.http1CheckpointOwnerError(); err != nil {
		return err
	}
	if c.http1ReadAbort || int64(len(readErrors)) != c.result.http1ReadInterruptCount {
		return errors.New("HTTP1_CHECKPOINT_WIRE_INTERRUPTS_UNCONFIRMED")
	}
	for _, err := range readErrors {
		if !errors.Is(c.result.http1ReadInterruptErr, err) {
			return errors.New("HTTP1_CHECKPOINT_WIRE_ERROR_UNOWNED")
		}
	}
	if owner := tlsCheckpointOwner(c.Conn); owner != nil {
		proof := owner.http1InterruptInventory()
		if proof == nil || proof.DomainID != c.inputDomainID || proof.WireErrors != uint64(len(readErrors)) {
			return errors.New("TLS_HTTP1_CHECKPOINT_INTERRUPTS_UNCONFIRMED")
		}
	}
	return nil
}

func (c *retiringTunnelHTTPConn) revalidateHTTP1Checkpoint(prefix *http1RequestPrefixFacts, tickets []*requestAdmissionTicket, domainID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.http1CheckpointOwnerError(); err != nil {
		return err
	}
	h := c.http1
	if h.domainID != domainID || h.failure != "" || h.bytes != prefix.ClientBytes || int64(h.prefix.Len()) != h.bytes ||
		hex.EncodeToString(h.digest.Sum(nil)) != prefix.ClientSHA256 || h.admitted != prefix.AdmittedRequests ||
		hex.EncodeToString(h.acknowledgments.Sum(nil)) != prefix.AcknowledgedSHA256 || len(h.admissionTickets) != len(tickets) {
		return errors.New("HTTP1_CHECKPOINT_FRONTIER_CHANGED")
	}
	for i, ticket := range tickets {
		if h.admissionTickets[i] != ticket {
			return errors.New("HTTP1_CHECKPOINT_ADMISSION_CHANGED")
		}
	}
	return nil
}

func (c *retiringTunnelHTTPConn) http1CheckpointAdmissions() (*http1RequestPrefixFacts, []store.NetworkRequestAdmission, []*requestAdmissionTicket, error) {
	snapshot, err := c.snapshotHTTP1Checkpoint()
	if err != nil {
		return nil, nil, nil, err
	}
	prefix := snapshot.parse()
	admissions, tickets, err := snapshot.admissions()
	return prefix, admissions, tickets, err
}

// A live parser-prefix receipt does not close/join IO or wait for responses.
// It cannot by itself establish upstream exhaustion or first publication.
func (c *retiringTunnelHTTPConn) http1Checkpoint() (*http1RequestPrefixFacts, error) {
	snapshot, err := c.snapshotHTTP1Checkpoint()
	if err != nil {
		return nil, err
	}
	return snapshot.parse(), nil
}

func (c *retiringTunnelHTTPConn) http1HandlerReturned() {
	c.mu.Lock()
	if c.http1 != nil {
		c.http1.returned++
	}
	if !c.closing && !c.result.httpHijackCompleted {
		c.http1HandlerEnded = true
	}
	c.mu.Unlock()
}

func (c *retiringTunnelHTTPConn) http1HandlerAborted() {
	c.mu.Lock()
	if c.http1 != nil {
		c.http1.aborted++
	}
	if !c.closing && !c.result.httpHijackCompleted {
		c.http1HandlerEnded = true
	}
	c.mu.Unlock()
}

func connectHeaderDigest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

type connectLiveInputOwner struct {
	http          *retiringTunnelHTTPConn
	parent, child *transparentIngress
	input         *connectProtocolInputConn
	handoff       connectProtocolHandoff
	authority     string
	status        int
	admission     *requestAdmissionTicket
	physical      store.NetworkTransportIdentity
	tickets       []*requestAdmissionTicket
}

func (o *connectLiveInputOwner) headerCheckpoint(readErrors []error) (liveInputCheckpointFacts, error) {
	c := o.http
	c.mu.Lock()
	defer c.mu.Unlock()
	f := liveInputCheckpointFacts{Status: "unresolved", DomainID: o.parent.id}
	h := c.http1
	reject := func(reason string) (liveInputCheckpointFacts, error) {
		prefixBytes, admitted, tickets := 0, int64(0), 0
		if h != nil {
			prefixBytes = h.prefix.Len()
			admitted = h.admitted
			tickets = len(h.admissionTickets)
		}
		return f, &connectCheckpointError{Code: "NETWORK_RECORDING_CONNECT_HEADER_UNRESOLVED", Reason: reason, Details: fmt.Sprintf("parent=%s child=%s parentErrors=%d hijackCompleted=%t hijacking=%t hijackInterrupted=%t hijackJoinedError=%t hijackCandidate=%t h1Pending=%t h1Candidate=%t applicationError=%t deadlineClear=%t closing=%t localClose=%t contextEnded=%t headerBytes=%d readAheadBytes=%d parentReadBytes=%d retainedBytes=%d parsed=%d admitted=%d headerTickets=%d tickets=%d", o.parent.id, o.child.id, len(readErrors), c.result.httpHijackCompleted, c.httpHijacking, c.result.httpHijackReadInterrupted, c.result.httpHijackReadErr != nil, c.httpHijackReadErr != nil, c.http1ReadAbort, c.http1ReadAbortErr != nil, c.result.applicationReadErr != nil, c.readDeadline.IsZero(), c.closing, c.localCloseStarted, c.ctx.Err() != nil, o.handoff.HeaderBytes, o.handoff.ReadAheadBytes, o.handoff.ParentReadBytes, prefixBytes, o.handoff.ParsedRequests, admitted, len(o.tickets), tickets)}
	}
	switch {
	case c.connectLive != o:
		return reject("connect_owner_changed")
	case c.closing || c.localCloseStarted || c.ctx.Err() != nil:
		return reject("parent_ending")
	case !c.result.httpHijackCompleted || c.httpHijacking || !c.readDeadline.IsZero():
		return reject("hijack_join_or_deadline")
	case h == nil || h.domainID != o.parent.id:
		return reject("header_domain")
	case h.failure != "":
		return reject("header_retention")
	case errors.Join(c.result.applicationReadErr, c.http1ReadAbortErr, c.httpHijackReadErr) != nil || c.http1ReadAbort:
		return reject("pending_or_application_read_error")
	case o.handoff.Error != "" || !o.handoff.OwnerTransferred:
		return reject("handoff_unconfirmed")
	case o.handoff.HeaderBytes <= 0 || o.handoff.ParentReadBytes != o.handoff.HeaderBytes+o.handoff.ReadAheadBytes:
		return reject("handoff_byte_ranges")
	case o.handoff.ParsedRequests != h.admitted || h.bytes != o.handoff.ParentReadBytes || int64(h.prefix.Len()) != h.bytes:
		return reject("header_prefix_inventory")
	case hex.EncodeToString(h.acknowledgments.Sum(nil)) != o.handoff.AcknowledgedSHA256 || o.handoff.ParsedSHA256 != o.handoff.AcknowledgedSHA256:
		return reject("header_metadata_ack")
	case int64(h.prefix.Len()) < o.handoff.HeaderBytes:
		return reject("header_range")
	case connectHeaderDigest(h.prefix.Bytes()[:o.handoff.HeaderBytes]) != o.handoff.HeaderSHA256:
		return reject("header_digest")
	case connectHeaderDigest(h.prefix.Bytes()[o.handoff.HeaderBytes:]) != o.handoff.ReadAheadSHA256:
		return reject("readahead_digest")
	case o.status < 200 || o.status >= 300 || o.admission == nil:
		return reject("connect_admission")
	case len(o.tickets) != len(h.admissionTickets):
		return reject("header_ticket_count")
	}
	select {
	case <-c.httpConnectDone:
		return reject("child_already_retired")
	default:
	}
	// These are only this original parent domain's qualified errors. The
	// physical inventory is partitioned before entering this header verifier.
	joined := errors.Join(c.result.http1ReadInterruptErr, c.result.httpHijackReadErr)
	expected := c.result.http1ReadInterruptCount
	if c.result.httpHijackReadErr != nil {
		if !c.result.httpHijackReadInterrupted {
			return reject("hijack_interruption_unconfirmed")
		}
		expected++
	}
	if int64(len(readErrors)) != expected {
		return reject("parent_interrupt_count")
	}
	for _, e := range readErrors {
		if !errors.Is(joined, e) {
			return reject("parent_error_unowned")
		}
	}
	for i, t := range o.tickets {
		if h.admissionTickets[i] != t {
			return reject("header_ticket_identity")
		}
		a := t.facts()
		if a.DomainID != o.parent.id || a.Ordinal != uint64(i+1) || a.FlowID == "" {
			return reject("header_admission_identity")
		}
		f.Admissions = append(f.Admissions, a)
	}
	if len(f.Admissions) == 0 || f.Admissions[len(f.Admissions)-1] != o.admission.facts() || int64(len(f.Admissions)) != o.handoff.ParsedRequests {
		return reject("connect_last_admission")
	}
	f.tickets = append([]*requestAdmissionTicket(nil), o.tickets...)
	f.Status = "acknowledged"
	return f, nil
}

// A finite empty H2 prefix is witnessed by the actual pending parser Read and
// its owned TLS application/record demand. It is neither EOF nor an exclusion.
type http2UnstartedPrefixAck struct {
	Contract                 string `json:"contract"`
	DomainID                 string `json:"domainId"`
	ParserReadTicket         uint64 `json:"parserReadTicket"`
	TLSApplicationReadTicket uint64 `json:"tlsApplicationReadTicket"`
	TLSWireReadTicket        uint64 `json:"tlsWireReadTicket"`
	ClientPrefaceUnstarted   bool   `json:"clientPrefaceUnstarted"`
}

func (c *retiringTunnelHTTPConn) checkpointUnstartedHTTP2(domain string, tlsOwner *tlsInputCheckpoint, a tlsApplicationPrefixAck) (*http2UnstartedPrefixAck, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	invalid := errors.New("HTTP2_UNSTARTED_PREFIX_NOT_OWNED")
	if domain == "" || domain != c.inputDomainID || a.SourceID != domain || tlsOwner == nil || tlsCheckpointOwner(c.Conn) != tlsOwner || c.closing || c.localCloseStarted || c.ctx.Err() != nil || c.http2 == nil || c.http1 != nil || c.http2Replay != nil || c.http2Gate != nil || c.result.protocolReadBytes != 0 || c.result.applicationReadBytes != 0 || c.activeParserRead == 0 || errors.Join(c.result.applicationReadErr, c.result.httpHijackReadErr) != nil || a.Status != "acknowledged" || a.TerminalInput || a.ApplicationReader != "http" || a.Application != (inputCheckpointPrefix{Bytes: 0, SHA256: hex.EncodeToString(sha256.New().Sum(nil))}) || a.ApplicationRead == 0 || a.WireRead == 0 || a.ParserRead != c.activeParserRead || !a.NextHeaderDemand {
		return nil, invalid
	}
	h := c.http2
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.incomingBytes != 0 || h.incoming.count != 0 || h.incoming.preface != len(http2.ClientPreface) || h.incoming.used != 0 || h.incoming.left != 0 || h.incoming.copied != 0 || h.incoming.continuation != 0 || h.incoming.endStream || h.readAck || len(h.errors) != 0 || h.failed || h.pending || h.admittedRequests != 0 || h.completedRequests != 0 || len(h.streams) != 0 || h.upgrade != nil || h.requestAccountingIncomplete {
		return nil, invalid
	}
	return &http2UnstartedPrefixAck{Contract: "go_http2_unstarted_preface_checkpoint_v1", DomainID: domain, ParserReadTicket: c.activeParserRead, TLSApplicationReadTicket: a.ApplicationRead, TLSWireReadTicket: a.WireRead, ClientPrefaceUnstarted: true}, nil
}

type tunnelHTTPConnectRetirement struct {
	protocol    *connectProtocolRetirement
	terminal    string
	protocolErr error
	nested      *tunnelHTTPRetirement
}

// CONNECT ends this HTTP parser's ownership, not the socket. Hijack has joined
// its background reader; detach only its actual buffered bytes, then let the
// nested protocol own all later reads, close and drain receipts.
func (c *retiringTunnelHTTPConn) transferHTTPConnect(reader *bufio.Reader, parent, child *transparentIngress, protocol *connectProtocolRetirement, admission *requestAdmissionTicket, status int) (*connectProtocolInputConn, func(tunnelHTTPConnectRetirement), error) {
	prefix := make([]byte, reader.Buffered())
	if _, err := io.ReadFull(reader, prefix); err != nil {
		return nil, nil, err
	}
	var header []byte
	protocol.Handoff, header = c.connectHandoff(prefix, protocol.Authority, parent)
	c.mu.Lock()
	c.httpConnectDone = make(chan struct{})
	done := c.httpConnectDone
	c.mu.Unlock()
	source := newConnectProtocolInput(&bufferedConn{Conn: c.Conn, reader: bufio.NewReader(io.MultiReader(bytes.NewReader(prefix), c.Conn))}, child.ctx, header, parent.n.captureMemory, parent.l.workspaceID)
	c.mu.Lock()
	live := &connectLiveInputOwner{http: c, parent: parent, child: child, input: source, handoff: protocol.Handoff, authority: protocol.Authority, status: status, admission: admission, physical: protocol.PhysicalSource}
	if c.http1 != nil {
		live.tickets = append([]*requestAdmissionTicket(nil), c.http1.admissionTickets...)
	}
	c.connectLive = live
	c.mu.Unlock()
	return source, func(receipt tunnelHTTPConnectRetirement) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if receipt.nested != nil {
			c.result.drainErr = errors.Join(c.result.drainErr, receipt.nested.drainErr)
			c.result.actualCloseErr = errors.Join(c.result.actualCloseErr, receipt.nested.actualCloseErr)
			c.result.retiredConnectChild = receipt.nested.retiredInput
		}
		if receipt.protocolErr != nil {
			c.result.drainErr = errors.Join(c.result.drainErr, receipt.protocolErr)
		}
		if receipt.terminal != "" {
			c.result.drainErr = errors.Join(c.result.drainErr, errors.New(receipt.terminal))
		}
		c.result.httpConnectRetirement = receipt.protocol
		close(done)
	}, nil
}

func (c *retiringTunnelHTTPConn) Write(b []byte) (int, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.mu.Lock()
	closing := c.closing
	c.mu.Unlock()
	if closing {
		return 0, net.ErrClosed
	}
	n, err := c.Conn.Write(b)
	if c.http2 != nil {
		c.http2.observe(b[:n], false)
		if err != nil || n != len(b) {
			c.http2.responseWriteError()
		}
	}
	return n, err
}

// The WebSocket owner has joined both pumps and forwarded both valid Close
// frames. Its hijacked reader may still hold read-ahead: retain that tail as
// unparsed evidence rather than turning it into protocol completion.
func websocketTerminal(conn net.Conn, tail []byte) {
	for {
		switch typed := conn.(type) {
		case *notifyConn:
			conn = typed.Conn
		case *boundConn:
			conn = typed.Conn
		case *bufferedConn:
			conn = typed.Conn
		case *retiringTunnelHTTPConn:
			typed.mu.Lock()
			typed.result.protocolTerminalBasis = "websocket_close_handshake"
			typed.result.applicationTailBytes += int64(len(tail))
			_, _ = typed.applicationTail.Write(tail)
			typed.mu.Unlock()
			return
		default:
			return
		}
	}
}

// These are carrier teardown failures, not EOF. They may be separated from
// protocol integrity only after an explicit protocol terminal and an empty
// observed tail. Timeouts, TLS errors, cancellation and parser errors retain
// their original failure classification.
func terminalCarrierError(err error) bool {
	if err == syscall.ECONNRESET || err == syscall.ENOTCONN || err == syscall.EPIPE {
		return true
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		causes := joined.Unwrap()
		if len(causes) == 0 {
			return false
		}
		for _, cause := range causes {
			if !terminalCarrierError(cause) {
				return false
			}
		}
		return true
	}
	if wrapped, ok := err.(interface{ Unwrap() error }); ok {
		return terminalCarrierError(wrapped.Unwrap())
	}
	return false
}

func (c *retiringTunnelHTTPConn) closeSocket() {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.localCloseStarted = true
		c.result.sourceCloseAttempted = true
		c.mu.Unlock()
		err := c.physical.Close()
		c.mu.Lock()
		c.result.actualCloseErr = err
		c.result.sourceCloseCompleted = true
		c.mu.Unlock()
	})
}

func tunnelHTTPWriteCloser(conn net.Conn) (interface{ CloseWrite() error }, error) {
	for {
		switch typed := conn.(type) {
		case *boundConn:
			conn = typed.Conn
		case *bufferedConn:
			conn = typed.Conn
		case *protocolReplayConn:
			conn = typed.Conn
		case *transparentSourceConn:
			conn = typed.Conn
		case *tlsRecordBoundaryConn:
			conn = typed.Conn
		case *httpConnectSourceConn:
			conn = typed.Conn
		default:
			writer, ok := conn.(interface{ CloseWrite() error })
			if !ok {
				return nil, errors.New("HTTP_TUNNEL_HALF_CLOSE_UNSUPPORTED")
			}
			return writer, nil
		}
	}
}

func (c *retiringTunnelHTTPConn) Close() error {
	c.once.Do(func() {
		defer func() {
			c.mu.Lock()
			if owner := tlsCheckpointOwner(c.Conn); owner != nil {
				owner.releaseHTTP1Interrupts()
			}
			if c.http1 != nil {
				if !c.result.httpHijackCompleted && !c.http1Upgraded {
					c.result.retiredHTTP1 = parseHTTP1Prefix(c.http1.prefixFacts(), c.http1.prefix.Bytes(), false, false)
					c.result.retiredHTTP1.Producer = "go_http1_retired_request_prefix_v1"
				}
				c.result.http1RequestPrefix = c.http1.finish(c.result.httpHijackCompleted && !c.http1Upgraded)
				if !c.http1Upgraded {
					c.result.http1ApplicationReadSHA256 = hex.EncodeToString(c.http1ApplicationDigest.Sum(nil))
				}
			}
			c.mu.Unlock()
		}()
		c.mu.Lock()
		if owner := tlsCheckpointOwner(c.Conn); owner != nil && c.http1 != nil && c.http2 == nil {
			c.result.http1TLSInterrupts = owner.http1InterruptInventory()
		}
		c.closing = true
		c.settleHTTP1ReadAbortLocked(false)
		transferred := c.httpConnectDone
		c.mu.Unlock()
		if transferred != nil {
			<-transferred
			c.mu.Lock()
			c.result.closeContextErr = c.ctx.Err()
			c.result.drainErr = errors.Join(c.result.drainErr, c.result.applicationReadErr, c.result.closeContextErr)
			c.mu.Unlock()
			if !c.stopCancellation() {
				<-c.cancelled
			}
			return
		}
		// Join the protocol reader before examining framing or draining. This
		// temporary deadline is a handoff, never evidence of peer termination.
		stage := "interrupt_protocol_read"
		c.mu.Lock()
		c.result.readDeadlineWasClear = c.readDeadline.IsZero()
		err := c.Conn.SetReadDeadline(time.Now())
		c.result.readInterruptDeadlineSet = err == nil
		c.mu.Unlock()
		c.readMu.Lock()
		defer c.readMu.Unlock()
		// Flush receipts must be stable when GOAWAY and END_STREAM are
		// examined. Fence new writes and join an in-flight server writer.
		c.writeMu.Lock()
		defer c.writeMu.Unlock()
		c.mu.Lock()
		// closing rejects all later IO; these locks also join every operation
		// that passed that fence before Close began. Late server goroutines
		// can return only synthetic EOF/ErrClosed, never touch the source.
		c.result.sourceIOFenced = true
		c.mu.Unlock()
		if err == nil {
			stage = "restore_read_deadline"
			err = c.Conn.SetReadDeadline(time.Time{})
		}
		c.mu.Lock()
		if c.http1Upgraded && c.http1 != nil {
			c.result.http1RequestPrefix = c.http1.finish(false)
			c.http1 = nil
			if !c.result.http1RequestPrefix.ParserAcknowledged {
				err = errors.Join(err, errors.New("HTTP1_UPGRADE_PREFIX_UNCONFIRMED"))
			}
		}
		if c.http2Replay != nil {
			remaining := c.http2Replay.Bytes()[c.http2ReplayOffset:]
			if len(remaining) != 0 {
				c.result.applicationTailBytes += int64(len(remaining))
				_, _ = c.applicationTail.Write(remaining)
				err = errors.Join(err, errors.New("HTTP2_UPGRADE_READAHEAD_UNCONSUMED"))
			}
			c.http2Replay.close()
			c.http2Replay = nil
		}
		if c.http2Gate != nil {
			gate := c.http2Gate
			pending := gate.raw.Bytes()[gate.offset:]
			if len(pending) != 0 {
				c.result.applicationTailBytes += int64(len(pending))
				_, _ = c.applicationTail.Write(pending)
				err = errors.Join(err, errors.New("HTTP2_INGRESS_HEADERS_UNCONSUMED"))
				stage = "http2_ingress_gate"
			}
			if gate.failure != nil && !errors.Is(gate.failure, io.EOF) {
				err = errors.Join(err, gate.failure)
				stage = "http2_ingress_gate"
			}
			gate.raw.close()
			c.http2Gate = nil
		}
		// Keep source/deadline/parser errors separate before merging the H2
		// owner's original bidirectional protocol verdict. A request-domain
		// consumer must never classify errors by splitting drainErr's text.
		requestSourceErr := errors.Join(c.result.drainErr, err)
		if c.http2 != nil {
			terminal, facts, protocolErr := c.http2.terminal()
			err = errors.Join(err, protocolErr)
			c.result.protocolTerminalFacts = facts
			if terminal && (!c.http1Upgraded || err == nil) {
				c.result.protocolTerminalBasis = "http2_graceful_goaway"
			}
		}
		terminal := c.result.protocolTerminalBasis != ""
		readErr, handoffErr := c.result.applicationReadErr, c.result.applicationHandoffErr
		idle := c.result.http1IdleRead
		idleSourceErr := c.result.http1IdleReadErr
		protocolBytes, hijacked := c.result.protocolReadBytes, c.result.httpHijackCompleted
		ownedReadInterrupt := c.result.readInterruptDeadlineSet && c.result.readDeadlineWasClear && c.result.applicationHandoffBytes == 0
		c.mu.Unlock()
		var carrierErr error
		separateCarrier := func(observed error) error {
			if terminal && terminalCarrierError(observed) {
				carrierErr = errors.Join(carrierErr, observed)
				return nil
			}
			return observed
		}
		// Protocol termination can explain a later carrier reset, never a
		// parser/TLS failure or cancellation. Preserve both original reads.
		// Preserve a real idle timeout in the receipt. Its original server
		// owner may still retire this same source after clearing the deadline;
		// it is neither a request replay nor evidence of EOF or an empty tail.
		var idleReadErr error
		idleReadOnly := readErr
		for idleReadOnly != nil {
			joined, ok := idleReadOnly.(interface{ Unwrap() []error })
			if !ok {
				break
			}
			causes := joined.Unwrap()
			if len(causes) != 1 {
				idleReadOnly = nil
				break
			}
			idleReadOnly = causes[0]
		}
		if idle != nil && idleSourceErr != nil && errors.Is(idleReadOnly, idleSourceErr) &&
			idle.ProtocolBytes == protocolBytes &&
			c.ctx.Err() == nil && !hijacked {
			idleReadErr = readErr
			c.mu.Lock()
			if q := c.result.http1IdleQualification; q != nil {
				// readMu is held and the actual deadline restoration succeeded.
				q.ReadJoined = err == nil && q.Read == c.result.lastOriginalRead && errors.Is(idleSourceErr, c.result.lastOriginalReadErr)
				q.DeadlineRestored = q.ReadJoined && q.DeadlineUnixNano == c.readDeadline.UnixNano()
			}
			c.mu.Unlock()
		} else {
			failure := separateCarrier(readErr)
			err = errors.Join(err, failure)
			requestSourceErr = errors.Join(requestSourceErr, failure)
		}
		// Only this successful deadline handoff from a cleared deadline can
		// explain the joined reader's OS deadline error. Preserve the raw error
		// in applicationHandoffError; other timeouts remain capture failures.
		if handoffErr != nil && !errors.Is(handoffErr, io.EOF) && !(ownedReadInterrupt && errors.Is(handoffErr, os.ErrDeadlineExceeded)) {
			failure := separateCarrier(handoffErr)
			err = errors.Join(err, failure)
			requestSourceErr = errors.Join(requestSourceErr, failure)
		}
		if err == nil {
			if secure := tunnelHTTPUnderlyingTLS(c.Conn); secure != nil {
				stage = "tls_close_write"
				err = separateCarrier(secure.CloseWrite())
				requestSourceErr = errors.Join(requestSourceErr, err)
			}
		}
		if err == nil {
			stage = "tcp_close_write"
			var writer interface{ CloseWrite() error }
			writer, err = tunnelHTTPWriteCloser(c.physical)
			if err == nil {
				err = separateCarrier(writer.CloseWrite())
			}
			requestSourceErr = errors.Join(requestSourceErr, err)
		}
		var applicationTail, rawTail int64
		applicationEOF, rawEOF := false, false
		applicationAttempted, rawAttempted := false, false
		rawDigest := sha256.New()
		if err == nil {
			stage = "application_drain"
			applicationAttempted = true
			var applicationWriter io.Writer = c.applicationTail
			if c.http1 != nil && !c.http1Upgraded {
				applicationWriter = io.MultiWriter(c.applicationTail, c.http1ApplicationDigest)
			}
			applicationTail, err = io.Copy(applicationWriter, c.Conn)
			applicationEOF = err == nil
			err = separateCarrier(err)
			requestSourceErr = errors.Join(requestSourceErr, err)
			if err == nil && c.physical != c.Conn {
				stage = "raw_drain"
				rawAttempted = true
				rawTail, err = io.Copy(rawDigest, c.physical)
				rawEOF = err == nil
				err = separateCarrier(err)
				requestSourceErr = errors.Join(requestSourceErr, err)
			}
		}
		c.mu.Lock()
		if err != nil {
			c.result.drainFailureStage = stage
		}
		c.result.closeContextErr = c.ctx.Err()
		c.result.carrierRetirementErr = carrierErr
		c.result.drainErr = errors.Join(c.result.drainErr, idleReadErr, err, c.result.closeContextErr)
		c.result.applicationReadBytes += applicationTail
		c.result.applicationReadEOF = c.result.applicationReadEOF || applicationEOF
		c.result.applicationTailBytes += applicationTail
		c.result.rawTailBytes += rawTail
		c.result.applicationDrainBytes = applicationTail
		c.result.applicationDrainAttempted = applicationAttempted
		c.result.applicationDrainEOF = applicationEOF
		c.result.rawDrainAttempted = rawAttempted
		c.result.rawDrainEOF = rawEOF
		if c.result.applicationTailBytes != 0 {
			c.result.applicationTailSHA256 = hex.EncodeToString(c.applicationTail.Sum(nil))
		}
		if rawTail != 0 {
			c.result.rawTailSHA256 = hex.EncodeToString(rawDigest.Sum(nil))
		}
		if c.result.applicationTailBytes != 0 || c.result.rawTailBytes != 0 {
			c.result.drainErr = errors.Join(c.result.drainErr, errors.New("HTTP_TUNNEL_UNPARSED_TAIL"))
		}
		if c.http2 != nil {
			prefix := c.result.protocolTerminalFacts["requestPrefix"].(http2RequestPrefixFacts)
			message := ""
			if failure := errors.Join(requestSourceErr, idleReadErr, c.result.closeContextErr); failure != nil {
				message = failure.Error()
			}
			prefix.RequestSourceError = &message
			c.result.protocolTerminalFacts["requestPrefix"] = prefix
		}
		c.mu.Unlock()
		c.closeSocket()
		if !c.stopCancellation() {
			<-c.cancelled
		}
		c.mu.Lock()
		c.result.sourceCancellationRetired = true
		c.mu.Unlock()
	})
	result := c.retirement()
	return errors.Join(result.drainErr, result.actualCloseErr)
}

func (c *retiringTunnelHTTPConn) retirement() tunnelHTTPRetirement {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.result
}

// This proof belongs to the original retired protocol owner. It has no future
// native checkpoint ID and does not turn a local read interruption into EOF.
type retiredProtocolInputFacts struct {
	Contract            string                            `json:"contract"`
	DomainID            string                            `json:"domainId"`
	Wire                inputCheckpointPrefix             `json:"wire"`
	Client              inputCheckpointPrefix             `json:"client"`
	Read                inputCheckpointReadResult         `json:"read"`
	ReadEnd             string                            `json:"readEnd"`
	OwnedReadInterrupt  bool                              `json:"ownedReadInterrupt"`
	IOJoined            bool                              `json:"ioJoined"`
	HandlersJoined      bool                              `json:"handlersJoined"`
	SourceClosed        bool                              `json:"sourceClosed"`
	CancellationJoined  bool                              `json:"cancellationJoined"`
	TLS                 *tlsRetiredInputPrefix            `json:"tls,omitempty"`
	HTTP1               *http1RequestPrefixFacts          `json:"http1,omitempty"`
	HTTP2               *http2RetiredRequestPrefixFacts   `json:"http2,omitempty"`
	Publications        []store.NetworkRequestPublication `json:"publications"`
	Connect             *retiredConnectInputFacts         `json:"connect,omitempty"`
	ReadInterrupts      []retiredReadInterrupt            `json:"readInterrupts,omitempty"`
	IdleRead            *http1IdleReadQualification       `json:"idleRead,omitempty"`
	readErrorIdentities []error
	readErrorIdentity   error
}

type retiredConnectInputFacts struct {
	PhysicalSource     store.NetworkTransportIdentity    `json:"physicalSource"`
	ParentTunnelID     string                            `json:"parentTunnelId"`
	TunnelID           string                            `json:"tunnelId"`
	Authority          string                            `json:"authority"`
	Status             int                               `json:"status"`
	Handoff            connectProtocolHandoff            `json:"handoff"`
	Input              connectProtocolInputFacts         `json:"input"`
	HeaderPublications []store.NetworkRequestPublication `json:"headerPublications"`
	Child              *retiredProtocolInputFacts        `json:"child"`
}

func retiredTicketPublications(tickets []*requestAdmissionTicket) ([]store.NetworkRequestPublication, bool) {
	out := make([]store.NetworkRequestPublication, 0, len(tickets))
	for _, ticket := range tickets {
		r, done := ticket.snapshot()
		if !done || r.Err != nil || r.Admission != ticket.facts() || r.Source.Admission == nil || *r.Source.Admission != r.Admission || r.FirstPublicationSeq <= 0 {
			return nil, false
		}
		out = append(out, store.NetworkRequestPublication{Admission: r.Admission, Source: r.Source, FirstPublicationSeq: r.FirstPublicationSeq})
	}
	return out, true
}

// Called after Close joined original reads/writes and the actual server joined
// its handlers, but before the same budgeted protocol retention is released.
func (c *retiringTunnelHTTPConn) freezeRetiredInput() {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer func() {
		if c.readInterruptCharge != 0 {
			c.http1.prefix.pool.release(c.http1.prefix.workspace, c.readInterruptCharge)
			c.readInterruptCharge = 0
			c.result.readInterrupts = nil
			c.result.readInterruptOriginals = nil
			c.result.http1IdleQualification = nil
		}
	}()
	r := &c.result
	if !r.sourceHandlersRetired || r.actualCloseErr != nil || c.inputDomainID == "" {
		return
	}
	if c.http2 != nil && c.http1 == nil && c.connectLive == nil && tlsCheckpointOwner(c.Conn) != nil &&
		(r.drainFailureStage == "tls_close_write" || r.drainFailureStage == "restore_read_deadline") && r.drainErr != nil &&
		r.sourceIOFenced && r.sourceCloseCompleted && r.sourceCancellationRetired {
		r.http2TerminalContinuation = c.freezeHTTP2TerminalContinuation()
	}
	p := &retiredProtocolInputFacts{Contract: "go_retired_protocol_input_v2", DomainID: c.inputDomainID, Publications: []store.NetworkRequestPublication{}, HandlersJoined: true,
		ReadInterrupts: append([]retiredReadInterrupt(nil), r.readInterrupts...)}
	if tlsCheckpointOwner(c.Conn) == nil {
		interrupts := r.http1ReadInterruptCount
		if r.httpHijackReadInterrupted {
			interrupts++
		}
		if int64(len(p.ReadInterrupts)) != interrupts {
			return
		}
	}
	if o := c.connectLive; o != nil {
		child := r.retiredConnectChild
		protocol := r.httpConnectRetirement
		if child == nil || protocol == nil || o.handoff.Error != "" || !o.handoff.OwnerTransferred || !r.httpHijackCompleted || c.httpHijackReadErr != nil || r.applicationReadErr != nil || protocol.UpstreamCloseError != "" || protocol.ProtocolReadError != "" {
			return
		}
		header, ok := retiredTicketPublications(o.tickets)
		if !ok || int64(len(header)) != o.handoff.ParsedRequests {
			return
		}
		p.Connect = &retiredConnectInputFacts{PhysicalSource: o.physical, ParentTunnelID: o.parent.id, TunnelID: o.child.id, Authority: o.authority, Status: o.status, Handoff: o.handoff, Input: protocol.Input, HeaderPublications: header, Child: child}
		p.Wire = inputCheckpointPrefix{Bytes: protocol.Input.CombinedBytes, SHA256: protocol.Input.CombinedSHA256}
		p.Client = p.Wire
		p.IOJoined, p.SourceClosed, p.CancellationJoined = child.IOJoined, child.SourceClosed, child.CancellationJoined
		p.Publications = append(header, child.Publications...)
		p.readErrorIdentity = errors.Join(r.http1ReadInterruptErr, r.httpHijackReadErr, child.readErrorIdentity)
	} else {
		if !r.sourceIOFenced || !r.sourceCloseCompleted || !r.sourceCancellationRetired || r.applicationTailBytes != 0 || r.rawTailBytes != 0 || r.applicationHandoffBytes != 0 || r.lastOriginalRead.Ticket == 0 || r.lastOriginalRead.Bytes != 0 {
			return
		}
		p.IOJoined, p.SourceClosed, p.CancellationJoined = true, true, true
		if q := r.http1IdleQualification; q != nil && q.ReadJoined && q.DeadlineRestored &&
			q.Read == r.lastOriginalRead && errors.Is(r.http1IdleReadErr, r.lastOriginalReadErr) &&
			retiredReadErrorsOwned(r.http1IdleReadErr, r.applicationReadErr) && retiredReadErrorsOwned(r.http1IdleReadErr, r.drainErr) &&
			r.applicationHandoffErr == nil && r.closeContextErr == nil && r.carrierRetirementErr == nil &&
			r.applicationDrainAttempted && r.applicationDrainEOF && (c.physical == c.Conn || r.rawDrainAttempted && r.rawDrainEOF) {
			proof := *q
			proof.SourceDrained = true
			p.IdleRead = &proof
			p.readErrorIdentities = append(append([]error{}, r.readInterruptOriginals...), r.http1IdleReadErr)
		}
		p.Read = r.lastOriginalRead
		p.OwnedReadInterrupt = r.readInterruptDeadlineSet && r.readDeadlineWasClear && r.applicationHandoffErr != nil && errors.Is(r.applicationHandoffErr, os.ErrDeadlineExceeded)
		if errors.Is(r.lastOriginalReadErr, io.EOF) {
			p.ReadEnd = "eof"
		} else if errors.Is(r.lastOriginalReadErr, os.ErrDeadlineExceeded) {
			p.ReadEnd = "deadline"
		} else {
			return
		}
		p.readErrorIdentity = r.lastOriginalReadErr
		if !retiredReadErrorsOwned(p.readErrorIdentity, r.applicationReadErr) || !retiredReadErrorsOwned(p.readErrorIdentity, r.applicationHandoffErr) {
			return
		}
		if owner := tlsCheckpointOwner(c.Conn); owner != nil {
			p.TLS = owner.retiredInput(p.OwnedReadInterrupt, r.applicationHandoffErr)
			if p.TLS == nil || p.TLS.ParserRead != p.Read.Ticket {
				return
			}
			if p.TLS.ApplicationEOFRecord != nil && (!r.protocolReadEOFBeforeLocalClose || !r.applicationDrainAttempted || !r.applicationDrainEOF || !r.rawDrainAttempted || !r.rawDrainEOF) {
				return
			}
			p.Wire, p.Client = p.TLS.Wire, p.TLS.Application
			if history := p.TLS.HTTP1Interrupts; history != nil {
				if c.http1 == nil || c.http2 != nil || r.http1ReadInterruptCount < int64(history.WireErrors) || r.http1ReadInterruptCount > int64(history.WireErrors)+1 {
					return
				}
				if r.http1ReadInterruptCount == int64(history.WireErrors)+1 {
					// The final original return may itself have been qualified by
					// H1 before Close. It must be that exact ticket, not another abort.
					full := r.http1TLSInterrupts
					if full == nil || full.DomainID != p.DomainID || full.WireErrors != uint64(r.http1ReadInterruptCount) || !verifyTLSHTTP1InterruptInventory(full, p.Wire, p.Client) {
						return
					}
					last := full.Entries[len(full.Entries)-1]
					if last.ParserRead != p.TLS.ParserRead || last.WireRead != p.TLS.WireRead || last.ApplicationRead != p.TLS.ApplicationRead || last.Wire != p.Wire || last.Application != p.Client {
						return
					}
				}
				p.readErrorIdentity = errors.Join(p.readErrorIdentity, r.http1ReadInterruptErr)
			}
		} else if r.applicationReadErr != nil && p.IdleRead == nil || !r.applicationDrainAttempted || !r.applicationDrainEOF || c.physical != c.Conn && (!r.rawDrainAttempted || !r.rawDrainEOF) {
			return
		}
		var tickets []*requestAdmissionTicket
		if c.http2 != nil {
			p.HTTP2, tickets = c.retiredHTTP2Prefix()
			if p.HTTP2 == nil {
				return
			}
			p.Client = p.HTTP2.Client
		} else if c.http1 != nil && !c.http1Upgraded {
			p.HTTP1 = r.retiredHTTP1
			if p.HTTP1 == nil {
				return
			}
			p.Client = inputCheckpointPrefix{Bytes: p.HTTP1.ClientBytes, SHA256: p.HTTP1.ClientSHA256}
			tickets = c.http1.admissionTickets
			if p.TLS == nil {
				if p.IdleRead != nil {
					p.ReadEnd = "http1_idle_deadline"
				} else if p.lastReadIsHTTP1Abort() {
					p.ReadEnd = "http1_background_abort"
				}
				p.readErrorIdentity = errors.Join(p.readErrorIdentity, r.http1ReadInterruptErr)
			}
		} else {
			return
		}
		if p.TLS == nil {
			p.Wire = p.Client
			if p.ReadEnd == "deadline" && !p.OwnedReadInterrupt {
				return
			}
		}
		var ok bool
		p.Publications, ok = retiredTicketPublications(tickets)
		if !ok {
			return
		}
	}
	if verifyRetiredProtocolInput(p, c.inputPhysicalID) {
		r.retiredInput = p
	}
}

func (p *retiredProtocolInputFacts) ownsWireErrors(readErrors []error) bool {
	if p.IdleRead != nil {
		if len(p.readErrorIdentities) != len(readErrors) || len(readErrors) != len(p.ReadInterrupts)+1 {
			return false
		}
		for i, observed := range readErrors {
			matches := 0
			for j, original := range p.readErrorIdentities {
				if errors.Is(original, observed) {
					if i != j {
						return false
					}
					matches++
				}
			}
			if matches != 1 {
				return false
			}
		}
		return true
	}
	for _, err := range readErrors {
		if !errors.Is(p.readErrorIdentity, err) {
			return false
		}
	}
	return true
}

// A retired TLS deadline bounds a finite prefix, not peer EOF. Preserve the
// original failure and accept no additional unowned read failure in that proof.
func retiredReadErrorsOwned(original, observed error) bool {
	if observed == nil {
		return true
	}
	if joined, ok := observed.(interface{ Unwrap() []error }); ok {
		for _, cause := range joined.Unwrap() {
			if !retiredReadErrorsOwned(original, cause) {
				return false
			}
		}
		return true
	}
	return errors.Is(original, observed)
}

func verifyRetiredProtocolInput(p *retiredProtocolInputFacts, physical string) bool {
	if p == nil || p.Contract != "go_retired_protocol_input_v2" || p.DomainID == "" || !p.IOJoined || !p.HandlersJoined || !p.SourceClosed || !p.CancellationJoined || p.Wire.Bytes < 0 || !validLowerSHA256(p.Wire.SHA256) || p.Client.Bytes < 0 || !validLowerSHA256(p.Client.SHA256) || !verifyRetiredReadInterrupts(p) || !verifyHTTP1IdleRead(p) {
		return false
	}
	if c := p.Connect; c != nil {
		h, i := c.Handoff, c.Input
		if p.TLS != nil || p.HTTP1 != nil || p.HTTP2 != nil || c.ParentTunnelID != p.DomainID || c.PhysicalSource.TunnelID != physical || c.TunnelID == "" || c.TunnelID == p.DomainID || c.Authority == "" || c.Status < 200 || c.Status >= 300 || !h.OwnerTransferred || h.Error != "" || h.HeaderBytes <= 0 || h.ReadAheadBytes < 0 || h.ParentReadBytes != h.HeaderBytes+h.ReadAheadBytes || h.ParsedRequests != int64(len(c.HeaderPublications)) || len(c.HeaderPublications) == 0 || !validLowerSHA256(h.HeaderSHA256) || !validLowerSHA256(h.ReadAheadSHA256) || !validLowerSHA256(h.ParsedSHA256) || h.ParsedSHA256 != h.AcknowledgedSHA256 || i.Producer != "go_connect_tunnel_input_v1" || i.ReadBytes < h.ReadAheadBytes || !validLowerSHA256(i.ReadSHA256) || i.CombinedBytes != h.HeaderBytes+i.ReadBytes || p.Wire != (inputCheckpointPrefix{Bytes: i.CombinedBytes, SHA256: i.CombinedSHA256}) || p.Client != p.Wire || !i.LocalCloseStarted || !i.SourceClosed || i.SourceCloseError != "" || c.Child == nil || c.Child.DomainID != c.TunnelID || c.Child.Wire != (inputCheckpointPrefix{Bytes: i.ReadBytes, SHA256: i.ReadSHA256}) || !verifyRetiredProtocolInput(c.Child, physical) {
			return false
		}
		if !verifyRetiredConnectReadErrors(p) {
			return false
		}
		if len(p.Publications) != len(c.HeaderPublications)+len(c.Child.Publications) {
			return false
		}
		for j, pub := range append(append([]store.NetworkRequestPublication{}, c.HeaderPublications...), c.Child.Publications...) {
			if !reflect.DeepEqual(pub, p.Publications[j]) {
				return false
			}
		}
		return validRetiredPublications(p.DomainID, physical, c.HeaderPublications)
	}
	if p.Read.Ticket == 0 || p.Read.Bytes != 0 || !(p.ReadEnd == "eof" && p.Read.Error == io.EOF.Error() || p.ReadEnd == "deadline" && (p.TLS != nil || p.OwnedReadInterrupt) && p.Read.Error != "" || p.ReadEnd == "http1_background_abort" && !p.OwnedReadInterrupt && p.lastReadIsHTTP1Abort() || p.ReadEnd == "http1_idle_deadline" && p.IdleRead != nil) || (p.HTTP1 == nil) == (p.HTTP2 == nil) {
		return false
	}
	if p.TLS != nil {
		if !verifyTLSRetiredInput(p.TLS) || p.TLS.DomainID != p.DomainID || p.TLS.Wire != p.Wire || p.TLS.Application != p.Client || p.TLS.ParserRead != p.Read.Ticket || p.TLS.ReadEnd != p.ReadEnd || p.TLS.HTTP1Interrupts != nil && p.HTTP1 == nil {
			return false
		}
	} else if p.Wire != p.Client {
		return false
	}
	admissions := make([]store.NetworkRequestAdmission, 0, len(p.Publications))
	for _, pub := range p.Publications {
		admissions = append(admissions, pub.Admission)
	}
	if h := p.HTTP2; h != nil {
		if h.DomainID != p.DomainID || h.Client != p.Client || !verifyHTTP2RetiredPrefix(h, admissions) {
			return false
		}
	} else {
		h := p.HTTP1
		if h.Producer != "go_http1_retired_request_prefix_v1" || !h.ParserAcknowledged || !h.RetainedComplete || !h.RequestBoundary || h.Error != "" || h.UpgradedRequests != 0 || h.ClientBytes != p.Client.Bytes || h.ClientSHA256 != p.Client.SHA256 || h.ParserConsumedBytes != h.ClientBytes || h.ParsedRequests != h.AdmittedRequests || h.AdmittedRequests != int64(len(admissions)) || !validLowerSHA256(h.ParsedSHA256) || h.ParsedSHA256 != h.AcknowledgedSHA256 {
			return false
		}
	}
	return validRetiredPublications(p.DomainID, physical, p.Publications)
}

func validRetiredPublications(domain, physical string, pubs []store.NetworkRequestPublication) bool {
	for i, p := range pubs {
		a := p.Admission
		if a.DomainID != domain || a.Ordinal != uint64(i+1) || a.FlowID == "" || p.Source.FlowID != a.FlowID || p.Source.TunnelID != physical || p.Source.Admission == nil || *p.Source.Admission != a || p.FirstPublicationSeq <= 0 {
			return false
		}
	}
	return true
}
