package netplane

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/proxyroute/iossimcapture"
	"dev.vilox/engine/internal/store"
)

// A separate resource proof. Cursor and all original source evidence remain
// incomplete; this receipt cannot satisfy a recording or input boundary.
type hostCaptureStoppedLoss struct {
	Operation iossimcapture.ConfigureOperation
	Request   iossimcapture.RegistryRequest
	Result    iossimcapture.Status
	Cursor    hostCaptureSourceCursor
}

func hostCaptureLossOwner(r hostCaptureRecord, t *iossimcapture.StoppedLossTerminal) bool {
	return t != nil && t.Valid() && t.SessionID == r.SessionID && t.CaptureID == r.ID && t.Generation == r.Configuration.Generation && t.ConfigurationHash == iossimcapture.ConfigurationIdentity(r.Configuration) && t.BuildIdentity == r.Component.Identity && t.Registry.RegistryID == r.Registry.RegistryID && t.Registry.RegistryEpoch == r.Registry.RegistryEpoch && t.Registry.ProviderEpoch == r.Registry.ProviderEpoch && t.Registry.RegistryRevision <= r.Registry.RegistryRevision
}

func hostCaptureStoppedLossValid(r hostCaptureRecord) bool {
	q := r.StoppedLoss
	if q == nil || r.SourceCursor == nil || !r.LostEvents {
		return false
	}
	op, request, result := q.Operation, q.Request, q.Result
	t := result.StoppedLossTerminal
	if !hostCaptureLossOwner(r, t) || op.Action != "stop" || op.ID != t.StopOperationID || op.Process == nil || op.BuildIdentity != r.Component.Identity || op.ConfigurationHash != captureHash(request) || op.SessionID != r.SessionID || op.CaptureID != r.ID || op.Generation != r.Configuration.Generation || op.Registry != request.Registry || request.Action != "stop" || request.OperationID != op.ID || request.SessionID != r.SessionID || request.CaptureID != r.ID || request.Generation != r.Configuration.Generation || request.ConfigurationHash != t.ConfigurationHash || request.Registry.RegistryID != t.Registry.RegistryID || request.Registry.RegistryEpoch != t.Registry.RegistryEpoch || request.Registry.ProviderEpoch != t.Registry.ProviderEpoch || request.JournalID != t.JournalID || request.LossRetirement != nil || result.OperationID != op.ID || result.OperationAction != "stop" || result.OperationState != "completed" || result.Registry != t.Registry || hostCaptureStatusOwner(r, result) != nil || !result.EntryPresent || result.Removed || result.EntryState != "detached" || result.Provider != nil || result.EntryTerminal != nil {
		return false
	}
	stopFound := r.ConfigureOperation != nil && captureHash(*r.ConfigureOperation) == captureHash(op)
	for _, original := range r.ConfigureHistory {
		if captureHash(original) == captureHash(op) {
			stopFound = true
			break
		}
	}
	if !stopFound {
		return false
	}
	c := q.Cursor
	// A loss may precede the first imported event. Keep that absent evidence
	// build field absent; resource identity comes from the new typed terminal
	// and original writer, never from a guessed cursor default.
	return c.SessionID == r.SessionID && c.CaptureID == r.ID && c.Generation == r.Configuration.Generation && c.JournalID == t.JournalID && (c.BuildIdentity == "" || c.BuildIdentity == t.BuildIdentity) && c.LostEvents && !c.Drained && c.After <= t.DeliveredThrough && c.HighWatermark <= t.Sequence && c.ObservedSequence <= t.Sequence && c.ProviderCommittedAfter == t.CommittedAfter && request.After == c.After && request.HighWatermark == c.HighWatermark && captureHash(c) == captureHash(*r.SourceCursor)
}

func hostCaptureLossDrainedPage(r hostCaptureRecord, status iossimcapture.Status) bool {
	p := status.Provider
	return hostCaptureStatusOwner(r, status) == nil && status.EntryPresent && status.EntryState == "detached" && p != nil && p.JournalFailure != nil && p.JournalFailure.Valid() && p.EventsLost && p.JournalError == p.JournalFailure.ErrorDomain && p.EntryState == "detached" && p.Drained && p.CallbacksJoined && p.ActiveFlows == 0 && p.SessionID == r.SessionID && p.CaptureID == r.ID && p.Generation == r.Configuration.Generation && p.JournalID == r.SourceCursor.JournalID && p.BuildIdentity == r.Component.Identity && p.ConfigurationHash == iossimcapture.ConfigurationIdentity(r.Configuration) && p.Registry.RegistryID == r.Registry.RegistryID && p.Registry.RegistryEpoch == r.Registry.RegistryEpoch && p.Registry.ProviderEpoch == r.Registry.ProviderEpoch && p.Sequence == p.JournalFailure.ObservedSequence && p.CommittedAfter == p.JournalFailure.CommittedAfter
}

// The original drain really completed and its writer joined. A lossy current
// status alone does not authorize a replacement drain or retirement.
func (n *Netplane) hostCaptureLossDrain(r hostCaptureRecord, status iossimcapture.Status) error {
	invalid := errors.New("HOST_CAPTURE_LOSS_DRAIN_UNCONFIRMED")
	if r.State != "drained" || r.Pending != "" || r.SourceCursor == nil || !r.LostEvents || !r.SourceCursor.LostEvents || r.SourceCursor.Drained || r.ConfigureStage != "completed" || r.ConfigureOperation == nil || r.OperationRequest == nil || r.ConfigureOperation.Action != "drain" || r.OperationRequest.Action != "drain" || r.ConfigureOperation.ID != r.OperationRequest.OperationID || r.ConfigureOperation.Process == nil || r.ConfigureOperation.ConfigurationHash != captureHash(*r.OperationRequest) || !hostCaptureLossDrainedPage(r, status) {
		return invalid
	}
	observation, err := r.Component.ReadConfigure(*r.ConfigureOperation)
	if err != nil {
		return err
	}
	receipt := observation.Receipt
	if !observation.Exited || observation.ExitCode == nil || *observation.ExitCode != 0 || receipt == nil || !receipt.Terminal || receipt.Outcome != "completed" || receipt.Result == nil || receipt.OperationID != r.ConfigureOperation.ID || receipt.OperationAction != "drain" || receipt.Result.OperationID != receipt.OperationID || receipt.Result.OperationAction != "drain" || receipt.Result.OperationState != "completed" || !hostCaptureLossDrainedPage(r, *receipt.Result) || *receipt.Result.Provider.JournalFailure != *status.Provider.JournalFailure || receipt.Result.Provider.Sequence != status.Provider.Sequence {
		return invalid
	}
	return nil
}

// This read-only cursor guard joins the already durable stop receipt to the
// removal intent transaction. No loss terminal means the normal ACK path.
func (n *Netplane) hostCaptureLossRemoveAdmission(ctx context.Context, r hostCaptureRecord) (*iossimcapture.StoppedLossTerminal, store.Doc, error) {
	if err := n.loadHostCaptureCursor(ctx, &r); err != nil {
		return nil, store.Doc{}, err
	}
	if !hostCaptureStoppedLossValid(r) || r.State != "detached" {
		return nil, store.Doc{}, errors.New("HOST_CAPTURE_LOSS_STOP_NOT_DURABLE")
	}
	var cursor hostCaptureSourceCursor
	id := hostCaptureCursorID(&r)
	revision, err := n.DB.GetInWorkspace(ctx, "host_capture_source_cursor", id, r.WorkspaceID, &cursor)
	if err != nil {
		return nil, store.Doc{}, err
	}
	if captureHash(cursor) != captureHash(r.StoppedLoss.Cursor) {
		return nil, store.Doc{}, errors.New("HOST_CAPTURE_LOSS_CURSOR_CHANGED")
	}
	return r.StoppedLoss.Result.StoppedLossTerminal, store.Doc{Kind: "host_capture_source_cursor", ID: id, Workspace: r.WorkspaceID, Expected: &revision, ReadOnly: true}, nil
}

func (n *Netplane) completeHostCaptureLossOperation(ctx context.Context, r *hostCaptureRecord, status iossimcapture.Status) error {
	invalid := errors.New("HOST_CAPTURE_LOSS_TERMINAL_UNCONFIRMED")
	request := r.OperationRequest
	if request == nil || status.Provider != nil || status.EntryTerminal != nil {
		return invalid
	}
	r.Registry = status.Registry
	if err := n.loadHostCaptureCursor(ctx, r); err != nil {
		return err
	}
	switch request.Action {
	case "stop":
		if r.State != "drained" || r.StoppedLoss != nil || request.LossRetirement != nil || !hostCaptureLossOwner(*r, status.StoppedLossTerminal) {
			return invalid
		}
		r.StoppedLoss = &hostCaptureStoppedLoss{Operation: *r.ConfigureOperation, Request: *request, Result: status, Cursor: *r.SourceCursor}
		if !hostCaptureStoppedLossValid(*r) {
			return invalid
		}
		r.State = "detached"
	case "remove":
		if !hostCaptureStoppedLossValid(*r) || request.LossRetirement == nil || status.StoppedLossTerminal == nil || *request.LossRetirement != *r.StoppedLoss.Result.StoppedLossTerminal || *status.StoppedLossTerminal != *request.LossRetirement || status.EntryPresent || !status.Removed || status.EntryState != "removed" {
			return invalid
		}
		r.State = "removed"
	default:
		return invalid
	}
	// No hostCaptureEvents call here: the incomplete cursor/ACK is not a fake
	// clean page. This CAS persists stop before any remove can be dispatched.
	return n.commitHostCaptureOperation(ctx, r, status)
}
