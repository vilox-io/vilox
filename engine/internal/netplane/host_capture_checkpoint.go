package netplane

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sort"
	"strconv"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/proxyroute/iossimcapture"
	"dev.vilox/engine/internal/store"
)

var errHostCaptureCheckpointProducerIncomplete = errors.New("HOST_CAPTURE_CHECKPOINT_PRODUCER_INCOMPLETE")

// This is a history/index of the existing supervised operation, not another
// dispatcher. Pending and failed original intents cannot be silently replayed.
type hostCaptureCheckpointControlReceipt struct {
	WorkspaceID, CaptureID, SessionID, DeviceID, Generation string
	SourceOperationID, SourceCursorID, Outcome, ErrorCode   string
	Operation                                               iossimcapture.ConfigureOperation
	Request                                                 iossimcapture.RegistryRequest
	Result                                                  *iossimcapture.Status
	WriterReceipt                                           *iossimcapture.ConfigureReceipt
	WriterExitCode                                          *int
	KnownFailure                                            *hostCaptureCheckpointKnownFailure
}

// A host observation of an exited failed writer and its released native gate.
// It does not change the provider's original operation ledger or prove a cut.
type hostCaptureCheckpointKnownFailure struct {
	NativeOperationStatus iossimcapture.Status
	CurrentStatus         iossimcapture.Status
	Released              hostCaptureTCPEventRef
	SourceReleases        []hostCaptureTCPEventRef
	EvidenceRefs          []string
}

func hostCaptureCheckpointWriter(action string) bool {
	return action == "checkpoint-begin" || action == "checkpoint-cancel" || action == "checkpoint-release"
}

func hostCaptureCheckpointOperationID(r *hostCaptureRecord, checkpointID, action string) string {
	return hostCaptureCursorID(r) + ":" + checkpointID + ":" + action
}

func hostCaptureCheckpointIntent(r *hostCaptureRecord) hostCaptureCheckpointControlReceipt {
	return hostCaptureCheckpointControlReceipt{WorkspaceID: r.WorkspaceID, CaptureID: r.ID, SessionID: r.SessionID,
		DeviceID: r.DeviceID, Generation: r.Configuration.Generation, SourceOperationID: r.SourceOperationID,
		SourceCursorID: hostCaptureCursorID(r), Outcome: "pending", Operation: *r.ConfigureOperation, Request: *r.OperationRequest}
}

func (n *Netplane) hostCaptureCheckpointOperationDoc(ctx context.Context, r *hostCaptureRecord, outcome string, result *iossimcapture.Status) (store.Doc, error) {
	var receipt hostCaptureCheckpointControlReceipt
	request := r.OperationRequest
	if request == nil || !hostCaptureCheckpointWriter(request.Action) || request.Checkpoint == nil || r.ConfigureOperation == nil {
		return store.Doc{}, errors.New("HOST_CAPTURE_CHECKPOINT_ORIGINAL_INTENT_REQUIRED")
	}
	id := hostCaptureCheckpointOperationID(r, request.Checkpoint.CheckpointID, request.Action)
	revision, err := n.DB.GetInWorkspace(ctx, "host_capture_checkpoint_operation", id, r.WorkspaceID, &receipt)
	if err != nil {
		return store.Doc{}, err
	}
	if err = validateHostCaptureCheckpointControl(hostCaptureLiveReadOwner(r), receipt); err != nil {
		return store.Doc{}, err
	}
	if receipt.Operation.ID != r.ConfigureOperation.ID || captureHash(receipt.Request) != captureHash(*request) || receipt.Outcome != "pending" {
		return store.Doc{}, errors.New("HOST_CAPTURE_CHECKPOINT_ORIGINAL_INTENT_CHANGED")
	}
	if receipt.Operation.Process != nil && captureHash(receipt.Operation) != captureHash(*r.ConfigureOperation) {
		return store.Doc{}, errors.New("HOST_CAPTURE_CHECKPOINT_WRITER_CHANGED")
	}
	receipt.Operation, receipt.Outcome, receipt.Result, receipt.ErrorCode = *r.ConfigureOperation, outcome, result, r.ErrorCode
	if outcome == "completed" || outcome == "not_applied" {
		observation, readErr := r.Component.ReadConfigure(*r.ConfigureOperation)
		if readErr != nil {
			return store.Doc{}, readErr
		}
		if !observation.Exited || observation.Receipt == nil || !observation.Receipt.Terminal || observation.ExitCode == nil {
			return store.Doc{}, errors.New("HOST_CAPTURE_CHECKPOINT_WRITER_EXIT_UNCONFIRMED")
		}
		receipt.WriterReceipt, receipt.WriterExitCode = observation.Receipt, observation.ExitCode
		if outcome == "not_applied" {
			receipt.ErrorCode = observation.Receipt.ErrorDomain
		}
	}
	if outcome == "not_dispatched" {
		receipt.ErrorCode = "HOST_CAPTURE_OPERATION_NOT_DISPATCHED"
	}
	return store.Doc{Kind: "host_capture_checkpoint_operation", ID: id, Workspace: r.WorkspaceID, Value: receipt, Expected: &revision}, nil
}

func validateHostCaptureCheckpointControl(r hostCaptureReadOwner, receipt hostCaptureCheckpointControlReceipt) error {
	request, operation := receipt.Request, receipt.Operation
	if receipt.WorkspaceID != r.WorkspaceID || receipt.CaptureID != r.ID || receipt.SessionID != r.SessionID || receipt.DeviceID != r.DeviceID || receipt.Generation != r.Configuration.Generation ||
		receipt.SourceOperationID != r.SourceOperationID || receipt.SourceCursorID != r.cursorID() || !hostCaptureCheckpointWriter(request.Action) || request.Checkpoint == nil ||
		request.SessionID != r.SessionID || request.CaptureID != r.ID || request.Generation != r.Configuration.Generation || request.ConfigurationHash != r.ConfigurationHash ||
		request.Registry.RegistryID != r.Registry.RegistryID || request.Registry.RegistryEpoch != r.Registry.RegistryEpoch || request.Registry.ProviderEpoch != r.Registry.ProviderEpoch ||
		operation.ID != request.OperationID || operation.Action != request.Action || operation.Registry != request.Registry || operation.ConfigurationHash != captureHash(request) || operation.BuildIdentity != r.BuildIdentity ||
		operation.SessionID != r.SessionID || operation.CaptureID != r.ID || operation.Generation != r.Configuration.Generation || r.SourceCursor == nil || request.JournalID == "" || request.JournalID != r.SourceCursor.JournalID {
		return errors.New("HOST_CAPTURE_CHECKPOINT_OPERATION_OWNER_CHANGED")
	}
	if receipt.Outcome == "completed" {
		if receipt.Operation.Process == nil || receipt.Result == nil || receipt.WriterReceipt == nil || !receipt.WriterReceipt.Terminal || receipt.WriterExitCode == nil ||
			receipt.WriterReceipt.OperationID != operation.ID || receipt.WriterReceipt.ConfigurationHash != operation.ConfigurationHash {
			return errors.New("HOST_CAPTURE_CHECKPOINT_WRITER_RECEIPT_MISSING")
		}
		writer := receipt.WriterReceipt
		if writer.OperationAction != operation.Action || writer.BuildIdentity != operation.BuildIdentity || writer.SessionID != operation.SessionID || writer.CaptureID != operation.CaptureID || writer.Generation != operation.Generation || writer.PID != operation.Process.PID {
			return errors.New("HOST_CAPTURE_CHECKPOINT_WRITER_RECEIPT_OWNER_CHANGED")
		}
		if writer.Outcome == "completed" && (*receipt.WriterExitCode != 0 || writer.Result == nil || captureHash(*writer.Result) != captureHash(*receipt.Result)) {
			return errors.New("HOST_CAPTURE_CHECKPOINT_WRITER_RESULT_CHANGED")
		}
		return validateHostCaptureCheckpointResult(r, request, *receipt.Result)
	}
	if receipt.Outcome == "known_failed" {
		return validateHostCaptureCheckpointKnownFailure(r, receipt)
	}
	if receipt.Outcome != "pending" && receipt.Outcome != "not_applied" && receipt.Outcome != "not_dispatched" {
		return errors.New("HOST_CAPTURE_CHECKPOINT_ORIGINAL_OUTCOME_INVALID")
	}
	return nil
}

func (n *Netplane) hostCaptureCheckpointRecordLocked(ctx context.Context, s Session) (hostCaptureRecord, error) {
	current, err := captureCurrentSession(ctx, n, s.WorkspaceID, s.SessionID)
	if err != nil {
		return hostCaptureRecord{}, err
	}
	if !sameSessionControl(current, s) || current.Capture.Facts.HostCaptureID != s.Capture.Facts.HostCaptureID {
		return hostCaptureRecord{}, errors.New("HOST_CAPTURE_SESSION_OWNER_CHANGED")
	}
	r, _, err := n.hostCaptureRecord(ctx, s)
	if err != nil {
		return r, err
	}
	lease, _, err := n.hostCaptureLease(ctx, r)
	if err != nil {
		return r, err
	}
	if r.State != "active" || lease.State != "active" || r.SourceRetirement != nil || r.SourceOperationID == "" || r.SourceCursor == nil || r.SourceCursor.JournalID == "" || !n.hostCaptureBridgeAdmitted(r) {
		return r, errors.New("HOST_CAPTURE_CHECKPOINT_ACTIVE_SOURCE_REQUIRED")
	}
	if _, err = n.hostCaptureBirthBinding(ctx, hostCaptureLiveReadOwner(&r)); err != nil {
		return r, err
	}
	return r, nil
}

func (n *Netplane) beginHostCaptureCheckpoint(ctx context.Context, s Session, checkpointID string, budgets iossimcapture.CheckpointBudgets) (hostCaptureCheckpointControlReceipt, error) {
	return n.operateHostCaptureCheckpoint(ctx, s, "checkpoint-begin", iossimcapture.CheckpointRequest{Contract: iossimcapture.CheckpointContract, CheckpointID: checkpointID, Budgets: &budgets})
}
func (n *Netplane) cancelHostCaptureCheckpoint(ctx context.Context, s Session, checkpointID, reason string) (hostCaptureCheckpointControlReceipt, error) {
	return n.operateHostCaptureCheckpoint(ctx, s, "checkpoint-cancel", iossimcapture.CheckpointRequest{Contract: iossimcapture.CheckpointContract, CheckpointID: checkpointID, Reason: reason})
}

type hostCaptureCheckpointDispatch uint8

const (
	hostCaptureCheckpointNoIntent hostCaptureCheckpointDispatch = iota
	hostCaptureCheckpointNotDispatched
	hostCaptureCheckpointDispatchedOrUnknown
)

func (n *Netplane) releaseHostCaptureCheckpoint(ctx context.Context, s Session, checkpointID string, expected iossimcapture.CheckpointExpected, hostCommitReceiptSHA256 string) (hostCaptureCheckpointControlReceipt, hostCaptureCheckpointDispatch, error) {
	receipt, err := n.operateHostCaptureCheckpoint(ctx, s, "checkpoint-release", iossimcapture.CheckpointRequest{Contract: iossimcapture.CheckpointContract, CheckpointID: checkpointID, Expected: &expected, HostCommitReceiptSHA256: hostCommitReceiptSHA256})
	dispatch, probeErr := n.hostCaptureCheckpointReleaseDisposition(ctx, s, checkpointID, receipt, err)
	return receipt, dispatch, errors.Join(err, probeErr)
}

// An empty result may mean the caller stopped before durable intent, or that a
// post-launch read failed. Re-read only the deterministic operation identity
// when that distinction changes whether a held checkpoint may be cancelled.
func (n *Netplane) hostCaptureCheckpointReleaseDisposition(ctx context.Context, s Session, checkpointID string, receipt hostCaptureCheckpointControlReceipt, callErr error) (hostCaptureCheckpointDispatch, error) {
	if receipt.Operation.ID != "" {
		return checkpointReceiptDisposition(receipt), nil
	}
	var launch *iossimcapture.ConfigureLaunchError
	var admission *iossimcapture.ConfigureAdmissionError
	if errors.As(callErr, &launch) || errors.As(callErr, &admission) {
		return hostCaptureCheckpointNotDispatched, nil
	}
	probe, cancel := capturePersistence(context.WithoutCancel(ctx))
	defer cancel()
	current, err := captureCurrentSession(probe, n, s.WorkspaceID, s.SessionID)
	if errors.Is(err, store.ErrNotFound) {
		return hostCaptureCheckpointNoIntent, nil
	}
	if err != nil {
		return hostCaptureCheckpointDispatchedOrUnknown, err
	}
	r, _, err := n.hostCaptureRecord(probe, current)
	if errors.Is(err, store.ErrNotFound) {
		return hostCaptureCheckpointNoIntent, nil
	}
	if err != nil {
		return hostCaptureCheckpointDispatchedOrUnknown, err
	}
	operationID := hostCaptureCheckpointOperationID(&r, checkpointID, "checkpoint-release")
	var original hostCaptureCheckpointControlReceipt
	_, err = n.DB.GetInWorkspace(probe, "host_capture_checkpoint_operation", operationID, r.WorkspaceID, &original)
	if errors.Is(err, store.ErrNotFound) {
		return hostCaptureCheckpointNoIntent, nil
	}
	if err != nil {
		return hostCaptureCheckpointDispatchedOrUnknown, err
	}
	return checkpointReceiptDisposition(original), nil
}

func checkpointReceiptDisposition(receipt hostCaptureCheckpointControlReceipt) hostCaptureCheckpointDispatch {
	if receipt.Outcome == "not_dispatched" || receipt.Outcome == "not_applied" {
		return hostCaptureCheckpointNotDispatched
	}
	return hostCaptureCheckpointDispatchedOrUnknown
}

func (n *Netplane) operateHostCaptureCheckpoint(ctx context.Context, s Session, action string, checkpoint iossimcapture.CheckpointRequest) (hostCaptureCheckpointControlReceipt, error) {
	unlock := n.lockHostCapture(s.Capture.Facts.HostCaptureID)
	defer unlock()
	r, err := n.hostCaptureCheckpointRecordLocked(ctx, s)
	if err != nil {
		return hostCaptureCheckpointControlReceipt{}, err
	}
	id := hostCaptureCheckpointOperationID(&r, checkpoint.CheckpointID, action)
	var original hostCaptureCheckpointControlReceipt
	_, readErr := n.DB.GetInWorkspace(ctx, "host_capture_checkpoint_operation", id, r.WorkspaceID, &original)
	if readErr == nil {
		if err = validateHostCaptureCheckpointControl(hostCaptureLiveReadOwner(&r), original); err != nil {
			return original, err
		}
		if captureHash(original.Request.Checkpoint) != captureHash(checkpoint) {
			return original, errors.New("HOST_CAPTURE_CHECKPOINT_REQUEST_CHANGED")
		}
		if original.Outcome == "completed" {
			if original.Result == nil {
				return original, errors.New("HOST_CAPTURE_CHECKPOINT_RESULT_MISSING")
			}
			return original, hostCaptureCheckpointControlFailure(original)
		}
		if original.Outcome == "known_failed" {
			return original, hostCaptureCheckpointControlFailure(original)
		}
		if original.Outcome != "pending" {
			return original, errors.New("HOST_CAPTURE_CHECKPOINT_ORIGINAL_OPERATION_NOT_APPLIED")
		}
		if r.Pending != action || r.ConfigureOperation == nil || r.ConfigureOperation.ID != original.Operation.ID {
			return original, errors.New("HOST_CAPTURE_CHECKPOINT_ORIGINAL_WRITER_UNCONFIRMED")
		}
		if err = n.reconcileHostCaptureOperation(ctx, &r); err != nil {
			return original, err
		}
		_, err = n.DB.GetInWorkspace(ctx, "host_capture_checkpoint_operation", id, r.WorkspaceID, &original)
		return original, errors.Join(err, hostCaptureCheckpointControlFailure(original))
	}
	if !errors.Is(readErr, store.ErrNotFound) {
		return original, readErr
	}
	if r.Pending != "" {
		return original, errors.New("HOST_CAPTURE_CHECKPOINT_OTHER_ORIGINAL_OPERATION_PENDING")
	}
	if action != "checkpoint-begin" {
		var begin hostCaptureCheckpointControlReceipt
		if _, err = n.DB.GetInWorkspace(ctx, "host_capture_checkpoint_operation", hostCaptureCheckpointOperationID(&r, checkpoint.CheckpointID, "checkpoint-begin"), r.WorkspaceID, &begin); err != nil {
			return original, err
		}
		if err = validateHostCaptureCheckpointControl(hostCaptureLiveReadOwner(&r), begin); err != nil {
			return original, err
		}
		if begin.Outcome != "completed" || begin.Result == nil {
			return original, errors.New("HOST_CAPTURE_CHECKPOINT_BEGIN_UNCONFIRMED")
		}
	} else {
		// Historical pages belong to the original add, but do not need a native
		// input hold. Catch up their fixed watermark before starting its timer.
		if _, err = n.collectHostCaptureEvents(ctx, &r, "status"); err != nil {
			return original, err
		}
		current, readErr := n.hostCaptureCheckpointRecordLocked(ctx, s)
		if readErr != nil {
			return original, readErr
		}
		if current.SourceOperationID != r.SourceOperationID || current.Configuration.Generation != r.Configuration.Generation || current.Registry != r.Registry || current.SourceCursor.JournalID != r.SourceCursor.JournalID || current.Component.Identity != r.Component.Identity || current.Pending != "" || current.LostEvents || current.SourceCursor.LostEvents {
			return original, errors.New("HOST_CAPTURE_CHECKPOINT_PREFLIGHT_SOURCE_CHANGED")
		}
		r = current
		if err = n.preloadHostCaptureCheckpointPages(ctx, &r, checkpoint.CheckpointID); err != nil {
			return original, err
		}
		if err = n.preflightRecordingTerminalReceipts(ctx, &r); err != nil {
			return original, err
		}
		// Receipt preflight can take long enough for several journal pages
		// to arrive. Import that finite backlog before starting the hold.
		// The held reader still proves the warmed prefix and its actual tail.
		if _, err = n.collectHostCaptureEvents(ctx, &r, "status"); err != nil {
			return original, err
		}
		if r.LostEvents || r.SourceCursor.LostEvents {
			return original, errors.New("HOST_CAPTURE_CHECKPOINT_PREFLIGHT_SOURCE_CHANGED")
		}
	}
	r, err = n.launchHostCaptureOperation(ctx, s, r, action, &checkpoint, true)
	_, receiptErr := n.DB.GetInWorkspace(ctx, "host_capture_checkpoint_operation", id, r.WorkspaceID, &original)
	return original, errors.Join(err, receiptErr, hostCaptureCheckpointControlFailure(original))
}

// Decode the already committed journal while the app can still send traffic.
// The cut reader still checks the exact prefix of original references and
// event owners; the preflight has no authority to decide the cut membership.
func (n *Netplane) preloadHostCaptureCheckpointPages(ctx context.Context, r *hostCaptureRecord, checkpointID string) error {
	pages, _ := ctx.Value(hostCaptureReceiptPagesKey{}).(*hostCaptureReceiptPages)
	cursorID := hostCaptureCursorID(r)
	if pages == nil || pages.workspace != r.WorkspaceID || pages.captureID != r.ID || pages.checkpointID != checkpointID || pages.sourceCursorID != "" && pages.sourceCursorID != cursorID {
		return errors.New("HOST_CAPTURE_CHECKPOINT_PAGE_OWNER_CHANGED")
	}
	pages.sourceCursorID = cursorID
	pages.releaseHistoryPrefix()
	pages.historyPrefix = &hostCheckpointHistoryPrefix{
		active: map[string]*hostCheckpointHistorySource{},
		seen:   map[string]bool{},
	}
	cursor := r.SourceCursor
	owner := hostCaptureLiveReadOwner(r)
	var through uint64
	for _, ref := range cursor.SourcePages {
		if ref.First != through+1 || ref.Through < ref.First || ref.Through > cursor.After || ref.EvidenceID == "" || !validLowerSHA256(ref.SHA256) {
			return errors.New("HOST_CAPTURE_CHECKPOINT_HISTORY_PAGE_MISSING")
		}
		page, err := n.readHostCaptureSourcePage(ctx, r.WorkspaceID, ref.EvidenceID)
		if err != nil {
			return err
		}
		if page.item.Hash != ref.SHA256 || page.events[0].Sequence != ref.First || page.events[len(page.events)-1].Sequence != ref.Through {
			return errors.New("HOST_CAPTURE_CHECKPOINT_HISTORY_PAGE_CHANGED")
		}
		if err = pages.preflightCheckpointHistory(owner, ref, page.events); err != nil {
			return err
		}
		if !page.lifecycleDocsProven && pages.lifecycleProofs[ref.EvidenceID] != ref {
			documents := make(map[string]map[string]any, len(page.events))
			for _, event := range page.events {
				name, _ := event.Data["event"].(string)
				if recordingLifecycleEvent(name) {
					id := fmt.Sprintf("%s:%s:%s:%d", r.ID, r.Configuration.Generation, cursor.JournalID, event.Sequence)
					documents[id] = event.Data
				}
			}
			if err := n.DB.VerifyHostCaptureEventPage(ctx, r.WorkspaceID, documents); err != nil {
				return err
			}
			// Keep the verification of create-only rows independently from
			// their much larger decoded event page. The held reader still
			// checks the exact reference and authenticates the page on read.
			charge := len(ref.EvidenceID) + len(ref.SHA256) + 128
			if pages.pool.acquireWithHeadroom(r.WorkspaceID, charge, recordingLiveCaptureHeadroom) {
				if pages.lifecycleProofs == nil {
					pages.lifecycleProofs = make(map[string]hostCaptureSourcePageRef)
				}
				pages.lifecycleProofs[ref.EvidenceID] = ref
				pages.lifecycleProofCharge += charge
			}
			if cached, ok := pages.pages[ref.EvidenceID]; ok {
				cached.lifecycleDocsProven = true
				pages.pages[ref.EvidenceID] = cached
			}
		}
		through = ref.Through
	}
	if through != cursor.After {
		return errors.New("HOST_CAPTURE_CHECKPOINT_HISTORY_INCOMPLETE")
	}
	return nil
}

// Reobserve a previously verified cut after the host has assembled its prefix.
// The provider's sealed roster is immutable while held. The release reader
// separately verifies the release events against the original cut.
func (n *Netplane) revalidateHostCaptureCheckpointHold(ctx context.Context, s Session, cut hostCaptureCheckpointReceipt) error {
	unlock := n.lockHostCapture(s.Capture.Facts.HostCaptureID)
	defer unlock()
	r, err := n.hostCaptureCheckpointRecordLocked(ctx, s)
	if err != nil {
		return err
	}
	cursor := r.SourceCursor
	refs := cursor.Checkpoints[cut.CheckpointID]
	if r.Pending != "" || cut.CaptureID != r.ID || cut.SourceOperationID != r.SourceOperationID || cut.SourceCursorID != hostCaptureCursorID(&r) || cut.JournalID != cursor.JournalID || cut.Registry != r.Registry || cut.BuildIdentity != r.Component.Identity ||
		cursor.BuildIdentity != cut.BuildIdentity || r.LostEvents || cursor.LostEvents || refs.Started != cut.Started || refs.Sealed != cut.Sealed || refs.Released.EventID != "" || len(refs.SourceReleases) != 0 {
		return errors.New("HOST_CAPTURE_CHECKPOINT_CURRENT_OWNER_CHANGED")
	}
	current, err := n.queryHostCaptureCheckpointStatus(ctx, &r, cut.Begin)
	if err != nil {
		return err
	}
	if current.Checkpoint.CheckpointState == "incomplete" {
		return errors.New(current.Checkpoint.FailureReason)
	}
	if !recordingCheckpointStatusMatches(cut, current.Checkpoint, "held", "") || current.Checkpoint.JournalThrough < cut.CurrentStatus.Checkpoint.JournalThrough || current.Checkpoint.Revision < cut.CurrentStatus.Checkpoint.Revision {
		return errors.New("HOST_CAPTURE_CHECKPOINT_CURRENT_PROOF_CHANGED")
	}
	return nil
}

func (n *Netplane) queryHostCaptureCheckpointStatus(ctx context.Context, r *hostCaptureRecord, begin hostCaptureCheckpointControlReceipt) (iossimcapture.Status, error) {
	query := n.hostCaptureRequest(*r, "checkpoint-status")
	query.OperationID, query.JournalID = begin.Operation.ID, begin.Request.JournalID
	checkpointID := begin.Request.Checkpoint.CheckpointID
	query.Checkpoint = &iossimcapture.CheckpointRequest{Contract: iossimcapture.CheckpointContract, CheckpointID: checkpointID}
	status, err := r.Component.RunRegistry(ctx, query)
	if err != nil {
		return status, err
	}
	if err = hostCaptureStatusOwner(*r, status); err != nil {
		return status, err
	}
	if status.Checkpoint == nil || status.Checkpoint.CheckpointID != checkpointID || status.Checkpoint.Contract != iossimcapture.CheckpointContract || status.BuildIdentity != r.Component.Identity || !status.EntryPresent || status.EntryState != "active" || !status.Enabled || status.Status != 3 {
		return status, errors.New("HOST_CAPTURE_CHECKPOINT_STATUS_CHANGED")
	}
	return status, nil
}

// A checkpoint index points only to original journal evidence. Native source
// snapshots and sealed snapshots remain separate so unresolved entries survive.
type hostCaptureCheckpointEventRefs struct {
	Started, Sealed, Released       hostCaptureTCPEventRef
	Roster, Sources, SourceReleases []hostCaptureTCPEventRef
}
type hostCaptureSourcePageRef struct {
	First, Through     uint64
	EvidenceID, SHA256 string
}

func cloneHostCaptureCheckpointRefs(prior map[string]hostCaptureCheckpointEventRefs) map[string]hostCaptureCheckpointEventRefs {
	next := maps.Clone(prior)
	for id, refs := range next {
		refs.Roster = append([]hostCaptureTCPEventRef(nil), refs.Roster...)
		refs.Sources = append([]hostCaptureTCPEventRef(nil), refs.Sources...)
		refs.SourceReleases = append([]hostCaptureTCPEventRef(nil), refs.SourceReleases...)
		next[id] = refs
	}
	return next
}

func indexHostCaptureCheckpointEvent(cursor *hostCaptureSourceCursor, r *hostCaptureRecord, event iossimcapture.Event, item contracts.EvidenceItem) error {
	name, _ := event.Data["event"].(string)
	if name != "checkpoint_started" && name != "checkpoint_roster_source" && name != "checkpoint_source" && name != "checkpoint_sealed" && name != "checkpoint_source_released" && name != "checkpoint_released" {
		return nil
	}
	id, ok := event.Data["checkpointID"].(string)
	if !ok || id == "" || event.Data["checkpointContract"] != iossimcapture.CheckpointContract {
		return errors.New("HOST_CAPTURE_CHECKPOINT_EVENT_CONTRACT_INVALID")
	}
	raw, err := event.MarshalJSON()
	if err != nil {
		return err
	}
	ref := hostCaptureTCPEventRef{Sequence: event.Sequence, EventID: fmt.Sprintf("%s:%s:%s:%d", r.ID, r.Configuration.Generation, cursor.JournalID, event.Sequence), EvidenceID: item.EvidenceID, SHA256: item.Hash, EventSHA256: digest.Hash(raw)}
	if cursor.Checkpoints == nil {
		cursor.Checkpoints = map[string]hostCaptureCheckpointEventRefs{}
	}
	refs := cursor.Checkpoints[id]
	switch name {
	case "checkpoint_started":
		if refs.Started.EventID != "" {
			return errors.New("HOST_CAPTURE_CHECKPOINT_STARTED_DUPLICATE")
		}
		refs.Started = ref
	case "checkpoint_roster_source":
		if refs.Started.EventID == "" || refs.Sealed.EventID != "" {
			return errors.New("HOST_CAPTURE_CHECKPOINT_ROSTER_ORDER_INVALID")
		}
		refs.Roster = append(refs.Roster, ref)
	case "checkpoint_source":
		if refs.Started.EventID == "" || refs.Sealed.EventID != "" {
			return errors.New("HOST_CAPTURE_CHECKPOINT_SOURCE_ORDER_INVALID")
		}
		refs.Sources = append(refs.Sources, ref)
	case "checkpoint_sealed":
		if refs.Started.EventID == "" || refs.Sealed.EventID != "" {
			return errors.New("HOST_CAPTURE_CHECKPOINT_SEAL_ORDER_INVALID")
		}
		refs.Sealed = ref
	case "checkpoint_source_released":
		if refs.Started.EventID == "" || refs.Released.EventID != "" {
			return errors.New("HOST_CAPTURE_CHECKPOINT_RELEASE_ORDER_INVALID")
		}
		refs.SourceReleases = append(refs.SourceReleases, ref)
	case "checkpoint_released":
		if refs.Started.EventID == "" || refs.Released.EventID != "" {
			return errors.New("HOST_CAPTURE_CHECKPOINT_RELEASED_DUPLICATE")
		}
		refs.Released = ref
	}
	cursor.Checkpoints[id] = refs
	return nil
}

func validateHostCaptureCheckpointResult(r hostCaptureReadOwner, request iossimcapture.RegistryRequest, status iossimcapture.Status) error {
	if err := hostCaptureReadStatusOwner(r, status); err != nil {
		return err
	}
	if request.Checkpoint == nil || status.Checkpoint == nil || status.Checkpoint.Contract != iossimcapture.CheckpointContract || status.Checkpoint.CheckpointID != request.Checkpoint.CheckpointID ||
		status.OperationID != request.OperationID || status.OperationAction != request.Action || status.OperationState != "completed" || status.BuildIdentity != r.BuildIdentity ||
		!status.EntryPresent || status.EntryState != "active" || !status.Enabled || status.Status != 3 {
		return errors.New("HOST_CAPTURE_CHECKPOINT_OPERATION_RECEIPT_CHANGED")
	}
	return nil
}

func (n *Netplane) rejectHostCaptureCheckpointBeforeEffects(ctx context.Context, r *hostCaptureRecord, observation iossimcapture.ConfigureObservation) error {
	if !hostCaptureCheckpointWriter(r.Pending) || r.OperationRequest == nil || r.ConfigureOperation == nil ||
		observation.BeforeEffectsFailure == nil || !observation.Exited || observation.ExitCode == nil || observation.Receipt == nil || !observation.Receipt.Terminal || observation.Receipt.LastStage != "checking_preferences" ||
		r.OperationRequest.OperationID != r.ConfigureOperation.ID || captureHash(*r.OperationRequest) != r.ConfigureOperation.ConfigurationHash || r.State != "active" {
		return errors.New("HOST_CAPTURE_CHECKPOINT_BEFORE_EFFECT_OWNER_CHANGED")
	}
	lease, _, err := n.hostCaptureLease(ctx, *r)
	if err != nil {
		return err
	}
	if lease.State != "active" {
		return errors.New("HOST_CAPTURE_CHECKPOINT_LEASE_CHANGED")
	}
	r.ConfigureStage = observation.Receipt.Stage
	return n.releaseHostCaptureUnappliedOperation(ctx, r)
}

type hostCaptureCheckpointSource struct {
	ConnectionID, ReservationID                         string
	HostAssociation, InputPrefixState                   string
	SourceEpoch, AdmissionOrdinal, RosterIndex          uint64
	ObservedOffset, SendCompletedOffset                 uint64
	ObservedSHA256, SendCompletedSHA256                 string
	PendingReadID, PendingReadDisposition, PrecutSendID string
	PendingReadIssuedEpoch                              uint64
	Selected, Connected                                 hostCaptureTCPEventRef
	Marker, Settled                                     hostCaptureTCPEventRef
}

func (s hostCaptureCheckpointSource) unissuedInputPrefix() bool {
	return s.InputPrefixState == "unissued" && s.HostAssociation == "pending" && s.ObservedOffset == 0 && s.SendCompletedOffset == 0 &&
		s.ObservedSHA256 == digest.Hash(nil) && s.SendCompletedSHA256 == s.ObservedSHA256 &&
		s.PendingReadID == "" && s.PendingReadIssuedEpoch == 0 && s.PendingReadDisposition == "none" && s.PrecutSendID == "" && s.Connected.EventID == ""
}

// An issued first read remains live. Its future observation belongs to the
// next epoch and must remain held; this describes only the empty cut prefix.
func (s hostCaptureCheckpointSource) pendingFirstReadPrefix() bool {
	return s.InputPrefixState == "first_read_pending" && s.HostAssociation == "pending" &&
		s.ObservedOffset == 0 && s.SendCompletedOffset == 0 && s.ObservedSHA256 == digest.Hash(nil) &&
		s.SendCompletedSHA256 == s.ObservedSHA256 && s.PendingReadID != "" && s.PendingReadIssuedEpoch > 0 &&
		s.PendingReadDisposition == "pending_read_to_next_observation_epoch" && s.PrecutSendID == "" && s.Connected.EventID == ""
}

func (s hostCaptureCheckpointSource) emptyInputPrefix() bool {
	return s.unissuedInputPrefix() || s.pendingFirstReadPrefix()
}

// A completed request side can preserve the cut even if its response did not
// finish. This matches only the input bytes; it does not establish delivery to
// the host parser, request publication or response success.
func (s hostCaptureCheckpointSource) matchesTerminalRequestPrefix(t *hostCaptureTCPTerminal) bool {
	return t != nil && s.InputPrefixState == "carrier" && s.HostAssociation == "connected" &&
		t.ConnectionID == s.ConnectionID && t.Selected == s.Selected && t.Connected == s.Connected &&
		t.CallbacksJoined && !t.LostEvents && t.RequestStreamTerminal == hostCaptureTCPRequestEOF && t.ClientTerminalSend == hostCaptureTCPTerminalSendCompleted &&
		t.ClientReadErrorDomain == "" && t.ClientReadErrorCode == 0 && t.ClientTerminalSendErrorDomain == "" && t.ClientTerminalSendErrorCode == 0 &&
		t.ClientReadBytes >= 0 && uint64(t.ClientReadBytes) == s.ObservedOffset && t.ClientObservedSHA256 == s.ObservedSHA256 &&
		t.ClientSendCompletedBytes >= 0 && uint64(t.ClientSendCompletedBytes) == s.SendCompletedOffset && t.ClientSendCompletedSHA256 == s.SendCompletedSHA256 &&
		s.ObservedOffset == s.SendCompletedOffset && s.ObservedSHA256 == s.SendCompletedSHA256
}

// A selection after the cut belongs to the held prefix only if it resolves
// the original pending identity after its marker, before any input is issued.
// The source decoder and raw history then prove that reservation and target.
func (s hostCaptureCheckpointSource) selectionAtCut(historyThrough uint64) bool {
	return s.Selected.Sequence <= historyThrough || s.Selected.Sequence > s.Marker.Sequence && s.unissuedInputPrefix()
}

func sameHostCaptureCheckpointStatus(a, b iossimcapture.CheckpointStatus) bool {
	a.JournalThrough, b.JournalThrough = 0, 0
	return a == b
}

func (n *Netplane) hostCaptureCheckpointRequestTerminal(ctx context.Context, r hostCaptureReadOwner, binding contracts.Binding, source hostCaptureCheckpointSource) (*hostCaptureTCPTerminal, error) {
	refs := r.SourceCursor.TCPConnections[source.ConnectionID]
	if refs.Selected != source.Selected || refs.Connected != source.Connected || refs.Closed.EventID == "" || refs.Closed.Sequence <= source.Marker.Sequence {
		return nil, errors.New("HOST_CAPTURE_CHECKPOINT_REQUEST_TERMINAL_ORDER_CHANGED")
	}
	selected, err := n.loadHostCaptureTCPEvent(ctx, r.WorkspaceID, r, r.SourceCursor.JournalID, refs.Selected)
	if err != nil {
		return nil, err
	}
	connected, err := n.loadHostCaptureTCPEvent(ctx, r.WorkspaceID, r, r.SourceCursor.JournalID, refs.Connected)
	if err != nil {
		return nil, err
	}
	closed, err := n.loadHostCaptureTCPEvent(ctx, r.WorkspaceID, r, r.SourceCursor.JournalID, refs.Closed)
	if err != nil {
		return nil, err
	}
	birth, err := hostRecordingBirth(closed)
	if err != nil {
		return nil, err
	}
	if birth.reservation != source.ReservationID || birth.epoch != source.SourceEpoch || birth.ordinal != source.AdmissionOrdinal || closed.Data["drainReason"] != nil {
		return nil, errors.New("HOST_CAPTURE_CHECKPOINT_REQUEST_TERMINAL_CHANGED")
	}
	reads, readErr := nativeCheckpointUint(closed, "cancelledReadContinuations")
	writes, writeErr := nativeCheckpointUint(closed, "cancelledWriteContinuations")
	closeError, errorPresent := closed.Data["error"].(string)
	if readErr != nil || writeErr != nil || !errorPresent || reads != 0 || closeError == "" && writes != 0 {
		return nil, errors.New("HOST_CAPTURE_CHECKPOINT_REQUEST_TERMINAL_CANCELLED")
	}
	if closeError != "" {
		// Only the original carrier/response failure's typed closure can use
		// this proof. Neither an explanation string nor a locally cancelled
		// read/write suffices to classify lost traffic as response-only.
		origin := closed.Data["closeFailureOrigin"]
		domain, _ := closed.Data["closeErrorDomain"].(string)
		code, ok := hostCaptureInt64(closed.Data, "closeErrorCode")
		if origin != "carrier_state" && origin != "carrier_receive" && origin != "app_response_write" || domain == "" || !ok || code == 0 {
			return nil, errors.New("HOST_CAPTURE_CHECKPOINT_REQUEST_TERMINAL_FAILURE_UNCONFIRMED")
		}
	}
	terminal, err := decodeHostCaptureTCPTerminal(r, *r.SourceCursor, binding, source.ConnectionID, selected, connected, closed)
	if err != nil {
		return nil, err
	}
	if !source.matchesTerminalRequestPrefix(terminal) {
		return nil, errors.New("HOST_CAPTURE_CHECKPOINT_REQUEST_TERMINAL_PREFIX_CHANGED")
	}
	return terminal, nil
}

func (n *Netplane) verifyHostCaptureCheckpointRequestTerminal(ctx context.Context, r hostCaptureReadOwner, binding contracts.Binding, receipt hostCaptureCheckpointReceipt, connectionID string, releaseSequence uint64) error {
	for _, source := range receipt.Sources {
		if source.ConnectionID == connectionID {
			terminal, err := n.hostCaptureCheckpointRequestTerminal(ctx, r, binding, source)
			if err != nil {
				return err
			}
			if terminal.Closed.Sequence >= releaseSequence {
				return errors.New("HOST_CAPTURE_CHECKPOINT_TERMINAL_RELEASE_ORDER_CHANGED")
			}
			return nil
		}
	}
	return errors.New("HOST_CAPTURE_CHECKPOINT_TERMINAL_SOURCE_MISSING")
}

type hostCaptureCheckpointReceipt struct {
	WorkspaceID, CaptureID, SessionID, DeviceID, Generation                                  string
	SourceOperationID, SourceCursorID, JournalID, BuildIdentity                              string
	BindingID, RulesGeneration, CheckpointID                                                 string
	Registry                                                                                 iossimcapture.RegistryIdentity
	Begin                                                                                    hostCaptureCheckpointControlReceipt
	SourceOperation                                                                          iossimcapture.ConfigureOperation
	CutEpoch, NextEpoch, MarkerOrdinal, HistoryThrough, SealSequence, DeadlineMonotonicNanos uint64
	RosterSHA256, ProducerReceiptSHA256, ReleaseState, HostCommitReceiptSHA256               string
	Started, Sealed, Released                                                                hostCaptureTCPEventRef
	Sources                                                                                  []hostCaptureCheckpointSource
	EvidenceRefs                                                                             []string
	CurrentStatus                                                                            iossimcapture.Status
	SourceReleases                                                                           []hostCaptureTCPEventRef
	historyPages                                                                             []hostCaptureSourcePageRef
}

func nativeCheckpointUint(event iossimcapture.Event, key string) (uint64, error) {
	number, ok := event.Data[key].(json.Number)
	if !ok {
		return 0, fmt.Errorf("HOST_CAPTURE_CHECKPOINT_UINT_REQUIRED:%s", key)
	}
	value, err := strconv.ParseUint(string(number), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("HOST_CAPTURE_CHECKPOINT_UINT_INVALID:%s", key)
	}
	return value, nil
}
func nativeCheckpointString(event iossimcapture.Event, key string) (string, error) {
	value, ok := event.Data[key].(string)
	if !ok {
		return "", fmt.Errorf("HOST_CAPTURE_CHECKPOINT_STRING_REQUIRED:%s", key)
	}
	return value, nil
}
func checkpointCanonical(value any) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte{'\n'}), nil
}

func (n *Netplane) loadHostCaptureCheckpointEvent(ctx context.Context, r hostCaptureReadOwner, ref hostCaptureTCPEventRef, checkpointID, name string) (iossimcapture.Event, error) {
	if ref.EventID == "" || !validLowerSHA256(ref.SHA256) || !validLowerSHA256(ref.EventSHA256) {
		return iossimcapture.Event{}, errors.New("HOST_CAPTURE_CHECKPOINT_REFERENCE_MISSING")
	}
	event, item, err := n.loadHostCaptureSourceEvent(ctx, r.WorkspaceID, r, r.SourceCursor.JournalID, ref.Sequence, ref.EventID, ref.EvidenceID)
	if err != nil {
		return event, err
	}
	raw, err := event.MarshalJSON()
	if err != nil {
		return event, err
	}
	if item.Hash != ref.SHA256 || digest.Hash(raw) != ref.EventSHA256 || event.Data["checkpointContract"] != iossimcapture.CheckpointContract || event.Data["checkpointID"] != checkpointID || event.Data["event"] != name {
		return event, errors.New("HOST_CAPTURE_CHECKPOINT_EVIDENCE_CHANGED")
	}
	return event, nil
}

func (n *Netplane) hostCaptureOriginalAddReceipt(r *hostCaptureRecord) (iossimcapture.ConfigureOperation, error) {
	var source *iossimcapture.ConfigureOperation
	for i := range r.ConfigureHistory {
		if r.ConfigureHistory[i].ID == r.SourceOperationID {
			if source != nil {
				return iossimcapture.ConfigureOperation{}, errors.New("HOST_CAPTURE_SOURCE_OPERATION_DUPLICATE")
			}
			source = &r.ConfigureHistory[i]
		}
	}
	if r.ConfigureOperation != nil && r.ConfigureOperation.ID == r.SourceOperationID {
		if source != nil {
			return iossimcapture.ConfigureOperation{}, errors.New("HOST_CAPTURE_SOURCE_OPERATION_DUPLICATE")
		}
		source = r.ConfigureOperation
	}
	if source == nil || source.Action != "add" || source.Process == nil || source.SessionID != r.SessionID || source.CaptureID != r.ID || source.Generation != r.Configuration.Generation || source.BuildIdentity != r.Component.Identity ||
		source.Registry.RegistryID != r.Registry.RegistryID || source.Registry.RegistryEpoch != r.Registry.RegistryEpoch || source.Registry.ProviderEpoch != "" && source.Registry.ProviderEpoch != r.Registry.ProviderEpoch {
		return iossimcapture.ConfigureOperation{}, errors.New("HOST_CAPTURE_SOURCE_ORIGINAL_ADD_REQUIRED")
	}
	request := n.hostCaptureRequest(*r, "add")
	request.Registry = source.Registry
	request.OperationID = source.ID
	request.Configuration = &r.Configuration
	request.Bootstrap = source.Registry.ProviderEpoch == "" && source.Registry.RegistryRevision == 0
	if captureHash(request) != source.ConfigurationHash {
		return *source, errors.New("HOST_CAPTURE_SOURCE_ORIGINAL_REQUEST_CHANGED")
	}
	observation, err := r.Component.ReadConfigure(*source)
	if err != nil {
		return *source, err
	}
	if !observation.Exited || observation.ExitCode == nil || *observation.ExitCode != 0 || observation.Receipt == nil || !observation.Receipt.Terminal || observation.Receipt.Outcome != "completed" || observation.Receipt.Result == nil {
		return *source, errors.New("HOST_CAPTURE_SOURCE_ADD_RECEIPT_UNCONFIRMED")
	}
	status := *observation.Receipt.Result
	if err = hostCaptureStatusOwner(*r, status); err != nil {
		return *source, err
	}
	if status.OperationID != source.ID || status.OperationAction != "add" || status.OperationState != "completed" || status.Provider == nil || status.Provider.JournalID != r.SourceCursor.JournalID || status.Provider.BuildIdentity != r.Component.Identity || !status.EntryPresent || status.EntryState != "active" {
		return *source, errors.New("HOST_CAPTURE_SOURCE_ADD_JOURNAL_CHANGED")
	}
	return *source, nil
}

var nativeCheckpointSourceFields = []string{"checkpointContract", "checkpointID", "cutEpoch", "rosterIndex", "connectionID", "reservationID", "sourceEpoch", "admissionOrdinal", "identityState", "hostAssociation", "inputPrefixState", "observedOffset", "observedSha256", "sendCompletedOffset", "sendCompletedSha256", "pendingReadID", "pendingReadIssuedEpoch", "pendingReadDisposition", "precutSendID"}

func checkpointSourceDescriptor(event iossimcapture.Event) (map[string]any, error) {
	value := make(map[string]any, len(nativeCheckpointSourceFields))
	for _, key := range nativeCheckpointSourceFields {
		item, ok := event.Data[key]
		if !ok {
			return nil, fmt.Errorf("HOST_CAPTURE_CHECKPOINT_SOURCE_FIELD_REQUIRED:%s", key)
		}
		value[key] = item
	}
	return value, nil
}

func (n *Netplane) decodeHostCaptureCheckpointSource(ctx context.Context, r hostCaptureReadOwner, checkpointID string, cut, marker uint64, markerRef, settledRef hostCaptureTCPEventRef, index uint64) (hostCaptureCheckpointSource, map[string]any, error) {
	var source hostCaptureCheckpointSource
	settled, err := n.loadHostCaptureCheckpointEvent(ctx, r, settledRef, checkpointID, "checkpoint_source")
	if err != nil {
		return source, nil, err
	}
	initial, err := n.loadHostCaptureCheckpointEvent(ctx, r, markerRef, checkpointID, "checkpoint_roster_source")
	if err != nil {
		return source, nil, err
	}
	descriptor, err := checkpointSourceDescriptor(settled)
	if err != nil {
		return source, nil, err
	}
	readUint := func(key string, target *uint64) error {
		value, err := nativeCheckpointUint(settled, key)
		*target = value
		return err
	}
	readString := func(key string, target *string) error {
		value, err := nativeCheckpointString(settled, key)
		*target = value
		return err
	}
	for _, field := range []struct {
		key   string
		value *uint64
	}{{"rosterIndex", &source.RosterIndex}, {"sourceEpoch", &source.SourceEpoch}, {"admissionOrdinal", &source.AdmissionOrdinal}, {"observedOffset", &source.ObservedOffset}, {"sendCompletedOffset", &source.SendCompletedOffset}, {"pendingReadIssuedEpoch", &source.PendingReadIssuedEpoch}} {
		if err = readUint(field.key, field.value); err != nil {
			return source, nil, err
		}
	}
	for _, field := range []struct {
		key   string
		value *string
	}{{"connectionID", &source.ConnectionID}, {"reservationID", &source.ReservationID}, {"hostAssociation", &source.HostAssociation}, {"inputPrefixState", &source.InputPrefixState}, {"observedSha256", &source.ObservedSHA256}, {"sendCompletedSha256", &source.SendCompletedSHA256}, {"pendingReadID", &source.PendingReadID}, {"pendingReadDisposition", &source.PendingReadDisposition}, {"precutSendID", &source.PrecutSendID}} {
		if err = readString(field.key, field.value); err != nil {
			return source, nil, err
		}
	}
	sourceCut, err := nativeCheckpointUint(settled, "cutEpoch")
	if err != nil {
		return source, nil, err
	}
	if sourceCut != cut || source.RosterIndex != index || source.SourceEpoch == 0 || source.SourceEpoch > cut || source.AdmissionOrdinal == 0 || source.AdmissionOrdinal >= marker || !nativeCaptureConnectionIDValid(source.ConnectionID) || source.ReservationID == "" ||
		settled.Data["identityState"] != "verified" || source.InputPrefixState != "carrier" && !source.emptyInputPrefix() || source.HostAssociation != "connected" && !source.emptyInputPrefix() || source.pendingFirstReadPrefix() && source.PendingReadIssuedEpoch > cut || source.ObservedOffset != source.SendCompletedOffset || !validLowerSHA256(source.ObservedSHA256) || source.ObservedSHA256 != source.SendCompletedSHA256 ||
		source.PendingReadID == "" && (source.PendingReadIssuedEpoch != 0 || source.PendingReadDisposition != "none") || source.PendingReadID != "" && (source.PendingReadIssuedEpoch == 0 || source.PendingReadIssuedEpoch > cut+1 || source.PendingReadDisposition != "pending_read_to_next_observation_epoch") {
		return source, nil, errors.New("HOST_CAPTURE_CHECKPOINT_SOURCE_FRONTIER_INVALID")
	}
	pendingIdentity := initial.Data["identityState"] == "pending"
	if pendingIdentity && (initial.Data["inputPrefixState"] != "unresolved" || !source.unissuedInputPrefix()) {
		return source, nil, errors.New("HOST_CAPTURE_CHECKPOINT_PENDING_IDENTITY_FRONTIER_CHANGED")
	}
	for _, key := range []string{"checkpointContract", "checkpointID", "cutEpoch", "rosterIndex", "connectionID", "reservationID", "sourceEpoch", "admissionOrdinal", "identityState", "inputPrefixState", "observedOffset", "observedSha256", "pendingReadID", "pendingReadIssuedEpoch", "pendingReadDisposition", "precutSendID"} {
		if pendingIdentity && (key == "identityState" || key == "inputPrefixState") {
			continue
		}
		if captureHash(initial.Data[key]) != captureHash(settled.Data[key]) {
			return source, nil, fmt.Errorf("HOST_CAPTURE_CHECKPOINT_MARKER_CHANGED:%s", key)
		}
	}
	refs, ok := r.SourceCursor.TCPConnections[source.ConnectionID]
	if !ok || refs.Selected.EventID == "" {
		return source, nil, errors.New("HOST_CAPTURE_CHECKPOINT_SOURCE_BIRTH_MISSING")
	}
	selected, err := n.loadHostCaptureTCPEvent(ctx, r.WorkspaceID, r, r.SourceCursor.JournalID, refs.Selected)
	if err != nil {
		return source, nil, err
	}
	if err = hostCaptureFlowTarget(r.Configuration, selected.Data); err != nil {
		return source, nil, err
	}
	if selected.Data["reservationID"] != source.ReservationID || selected.Data["sourceEpoch"] != settled.Data["sourceEpoch"] || selected.Data["admissionOrdinal"] != settled.Data["admissionOrdinal"] || selected.Sequence >= settledRef.Sequence ||
		!pendingIdentity && selected.Sequence >= markerRef.Sequence || pendingIdentity && selected.Sequence <= markerRef.Sequence {
		return source, nil, errors.New("HOST_CAPTURE_CHECKPOINT_SOURCE_BIRTH_CHANGED")
	}
	if selected.Data["event"] != "flow_selected" || selected.Data["connectionID"] != source.ConnectionID {
		return source, nil, errors.New("HOST_CAPTURE_CHECKPOINT_SOURCE_ASSOCIATION_MISSING")
	}
	if source.emptyInputPrefix() {
		if initial.Data["hostAssociation"] != "pending" || initial.Data["sendCompletedOffset"] != settled.Data["sendCompletedOffset"] || initial.Data["sendCompletedSha256"] != settled.Data["sendCompletedSha256"] || refs.Connected.EventID != "" && refs.Connected.Sequence <= settledRef.Sequence {
			return source, nil, errors.New("HOST_CAPTURE_CHECKPOINT_UNISSUED_INPUT_CHANGED")
		}
		source.Selected, source.Marker, source.Settled = refs.Selected, markerRef, settledRef
		return source, descriptor, nil
	}
	if refs.Connected.EventID == "" {
		return source, nil, errors.New("HOST_CAPTURE_CHECKPOINT_SOURCE_ASSOCIATION_MISSING")
	}
	connected, err := n.loadHostCaptureTCPEvent(ctx, r.WorkspaceID, r, r.SourceCursor.JournalID, refs.Connected)
	if err != nil {
		return source, nil, err
	}
	prefix, err := nativeCheckpointUint(connected, "initialPrefixBytes")
	if err != nil {
		return source, nil, err
	}
	prefixSHA, err := nativeCheckpointString(connected, "initialPrefixSha256")
	if err != nil {
		return source, nil, err
	}
	if connected.Data["event"] != "ingress_connected" || connected.Data["connectionID"] != source.ConnectionID || selected.Sequence >= connected.Sequence || connected.Sequence >= settledRef.Sequence || prefix == 0 || prefix > source.ObservedOffset || !validLowerSHA256(prefixSHA) || prefix == source.ObservedOffset && prefixSHA != source.ObservedSHA256 {
		return source, nil, errors.New("HOST_CAPTURE_CHECKPOINT_SOURCE_ASSOCIATION_CHANGED")
	}
	initialC, err := nativeCheckpointUint(initial, "sendCompletedOffset")
	if err != nil {
		return source, nil, err
	}
	initialSHA, err := nativeCheckpointString(initial, "sendCompletedSha256")
	if err != nil {
		return source, nil, err
	}
	if initialC > source.ObservedOffset || !validLowerSHA256(initialSHA) || initialC == source.ObservedOffset && initialSHA != source.ObservedSHA256 {
		return source, nil, errors.New("HOST_CAPTURE_CHECKPOINT_MARKER_SEND_FRONTIER_CHANGED")
	}
	source.Selected, source.Connected, source.Marker, source.Settled = refs.Selected, refs.Connected, markerRef, settledRef
	return source, descriptor, nil
}

// verifyHostCaptureCheckpointHistory proves the exact original page chain and
// operation observations, not that terminal sources contain no unknown traffic.
func (n *Netplane) verifyHostCaptureCheckpointHistory(ctx context.Context, r hostCaptureReadOwner, receipt *hostCaptureCheckpointReceipt) error {
	sources := map[string]hostCaptureCheckpointSource{}
	for _, source := range receipt.Sources {
		sources[source.ConnectionID] = source
	}
	readIssued := map[string]bool{}
	pendingObserved := map[string]bool{}
	sendIssued := map[string]string{}
	sendCompleted := map[string]bool{}
	observed := map[string]iossimcapture.Event{}
	completed := map[string]iossimcapture.Event{}
	activeSources := map[string]bool{}
	observe := func(event iossimcapture.Event) error {
		connectionID, _ := event.Data["connectionID"].(string)
		name, _ := event.Data["event"].(string)
		if event.Sequence <= receipt.HistoryThrough {
			switch name {
			case "source_reserved":
				epoch, err := nativeCheckpointUint(event, "sourceEpoch")
				if err != nil {
					return err
				}
				ordinal, err := nativeCheckpointUint(event, "admissionOrdinal")
				if err != nil {
					return err
				}
				if !nativeCaptureConnectionIDValid(connectionID) || activeSources[connectionID] || epoch == 0 || epoch > receipt.CutEpoch || ordinal == 0 || ordinal >= receipt.MarkerOrdinal {
					return errors.New("HOST_CAPTURE_CHECKPOINT_ADMISSION_ROSTER_CHANGED")
				}
				activeSources[connectionID] = true
				if source, ok := sources[connectionID]; ok && source.Selected.Sequence > source.Marker.Sequence {
					if !source.unissuedInputPrefix() || event.Data["reservationID"] != source.ReservationID || epoch != source.SourceEpoch || ordinal != source.AdmissionOrdinal {
						return errors.New("HOST_CAPTURE_CHECKPOINT_PENDING_IDENTITY_ADMISSION_CHANGED")
					}
					selected, err := n.loadHostCaptureTCPEvent(ctx, r.WorkspaceID, r, r.SourceCursor.JournalID, source.Selected)
					if err != nil {
						return err
					}
					if err = hostCaptureFlowTarget(r.Configuration, event.Data); err != nil {
						return err
					}
					for _, key := range []string{"signingID", "auditToken", "pid", "executablePath", "applicationEndpoint", "connectionID", "targetKind", "simulatorID"} {
						if captureHash(event.Data[key]) != captureHash(selected.Data[key]) {
							return errors.New("HOST_CAPTURE_CHECKPOINT_PENDING_IDENTITY_TARGET_CHANGED")
						}
					}
				}
			case "flow_closed", "source_not_captured":
				// This retires native ownership only. It does not prove any old
				// terminal source's TLS, request or capture coverage complete.
				delete(activeSources, connectionID)
			}
		}
		source, ok := sources[connectionID]
		if ok && source.unissuedInputPrefix() && event.Sequence <= receipt.SealSequence {
			switch name {
			case "client_read_issued", "client_read_observed", "client_payload_send_issued", "client_payload_send_completed", "client_payload_send_failed", "client_terminal_send_issued", "client_terminal_send_completed", "client_terminal_send_failed", "ingress_connected", "flow_closed":
				return errors.New("HOST_CAPTURE_CHECKPOINT_UNISSUED_INPUT_OPERATION_PRESENT")
			}
		}
		if ok && source.pendingFirstReadPrefix() && event.Sequence <= receipt.SealSequence {
			switch name {
			case "client_read_issued":
				if event.Data["readID"] != source.PendingReadID || event.Sequence > receipt.HistoryThrough {
					return errors.New("HOST_CAPTURE_CHECKPOINT_FIRST_READ_CHANGED")
				}
			case "client_read_observed":
				epoch, e := nativeCheckpointUint(event, "observationEpoch")
				ordinal, oe := nativeCheckpointUint(event, "observationOrdinal")
				issued, ie := nativeCheckpointUint(event, "issuedEpoch")
				start, se := nativeCheckpointUint(event, "byteStart")
				if e != nil || oe != nil || ie != nil || se != nil || !readIssued[connectionID] || pendingObserved[connectionID] || event.Data["readID"] != source.PendingReadID || issued != source.PendingReadIssuedEpoch || event.Sequence <= receipt.HistoryThrough || epoch != receipt.NextEpoch || ordinal <= receipt.MarkerOrdinal || start != 0 || event.Data["errorDomain"] != nil || event.Data["errorCode"] != nil {
					return errors.New("HOST_CAPTURE_CHECKPOINT_FIRST_READ_OBSERVATION_CHANGED")
				}
				pendingObserved[connectionID] = true
			case "client_payload_send_issued", "client_payload_send_completed", "client_payload_send_failed", "client_terminal_send_issued", "client_terminal_send_completed", "client_terminal_send_failed", "ingress_connected", "flow_closed":
				return errors.New("HOST_CAPTURE_CHECKPOINT_FIRST_READ_ESCAPED_GATE")
			}
		}
		if !ok || event.Sequence >= source.Settled.Sequence {
			return nil
		}
		if name == "client_read_observed" {
			if event.Sequence <= receipt.HistoryThrough {
				observed[connectionID] = event
			}
			if event.Data["readID"] == source.PendingReadID && source.PendingReadID != "" {
				epoch, err := nativeCheckpointUint(event, "observationEpoch")
				if err != nil {
					return err
				}
				ordinal, err := nativeCheckpointUint(event, "observationOrdinal")
				if err != nil {
					return err
				}
				if event.Sequence <= receipt.HistoryThrough || epoch <= receipt.CutEpoch || ordinal <= receipt.MarkerOrdinal {
					return errors.New("HOST_CAPTURE_CHECKPOINT_PENDING_READ_ALREADY_OBSERVED")
				}
			}
		}
		if name == "client_read_issued" && event.Data["readID"] == source.PendingReadID && source.PendingReadID != "" {
			epoch, err := nativeCheckpointUint(event, "issuedEpoch")
			if err != nil {
				return err
			}
			offset, err := nativeCheckpointUint(event, "issuedAfterOffset")
			if err != nil {
				return err
			}
			if readIssued[connectionID] || event.Sequence > receipt.HistoryThrough || epoch != source.PendingReadIssuedEpoch || offset != source.ObservedOffset {
				return errors.New("HOST_CAPTURE_CHECKPOINT_PENDING_READ_ISSUE_CHANGED")
			}
			readIssued[connectionID] = true
		}
		if name == "client_payload_send_completed" {
			completed[connectionID] = event
		}
		if source.PrecutSendID != "" && event.Data["sendID"] == source.PrecutSendID {
			switch name {
			case "client_payload_send_issued", "client_terminal_send_issued":
				if sendIssued[connectionID] != "" || event.Sequence > receipt.HistoryThrough {
					return errors.New("HOST_CAPTURE_CHECKPOINT_PRECUT_SEND_ISSUE_CHANGED")
				}
				sendIssued[connectionID] = name
			case "client_payload_send_completed", "client_terminal_send_completed":
				want := "client_payload_send_issued"
				if name == "client_terminal_send_completed" {
					want = "client_terminal_send_issued"
				}
				if sendIssued[connectionID] != want || sendCompleted[connectionID] {
					return errors.New("HOST_CAPTURE_CHECKPOINT_PRECUT_SEND_COMPLETION_CHANGED")
				}
				sendCompleted[connectionID] = true
			case "client_payload_send_failed", "client_terminal_send_failed":
				return errors.New("HOST_CAPTURE_CHECKPOINT_PRECUT_SEND_FAILED")
			}
		}
		return nil
	}
	refs := r.SourceCursor.SourcePages
	firstPage := 0
	if pages, _ := ctx.Value(hostCaptureReceiptPagesKey{}).(*hostCaptureReceiptPages); pages != nil {
		var err error
		firstPage, err = pages.historyPrefix.replay(receipt, refs, observe)
		if err != nil {
			return err
		}
		pages.historyProofPages += firstPage
	}
	var next uint64 = 1
	for _, ref := range refs[:firstPage] {
		receipt.EvidenceRefs = append(receipt.EvidenceRefs, ref.EvidenceID)
		receipt.historyPages = append(receipt.historyPages, ref)
		next = ref.Through + 1
	}
	for _, ref := range refs[firstPage:] {
		if next > receipt.SealSequence {
			break
		}
		if ref.First != next || ref.Through < ref.First || ref.EvidenceID == "" || !validLowerSHA256(ref.SHA256) {
			return errors.New("HOST_CAPTURE_CHECKPOINT_HISTORY_PAGE_MISSING")
		}
		page, err := n.readHostCaptureSourcePage(ctx, r.WorkspaceID, ref.EvidenceID)
		if err != nil {
			return err
		}
		events := page.events
		if page.item.Hash != ref.SHA256 || events[0].Sequence != ref.First || events[len(events)-1].Sequence != ref.Through {
			return errors.New("HOST_CAPTURE_CHECKPOINT_HISTORY_PAGE_CHANGED")
		}
		receipt.EvidenceRefs = append(receipt.EvidenceRefs, ref.EvidenceID)
		receipt.historyPages = append(receipt.historyPages, ref)
		for _, event := range events {
			if !hostCheckpointHistoryEventMatches(r, event, next) {
				return errors.New("HOST_CAPTURE_CHECKPOINT_HISTORY_OWNER_CHANGED")
			}
			next++
			if err = observe(event); err != nil {
				return err
			}
		}
	}
	if next <= receipt.SealSequence {
		return errors.New("HOST_CAPTURE_CHECKPOINT_HISTORY_INCOMPLETE")
	}
	if len(activeSources) != len(sources) {
		return errors.New("HOST_CAPTURE_CHECKPOINT_ACTIVE_ROSTER_MISSING_SOURCE")
	}
	for _, source := range receipt.Sources {
		if !activeSources[source.ConnectionID] {
			return errors.New("HOST_CAPTURE_CHECKPOINT_SOURCE_NOT_ACTIVE_AT_CUT")
		}
		if source.unissuedInputPrefix() {
			continue // the complete original history positively excludes input operations
		}
		if source.pendingFirstReadPrefix() {
			if !readIssued[source.ConnectionID] {
				return errors.New("HOST_CAPTURE_CHECKPOINT_FIRST_READ_ISSUE_MISSING")
			}
			continue // the original read is outstanding or its next-epoch envelope is held
		}
		read, ok := observed[source.ConnectionID]
		if !ok {
			return errors.New("HOST_CAPTURE_CHECKPOINT_OBSERVED_PREFIX_MISSING")
		}
		offset, err := nativeCheckpointUint(read, "byteEnd")
		if err != nil {
			return err
		}
		if offset != source.ObservedOffset || read.Data["observedSha256"] != source.ObservedSHA256 {
			return errors.New("HOST_CAPTURE_CHECKPOINT_OBSERVED_PREFIX_CHANGED")
		}
		sent, ok := completed[source.ConnectionID]
		if !ok {
			return errors.New("HOST_CAPTURE_CHECKPOINT_SENT_PREFIX_MISSING")
		}
		offset, err = nativeCheckpointUint(sent, "sendCompletedOffset")
		if err != nil {
			return err
		}
		if offset != source.SendCompletedOffset || sent.Data["sendCompletedSha256"] != source.SendCompletedSHA256 {
			return errors.New("HOST_CAPTURE_CHECKPOINT_SENT_PREFIX_CHANGED")
		}
		if source.PendingReadID != "" && !readIssued[source.ConnectionID] || source.PrecutSendID != "" && !sendCompleted[source.ConnectionID] {
			return errors.New("HOST_CAPTURE_CHECKPOINT_OPERATION_OBSERVATION_MISSING")
		}
	}
	return nil
}

func (n *Netplane) readHostCaptureCheckpointReceipt(ctx context.Context, s Session, checkpointID string, verifiedCut *hostCaptureCheckpointReceipt) (hostCaptureCheckpointReceipt, error) {
	var receipt hostCaptureCheckpointReceipt
	unlock := n.lockHostCapture(s.Capture.Facts.HostCaptureID)
	defer unlock()
	r, err := n.hostCaptureCheckpointRecordLocked(ctx, s)
	if err != nil {
		return receipt, err
	}
	started := time.Now()
	stage := "original_begin"
	pages, _ := ctx.Value(hostCaptureReceiptPagesKey{}).(*hostCaptureReceiptPages)
	localPages := pages == nil
	if localPages {
		pages = &hostCaptureReceiptPages{pool: n.captureMemory, workspace: r.WorkspaceID, captureID: r.ID, checkpointID: checkpointID, sourceCursorID: hostCaptureCursorID(&r), pages: map[string]hostCaptureReceiptPage{}}
		ctx = context.WithValue(ctx, hostCaptureReceiptPagesKey{}, pages)
	} else if pages.workspace != r.WorkspaceID || pages.captureID != r.ID || pages.checkpointID != checkpointID || pages.sourceCursorID != hostCaptureCursorID(&r) {
		return receipt, errors.New("HOST_CAPTURE_CHECKPOINT_PAGE_OWNER_CHANGED")
	}
	before := *pages
	defer func() {
		retainedBytes := pages.charge
		if localPages {
			pages.close()
		}
		slog.Info("Host capture checkpoint receipt timing", "captureId", r.ID, "checkpointId", checkpointID,
			"stage", stage, "elapsedNs", time.Since(started).Nanoseconds(), "contextDone", ctx.Err() != nil,
			"uniquePages", pages.uniquePages-before.uniquePages, "eventLoads", pages.eventLoads-before.eventLoads, "pageReuseHits", pages.hits-before.hits,
			"retainedBytes", retainedBytes, "pageReadNs", pages.readNs-before.readNs, "pageDecodeNs", pages.decodeNs-before.decodeNs)
	}()
	var begin hostCaptureCheckpointControlReceipt
	if _, err = n.DB.GetInWorkspace(ctx, "host_capture_checkpoint_operation", hostCaptureCheckpointOperationID(&r, checkpointID, "checkpoint-begin"), r.WorkspaceID, &begin); err != nil {
		return receipt, err
	}
	if err = validateHostCaptureCheckpointControl(hostCaptureLiveReadOwner(&r), begin); err != nil {
		return receipt, err
	}
	if begin.Outcome != "completed" || begin.Result == nil {
		return receipt, errors.New("HOST_CAPTURE_CHECKPOINT_BEGIN_UNCONFIRMED")
	}
	stage = "native_status"
	current, err := n.queryHostCaptureCheckpointStatus(ctx, &r, begin)
	receipt.CurrentStatus = current
	if err != nil {
		return receipt, err
	}
	native := current.Checkpoint
	if native != nil {
		receipt.ReleaseState = native.ReleaseState
		receipt.HostCommitReceiptSHA256 = native.HostCommitReceiptSHA256
	}
	if native == nil || native.CheckpointState != "producer_ready" || native.ReleaseState != "held" && native.ReleaseState != "released" {
		return receipt, errHostCaptureCheckpointProducerIncomplete
	}
	// Include natural callback terminals known at this exact status observation,
	// without chasing a newer journal watermark during the held source window.
	stage = "journal_catchup"
	_, err = n.collectHostCaptureEventPages(ctx, &r, native.JournalThrough)
	if err != nil {
		return receipt, err
	}
	if r.SourceCursor.LostEvents || r.LostEvents || r.SourceCursor.BuildIdentity != r.Component.Identity {
		return receipt, errors.New("HOST_CAPTURE_CHECKPOINT_SOURCE_HISTORY_INCOMPLETE")
	}
	refs, ok := r.SourceCursor.Checkpoints[checkpointID]
	if !ok || refs.Started.EventID == "" || refs.Sealed.EventID == "" || refs.Sealed.Sequence > r.SourceCursor.After {
		return receipt, errors.New("HOST_CAPTURE_CHECKPOINT_SEAL_EVIDENCE_MISSING")
	}
	stage = "original_sources"
	startedEvent, err := n.loadHostCaptureCheckpointEvent(ctx, hostCaptureLiveReadOwner(&r), refs.Started, checkpointID, "checkpoint_started")
	if err != nil {
		return receipt, err
	}
	sealed, err := n.loadHostCaptureCheckpointEvent(ctx, hostCaptureLiveReadOwner(&r), refs.Sealed, checkpointID, "checkpoint_sealed")
	if err != nil {
		return receipt, err
	}
	receipt.WorkspaceID, receipt.CaptureID, receipt.SessionID, receipt.DeviceID, receipt.Generation = r.WorkspaceID, r.ID, r.SessionID, r.DeviceID, r.Configuration.Generation
	receipt.SourceOperationID, receipt.SourceCursorID, receipt.JournalID, receipt.BuildIdentity = r.SourceOperationID, hostCaptureCursorID(&r), r.SourceCursor.JournalID, r.Component.Identity
	receipt.Registry, receipt.CheckpointID, receipt.Begin = r.Registry, checkpointID, begin
	receipt.Started, receipt.Sealed, receipt.SealSequence = refs.Started, refs.Sealed, refs.Sealed.Sequence
	for _, field := range []struct {
		key   string
		value *uint64
	}{{"cutEpoch", &receipt.CutEpoch}, {"nextEpoch", &receipt.NextEpoch}, {"markerOrdinal", &receipt.MarkerOrdinal}, {"journalHistoryThrough", &receipt.HistoryThrough}, {"deadlineMonotonicNanos", &receipt.DeadlineMonotonicNanos}} {
		value, err := nativeCheckpointUint(sealed, field.key)
		if err != nil {
			return receipt, err
		}
		*field.value = value
		original, err := nativeCheckpointUint(startedEvent, field.key)
		if err != nil || original != value {
			return receipt, errors.New("HOST_CAPTURE_CHECKPOINT_STARTED_SEAL_CHANGED")
		}
	}
	count, err := nativeCheckpointUint(sealed, "sourceCount")
	if err != nil {
		return receipt, err
	}
	budgetBytes, err := json.Marshal(startedEvent.Data["budgets"])
	if err != nil {
		return receipt, err
	}
	var actualBudgets iossimcapture.CheckpointBudgets
	if contracts.DecodeJSON(budgetBytes, &actualBudgets) != nil || begin.Request.Checkpoint.Budgets == nil || captureHash(actualBudgets) != captureHash(*begin.Request.Checkpoint.Budgets) {
		return receipt, errors.New("HOST_CAPTURE_CHECKPOINT_ORIGINAL_BUDGET_CHANGED")
	}
	if receipt.HistoryThrough+1 != refs.Started.Sequence || refs.Started.Sequence >= refs.Sealed.Sequence || uint64(len(refs.Roster)) != count || uint64(len(refs.Sources)) != count || native.SourceCount != count ||
		native.CutEpoch != receipt.CutEpoch || native.NextEpoch != receipt.NextEpoch || native.MarkerOrdinal != receipt.MarkerOrdinal || native.SealSequence != receipt.SealSequence || native.DeadlineMonotonicNanos != receipt.DeadlineMonotonicNanos ||
		begin.Result.Checkpoint.CutEpoch != receipt.CutEpoch || begin.Result.Checkpoint.NextEpoch != receipt.NextEpoch || begin.Result.Checkpoint.MarkerOrdinal != receipt.MarkerOrdinal || begin.Result.Checkpoint.DeadlineMonotonicNanos != receipt.DeadlineMonotonicNanos {
		return receipt, errors.New("HOST_CAPTURE_CHECKPOINT_SEALED_FRONTIER_CHANGED")
	}
	birth, err := n.hostCaptureBirthBinding(ctx, hostCaptureLiveReadOwner(&r))
	if err != nil {
		return receipt, err
	}
	receipt.BindingID, receipt.RulesGeneration = birth.BindingID, birth.Revision
	receipt.SourceOperation, err = n.hostCaptureOriginalAddReceipt(&r)
	if err != nil {
		return receipt, err
	}
	markers := append([]hostCaptureTCPEventRef(nil), refs.Roster...)
	settled := append([]hostCaptureTCPEventRef(nil), refs.Sources...)
	sort.Slice(markers, func(i, j int) bool { return markers[i].Sequence < markers[j].Sequence })
	sort.Slice(settled, func(i, j int) bool { return settled[i].Sequence < settled[j].Sequence })
	descriptors := make([]map[string]any, 0, len(settled))
	connections := map[string]bool{}
	reservations := map[string]bool{}
	var priorOrdinal uint64
	for i := range settled {
		if markers[i].Sequence <= refs.Started.Sequence || markers[i].Sequence >= settled[i].Sequence || settled[i].Sequence >= refs.Sealed.Sequence {
			return receipt, errors.New("HOST_CAPTURE_CHECKPOINT_SOURCE_ORDER_CHANGED")
		}
		source, descriptor, err := n.decodeHostCaptureCheckpointSource(ctx, hostCaptureLiveReadOwner(&r), checkpointID, receipt.CutEpoch, receipt.MarkerOrdinal, markers[i], settled[i], uint64(i))
		if err != nil {
			return receipt, err
		}
		// Decode admits a post-marker selection only for the original pending
		// identity's verified, still-unissued frontier. History below must also
		// prove its same reservation and target were already owned at the cut.
		if !source.selectionAtCut(receipt.HistoryThrough) || source.AdmissionOrdinal <= priorOrdinal || connections[source.ConnectionID] || reservations[source.ReservationID] {
			return receipt, errors.New("HOST_CAPTURE_CHECKPOINT_SOURCE_ROSTER_CHANGED")
		}
		priorOrdinal = source.AdmissionOrdinal
		connections[source.ConnectionID] = true
		reservations[source.ReservationID] = true
		receipt.Sources = append(receipt.Sources, source)
		descriptors = append(descriptors, descriptor)
	}
	roster, err := checkpointCanonical(descriptors)
	if err != nil {
		return receipt, err
	}
	receipt.RosterSHA256 = digest.Hash(roster)
	body := map[string]any{}
	for _, key := range []string{"checkpointContract", "checkpointID", "cutEpoch", "nextEpoch", "markerOrdinal", "rosterSha256", "sourceCount", "journalHistoryThrough", "deadlineMonotonicNanos"} {
		value, ok := sealed.Data[key]
		if !ok {
			return receipt, errors.New("HOST_CAPTURE_CHECKPOINT_SEAL_FIELD_MISSING")
		}
		body[key] = value
	}
	canonical, err := checkpointCanonical(body)
	if err != nil {
		return receipt, err
	}
	receipt.ProducerReceiptSHA256 = digest.Hash(canonical)
	if sealed.Data["rosterSha256"] != receipt.RosterSHA256 || native.RosterSHA256 != receipt.RosterSHA256 || sealed.Data["producerReceiptSha256"] != receipt.ProducerReceiptSHA256 || native.ProducerReceiptSHA256 != receipt.ProducerReceiptSHA256 {
		return receipt, errors.New("HOST_CAPTURE_CHECKPOINT_SEAL_HASH_CHANGED")
	}
	stage = "original_history"
	if verifiedCut == nil {
		err = n.verifyHostCaptureCheckpointHistory(ctx, hostCaptureLiveReadOwner(&r), &receipt)
	} else {
		err = receipt.reuseVerifiedHistory(*verifiedCut, r.SourceCursor.SourcePages, native.ReleaseState)
	}
	if err != nil {
		return receipt, err
	}
	stage = "release_proof"
	receipt.ReleaseState = native.ReleaseState
	if native.ReleaseState == "held" {
		if refs.Released.EventID != "" {
			return receipt, errors.New("HOST_CAPTURE_CHECKPOINT_CURRENT_RELEASE_CHANGED")
		}
	} else {
		if refs.Released.EventID == "" {
			return receipt, errors.New("HOST_CAPTURE_CHECKPOINT_RELEASE_EVIDENCE_BEHIND_CURRENT_STATE")
		}
		releasedSources := map[string]bool{}
		for _, ref := range refs.SourceReleases {
			event, err := n.loadHostCaptureCheckpointEvent(ctx, hostCaptureLiveReadOwner(&r), ref, checkpointID, "checkpoint_source_released")
			if err != nil {
				return receipt, err
			}
			if ref.Sequence <= refs.Sealed.Sequence || ref.Sequence >= refs.Released.Sequence {
				return receipt, errors.New("HOST_CAPTURE_CHECKPOINT_SOURCE_RELEASE_ORDER_CHANGED")
			}
			connectionID, _ := event.Data["connectionID"].(string)
			if connections[connectionID] {
				if releasedSources[connectionID] {
					return receipt, errors.New("HOST_CAPTURE_CHECKPOINT_SOURCE_RELEASE_DUPLICATE")
				}
				disposition, _ := event.Data["disposition"].(string)
				if disposition != "handed_to_pump" && disposition != "read_resumed" && disposition != "original_operation_continues" && disposition != "already_terminal" {
					return receipt, errors.New("HOST_CAPTURE_CHECKPOINT_SOURCE_RELEASE_UNRESOLVED")
				}
				closed := r.SourceCursor.TCPConnections[connectionID].Closed
				if closed.EventID != "" && closed.Sequence <= receipt.SealSequence && disposition != "already_terminal" {
					return receipt, errors.New("HOST_CAPTURE_CHECKPOINT_TERMINAL_RELEASE_CHANGED")
				}
				if disposition == "already_terminal" {
					if err = n.verifyHostCaptureCheckpointRequestTerminal(ctx, hostCaptureLiveReadOwner(&r), birth, receipt, connectionID, ref.Sequence); err != nil {
						return receipt, err
					}
				}
				releasedSources[connectionID] = true
			} else if event.Data["disposition"] == "already_terminal" {
				if err = n.verifyHostCaptureNextEpochOpenFailure(ctx, hostCaptureLiveReadOwner(&r), receipt, connectionID, ref.Sequence); err != nil {
					return receipt, err
				}
			}
			receipt.SourceReleases = append(receipt.SourceReleases, ref)
			receipt.EvidenceRefs = append(receipt.EvidenceRefs, ref.EvidenceID)
		}
		if len(releasedSources) != len(receipt.Sources) {
			return receipt, errors.New("HOST_CAPTURE_CHECKPOINT_SOURCE_RELEASE_MISSING")
		}
		released, err := n.loadHostCaptureCheckpointEvent(ctx, hostCaptureLiveReadOwner(&r), refs.Released, checkpointID, "checkpoint_released")
		if err != nil {
			return receipt, err
		}
		raw, err := json.Marshal(released.Data["checkpoint"])
		if err != nil {
			return receipt, err
		}
		var releaseStatus iossimcapture.CheckpointStatus
		if err = contracts.DecodeJSON(raw, &releaseStatus); err != nil {
			return receipt, err
		}
		if refs.Released.Sequence <= refs.Sealed.Sequence || releaseStatus.JournalThrough != refs.Released.Sequence || releaseStatus.JournalThrough > native.JournalThrough || releaseStatus.CheckpointState != "producer_ready" || releaseStatus.ReleaseState != "released" || !sameHostCaptureCheckpointStatus(releaseStatus, *native) {
			return receipt, errors.New("HOST_CAPTURE_CHECKPOINT_RELEASE_RECEIPT_CHANGED")
		}
		var control hostCaptureCheckpointControlReceipt
		if _, err = n.DB.GetInWorkspace(ctx, "host_capture_checkpoint_operation", hostCaptureCheckpointOperationID(&r, checkpointID, "checkpoint-release"), r.WorkspaceID, &control); err != nil {
			return receipt, err
		}
		if err = validateHostCaptureCheckpointControl(hostCaptureLiveReadOwner(&r), control); err != nil {
			return receipt, err
		}
		if control.Outcome != "completed" || control.Request.Checkpoint.Expected == nil || control.Request.Checkpoint.Expected.CutEpoch != receipt.CutEpoch || control.Request.Checkpoint.Expected.RosterSHA256 != receipt.RosterSHA256 || control.Request.Checkpoint.Expected.ProducerReceiptSHA256 != receipt.ProducerReceiptSHA256 || control.Request.Checkpoint.HostCommitReceiptSHA256 != native.HostCommitReceiptSHA256 {
			return receipt, errors.New("HOST_CAPTURE_CHECKPOINT_RELEASE_ORIGINAL_OPERATION_CHANGED")
		}
		receipt.Released, receipt.HostCommitReceiptSHA256 = refs.Released, native.HostCommitReceiptSHA256
		receipt.EvidenceRefs = append(receipt.EvidenceRefs, refs.Released.EvidenceID)
	}
	// Validation may take time. Take one final owner/status observation rather
	// than returning the earlier held snapshot after an automatic release.
	final, err := n.queryHostCaptureCheckpointStatus(ctx, &r, begin)
	receipt.CurrentStatus = final
	if err != nil {
		return receipt, err
	}
	receipt.ReleaseState = final.Checkpoint.ReleaseState
	receipt.HostCommitReceiptSHA256 = final.Checkpoint.HostCommitReceiptSHA256
	if final.Checkpoint.CheckpointState == "incomplete" {
		return receipt, errors.New(final.Checkpoint.FailureReason)
	}
	if final.Checkpoint.CheckpointState != "producer_ready" || final.Checkpoint.CutEpoch != receipt.CutEpoch || final.Checkpoint.RosterSHA256 != receipt.RosterSHA256 || final.Checkpoint.ProducerReceiptSHA256 != receipt.ProducerReceiptSHA256 {
		return receipt, errors.New("HOST_CAPTURE_CHECKPOINT_CURRENT_PROOF_CHANGED")
	}
	if final.Checkpoint.ReleaseState != native.ReleaseState {
		return receipt, errors.New("HOST_CAPTURE_CHECKPOINT_RELEASE_CHANGED_DURING_READ")
	}
	stage = "complete"
	return receipt, nil
}

// The held read verified the semantic history of these create-only pages.
// Release imports new events, then reuses the proof only for the same sealed
// cut and byte-identical history page references.
func (r *hostCaptureCheckpointReceipt) reuseVerifiedHistory(cut hostCaptureCheckpointReceipt, pages []hostCaptureSourcePageRef, state string) error {
	if state != "released" || cut.ReleaseState != "held" ||
		r.WorkspaceID != cut.WorkspaceID || r.CaptureID != cut.CaptureID ||
		r.SessionID != cut.SessionID || r.DeviceID != cut.DeviceID || r.Generation != cut.Generation ||
		r.SourceOperationID != cut.SourceOperationID || r.SourceCursorID != cut.SourceCursorID ||
		r.JournalID != cut.JournalID || r.BuildIdentity != cut.BuildIdentity || r.Registry != cut.Registry ||
		r.CheckpointID != cut.CheckpointID || r.BindingID != cut.BindingID || r.RulesGeneration != cut.RulesGeneration ||
		r.Started != cut.Started || r.Sealed != cut.Sealed ||
		r.RosterSHA256 != cut.RosterSHA256 || r.ProducerReceiptSHA256 != cut.ProducerReceiptSHA256 ||
		!slices.Equal(r.Sources, cut.Sources) {
		return errors.New("HOST_CAPTURE_CHECKPOINT_RELEASE_CUT_CHANGED")
	}
	count := len(cut.historyPages)
	if count == 0 || count > len(pages) || !slices.Equal(cut.historyPages, pages[:count]) {
		return errors.New("HOST_CAPTURE_CHECKPOINT_HISTORY_PAGE_CHANGED")
	}
	r.EvidenceRefs = append(r.EvidenceRefs, cut.EvidenceRefs...)
	return nil
}

// Operation completion is not prefix readiness. Keep the producer's precise
// deadline failure visible to the recording caller after its intent settles.
func hostCaptureCheckpointControlFailure(receipt hostCaptureCheckpointControlReceipt) error {
	if receipt.Outcome == "known_failed" {
		return errors.New(receipt.ErrorCode)
	}
	if receipt.Outcome == "completed" && receipt.Request.Action != "checkpoint-cancel" && receipt.Result != nil && receipt.Result.Checkpoint != nil && receipt.Result.Checkpoint.CheckpointState == "incomplete" {
		return errors.New(receipt.Result.Checkpoint.FailureReason)
	}
	return nil
}

func hostCaptureCheckpointReleaseRejection(code string) bool {
	return code == "CHECKPOINT_DEADLINE_EXCEEDED" || code == "CHECKPOINT_RELEASE_PROOF_CHANGED"
}

func validateHostCaptureCheckpointKnownFailure(r hostCaptureReadOwner, receipt hostCaptureCheckpointControlReceipt) error {
	failed, writer, operation := receipt.KnownFailure, receipt.WriterReceipt, receipt.Operation
	request := receipt.Request
	if failed == nil || writer == nil || receipt.WriterExitCode == nil || *receipt.WriterExitCode == 0 || operation.Process == nil || request.Action != "checkpoint-release" || request.Checkpoint == nil || request.Checkpoint.Expected == nil || receipt.Result != nil || !hostCaptureCheckpointReleaseRejection(receipt.ErrorCode) ||
		!writer.Terminal || writer.Stage != "failed" || writer.Outcome != "failed" || writer.LastStage != "dispatching_registry_operation" || writer.ErrorDomain != receipt.ErrorCode || writer.ErrorCode != 1 || writer.Result != nil ||
		writer.OperationID != operation.ID || writer.OperationAction != operation.Action || writer.ConfigurationHash != operation.ConfigurationHash || writer.BuildIdentity != operation.BuildIdentity || writer.SessionID != operation.SessionID || writer.CaptureID != operation.CaptureID || writer.Generation != operation.Generation || writer.PID != operation.Process.PID {
		return errors.New("HOST_CAPTURE_CHECKPOINT_FAILED_WRITER_UNCONFIRMED")
	}
	native := failed.NativeOperationStatus
	if native.OperationID != operation.ID || native.OperationState != "running" || native.BuildIdentity != r.BuildIdentity || native.Registry.RegistryID != r.Registry.RegistryID || native.Registry.RegistryEpoch != r.Registry.RegistryEpoch || native.Registry.ProviderEpoch != r.Registry.ProviderEpoch {
		return errors.New("HOST_CAPTURE_CHECKPOINT_ORIGINAL_OPERATION_CHANGED")
	}
	if err := hostCaptureReadStatusOwner(r, failed.CurrentStatus); err != nil {
		return err
	}
	current := failed.CurrentStatus
	checkpoint := current.Checkpoint
	expected := request.Checkpoint.Expected
	if checkpoint == nil || checkpoint.Contract != iossimcapture.CheckpointContract || checkpoint.CheckpointID != request.Checkpoint.CheckpointID || checkpoint.CheckpointState != "incomplete" || checkpoint.FailureReason == "" || receipt.ErrorCode == "CHECKPOINT_DEADLINE_EXCEEDED" && checkpoint.FailureReason != receipt.ErrorCode || checkpoint.ReleaseState != "released" || checkpoint.HeldBytes != 0 || checkpoint.HeldSources != 0 || checkpoint.HostCommitReceiptSHA256 != "" ||
		checkpoint.CutEpoch != expected.CutEpoch || checkpoint.RosterSHA256 != expected.RosterSHA256 || checkpoint.ProducerReceiptSHA256 != expected.ProducerReceiptSHA256 || request.Checkpoint.HostCommitReceiptSHA256 == "" ||
		current.BuildIdentity != r.BuildIdentity || !current.EntryPresent || current.EntryState != "active" || !current.Enabled || current.Status != 3 || r.SourceCursor == nil || r.SourceCursor.LostEvents || r.SourceCursor.BuildIdentity != r.BuildIdentity || request.JournalID != r.SourceCursor.JournalID {
		return errors.New("HOST_CAPTURE_CHECKPOINT_FAILED_GATE_UNCONFIRMED")
	}
	refs, ok := r.SourceCursor.Checkpoints[checkpoint.CheckpointID]
	if !ok || refs.Started.EventID == "" || refs.Sealed.Sequence != checkpoint.SealSequence || failed.Released.EventID == "" || refs.Released != failed.Released || failed.Released.Sequence <= checkpoint.SealSequence || failed.Released.Sequence > r.SourceCursor.After || failed.Released.Sequence > checkpoint.JournalThrough || uint64(len(refs.Sources)) != checkpoint.SourceCount || uint64(len(refs.SourceReleases)) < checkpoint.SourceCount || captureHash(refs.SourceReleases) != captureHash(failed.SourceReleases) || len(failed.EvidenceRefs) == 0 {
		return errors.New("HOST_CAPTURE_CHECKPOINT_FAILED_RELEASE_EVIDENCE_MISSING")
	}
	return nil
}

// Reconcile a rejected release only when the original native journal proves
// this same cut was revoked without accepting the host commit. A writer exit
// alone does not settle an unknown release. Nothing is redispatched.
func (n *Netplane) settleHostCaptureFailedCheckpoint(ctx context.Context, r *hostCaptureRecord, observation iossimcapture.ConfigureObservation) error {
	if r.Pending != "checkpoint-release" || r.State != "active" || r.LostEvents || r.OperationRequest == nil || r.OperationRequest.Checkpoint == nil || r.OperationRequest.Checkpoint.Expected == nil || r.ConfigureOperation == nil || observation.Receipt == nil || !observation.Exited || observation.ExitCode == nil || *observation.ExitCode == 0 || observation.Receipt.Outcome != "failed" || !hostCaptureCheckpointReleaseRejection(observation.Receipt.ErrorDomain) {
		return errors.New("HOST_CAPTURE_OPERATION_UNCONFIRMED")
	}
	request := *r.OperationRequest
	var original hostCaptureCheckpointControlReceipt
	id := hostCaptureCheckpointOperationID(r, request.Checkpoint.CheckpointID, request.Action)
	if _, err := n.DB.GetInWorkspace(ctx, "host_capture_checkpoint_operation", id, r.WorkspaceID, &original); err != nil {
		return err
	}
	if err := validateHostCaptureCheckpointControl(hostCaptureLiveReadOwner(r), original); err != nil {
		return err
	}
	if original.Outcome != "pending" || original.Operation.ID != r.ConfigureOperation.ID || captureHash(original.Request) != captureHash(request) || original.Operation.Process != nil && captureHash(original.Operation) != captureHash(*r.ConfigureOperation) {
		return errors.New("HOST_CAPTURE_CHECKPOINT_ORIGINAL_INTENT_CHANGED")
	}
	query := request
	query.Action, query.Configuration, query.Bootstrap, query.Checkpoint = "operation-status", nil, false, nil
	native, err := r.Component.RunRegistry(ctx, query)
	if err != nil {
		return err
	}
	query.Action = "checkpoint-status"
	query.Checkpoint = &iossimcapture.CheckpointRequest{Contract: iossimcapture.CheckpointContract, CheckpointID: request.Checkpoint.CheckpointID}
	current, err := r.Component.RunRegistry(ctx, query)
	if err != nil {
		return err
	}
	if current.Checkpoint == nil || current.Checkpoint.CheckpointState != "incomplete" || current.Checkpoint.ReleaseState != "released" || current.Checkpoint.HostCommitReceiptSHA256 != "" {
		return errors.New("HOST_CAPTURE_CHECKPOINT_FAILED_GATE_UNCONFIRMED")
	}
	if _, err = n.collectHostCaptureJournal(ctx, r, current.Checkpoint.JournalThrough, request.Checkpoint.CheckpointID); err != nil {
		return err
	}
	refs := r.SourceCursor.Checkpoints[request.Checkpoint.CheckpointID]
	released, err := n.loadHostCaptureCheckpointEvent(ctx, hostCaptureLiveReadOwner(r), refs.Released, request.Checkpoint.CheckpointID, "checkpoint_released")
	if err != nil {
		return err
	}
	raw, err := json.Marshal(released.Data["checkpoint"])
	if err != nil {
		return err
	}
	var releasedState iossimcapture.CheckpointStatus
	if contracts.DecodeJSON(raw, &releasedState) != nil || releasedState.JournalThrough != refs.Released.Sequence || !sameHostCaptureCheckpointStatus(releasedState, *current.Checkpoint) {
		return errors.New("HOST_CAPTURE_CHECKPOINT_FAILED_RELEASE_CHANGED")
	}
	evidenceRefs := []string{refs.Released.EvidenceID, refs.Sealed.EvidenceID}
	for _, ref := range refs.SourceReleases {
		event, err := n.loadHostCaptureCheckpointEvent(ctx, hostCaptureLiveReadOwner(r), ref, request.Checkpoint.CheckpointID, "checkpoint_source_released")
		if err != nil {
			return err
		}
		disposition, _ := event.Data["disposition"].(string)
		if ref.Sequence <= refs.Sealed.Sequence || ref.Sequence >= refs.Released.Sequence || disposition != "original_operation_continues" && disposition != "read_resumed" && disposition != "handed_to_pump" && disposition != "already_terminal" && disposition != "pending_identity_continues" {
			return errors.New("HOST_CAPTURE_CHECKPOINT_FAILED_SOURCE_RELEASE_UNCONFIRMED")
		}
		evidenceRefs = append(evidenceRefs, ref.EvidenceID)
	}
	original.Operation, original.Outcome, original.ErrorCode = *r.ConfigureOperation, "known_failed", observation.Receipt.ErrorDomain
	original.Result, original.WriterReceipt, original.WriterExitCode = nil, observation.Receipt, observation.ExitCode
	original.KnownFailure = &hostCaptureCheckpointKnownFailure{NativeOperationStatus: native, CurrentStatus: current, Released: refs.Released, SourceReleases: append([]hostCaptureTCPEventRef(nil), refs.SourceReleases...), EvidenceRefs: evidenceRefs}
	if err = validateHostCaptureCheckpointControl(hostCaptureLiveReadOwner(r), original); err != nil {
		return err
	}
	return n.commitHostCaptureKnownFailedCheckpoint(ctx, r, original)
}
