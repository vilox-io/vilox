package netplane

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"net"
	"net/http"
	"os"
	"reflect"
	"runtime"
	"sync"
	"time"

	"dev.vilox/engine/internal/store"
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

// These facts are recorded only at the actual adapter/application Read returns.
// A raw EOF must be a zero-byte read for a new record header, inside the exact
// application ticket that subsequently returned its own strict zero-byte EOF.
type tlsInputEOFFacts struct {
	WireRead               inputCheckpointReadResult `json:"wireRead"`
	Wire                   inputCheckpointPrefix     `json:"wire"`
	WireAtRecordHeader     bool                      `json:"wireAtRecordHeader"`
	OwnedApplicationRead   uint64                    `json:"ownedApplicationRead"`
	ApplicationEOFObserved bool                      `json:"applicationEOFObserved"`
	ApplicationRead        inputCheckpointReadResult `json:"applicationRead"`
	Application            inputCheckpointPrefix     `json:"application"`
	ApplicationReader      string                    `json:"applicationReader"`
}

// A finite retired reader is not an EOF or a live checkpoint. These cursors
// are captured at the original raw/application Read returns, before teardown.
type tlsRetiredInputPrefix struct {
	Contract              string                      `json:"contract"`
	DomainID              string                      `json:"domainId"`
	Toolchain             string                      `json:"toolchain"`
	HandshakeVerified     bool                        `json:"handshakeVerified"`
	Wire                  inputCheckpointPrefix       `json:"wire"`
	Application           inputCheckpointPrefix       `json:"application"`
	WireRead              inputCheckpointReadResult   `json:"wireRead"`
	ApplicationRead       inputCheckpointReadResult   `json:"applicationRead"`
	ParserRead            uint64                      `json:"parserReadTicket"`
	ApplicationReader     string                      `json:"applicationReader"`
	RecordSequence        uint64                      `json:"recordSequence"`
	WireAtRecordHeader    bool                        `json:"wireAtRecordHeader"`
	ApplicationReturned   bool                        `json:"applicationReturned"`
	ReadEnd               string                      `json:"readEnd"`
	OwnedReadInterrupt    bool                        `json:"ownedReadInterrupt"`
	PriorReadErrorsAbsent bool                        `json:"priorReadErrorsAbsent"`
	HTTP1Interrupts       *tlsHTTP1InterruptInventory `json:"http1Interrupts,omitempty"`
	ApplicationEOFRecord  *inputCheckpointReadResult  `json:"applicationEofRecord,omitempty"`
}

// Produced at the failed initial handshake's original return, before an
// application adapter exists. Input is the already retained source prefix.
type tlsInitialHandshakeEOF struct {
	Contract          string                    `json:"contract"`
	DomainID          string                    `json:"domainId"`
	Toolchain         string                    `json:"toolchain"`
	Wire              inputCheckpointPrefix     `json:"wire"`
	Read              inputCheckpointReadResult `json:"read"`
	RecordSequence    uint64                    `json:"recordSequence"`
	AtRecordHeader    bool                      `json:"atRecordHeader"`
	HandshakeReturned bool                      `json:"handshakeReturned"`
	ApplicationReads  uint64                    `json:"applicationReads"`
	ApplicationBytes  int64                     `json:"applicationBytes"`
	Input             []byte                    `json:"input"`
}

type tlsApplicationPrefixAck struct {
	Contract               string                      `json:"contract"`
	Status                 string                      `json:"status"`
	Reason                 string                      `json:"reason,omitempty"`
	CheckpointID           string                      `json:"checkpointId"`
	SourceID               string                      `json:"sourceId"`
	Toolchain              string                      `json:"toolchain"`
	HandshakeVerified      bool                        `json:"handshakeVerified"`
	Wire                   inputCheckpointPrefix       `json:"wire"`
	Application            inputCheckpointPrefix       `json:"application"`
	ApplicationRead        uint64                      `json:"applicationReadTicket"`
	ApplicationReader      string                      `json:"applicationReader"`
	ParserRead             uint64                      `json:"parserReadTicket"`
	WireRead               uint64                      `json:"wireReadTicket"`
	RecordSequence         uint64                      `json:"recordSequence"`
	NextHeaderDemand       bool                        `json:"nextHeaderDemand"`
	Parked                 bool                        `json:"parked"`
	WireReadError          string                      `json:"wireReadError,omitempty"`
	ApplicationError       string                      `json:"applicationReadError,omitempty"`
	WireNonEOFError        string                      `json:"wireNonEofError,omitempty"`
	ApplicationNonEOFError string                      `json:"applicationNonEofError,omitempty"`
	OwnerError             string                      `json:"ownerError,omitempty"`
	LastWireRead           inputCheckpointReadResult   `json:"lastWireRead"`
	LastApplicationRead    inputCheckpointReadResult   `json:"lastApplicationRead"`
	TerminalInput          bool                        `json:"terminalInput"`
	InputEOF               *tlsInputEOFFacts           `json:"inputEof,omitempty"`
	HTTP1Interrupts        *tlsHTTP1InterruptInventory `json:"http1Interrupts,omitempty"`
}

type tlsHTTP1ReadInterrupt struct {
	Ordinal          uint64                    `json:"ordinal"`
	ParserRead       uint64                    `json:"parserReadTicket"`
	ApplicationRead  inputCheckpointReadResult `json:"applicationRead"`
	WireRead         inputCheckpointReadResult `json:"wireRead"`
	Wire             inputCheckpointPrefix     `json:"wire"`
	Application      inputCheckpointPrefix     `json:"application"`
	RecordSequence   uint64                    `json:"recordSequence"`
	AtRecordHeader   bool                      `json:"atRecordHeader"`
	ReadJoined       bool                      `json:"readJoined"`
	DeadlineRestored bool                      `json:"deadlineRestored"`
}

type tlsHTTP1InterruptInventory struct {
	Contract          string                  `json:"contract"`
	DomainID          string                  `json:"domainId"`
	WireErrors        uint64                  `json:"wireErrors"`
	ApplicationErrors uint64                  `json:"applicationErrors"`
	Entries           []tlsHTTP1ReadInterrupt `json:"entries"`
}

type tlsHTTP1InterruptObservation struct {
	facts               tlsHTTP1ReadInterrupt
	appTicket           uint64
	appReturned         bool
	wireError, appError error
}

// tlsInputCheckpoint owns observations at the record adapter and immediately
// around tls.Conn.Read. It proves application-prefix exhaustion, not completion
// of TLS control messages: a fragmented post-handshake message may remain in
// crypto/tls's hand buffer and cannot contain HTTP plaintext.
type tlsInputCheckpoint struct {
	mu                            sync.Mutex
	sourceID                      string
	toolchain                     string
	handshakeVerified             bool
	wire, application             hash.Hash
	wireBytes, appBytes           int64
	nextApp, nextWire             uint64
	activeApp                     uint64
	parserRead, activeParserRead  uint64
	applicationReader             string
	activeApplicationReader       string
	activeWire                    uint64
	newHeader                     bool
	parked                        bool
	recordSequence                uint64
	wireErr, appErr               error
	wireNonEOFErr, appNonEOFErr   error
	inputEOF                      *tlsInputEOFFacts
	closed                        bool
	readDeadline                  time.Time
	lease                         *tlsInputCheckpointLease
	ctx                           context.Context
	lastWireRead, lastAppRead     inputCheckpointReadResult
	stopContext                   func() bool
	deadlineChanges               int
	ownerErr                      error
	retiredRead                   *tlsRetiredInputPrefix
	pendingApplicationEOF         *tlsRetiredInputPrefix
	retiredReadError              error
	retiredApplicationTicket      uint64
	lastRecordCompletedByApp      uint64
	wireErrorCount, appErrorCount uint64
	wireEOFSeen, appEOFSeen       bool
	http1InterruptCount           uint64
	http1InterruptObservation     *tlsHTTP1InterruptObservation
	http1Interrupts               *captureBuffer
	http1InterruptUnavailable     bool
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
	o.activeApplicationReader = o.applicationReader
	o.activeParserRead = o.parserRead
	if p := o.retiredRead; p != nil && p.ApplicationReturned && o.activeParserRead != 0 {
		// A new parser demand cannot inherit an earlier reader's finite proof.
		o.retiredRead = nil
	}
	if o.activeParserRead != 0 {
		o.pendingApplicationEOF = nil
	}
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
	if err != nil && err != io.EOF && o.appNonEOFErr == nil {
		o.appNonEOFErr = err
	}
	o.lastAppRead = checkpointReadResult(ticket, len(b), err)
	o.appEOFSeen = o.appEOFSeen || errors.Is(err, io.EOF)
	if err != nil && !errors.Is(err, io.EOF) {
		o.appErrorCount++
	}
	if pending := o.http1InterruptObservation; pending != nil && pending.appTicket == ticket {
		pending.appReturned, pending.appError = true, err
		pending.facts.ApplicationRead = o.lastAppRead
		pending.facts.Application = checkpointPrefix(o.appBytes, o.application)
	}
	if p := o.retiredRead; p != nil && ticket == o.retiredApplicationTicket {
		if len(b) == 0 && err != nil && errors.Is(err, o.retiredReadError) {
			p.ApplicationRead, p.ApplicationReturned = o.lastAppRead, true
			p.Application = checkpointPrefix(o.appBytes, o.application)
		} else {
			o.retiredRead = nil
		}
	} else if p != nil && p.ApplicationReturned && err != nil && !errors.Is(err, io.EOF) && !errors.Is(o.retiredReadError, err) {
		o.retiredRead = nil
	}
	if len(b) != 0 {
		o.retiredRead = nil
	}
	// The record adapter prevents crypto/tls from reading ahead. In the
	// supported toolchain, strict EOF after a successful complete record
	// consumed by this Read (without a raw EOF) is TLS's close_notify return.
	// This is only a candidate until the original raw drain reaches EOF at
	// the immediately following record boundary, without consuming a byte.
	if err != io.EOF || len(b) != 0 {
		o.pendingApplicationEOF = nil
	} else if o.retiredRead == nil && o.handshakeVerified && o.activeApplicationReader == "http" && o.activeParserRead != 0 &&
		o.lastRecordCompletedByApp == ticket && o.lastWireRead.Bytes > 0 && o.lastWireRead.Error == "" &&
		!o.wireEOFSeen && !o.closed && o.ownerErr == nil && o.ctx != nil && o.ctx.Err() == nil {
		priorErrorsAbsent := o.wireNonEOFErr == nil && o.appNonEOFErr == nil
		history := o.http1InterruptInventoryLocked()
		if priorErrorsAbsent || history != nil {
			record := o.lastWireRead
			o.pendingApplicationEOF = &tlsRetiredInputPrefix{Contract: "go_tls_retired_input_prefix_v1", DomainID: o.sourceID, Toolchain: o.toolchain,
				HandshakeVerified: true, Wire: checkpointPrefix(o.wireBytes, o.wire), Application: checkpointPrefix(o.appBytes, o.application),
				ApplicationRead: o.lastAppRead, ParserRead: o.activeParserRead, ApplicationReader: o.activeApplicationReader, RecordSequence: o.recordSequence,
				ApplicationReturned: true, ReadEnd: "eof", PriorReadErrorsAbsent: priorErrorsAbsent, HTTP1Interrupts: history, ApplicationEOFRecord: &record}
		}
	}
	if err == io.EOF && len(b) == 0 && o.inputEOF != nil && o.inputEOF.OwnedApplicationRead == ticket {
		o.inputEOF.ApplicationEOFObserved = true
		o.inputEOF.ApplicationRead = o.lastAppRead
		o.inputEOF.Application = checkpointPrefix(o.appBytes, o.application)
		o.inputEOF.ApplicationReader = o.activeApplicationReader
	}
	if o.activeApp == ticket {
		o.activeApp = 0
		o.activeApplicationReader = ""
		o.activeParserRead = 0
	}
	o.notifyLocked()
}

// The serialized original HTTP/2 caller names its pending Read before
// invoking tls.Conn.Read. beginApplicationRead freezes this relationship.
func (o *tlsInputCheckpoint) setParserRead(ticket uint64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.parserRead = ticket
}

func (o *tlsInputCheckpoint) setApplicationReader(reader string) {
	o.mu.Lock()
	o.applicationReader = reader
	o.mu.Unlock()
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
	priorErrorsAbsent := o.wireNonEOFErr == nil && o.appNonEOFErr == nil
	var priorHTTP1 *tlsHTTP1InterruptInventory
	if !priorErrorsAbsent && len(b) == 0 && err != nil && o.newHeader && o.activeApp != 0 {
		priorHTTP1 = o.http1InterruptInventoryLocked()
	}
	// Close's zero-byte drain may observe a later EOF after the original
	// deadline return. Keep that original ticket/cursor; EOF does not replace
	// it or upgrade its readEnd. Any byte or unexplained failure invalidates it.
	retained := o.retiredRead != nil && o.retiredRead.ApplicationReturned && o.activeParserRead == 0
	if len(b) != 0 || !retained && o.activeApp != 0 || retained && err != nil && !errors.Is(err, io.EOF) && !errors.Is(o.retiredReadError, err) {
		o.retiredRead = nil
	}
	o.wireBytes += int64(len(b))
	_, _ = o.wire.Write(b)
	if o.wireErr == nil {
		o.wireErr = err
	}
	if err != nil && err != io.EOF && o.wireNonEOFErr == nil {
		o.wireNonEOFErr = err
	}
	o.lastWireRead = checkpointReadResult(ticket, len(b), err)
	o.lastRecordCompletedByApp = 0
	if recordComplete && len(b) != 0 && err == nil {
		o.lastRecordCompletedByApp = o.activeApp
	}
	if p := o.pendingApplicationEOF; p != nil {
		o.pendingApplicationEOF = nil
		if o.activeApp == 0 && o.activeWire == ticket && ticket == p.ApplicationEOFRecord.Ticket+1 && o.newHeader && len(b) == 0 && err == io.EOF &&
			!o.closed && o.ownerErr == nil && o.ctx.Err() == nil && p.Wire == checkpointPrefix(o.wireBytes, o.wire) {
			p.WireRead, p.WireAtRecordHeader = o.lastWireRead, true
			o.retiredRead, o.retiredReadError = p, io.EOF
			o.retiredApplicationTicket = p.ApplicationRead.Ticket
		}
	}
	o.wireEOFSeen = o.wireEOFSeen || errors.Is(err, io.EOF)
	if err != nil && !errors.Is(err, io.EOF) {
		o.wireErrorCount++
	}
	if len(b) != 0 || o.activeApp != 0 {
		o.http1InterruptObservation = nil
	}
	if len(b) == 0 && errors.Is(err, os.ErrDeadlineExceeded) && o.newHeader && o.activeApp != 0 && o.activeApplicationReader == "http" && o.activeParserRead != 0 {
		o.http1InterruptObservation = &tlsHTTP1InterruptObservation{appTicket: o.activeApp, wireError: err, facts: tlsHTTP1ReadInterrupt{
			ParserRead: o.activeParserRead, WireRead: o.lastWireRead, Wire: checkpointPrefix(o.wireBytes, o.wire), RecordSequence: o.recordSequence, AtRecordHeader: true}}
	}
	if !retained && len(b) == 0 && err != nil && o.newHeader && o.activeWire == ticket && o.activeApp != 0 && (priorErrorsAbsent || priorHTTP1 != nil) && (errors.Is(err, io.EOF) || errors.Is(err, os.ErrDeadlineExceeded)) {
		end := "eof"
		if errors.Is(err, os.ErrDeadlineExceeded) {
			end = "deadline"
		}
		o.retiredRead = &tlsRetiredInputPrefix{Contract: "go_tls_retired_input_prefix_v1", DomainID: o.sourceID, Toolchain: o.toolchain,
			HandshakeVerified: o.handshakeVerified, Wire: checkpointPrefix(o.wireBytes, o.wire), WireRead: o.lastWireRead,
			ParserRead: o.activeParserRead, ApplicationReader: o.activeApplicationReader, RecordSequence: o.recordSequence,
			WireAtRecordHeader: true, ReadEnd: end, PriorReadErrorsAbsent: priorErrorsAbsent, HTTP1Interrupts: priorHTTP1}
		o.retiredReadError, o.retiredApplicationTicket = err, o.activeApp
	}
	if err == io.EOF && len(b) == 0 && o.newHeader && o.activeWire == ticket {
		o.inputEOF = &tlsInputEOFFacts{WireRead: o.lastWireRead, Wire: checkpointPrefix(o.wireBytes, o.wire), WireAtRecordHeader: o.newHeader, OwnedApplicationRead: o.activeApp}
	}
	if recordComplete {
		o.recordSequence++
	}
	if o.activeWire == ticket {
		o.activeWire, o.newHeader, o.parked = 0, false, false
	}
	o.notifyLocked()
}

func (o *tlsInputCheckpoint) retiredInput(interrupted bool, handoff error) *tlsRetiredInputPrefix {
	o.mu.Lock()
	defer o.mu.Unlock()
	p := o.retiredRead
	if p == nil || !p.ApplicationReturned || o.activeApp != 0 || o.activeWire != 0 || o.deadlineChanges != 0 || p.Wire != checkpointPrefix(o.wireBytes, o.wire) || p.Application != checkpointPrefix(o.appBytes, o.application) {
		return nil
	}
	if p.HTTP1Interrupts != nil {
		var finalErrors uint64
		if p.ReadEnd == "deadline" {
			finalErrors = 1
		}
		if o.wireErrorCount != p.HTTP1Interrupts.WireErrors+finalErrors || o.appErrorCount != p.HTTP1Interrupts.ApplicationErrors+finalErrors {
			return nil
		}
	}
	copy := *p
	copy.OwnedReadInterrupt = interrupted && handoff != nil && errors.Is(handoff, o.retiredReadError) && errors.Is(handoff, os.ErrDeadlineExceeded)
	if !verifyTLSRetiredInput(&copy) {
		return nil
	}
	return &copy
}

func (o *tlsInputCheckpoint) initialHandshakeEOF(err error) *tlsInitialHandshakeEOF {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err != io.EOF || o.handshakeVerified || o.closed || o.ownerErr != nil || o.deadlineChanges != 0 ||
		o.nextApp != 0 || o.activeApp != 0 || o.appBytes != 0 || o.activeWire != 0 || o.recordSequence != 1 ||
		o.wireNonEOFErr != nil || o.appNonEOFErr != nil || o.inputEOF == nil || !o.inputEOF.WireAtRecordHeader || o.inputEOF.OwnedApplicationRead != 0 ||
		o.lastWireRead.Ticket == 0 || o.lastWireRead.Bytes != 0 || o.lastWireRead.Error != io.EOF.Error() || !errors.Is(o.wireErr, io.EOF) ||
		o.inputEOF.WireRead != o.lastWireRead || o.inputEOF.Wire != checkpointPrefix(o.wireBytes, o.wire) {
		return nil
	}
	return &tlsInitialHandshakeEOF{Contract: "go_tls_initial_client_hello_eof_v1", DomainID: o.sourceID, Toolchain: o.toolchain,
		Wire: checkpointPrefix(o.wireBytes, o.wire), Read: o.lastWireRead, RecordSequence: o.recordSequence, AtRecordHeader: true,
		HandshakeReturned: true, ApplicationReads: o.nextApp, ApplicationBytes: o.appBytes}
}

// Only the original HTTP/1 response owner calls this after joining its real
// one-byte reader and successfully restoring that reader's owned deadline.
// Every error remains in the TLS diagnostics; qualification must cover all of
// them in order, including both actual raw and application read returns.
func (o *tlsInputCheckpoint) qualifyHTTP1ReadInterrupt(parser uint64, err error, admitted int64, pool *captureMemory, workspace string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	p := o.http1InterruptObservation
	ordinal := o.http1InterruptCount + 1
	if o.http1InterruptUnavailable || p == nil || !p.appReturned || !o.handshakeVerified || o.closed || o.ctx == nil || o.ctx.Err() != nil || o.wireEOFSeen || o.appEOFSeen ||
		o.activeApp != 0 || o.activeWire != 0 || o.deadlineChanges != 0 || !o.readDeadline.IsZero() || ordinal > uint64(admitted) ||
		o.wireErrorCount != ordinal || o.appErrorCount != ordinal || p.facts.ParserRead != parser || p.facts.WireRead.Bytes != 0 || p.facts.ApplicationRead.Bytes != 0 ||
		p.facts.RecordSequence == 0 || p.facts.ApplicationRead.Ticket != p.appTicket || p.facts.WireRead != o.lastWireRead || p.facts.ApplicationRead != o.lastAppRead ||
		!errors.Is(err, p.wireError) || !errors.Is(err, p.appError) || !errors.Is(p.appError, p.wireError) || !errors.Is(err, os.ErrDeadlineExceeded) ||
		p.facts.Wire != checkpointPrefix(o.wireBytes, o.wire) || p.facts.Application != checkpointPrefix(o.appBytes, o.application) {
		o.http1InterruptUnavailable = true
		return false
	}
	p.facts.Ordinal, p.facts.ReadJoined, p.facts.DeadlineRestored = ordinal, true, true
	raw, encodeErr := json.Marshal(p.facts)
	if o.http1Interrupts == nil {
		o.http1Interrupts = &captureBuffer{pool: pool, workspace: workspace}
	}
	if encodeErr != nil || !o.http1Interrupts.append(append(raw, '\n')) {
		o.http1InterruptUnavailable = true
		return false
	}
	o.http1InterruptCount = ordinal
	o.http1InterruptObservation = nil
	o.notifyLocked()
	return true
}

func (o *tlsInputCheckpoint) http1InterruptInventoryLocked() *tlsHTTP1InterruptInventory {
	if o.http1InterruptUnavailable || o.http1InterruptCount == 0 || o.http1InterruptCount != o.wireErrorCount || o.http1InterruptCount != o.appErrorCount || o.http1Interrupts == nil {
		return nil
	}
	p := &tlsHTTP1InterruptInventory{Contract: "go_tls_http1_joined_read_interrupts_v1", DomainID: o.sourceID, WireErrors: o.wireErrorCount, ApplicationErrors: o.appErrorCount}
	decoder := json.NewDecoder(bytes.NewReader(o.http1Interrupts.Bytes()))
	for decoder.More() {
		var entry tlsHTTP1ReadInterrupt
		if decoder.Decode(&entry) != nil {
			return nil
		}
		p.Entries = append(p.Entries, entry)
	}
	if !verifyTLSHTTP1InterruptInventory(p, checkpointPrefix(o.wireBytes, o.wire), checkpointPrefix(o.appBytes, o.application)) {
		return nil
	}
	return p
}

func (o *tlsInputCheckpoint) http1InterruptInventory() *tlsHTTP1InterruptInventory {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.http1InterruptInventoryLocked()
}

func (o *tlsInputCheckpoint) releaseHTTP1Interrupts() {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.http1Interrupts != nil {
		o.http1Interrupts.close()
		o.http1Interrupts = nil
	}
	o.http1InterruptUnavailable = true
}

func verifyTLSHTTP1InterruptInventory(p *tlsHTTP1InterruptInventory, wire, application inputCheckpointPrefix) bool {
	if p == nil || p.Contract != "go_tls_http1_joined_read_interrupts_v1" || p.DomainID == "" || len(p.Entries) == 0 || p.WireErrors != uint64(len(p.Entries)) || p.ApplicationErrors != p.WireErrors {
		return false
	}
	var previous tlsHTTP1ReadInterrupt
	for index, e := range p.Entries {
		if e.Ordinal != uint64(index+1) || e.ParserRead <= previous.ParserRead || e.ApplicationRead.Ticket <= previous.ApplicationRead.Ticket || e.WireRead.Ticket <= previous.WireRead.Ticket ||
			e.ApplicationRead.Bytes != 0 || e.WireRead.Bytes != 0 || e.WireRead.Error == "" || e.WireRead.Error != e.ApplicationRead.Error || !e.AtRecordHeader || !e.ReadJoined || !e.DeadlineRestored ||
			e.RecordSequence == 0 || e.RecordSequence < previous.RecordSequence || !validLowerSHA256(e.Wire.SHA256) || !validLowerSHA256(e.Application.SHA256) ||
			!checkpointPrefixContinues(previous.Wire, e.Wire, index == 0) || !checkpointPrefixContinues(previous.Application, e.Application, index == 0) ||
			!checkpointPrefixContinues(e.Wire, wire, false) || !checkpointPrefixContinues(e.Application, application, false) {
			return false
		}
		previous = e
	}
	return true
}

func checkpointPrefixContinues(before, after inputCheckpointPrefix, first bool) bool {
	return after.Bytes >= 0 && (first || before.Bytes <= after.Bytes && (before.Bytes != after.Bytes || before.SHA256 == after.SHA256))
}

func tlsHTTP1InterruptsPrecedeRead(p *tlsHTTP1InterruptInventory, domain string, wire, application inputCheckpointPrefix, parserRead, appRead, wireRead, records uint64) bool {
	if p == nil || p.DomainID != domain || !verifyTLSHTTP1InterruptInventory(p, wire, application) {
		return false
	}
	last := p.Entries[len(p.Entries)-1]
	return parserRead > last.ParserRead && appRead > last.ApplicationRead.Ticket && wireRead > last.WireRead.Ticket && records >= last.RecordSequence
}

func verifyTLSRetiredInput(p *tlsRetiredInputPrefix) bool {
	// In the reviewed TLS reader, a zero-byte application return which owned
	// this original new-record-header read cannot retain decrypted plaintext.
	// Close/drain's subsequent synthetic EOF is not used for this invariant.
	// A native H2 preconnection's original probe can reach real EOF before
	// ServeConn starts. Only that zero-plaintext EOF may retire as a probe;
	// an interrupted/deadline probe never acquires HTTP reader authority.
	probeEOF := p != nil && p.ApplicationReader == "protocol_probe" && p.ReadEnd == "eof" && !p.OwnedReadInterrupt && p.PriorReadErrorsAbsent && p.HTTP1Interrupts == nil && p.Application == checkpointPrefix(0, sha256.New())
	if p != nil && p.ApplicationEOFRecord != nil {
		r := p.ApplicationEOFRecord
		if p.ApplicationReader != "http" || p.ReadEnd != "eof" || p.OwnedReadInterrupt ||
			r.Ticket == 0 || p.WireRead.Ticket != r.Ticket+1 || r.Bytes <= 0 || int64(r.Bytes) > p.Wire.Bytes || r.Error != "" {
			return false
		}
		if h := p.HTTP1Interrupts; h != nil && !tlsHTTP1InterruptsPrecedeRead(h, p.DomainID, p.Wire, p.Application, p.ParserRead, p.ApplicationRead.Ticket, r.Ticket, p.RecordSequence) {
			return false
		}
	}
	return p != nil && p.Contract == "go_tls_retired_input_prefix_v1" && p.DomainID != "" && p.Toolchain == tlsApplicationCheckpointToolchain && p.HandshakeVerified && p.RecordSequence != 0 && p.Wire.Bytes >= 0 && validLowerSHA256(p.Wire.SHA256) && p.Application.Bytes >= 0 && validLowerSHA256(p.Application.SHA256) && p.WireRead.Ticket != 0 && p.WireRead.Bytes == 0 && p.ApplicationRead.Ticket != 0 && p.ApplicationRead.Bytes == 0 && p.ApplicationReturned && p.ParserRead != 0 && (p.ApplicationReader == "http" || probeEOF) && p.WireAtRecordHeader &&
		(p.PriorReadErrorsAbsent && p.HTTP1Interrupts == nil || !p.PriorReadErrorsAbsent && tlsHTTP1InterruptsPrecedeRead(p.HTTP1Interrupts, p.DomainID, p.Wire, p.Application, p.ParserRead, p.ApplicationRead.Ticket, p.WireRead.Ticket, p.RecordSequence)) &&
		(p.ReadEnd == "eof" && p.WireRead.Error == io.EOF.Error() && p.ApplicationRead.Error == io.EOF.Error() || p.ReadEnd == "deadline" && p.WireRead.Error != "" && p.ApplicationRead.Error != "")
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
	if err := validateInputCheckpointCut(cut, o.sourceID); err != nil {
		return nil, err
	}
	l := &tlsInputCheckpointLease{owner: o, cut: cut, ready: make(chan struct{}), release: make(chan struct{})}
	o.lease = l
	o.notifyLocked()
	return l, nil
}

func validateInputCheckpointCut(cut inputCheckpointCut, sourceID string) error {
	if cut.CheckpointID == "" || cut.SourceID == "" || cut.SourceID != sourceID || cut.Observed.Bytes < 0 || cut.Observed != cut.Sent || cut.Sent != cut.HostWire {
		return errors.New("INPUT_CHECKPOINT_SOURCE_PREFIX_MISMATCH")
	}
	decoded, err := hex.DecodeString(cut.HostWire.SHA256)
	if err != nil || len(decoded) != sha256.Size {
		return errors.New("INPUT_CHECKPOINT_DIGEST_INVALID")
	}
	return nil
}

func (o *tlsInputCheckpoint) inputEOFStateLocked(cut inputCheckpointCut) (complete, awaitingApplication bool) {
	eof := o.inputEOF
	if eof == nil || o.wireNonEOFErr != nil || o.appNonEOFErr != nil || !o.handshakeVerified || eof.OwnedApplicationRead == 0 ||
		eof.Wire != cut.HostWire || checkpointPrefix(o.wireBytes, o.wire) != cut.HostWire || o.activeWire != 0 {
		return false, false
	}
	if eof.ApplicationEOFObserved && o.activeApp == 0 && eof.Application == checkpointPrefix(o.appBytes, o.application) {
		return true, false
	}
	return false, !eof.ApplicationEOFObserved && o.activeApp == eof.OwnedApplicationRead && o.appErr == nil
}

func (o *tlsInputCheckpoint) ackLocked(l *tlsInputCheckpointLease) tlsApplicationPrefixAck {
	a := tlsApplicationPrefixAck{Contract: "go_tls_application_prefix_checkpoint_v2", Status: "unresolved", CheckpointID: l.cut.CheckpointID, SourceID: o.sourceID,
		Toolchain: o.toolchain, HandshakeVerified: o.handshakeVerified,
		Wire: checkpointPrefix(o.wireBytes, o.wire), Application: checkpointPrefix(o.appBytes, o.application),
		ApplicationRead: o.activeApp, WireRead: o.activeWire, RecordSequence: o.recordSequence,
		ApplicationReader: o.activeApplicationReader, ParserRead: o.activeParserRead,
		NextHeaderDemand: o.newHeader && o.activeWire != 0, Parked: o.parked,
		LastWireRead: o.lastWireRead, LastApplicationRead: o.lastAppRead}
	if o.inputEOF != nil {
		eof := *o.inputEOF
		a.InputEOF = &eof
	}
	if o.wireErr != nil {
		a.WireReadError = o.wireErr.Error()
	}
	if o.appErr != nil {
		a.ApplicationError = o.appErr.Error()
	}
	if o.wireNonEOFErr != nil {
		a.WireNonEOFError = o.wireNonEOFErr.Error()
	}
	if o.appNonEOFErr != nil {
		a.ApplicationNonEOFError = o.appNonEOFErr.Error()
	}
	if o.ownerErr != nil {
		a.OwnerError = o.ownerErr.Error()
	}
	a.HTTP1Interrupts = o.http1InterruptInventoryLocked()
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
	case (o.wireErr != nil || o.appErr != nil) && (a.HTTP1Interrupts == nil || o.wireEOFSeen || o.appEOFSeen):
		if complete, awaiting := o.inputEOFStateLocked(l.cut); complete {
			a.Status, a.TerminalInput = "acknowledged", true
		} else if awaiting {
			a.Reason = "TLS_CHECKPOINT_AWAITING_APPLICATION_EOF"
		} else {
			a.Reason = "TLS_CHECKPOINT_READ_ERROR"
		}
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
	if a.Reason == "TLS_CHECKPOINT_AWAITING_WIRE" || a.Reason == "TLS_CHECKPOINT_AWAITING_OWNED_HEADER_DEMAND" || a.Reason == "TLS_CHECKPOINT_AWAITING_APPLICATION_EOF" {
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

// This context names the actual parser input domain. A missing domain leaves
// generic/H2 callers uninstrumented; it never invents an admission identity.
type tunnelHTTPInputOwnerKey struct{}
type tunnelHTTPInputOwner struct {
	domainID string
	ingress  *transparentIngress
}

type liveInputCheckpointFacts struct {
	Status                 string                          `json:"status"`
	Reason                 string                          `json:"reason,omitempty"`
	DomainID               string                          `json:"domainId"`
	TLS                    *tlsApplicationPrefixAck        `json:"tls,omitempty"`
	Plaintext              *inputCheckpointPrefix          `json:"plaintext,omitempty"`
	TerminalInput          bool                            `json:"terminalInput"`
	EmptyApplicationPrefix bool                            `json:"emptyApplicationPrefix"`
	HTTP2                  *http2LiveRequestPrefixFacts    `json:"http2,omitempty"`
	HTTP2Unstarted         *http2UnstartedPrefixAck        `json:"http2Unstarted,omitempty"`
	HTTP1                  *http1RequestPrefixFacts        `json:"http1,omitempty"`
	Admissions             []store.NetworkRequestAdmission `json:"admissions"`
	tickets                []*requestAdmissionTicket
}

func failUnpublishedRequestAdmission(r *http.Request) {
	if ticket := requestPublicationAdmission(r); ticket != nil {
		// The publisher settles before response work. This only fills the
		// otherwise-unsettled early-return/panic path, under the ticket's own
		// short lock; a real committed/failed publication remains immutable.
		_ = ticket.fail(errors.New("NETWORK_HANDLER_RETURNED_BEFORE_INITIAL_PUBLICATION"))
	}
}

// This is input inventory, not a recording/completeness decision. The caller
// still owns producer/domain verification and each ticket's durable result.
func (t *transparentIngress) liveInputCheckpoint(ctx context.Context, lease *tlsInputCheckpointLease) (facts liveInputCheckpointFacts, parserFailure error) {
	tlsOwner, httpOwner, closed := t.liveInputOwners()
	facts = liveInputCheckpointFacts{Status: "unresolved", DomainID: t.id}
	if closed || tlsOwner == nil || lease == nil || lease.owner != tlsOwner || tlsOwner.sourceID != t.id {
		facts.Reason = "LIVE_INPUT_OWNER_UNAVAILABLE"
		return facts, nil
	}
	defer func() {
		if facts.Status != "acknowledged" {
			return
		}
		// Parsing a retained copy takes place outside IO locks. If the source
		// closed, errored, or left this actual demand meanwhile, that copy is
		// not a joined live receipt. The final publication fence remains the
		// caller's responsibility under its producer hold.
		latest := lease.snapshot()
		currentTLS, currentHTTP, closed := t.liveInputOwners()
		var parserErr error
		if httpOwner != nil {
			if facts.HTTP2 != nil {
				current, _, _, e := httpOwner.checkpointHTTP2Admissions(ctx, lease.cut, &latest)
				parserErr = e
				if e == nil && !reflect.DeepEqual(current, facts.HTTP2) {
					parserErr = errors.New("HTTP2_LIVE_FRONTIER_CHANGED")
				}
			} else if facts.HTTP2Unstarted != nil {
				current, e := httpOwner.checkpointUnstartedHTTP2(t.id, tlsOwner, latest)
				parserErr = e
				if e == nil && *current != *facts.HTTP2Unstarted {
					parserErr = errors.New("HTTP2_UNSTARTED_PREFIX_FRONTIER_CHANGED")
				}
			} else {
				parserErr = httpOwner.revalidateHTTP1Checkpoint(facts.HTTP1, facts.tickets, t.id)
			}
		}
		switch {
		case parserErr != nil:
			facts.Status, facts.Reason = "unresolved", parserErr.Error()
			parserFailure = parserErr
		case latest.Status != "acknowledged":
			facts.Status, facts.Reason = "unresolved", latest.Reason
		case closed || currentTLS != tlsOwner || currentHTTP != httpOwner || !sameTLSInputFrontier(latest, *facts.TLS):
			facts.Status, facts.Reason = "unresolved", "LIVE_INPUT_FRONTIER_CHANGED"
		}
		if facts.Status != "acknowledged" {
			facts.EmptyApplicationPrefix = false
			facts.TerminalInput = false
		}
		facts.TLS = &latest
	}()
	tlsFacts := lease.snapshot()
	facts.TLS = &tlsFacts
	if facts.TLS.Status != "acknowledged" {
		facts.Reason = facts.TLS.Reason
		return facts, nil
	}
	if httpOwner == nil {
		// The active reader identity is frozen at the actual tls.Conn.Read
		// entry. With no returned plaintext, the real probe/replay cannot hold
		// any application bytes; a nil HTTP owner alone proves nothing.
		if !facts.TLS.TerminalInput && facts.TLS.ApplicationReader == "protocol_probe" && facts.TLS.Application.Bytes == 0 {
			facts.Status, facts.EmptyApplicationPrefix = "acknowledged", true
		} else {
			facts.Reason = "LIVE_INPUT_APPLICATION_PREFIX_UNOWNED"
		}
		return facts, nil
	}
	httpOwner.mu.Lock()
	isH2 := httpOwner.http2 != nil
	httpOwner.mu.Unlock()
	if isH2 && tlsFacts.HTTP1Interrupts != nil {
		facts.Reason = "TLS_HTTP1_INTERRUPT_PROTOCOL_CHANGED"
		return facts, nil
	}
	if isH2 && tlsFacts.Application.Bytes != 0 {
		prefix, admissions, tickets, err := httpOwner.checkpointHTTP2Admissions(ctx, lease.cut, &tlsFacts)
		facts.HTTP2, facts.Admissions, facts.tickets = prefix, admissions, tickets
		if err != nil {
			facts.Reason = err.Error()
		} else {
			facts.Status = "acknowledged"
		}
		return facts, err
	}
	if isH2 {
		ack, err := httpOwner.checkpointUnstartedHTTP2(t.id, tlsOwner, tlsFacts)
		facts.HTTP2Unstarted = ack
		if err != nil {
			facts.Reason = err.Error()
		} else {
			facts.Status, facts.EmptyApplicationPrefix = "acknowledged", true
		}
		return facts, err
	}
	prefix, admissions, tickets, err := httpOwner.http1CheckpointAdmissions()
	facts.HTTP1, facts.Admissions, facts.tickets = prefix, admissions, tickets
	if err != nil {
		facts.Reason = err.Error()
		return facts, err
	}
	if !prefix.ParserAcknowledged || !prefix.RetainedComplete || prefix.Error != "" {
		facts.Reason = "LIVE_INPUT_HTTP1_PREFIX_UNCONFIRMED"
	} else if prefix.ClientBytes != facts.TLS.Application.Bytes || prefix.ClientSHA256 != facts.TLS.Application.SHA256 {
		facts.Reason = "LIVE_INPUT_APPLICATION_PREFIX_UNOWNED"
	} else {
		facts.Status = "acknowledged"
		facts.TerminalInput = facts.TLS.TerminalInput
	}
	return facts, nil
}

func sameTLSInputFrontier(a, b tlsApplicationPrefixAck) bool {
	if a.Wire != b.Wire || a.Application != b.Application || a.ApplicationRead != b.ApplicationRead || a.ParserRead != b.ParserRead || a.WireRead != b.WireRead || a.TerminalInput != b.TerminalInput || !reflect.DeepEqual(a.HTTP1Interrupts, b.HTTP1Interrupts) || a.WireReadError != b.WireReadError || a.ApplicationError != b.ApplicationError || a.WireNonEOFError != b.WireNonEOFError || a.ApplicationNonEOFError != b.ApplicationNonEOFError {
		return false
	}
	if a.InputEOF == nil || b.InputEOF == nil {
		return a.InputEOF == nil && b.InputEOF == nil
	}
	return *a.InputEOF == *b.InputEOF
}

func (t *transparentIngress) recordingInputOwners(cut inputCheckpointCut) (*tlsInputCheckpoint, *retiringTunnelHTTPConn, error) {
	if err := validateInputCheckpointCut(cut, t.id); err != nil {
		return nil, nil, err
	}
	t.mu.Lock()
	parentID, closed := t.parentTunnelID, t.closed
	channel := t.connectChannel
	tlsOwner, httpOwner := t.liveTLS, t.liveHTTP
	t.mu.Unlock()
	if parentID != "" {
		if channel == nil || channel.owner == nil || channel.owner.child != t || channel.owner.parent.id != parentID {
			return nil, nil, errors.New("RECORDING_INPUT_CONNECT_DOMAIN_UNSUPPORTED")
		}
		input := channel.owner.input
		input.mu.Lock()
		l := input.lease
		var ack connectInputPrefixAck
		var err error
		if l == nil {
			err = errors.New("RECORDING_INPUT_CONNECT_CUT_NOT_HELD")
		} else {
			ack, err = input.checkpointSnapshotLocked(l)
		}
		input.mu.Unlock()
		if err != nil {
			return nil, nil, err
		}
		if ack.CheckpointID != cut.CheckpointID || ack.ParentTunnelID != parentID || ack.TunnelID != t.id || ack.Input != cut.HostWire {
			return nil, nil, errors.New("RECORDING_INPUT_CONNECT_CUT_CHANGED")
		}
	}
	if closed || t.ctx.Err() != nil {
		return nil, nil, errors.New("RECORDING_INPUT_SOURCE_NOT_LIVE")
	}
	return tlsOwner, httpOwner, nil
}

// The caller verified and continues to hold the producer cut. A returned lease
// belongs to that coordinator even on failure; no defer here ends source IO.
func (t *transparentIngress) recordingInputCheckpoint(ctx context.Context, cut inputCheckpointCut) (liveInputCheckpointFacts, *tlsInputCheckpointLease, error) {
	facts := liveInputCheckpointFacts{Status: "unresolved", DomainID: t.id}
	if err := ctx.Err(); err != nil {
		facts.Reason = err.Error()
		return facts, nil, err
	}
	tlsOwner, _, err := t.recordingInputOwners(cut)
	if err != nil {
		facts.Reason = err.Error()
		return facts, nil, err
	}
	var lease *tlsInputCheckpointLease
	if tlsOwner != nil {
		lease, err = tlsOwner.armVerifiedCut(cut)
		if err != nil {
			facts.Reason = err.Error()
			return facts, nil, err
		}
		ack := lease.await(ctx)
		if ack.Status != "acknowledged" {
			facts.TLS, facts.Reason = &ack, ack.Reason
			if err := ctx.Err(); err != nil {
				return facts, lease, err
			}
			return facts, lease, errors.New(ack.Reason)
		}
	}
	facts, err = t.revalidateRecordingInputCheckpoint(ctx, cut, lease)
	if err == nil && ctx.Err() != nil {
		err = ctx.Err()
		facts.Status, facts.Reason, facts.TerminalInput = "unresolved", err.Error(), false
	}
	return facts, lease, err
}

func (t *transparentIngress) revalidateRecordingInputCheckpoint(ctx context.Context, cut inputCheckpointCut, lease *tlsInputCheckpointLease) (liveInputCheckpointFacts, error) {
	facts := liveInputCheckpointFacts{Status: "unresolved", DomainID: t.id}
	tlsOwner, httpOwner, err := t.recordingInputOwners(cut)
	if err != nil {
		facts.Reason = err.Error()
		return facts, err
	}
	var parserFailure error
	if tlsOwner != nil {
		if lease == nil || lease.owner != tlsOwner || lease.cut != cut {
			facts.Reason = "RECORDING_INPUT_TLS_LEASE_CHANGED"
		} else {
			facts, parserFailure = t.liveInputCheckpoint(ctx, lease)
		}
	} else if lease != nil || httpOwner == nil {
		facts.Reason = "RECORDING_INPUT_OWNER_UNAVAILABLE"
	} else {
		httpOwner.mu.Lock()
		isH2 := httpOwner.http2 != nil
		httpOwner.mu.Unlock()
		if isH2 {
			prefix, admissions, tickets, readErr := httpOwner.checkpointHTTP2Admissions(ctx, cut, nil)
			facts.HTTP2, facts.Admissions, facts.tickets = prefix, admissions, tickets
			if readErr != nil {
				facts.Reason = readErr.Error()
				parserFailure = readErr
			} else {
				plaintext := prefix.Client
				facts.Plaintext = &plaintext
				facts.Status = "acknowledged"
			}
		} else {
			prefix, admissions, tickets, readErr := httpOwner.http1CheckpointAdmissions()
			facts.HTTP1, facts.Admissions, facts.tickets = prefix, admissions, tickets
			if readErr != nil {
				facts.Reason = readErr.Error()
			} else {
				plaintext := inputCheckpointPrefix{Bytes: prefix.ClientBytes, SHA256: prefix.ClientSHA256}
				facts.Plaintext = &plaintext
				if !prefix.ParserAcknowledged || !prefix.RetainedComplete || prefix.Error != "" {
					facts.Reason = "RECORDING_INPUT_HTTP1_PREFIX_UNCONFIRMED"
				} else if plaintext != cut.HostWire {
					facts.Reason = "RECORDING_INPUT_PLAINTEXT_CUT_MISMATCH"
				} else if err := httpOwner.revalidateHTTP1Checkpoint(prefix, tickets, t.id); err != nil {
					facts.Reason = err.Error()
				} else {
					facts.Status = "acknowledged"
				}
			}
		}
	}
	currentTLS, currentHTTP, currentErr := t.recordingInputOwners(cut)
	if currentErr != nil {
		facts.Status, facts.Reason, facts.TerminalInput = "unresolved", currentErr.Error(), false
		return facts, currentErr
	} else if currentTLS != tlsOwner || currentHTTP != httpOwner {
		facts.Status, facts.Reason, facts.TerminalInput = "unresolved", "RECORDING_INPUT_OWNER_CHANGED", false
		return facts, errors.New(facts.Reason)
	}
	if facts.Status != "acknowledged" {
		if parserFailure != nil {
			return facts, parserFailure
		}
		return facts, errors.New(facts.Reason)
	}
	return facts, nil
}

// Call only after the explicit original handshake owner returned success.
func newTLSApplicationConn(ctx context.Context, conn *tls.Conn, checkpoint *tlsInputCheckpoint) *tlsApplicationConn {
	checkpoint.verifiedHandshake(ctx)
	checkpoint.setApplicationReader("http")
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
