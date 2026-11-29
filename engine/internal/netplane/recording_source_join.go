package netplane

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"os"

	"dev.vilox/engine/internal/vpntunnel"
)

func (t *transparentIngress) physicalInputOwner() *transparentIngress {
	if t.parentTunnelID != "" && t.connectChannel != nil && t.connectChannel.owner != nil {
		return t.connectChannel.owner.parent
	}
	return t
}

// Called with the protocol lock. No caller takes that lock while holding the
// ingress lock; source snapshots take ingress -> wire, then release both.
func (c *retiringTunnelHTTPConn) beginOriginalWireReadLocked() {
	input, _ := c.ctx.Value(tunnelHTTPInputOwnerKey{}).(tunnelHTTPInputOwner)
	if input.ingress == nil {
		return
	}
	root := input.ingress.physicalInputOwner()
	root.mu.Lock()
	c.activeWireOwner, c.activeWireErrorStart = root, len(root.wireReadErrors)
	root.mu.Unlock()
}

func (c *retiringTunnelHTTPConn) signalOriginalWireLocked() {
	input, _ := c.ctx.Value(tunnelHTTPInputOwnerKey{}).(tunnelHTTPInputOwner)
	if input.ingress != nil {
		input.ingress.physicalInputOwner().signalWireChanged()
	}
}

func (t *transparentIngress) signalWireChanged() {
	t.mu.Lock()
	t.wireVersion++
	if t.wireChanged != nil {
		close(t.wireChanged)
		t.wireChanged = nil
	}
	t.mu.Unlock()
}

func recordingPlanConnectChild(owner *transparentIngress, child *transparentIngress) *transparentIngress {
	if owner == nil || child != nil {
		return child
	}
	_, httpOwner, _ := owner.liveInputOwners()
	if httpOwner == nil {
		return nil
	}
	httpOwner.mu.Lock()
	defer httpOwner.mu.Unlock()
	if transfer := httpOwner.connectLive; transfer != nil && transfer.parent == owner {
		return transfer.child
	}
	return nil
}

// This recognizes pending ownership only for the original read's error range
// and typed deadline-abort transaction. It does not accept that error: after
// its join/restoration notification the full existing owner verifier must run.
func recordingReadQualification(root *transparentIngress, raw []error) (pending, ending bool) {
	_, parent, closed := root.liveInputOwners()
	ending = closed
	if parent == nil {
		return false, ending
	}
	scopes := []*retiringTunnelHTTPConn{parent}
	parent.mu.Lock()
	transferred := parent.connectLive
	parent.mu.Unlock()
	if transferred != nil && transferred.parent == root {
		_, child, _ := transferred.child.liveInputOwners()
		if child != nil {
			scopes = append(scopes, child)
		}
	}
	known := make([]bool, len(raw))
	waiting := make([]bool, len(raw))
	for _, scope := range scopes {
		scope.mu.Lock()
		ending = ending || scope.closing || scope.localCloseStarted
		// An issued abort can precede Source.Read's return. Its actual
		// reader must join and restore the deadline before a parser lease
		// is requested, even when the raw error inventory is still empty.
		if scope.ctx.Err() == nil && !scope.closing && !scope.localCloseStarted {
			pending = pending || scope.http1ReadAbort || scope.httpHijacking
		}
		confirmed := scope.result.http1ReadInterruptErr
		if !scope.httpHijacking && scope.result.httpHijackCompleted && scope.result.applicationReadErr == nil {
			confirmed = errors.Join(confirmed, scope.result.httpHijackReadErr)
		}
		for index, e := range raw {
			known[index] = known[index] || errors.Is(confirmed, e)
			if scope.ctx.Err() != nil || scope.closing || scope.localCloseStarted {
				continue
			}
			candidate := scope.http1ReadAbort && errors.Is(scope.http1ReadAbortErr, e) || scope.httpHijacking && errors.Is(scope.httpHijackReadErr, e)
			active := scope.activeWireOwner == root && scope.activeParserRead != 0 && index >= scope.activeWireErrorStart && errors.Is(e, os.ErrDeadlineExceeded) &&
				(scope.http1ReadAbort || scope.httpHijacking && scope.httpHijackAbort)
			waiting[index] = waiting[index] || candidate || active
		}
		scope.mu.Unlock()
	}
	for index := range raw {
		if !known[index] && !waiting[index] {
			return false, ending // an unknown error cannot borrow another read
		}
		pending = pending || !known[index] && waiting[index]
	}
	return pending, ending
}

// Join only the original source reads and qualification callbacks. A prior
// owned Hijack/H1 interruption is not a source terminal while later original
// reads are still delivering this fixed Native prefix.
type recordingPlanSourceScopeAttempt func(*vpntunnel.TCPStreamFacts) (*recordingPlanSourceScope, error)

func recordingPlanSourceScopeFrozenFrontier(wire *vpntunnel.TCPStreamFacts, sent inputCheckpointPrefix) error {
	if wire.ReadBytes > sent.Bytes || wire.ReadBytes == sent.Bytes && wire.ReadSHA256 != sent.SHA256 {
		return errors.New("TCP_INPUT_CHECKPOINT_PREFIX_MISMATCH")
	}
	return nil
}

func awaitRecordingSourceWire(ctx context.Context, owner *transparentIngress, sent inputCheckpointPrefix) (*vpntunnel.TCPStreamFacts, []error, bool, error) {
	_, wire, readErrors, ending, err := awaitRecordingSourceWireScope(ctx, owner, sent, nil)
	return wire, readErrors, ending, err
}

func awaitRecordingSourceWireScope(ctx context.Context, owner *transparentIngress, sent inputCheckpointPrefix, attempt recordingPlanSourceScopeAttempt) (*recordingPlanSourceScope, *vpntunnel.TCPStreamFacts, []error, bool, error) {
	for {
		owner.mu.Lock()
		if owner.wireChanged == nil {
			owner.wireChanged = make(chan struct{})
		}
		wake, version := owner.wireChanged, owner.wireVersion
		observed := owner.recordingWireObservationLocked()
		wire := observed.wire
		ending := owner.closed || owner.retirementStarted
		owner.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return nil, wire, nil, false, err
		}
		if err := recordingPlanSourceScopeFrozenFrontier(wire, sent); err != nil {
			return nil, wire, nil, false, err
		}
		if attempt != nil {
			scope, err := attempt(wire)
			if err != nil || scope != nil {
				return scope, wire, nil, false, err
			}
		}
		if ending {
			return nil, wire, nil, true, nil
		}
		ownershipErr := validateRecordingHostWireReadErrors(owner, observed)
		pending, closing := recordingReadQualification(owner, observed.readErrors)
		owner.mu.Lock()
		changed := owner.wireVersion != version
		owner.mu.Unlock()
		if changed {
			continue // the same original read/join notification changed state
		}
		if closing {
			return nil, wire, nil, true, nil
		}
		if ownershipErr != nil && !pending {
			return nil, wire, nil, false, ownershipErr
		}
		if wire.ReadEOF && !pending {
			return nil, wire, nil, true, nil
		}
		if ownershipErr == nil && !pending && wire.ReadBytes == sent.Bytes {
			// Keep the error inventory bound to the verified wire snapshot.
			// The parser lease and commit revalidate that same cut separately.
			return nil, wire, observed.readErrors, false, nil
		}
		timing := recordingHostTiming(ctx)
		timing.setWait("source_wire")
		select {
		case <-ctx.Done():
			return nil, wire, nil, false, ctx.Err()
		case <-owner.retirementDone:
			timing.setWait("")
			return nil, wire, nil, true, nil
		case <-wake:
			timing.setWait("")
		}
	}
}

type recordingStartRetirement struct {
	done     <-chan struct{}
	released bool
}

func (*recordingStartRetirement) Error() string {
	return "NETWORK_RECORDING_START_SOURCE_RETIREMENT_UNCONFIRMED"
}

func recordingStartRetirementRecut(owner *transparentIngress, source hostRecordingNativeSource) *recordingStartRetirement {
	current := source.Current
	if owner.nativeConnectionID != source.ConnectionID || current == nil ||
		current.HostAssociation != "connected" || current.PendingReadID == "" ||
		current.PendingReadDisposition != "pending_read_to_next_observation_epoch" {
		return nil
	}
	select {
	case <-owner.retirementDone:
		return nil
	default:
		return &recordingStartRetirement{done: owner.retirementDone}
	}
}

// Retirement completion includes the original durable receipt publication, not
// merely socket Close. Both the initially closed and naturally ending paths
// consume this same held Native prefix; no Native EOF is manufactured here.
func (n *Netplane) prepareRecordingJoinedSource(ctx context.Context, s Session, binding contracts.Binding, recording store.NetworkRecordingDocument, producer hostCaptureCheckpointReceipt, original recordingHostInputDomain, owner *transparentIngress, allowStartRecut bool) (recordingHostInputDomain, error) {
	if owner != nil {
		timing := recordingHostTiming(ctx)
		timing.setWait("source_retirement")
		if allowStartRecut {
			// The original close may need that read, which the native cut
			// cannot deliver until release. Only an uncommitted start can
			// abandon its candidate cut and wait outside the hold.
			if recut := recordingStartRetirementRecut(owner, original.Native); recut != nil {
				return original, recut
			}
		}
		select {
		case <-ctx.Done():
			return original, ctx.Err()
		case <-owner.retirementDone:
			timing.setWait("")
		}
	}
	domain := recordingHostInputDomain{Native: original.Native, PlanSourceScope: original.PlanSourceScope, Publications: []store.NetworkRequestPublication{}, EvidenceRefs: append([]string{}, original.Native.EvidenceRefs...)}
	sequence, err := n.DB.Seq(ctx)
	if err != nil {
		return domain, err
	}
	through, err := strconv.ParseInt(sequence, 10, 64)
	if err != nil {
		return domain, err
	}
	var refs []string
	domain.HeldFailedDial, refs, err = n.recordingHeldFailedDial(ctx, s.WorkspaceID, binding, domain.Native, inputCheckpointCut{CheckpointID: producer.CheckpointID}, through)
	if err != nil {
		return domain, err
	}
	if domain.HeldFailedDial != nil {
		domain.Cut = domain.HeldFailedDial.Cut
		domain.EvidenceRefs = append(domain.EvidenceRefs, refs...)
	} else {
		if err := n.prepareRecordingRetiredHost(ctx, s.WorkspaceID, binding, producer, &domain, through); err != nil {
			return domain, err
		}
		if domain.RetiredHost == nil {
			return domain, errors.New("NETWORK_RECORDING_LIVE_INPUT_OWNER_MISSING")
		}
		if domain.PlanSourceScope == nil {
			scope, scopeErr := n.recordingPlanSourceScopeForRetiredHost(ctx, s, binding, recording, producer, domain, domain.RetiredHost)
			if scopeErr != nil {
				return domain, scopeErr
			}
			if scope != nil {
				domain.PlanSourceScope = scope
			}
		}
	}
	if owner != nil && domain.Cut.SourceID != owner.id {
		return domain, errors.New("NETWORK_RECORDING_RETIRED_SOURCE_OWNER_CHANGED")
	}
	if domain.PlanSourceScope != nil {
		return domain, nil
	}
	return domain, nil
}

func recordingSourceEnding(owner *transparentIngress) bool {
	owner.mu.Lock()
	ending := owner.closed || owner.retirementStarted || owner.wire != nil && owner.wire.Snapshot().ReadEOF
	owner.mu.Unlock()
	_, closing := recordingReadQualification(owner, nil)
	return ending || closing
}

func (n *Netplane) prepareRecordingCurrentSource(ctx context.Context, s Session, binding contracts.Binding, recording store.NetworkRecordingDocument, producer hostCaptureCheckpointReceipt, domain recordingHostInputDomain, owner, child *transparentIngress, allowStartRecut bool) (recordingHostInputDomain, *recordingHostInputLease, error) {
	if owner == nil {
		joined, err := n.prepareRecordingJoinedSource(ctx, s, binding, recording, producer, domain, owner, allowStartRecut)
		return joined, nil, err
	}
	if owner.wire == nil {
		if recordingSourceEnding(owner) {
			joined, err := n.prepareRecordingJoinedSource(ctx, s, binding, recording, producer, domain, owner, allowStartRecut)
			return joined, nil, err
		}
		return domain, nil, errors.New("NETWORK_RECORDING_LIVE_INPUT_OWNER_MISSING")
	}
	if domain.Native.Current.ObservedOffset > math.MaxInt64 || domain.Native.Current.SendCompletedOffset > math.MaxInt64 {
		return domain, nil, errors.New("NETWORK_RECORDING_LIVE_INPUT_OWNER_MISSING")
	}
	observed := inputCheckpointPrefix{Bytes: int64(domain.Native.Current.ObservedOffset), SHA256: domain.Native.Current.ObservedSHA256}
	sent := inputCheckpointPrefix{Bytes: int64(domain.Native.Current.SendCompletedOffset), SHA256: domain.Native.Current.SendCompletedSHA256}
	timing := recordingHostTiming(ctx)
	owner.mu.Lock()
	earlyWire := owner.recordingWireObservationLocked().wire
	owner.mu.Unlock()
	attempt := func(wire *vpntunnel.TCPStreamFacts) (*recordingPlanSourceScope, error) {
		if err := recordingPlanSourceScopeFrozenFrontier(wire, sent); err != nil {
			return nil, err
		}
		scope, err := n.recordingPlanSourceScopeForRaw(ctx, s, binding, recording, producer, domain,
			newOpaqueCapture(owner).identity, owner.originalDestination(), wire)
		if err != nil || scope != nil {
			return scope, err
		}
		child = recordingPlanConnectChild(owner, child)
		return n.recordingPlanSourceScopeForLive(ctx, s, binding, recording, producer, domain, owner, child, wire)
	}
	scope, scopeErr := attempt(earlyWire)
	if scopeErr != nil {
		return domain, nil, scopeErr
	}
	// Once an original wire prefix positively excludes this recording's
	// authority, its parser and dial retirement are outside the cut. The
	// scope lease still revalidates that exact wire and source even if the
	// owner is closing, and publication checks reject a matching request.
	if scope != nil {
		domain.PlanSourceScope = scope
		domain.Cut = inputCheckpointCut{
			CheckpointID: producer.CheckpointID, SourceID: owner.id, Observed: observed, Sent: sent,
			HostWire: inputCheckpointPrefix{Bytes: earlyWire.ReadBytes, SHA256: earlyWire.ReadSHA256},
		}
		if observed != sent {
			return domain, nil, errors.New("INPUT_CHECKPOINT_SOURCE_PREFIX_MISMATCH")
		}
		if err := recordingPlanSourceScopeLeaseWire(scope, earlyWire, sent); err != nil {
			return domain, nil, err
		}
		timing.setWait("")
		return domain, recordingPlanSourceScopeLease(owner, domain.Cut), nil
	}
	if recordingSourceEnding(owner) {
		joined, err := n.prepareRecordingJoinedSource(ctx, s, binding, recording, producer, domain, owner, allowStartRecut)
		return joined, nil, err
	}
	scope, wire, readErrors, ending, err := awaitRecordingSourceWireScope(ctx, owner, sent, attempt)
	if err != nil {
		// Keep the domain code first: API and authored-step boundaries
		// deliberately retain only that code, never arbitrary error text.
		if errors.Is(err, context.DeadlineExceeded) {
			err = fmt.Errorf("NETWORK_RECORDING_SOURCE_READ_DEADLINE: %w", err)
		} else if errors.Is(err, context.Canceled) {
			err = fmt.Errorf("NETWORK_RECORDING_SOURCE_READ_CANCELLED: %w", err)
		}
		// Authored steps retain only the public code. Preserve this original
		// source frontier in its existing event stream before returning it.
		failure := fmt.Errorf("%w: checkpoint=%s native=%s source=%s W=%d C=%d", err, producer.CheckpointID, domain.Native.ConnectionID, owner.id, wire.ReadBytes, sent.Bytes)
		diagnosticErr := owner.event("network.recording_input_checkpoint_failed", "failed", failure.Error())
		return domain, nil, errors.Join(failure, diagnosticErr)
	}
	if scope != nil {
		domain.PlanSourceScope = scope
		domain.Cut = inputCheckpointCut{
			CheckpointID: producer.CheckpointID, SourceID: owner.id, Observed: observed, Sent: sent,
			HostWire: inputCheckpointPrefix{Bytes: wire.ReadBytes, SHA256: wire.ReadSHA256},
		}
		if observed != sent {
			return domain, nil, errors.New("INPUT_CHECKPOINT_SOURCE_PREFIX_MISMATCH")
		}
		if err := recordingPlanSourceScopeLeaseWire(scope, wire, sent); err != nil {
			return domain, nil, err
		}
		timing.setWait("")
		return domain, recordingPlanSourceScopeLease(owner, domain.Cut), nil
	}
	if ending {
		joined, err := n.prepareRecordingJoinedSource(ctx, s, binding, recording, producer, domain, owner, allowStartRecut)
		return joined, nil, err
	}
	var input *recordingHostInputLease
	domain.WireReadError = wire.ReadError
	domain.HTTP1ReadInterruptWireErrors = int64(len(readErrors))
	domain.Cut = inputCheckpointCut{CheckpointID: producer.CheckpointID, SourceID: owner.id, Observed: observed, Sent: sent, HostWire: inputCheckpointPrefix{Bytes: wire.ReadBytes, SHA256: wire.ReadSHA256}}
	if child != nil {
		owned, checkpointErr := prepareRecordingConnectPrefix(ctx, owner, child, &domain, readErrors)
		input, err = &owned, checkpointErr
	} else {
		timing.setWait("parser_checkpoint")
		facts, lease, checkpointErr := owner.recordingInputCheckpoint(ctx, domain.Cut)
		input = &recordingHostInputLease{owner: owner, cut: domain.Cut, lease: lease, facts: facts, wireReadErrors: readErrors}
		err = checkpointErr
		if err == nil {
			domain.Live = &facts
			timing.setWait("initial_publications")
			domain.Publications, err = awaitInputCheckpointPublications(ctx, facts)
			if err == nil {
				timing.setWait("")
			}
		}
	}
	// This is an owner lifecycle transition, never an error-code fallback.
	// Release only gates issued for this source before joining that same
	// owner's publisher. The coordinator retains the original Native hold.
	if recordingSourceEnding(owner) {
		if input != nil {
			input.releaseCut()
		}
		joined, joinErr := n.prepareRecordingJoinedSource(ctx, s, binding, recording, producer, domain, owner, allowStartRecut)
		return joined, nil, joinErr
	}
	if err != nil {
		code := strings.SplitN(err.Error(), ":", 2)[0]
		diagnostic := fmt.Sprintf("checkpoint=%s native=%s source=%s W=%d C=%d code=%s", producer.CheckpointID, domain.Native.ConnectionID, owner.id, wire.ReadBytes, sent.Bytes, code)
		var scopeFailure *connectCheckpointError
		if errors.As(err, &scopeFailure) {
			diagnostic += " " + scopeFailure.Error()
		}
		var h2Failure *http2CheckpointError
		if errors.As(err, &h2Failure) {
			diagnostic += " " + h2Failure.detail
		}

		_, httpOwner, _ := owner.liveInputOwners()
		if httpOwner != nil {
			httpOwner.mu.Lock()
			if h := httpOwner.http2; h != nil {
				h.mu.Lock()
				diagnostic += fmt.Sprintf(" parser=%d application=%d incoming=%d framer=%d serverAck=%d preface=%d header=%d payload=%d continuation=%d pending=%t ack=%t", httpOwner.activeParserRead, httpOwner.result.applicationReadBytes, h.incomingBytes, h.framerReadBytes, h.serverAckBytes, h.incoming.preface, h.incoming.used, h.incoming.left, h.incoming.continuation, h.pending, h.readAck)
				h.mu.Unlock()
			}
			httpOwner.mu.Unlock()
		}
		err = errors.Join(err, owner.event("network.recording_input_checkpoint_failed", "failed", diagnostic))
	}
	return domain, input, err
}
