package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"strconv"
	"unicode/utf8"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/vpntunnel"
)

func captureSequence(value string) (int64, error) {
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n < 0 || strconv.FormatInt(n, 10) != value {
		return 0, errors.New("ANDROID_CAPTURE_EVENT_CURSOR_INVALID")
	}
	return n, nil
}

func (s *AndroidCaptureService) receive(ctx context.Context, dispatched androidCaptureRecord, expected int64, result contracts.NativeNetworkCaptureResult, callErr error) (contracts.AndroidNetworkCapture, error) {
	persist, cancel := capturePersistence(ctx)
	defer cancel()
	return s.receiveContext(ctx, persist, dispatched, expected, result, callErr)
}

// An observation follows an already admitted mutation. It owns no new native
// effect and therefore uses the caller's existing lifecycle budget for its
// receipt commit and journal drain.
func (s *AndroidCaptureService) receiveObserved(ctx context.Context, dispatched androidCaptureRecord, expected int64, result contracts.NativeNetworkCaptureResult, callErr error) (contracts.AndroidNetworkCapture, error) {
	return s.receiveContext(ctx, ctx, dispatched, expected, result, callErr)
}

func (s *AndroidCaptureService) receiveContext(ctx, persist context.Context, dispatched androidCaptureRecord, expected int64, result contracts.NativeNetworkCaptureResult, callErr error) (contracts.AndroidNetworkCapture, error) {
	s.n.mu.Lock()
	r, rev, err := s.record(persist, dispatched.Capture.WorkspaceID, dispatched.Capture.CaptureID)
	if err == nil && (rev != expected || r.LastRequestID != dispatched.LastRequestID || r.LastKind != dispatched.LastKind) {
		err = store.ErrConflict
	}
	if err == nil && r.Capture.State == "closed" {
		s.n.mu.Unlock()
		return r.Capture, callErr
	}
	previous := captureHash(r)
	if err == nil {
		if callErr != nil {
			r.Capture.State, r.Capture.ErrorCode = "unresolved", "ANDROID_CAPTURE_NATIVE_UNCONFIRMED"
		} else {
			if invalid := acceptCaptureResult(&r, result); invalid != nil {
				callErr = invalid
				r.Capture.State, r.Capture.ErrorCode = "unresolved", "ANDROID_CAPTURE_NATIVE_INVALID"
			}
		}
	}
	if err == nil && callErr == nil && captureHash(r) == previous {
		// Repeated status reads are not new production facts. In particular,
		// an idle observation must not wake itself by publishing duplicates.
		s.n.mu.Unlock()
		return s.drain(ctx, r.Capture.WorkspaceID, r.Capture.CaptureID, r.Capture.EventHigh)
	}
	if err == nil {
		var gap map[string]any
		if callErr != nil || result.Error != "" || r.Capture.State == "failed" || r.Capture.State == "unresolved" {
			gap = captureGap(r, "android_native_capture_unconfirmed")
			if callErr != nil {
				gap["source"], gap["nativeRequestId"] = "native_transport", r.LastRequestID
			} else {
				gap["source"], gap["nativeEventHighWatermark"] = "native_receipt", result.EventHighWatermark
				if result.Operation.RequestID != "" {
					gap["nativeRequestId"] = result.Operation.RequestID
				}
			}
		}
		err = s.commitLocked(persist, r, rev, nil, "network.android_capture_observed", gap)
	}
	s.n.mu.Unlock()
	if err != nil {
		return r.Capture, errors.Join(callErr, err)
	}
	if callErr != nil {
		// Retain diagnostics at the owning boundary, including adapter failures
		// before HTTP dispatch. These logs do not acknowledge or replay Stop.
		attributes := []any{"deviceId", r.Device.DeviceID, "captureId", r.Capture.CaptureID,
			"nativeRequestId", r.LastRequestID, "kind", r.LastKind, "causes", providers.FailureCauses(callErr)}
		var transport *providers.TransportError
		if errors.As(callErr, &transport) {
			attributes = append(attributes, "transportWritten", transport.Written)
		}
		slog.WarnContext(persist, "Android native capture result unconfirmed", attributes...)
		return r.Capture, &androidCaptureUncertainty{cause: callErr}
	}
	return s.drain(ctx, r.Capture.WorkspaceID, r.Capture.CaptureID, r.Capture.EventHigh)
}

func acceptCaptureResult(r *androidCaptureRecord, result contracts.NativeNetworkCaptureResult) error {
	c := &r.Capture
	if result.State == "unknown" {
		r.Pending = true
		c.NativeResult = result
		c.State, c.ErrorCode = "unresolved", "ANDROID_CAPTURE_NATIVE_UNKNOWN"
		return nil
	}
	if result.Operation.RequestID != "" && (result.Operation.RequestID != r.LastRequestID || result.Operation.Kind != r.LastKind) {
		return errors.New("ANDROID_CAPTURE_OPERATION_MISMATCH")
	}
	high, err := captureSequence(result.EventHighWatermark)
	if err != nil {
		return err
	}
	previous, err := captureSequence(c.EventHigh)
	if err != nil || high < previous {
		return errors.New("ANDROID_CAPTURE_EVENT_HIGH_REGRESSED")
	}
	if r.Plan.PlanHash == "" {
		if result.Operation.Kind != "prepare" || result.Operation.RequestID != c.PrepareRequestID {
			return errors.New("ANDROID_CAPTURE_PREPARE_DISCOVERY_REQUIRED")
		}
		r.Plan.PlanHash = result.PlanHash
		r.Plan.ActualApps = append([]contracts.NativeNetworkCaptureApp(nil), result.ActualApps...)
	}
	c.NativeResult, c.EventHigh, c.ErrorCode = result, result.EventHighWatermark, ""
	if result.Operation.State == "completed" || result.Operation.State == "failed" {
		r.Pending = false
	}
	switch result.State {
	case "active":
		c.State = "running"
	case "retiring", "stopping", "closed":
		c.State = "stopping"
	case "prepared", "consent_required", "consent_denied", "starting", "failed", "unresolved":
		c.State = result.State
	default:
		return errors.New("ANDROID_CAPTURE_NATIVE_STATE_INVALID")
	}
	if c.StopIntent.RequestID != "" && c.State != "stopping" {
		c.State = "unresolved"
	}
	return nil
}

// commitLocked publishes the event page, its cursor, and any final resource
// proof in one FULL transaction. A page can never outrun its durable bytes.
func (s *AndroidCaptureService) commitLocked(ctx context.Context, r androidCaptureRecord, revision int64, docs []store.Doc, event string, gap map[string]any, nativeProofs ...contracts.NativeNetworkCaptureEvent) error {
	c := &r.Capture
	var resource contracts.ResourceClosure
	cr, err := s.n.DB.GetInWorkspace(ctx, "closure", c.ResourceID, c.WorkspaceID, &resource)
	if err != nil {
		return err
	}
	want := captureResource(r)
	if resource.Kind != want.Kind || resource.OwnerScope != want.OwnerScope || resource.OwnerID != want.OwnerID || resource.DeviceID != want.DeviceID || captureHash(resource.Metadata) != captureHash(want.Metadata) || resource.Status == "closed" {
		return errors.New("ANDROID_CAPTURE_CLOSURE_OWNER_CHANGED")
	}
	var owner androidCaptureOwner
	or, err := s.n.DB.Get(ctx, "android_capture_owner", c.Owner.DeviceID, &owner)
	if err != nil {
		return err
	}
	if owner.DeviceID != c.Owner.DeviceID || owner.CaptureID != c.CaptureID || owner.WorkspaceID != c.WorkspaceID {
		return errors.New("ANDROID_CAPTURE_DEVICE_OWNER_CHANGED")
	}
	expectedOwner := owner
	raw := c.NativeResult
	closed := c.StopIntent.RequestID != "" && raw.State == "closed" && raw.TunClosed && raw.ProducersRetired && raw.Operation.RequestID == c.StopIntent.RequestID && raw.Operation.Kind == "stop" && raw.Operation.State == "completed" && c.EventAfter == c.EventHigh && raw.EventHighWatermark == c.EventHigh
	resource.Status, resource.Reason = "pending", ""
	if c.State == "unresolved" || c.State == "failed" {
		resource.Status, resource.Reason = "unresolved", c.ErrorCode
	}
	if closed {
		c.State, c.ErrorCode = "closed", ""
		c.ProofRef = "android-vpn-retired:" + c.CaptureID + ":" + captureHash([]any{c.Owner, r.Plan.PlanHash, raw, c.EventAfter})
		resource.Status, resource.ProofRef = "closed", c.ProofRef
		owner.CaptureID, owner.WorkspaceID = "", ""
	}
	c.UpdatedAt = store.Now()
	ownerDoc := store.Doc{Kind: "android_capture_owner", ID: c.Owner.DeviceID, Expected: &or, ReadOnly: !closed,
		OwnerGuard: &store.DocumentOwnerGuard{Workspace: c.WorkspaceID, Check: func(raw json.RawMessage) error {
			var actual androidCaptureOwner
			if contracts.DecodeJSON(raw, &actual) != nil || actual != expectedOwner {
				return errors.New("ANDROID_CAPTURE_DEVICE_OWNER_CHANGED")
			}
			return nil
		}}}
	if closed {
		rootDocs, e := s.n.retireCaptureRootDocs(ctx, c.WorkspaceID, c.CaptureID, c.Owner.Generation)
		if e != nil {
			return e
		}
		docs = append(docs, rootDocs...)
		ownerDoc.Value = owner
	}
	docs = append(docs, store.Doc{Kind: "android_capture", ID: c.CaptureID, Workspace: c.WorkspaceID, Value: r, Expected: &revision}, store.Doc{Kind: "closure", ID: c.ResourceID, Workspace: c.WorkspaceID, Value: resource, Expected: &cr}, ownerDoc)
	data := captureEvent(r)
	if gap != nil {
		event, data = "network.capture_gap", gap
	}
	if closed {
		// The page, final cursor, original Stop receipt and resource proof
		// commit together. A native closed receipt alone never ends this
		// source interval while its final journal is still outstanding.
		data["captureSourceRetired"], data["proofRef"] = true, c.ProofRef
		// The final cursor and original native Stop receipt are an exact source
		// resource proof. They never assert that UDP socket queues were empty.
		data["nativeSourceRetirement"] = nativeSourceRetirement{
			Owner: c.Owner, Ownership: r.Ownership, PlanHash: r.Plan.PlanHash,
			StopIntent: c.StopIntent, NativeResult: raw, EventAfter: c.EventAfter,
		}
	}
	if len(nativeProofs) != 0 {
		return s.publishNativePage(ctx, r, docs, event, data, nativeProofs)
	}
	return s.n.DB.Batch(ctx, docs, event, c.BindingID, data)
}

func (s *AndroidCaptureService) Status(ctx context.Context, p authz.Principal, workspace, id, originalRequestID string) (contracts.AndroidNetworkCapture, error) {
	return s.ownedStatus(ctx, p, workspace, id, originalRequestID, false)
}

func (s *AndroidCaptureService) ownedStatus(ctx context.Context, p authz.Principal, workspace, id, originalRequestID string, wait bool) (contracts.AndroidNetworkCapture, error) {
	r, _, err := s.owned(ctx, p, workspace, id, "view")
	if err != nil {
		return r.Capture, err
	}
	return s.observeStatus(ctx, workspace, id, originalRequestID, wait)
}

func (s *AndroidCaptureService) status(ctx context.Context, workspace, id, originalRequestID string) (contracts.AndroidNetworkCapture, error) {
	return s.observeStatus(ctx, workspace, id, originalRequestID, false)
}

func (s *AndroidCaptureService) waitStatus(ctx context.Context, workspace, id, originalRequestID string) (contracts.AndroidNetworkCapture, error) {
	return s.observeStatus(ctx, workspace, id, originalRequestID, true)
}

func (s *AndroidCaptureService) observeStatus(ctx context.Context, workspace, id, originalRequestID string, wait bool) (capture contracts.AndroidNetworkCapture, resultErr error) {
	s.n.mu.Lock()
	r, rev, err := s.record(ctx, workspace, id)
	if err == nil && originalRequestID != r.LastRequestID {
		err = errors.New("ANDROID_CAPTURE_ORIGINAL_REQUEST_REQUIRED")
	}
	s.n.mu.Unlock()
	if err != nil || r.Capture.State == "closed" {
		return r.Capture, err
	}
	ctx, closeObserver, err := s.sourceObservation(ctx, r)
	if err != nil {
		if _, nativeUnavailable := err.(*androidCaptureNativeReadError); nativeUnavailable {
			if wait && ctx.Err() != nil {
				return r.Capture, ctx.Err()
			}
			if wait && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
				return r.Capture, err
			}
			// The source could not be read, just like an unavailable retained
			// carrier. Persist uncertainty without changing its last native facts.
			return s.receive(ctx, r, rev, contracts.NativeNetworkCaptureResult{}, err)
		}
		return r.Capture, err
	}
	defer func() {
		if closeErr := closeObserver(); closeErr != nil {
			resultErr = errors.Join(resultErr, closeErr)
		}
	}()
	result, callErr := s.captureReader(ctx).NetworkCaptureStatus(ctx, captureReadDevice(ctx, r.Device), r.Plan, contracts.NativeNetworkCaptureStatusRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: r.Plan.Owner, RequestID: originalRequestID, WaitForSettlement: wait})
	if wait && ctx.Err() != nil {
		return r.Capture, ctx.Err()
	}
	if wait && (errors.Is(callErr, context.Canceled) || errors.Is(callErr, context.DeadlineExceeded)) {
		// Abandoning an observation cannot rewrite the original operation or
		// its last durable facts as a failed mutation. Its intent stays owned.
		return r.Capture, callErr
	}
	if wait {
		return s.receiveObserved(ctx, r, rev, result, callErr)
	}
	return s.receive(ctx, r, rev, result, callErr)
}

func (s *AndroidCaptureService) Events(ctx context.Context, p authz.Principal, workspace, id string, limit int64) (contracts.NativeNetworkCaptureEventsResult, error) {
	if _, _, err := s.owned(ctx, p, workspace, id, "network.manual"); err != nil {
		return contracts.NativeNetworkCaptureEventsResult{}, err
	}
	page, err := s.events(ctx, workspace, id, limit)
	if _, nativeUncertainty := err.(*androidCaptureNativeReadError); nativeUncertainty {
		_, err = s.journalUnconfirmed(ctx, workspace, id, err)
	}
	return page, err
}

func (s *AndroidCaptureService) events(ctx context.Context, workspace, id string, limit int64) (result contracts.NativeNetworkCaptureEventsResult, resultErr error) {
	s.n.mu.Lock()
	r, rev, err := s.record(ctx, workspace, id)
	s.n.mu.Unlock()
	q := contracts.NativeNetworkCaptureEventsRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: r.Plan.Owner, After: r.Capture.EventAfter, Limit: limit}
	if err == nil {
		err = contracts.Validate("NativeNetworkCaptureEventsRequest", q)
	}
	if err != nil {
		return contracts.NativeNetworkCaptureEventsResult{}, err
	}
	if r.Capture.State == "closed" {
		return contracts.NativeNetworkCaptureEventsResult{ProtocolVersion: q.ProtocolVersion, Owner: q.Owner, EventHighWatermark: r.Capture.EventHigh, NextAfter: r.Capture.EventAfter, Events: []contracts.NativeNetworkCaptureEvent{}}, nil
	}
	ctx, closeObserver, err := s.sourceObservation(ctx, r)
	if err != nil {
		return contracts.NativeNetworkCaptureEventsResult{}, err
	}
	defer func() {
		if closeErr := closeObserver(); closeErr != nil {
			resultErr = errors.Join(resultErr, closeErr)
		}
	}()
	page, err := s.captureReader(ctx).NetworkCaptureEvents(ctx, captureReadDevice(ctx, r.Device), q)
	if err != nil {
		return page, &androidCaptureNativeReadError{cause: err}
	}
	if err = validateCapturePage(q, page); err != nil {
		return contracts.NativeNetworkCaptureEventsResult{}, &androidCaptureNativeReadError{cause: err}
	}
	s.n.mu.Lock()
	defer s.n.mu.Unlock()
	latest, lr, err := s.record(ctx, workspace, id)
	if err != nil {
		return page, err
	}
	if lr != rev || latest.Capture.EventAfter != q.After {
		return page, store.ErrConflict
	}
	before, err := captureSequence(r.Capture.EventHigh)
	if err != nil {
		return page, err
	}
	high, _ := captureSequence(page.EventHighWatermark)
	if high < before {
		return page, &androidCaptureNativeReadError{cause: errors.New("ANDROID_CAPTURE_EVENT_HIGH_REGRESSED")}
	}
	// No packet producers during preparation does not seal the lifecycle
	// journal. The final watermark belongs only to a closed capture source.
	if r.Capture.NativeResult.State == "closed" && r.Capture.NativeResult.ProducersRetired && page.EventHighWatermark != r.Capture.NativeResult.EventHighWatermark {
		return page, &androidCaptureNativeReadError{cause: errors.New("ANDROID_CAPTURE_FINAL_EVENT_HIGH_CHANGED")}
	}
	docs := make([]store.Doc, 0, len(page.Events))
	type nativeEventGap struct {
		Sequence           string `json:"nativeEventSequence"`
		Sha256             string `json:"sha256"`
		Reason             string `json:"reason"`
		Kind               string `json:"kind,omitempty"`
		NativeConnectionID string `json:"nativeConnectionId,omitempty"`
	}
	gaps := []nativeEventGap{}
	nativeProofs := []contracts.NativeNetworkCaptureEvent{}
	for _, event := range page.Events {
		docs = append(docs, store.Doc{Kind: "android_capture_event", ID: id + ":" + event.Sequence, Workspace: workspace, Value: event, CreateOnly: true})
		if reason := captureNativeGap(event.EventJson); reason != "" {
			fact := nativeEventGap{Sequence: event.Sequence, Sha256: event.Sha256, Reason: reason}
			var identity struct {
				Kind        string `json:"kind"`
				Destination struct {
					NativeConnectionID string `json:"nativeConnectionId"`
				} `json:"destination"`
			}
			if err := json.Unmarshal([]byte(event.EventJson), &identity); err == nil {
				fact.Kind = identity.Kind
				if nativeCaptureConnectionIDValid(identity.Destination.NativeConnectionID) {
					fact.NativeConnectionID = identity.Destination.NativeConnectionID
				}
			}
			gaps = append(gaps, fact)
		}
		var native vpntunnel.Event
		if json.Unmarshal([]byte(event.EventJson), &native) == nil &&
			(captureNativeGap(event.EventJson) != "" && nativePreapplicationRetainable(native) || nativeNaturalTCPRetirement(native)) {
			nativeProofs = append(nativeProofs, event)
		}
	}
	var gap map[string]any
	if len(gaps) != 0 {
		gap = captureGap(r, gaps[0].Reason)
		// Keep every source fact in the same cursor/page transaction. An early
		// undecoded stream must not erase a later connection's real IO failure.
		gap["nativeEventGaps"] = gaps
	}
	r.Capture.EventAfter, r.Capture.EventHigh = page.NextAfter, page.EventHighWatermark
	return page, s.commitLocked(ctx, r, rev, docs, "network.android_capture_events", gap, nativeProofs...)
}

func validateCapturePage(q contracts.NativeNetworkCaptureEventsRequest, page contracts.NativeNetworkCaptureEventsResult) error {
	if err := contracts.Validate("NativeNetworkCaptureEventsResult", page); err != nil {
		return err
	}
	after, err := captureSequence(q.After)
	if err != nil {
		return err
	}
	high, err := captureSequence(page.EventHighWatermark)
	if err != nil || high < after || page.Owner != q.Owner || page.ProtocolVersion != q.ProtocolVersion || int64(len(page.Events)) > q.Limit {
		return errors.New("ANDROID_CAPTURE_EVENT_PAGE_INVALID")
	}
	previous := after
	for _, event := range page.Events {
		seq, err := captureSequence(event.Sequence)
		if err != nil || previous == 1<<63-1 || seq != previous+1 || seq > high || !utf8.ValidString(event.EventJson) || !json.Valid([]byte(event.EventJson)) || digest.Hash([]byte(event.EventJson)) != event.Sha256 {
			return errors.New("ANDROID_CAPTURE_EVENT_BYTES_INVALID")
		}
		previous = seq
	}
	if page.NextAfter != strconv.FormatInt(previous, 10) || previous == after && high > after {
		return errors.New("ANDROID_CAPTURE_EVENT_PAGE_INVALID")
	}
	return nil
}

// Drain only the finite high watermark already observed. This is journal
// pagination, never a status poll or an implicit lifetime timeout.
func (s *AndroidCaptureService) drain(ctx context.Context, workspace, id, target string) (contracts.AndroidNetworkCapture, error) {
	high, err := captureSequence(target)
	if err != nil {
		return contracts.AndroidNetworkCapture{}, err
	}
	for {
		r, _, err := s.record(ctx, workspace, id)
		if err != nil {
			return r.Capture, err
		}
		after, err := captureSequence(r.Capture.EventAfter)
		if err != nil || after >= high || r.Capture.State == "closed" {
			return r.Capture, err
		}
		if _, err := s.events(ctx, workspace, id, 100); err != nil {
			if ctx.Err() != nil {
				// The already committed receipt/cursor remains authoritative;
				// cancellation is not evidence of a failed native journal.
				return r.Capture, ctx.Err()
			}
			return s.journalUnconfirmed(ctx, workspace, id, err)
		}
	}
}

func (s *AndroidCaptureService) journalUnconfirmed(ctx context.Context, workspace, id string, cause error) (contracts.AndroidNetworkCapture, error) {
	persist, cancel := capturePersistence(ctx)
	defer cancel()
	s.n.mu.Lock()
	defer s.n.mu.Unlock()
	r, revision, err := s.record(persist, workspace, id)
	if err == nil && r.Capture.State != "closed" {
		r.Capture.State, r.Capture.ErrorCode = "unresolved", "ANDROID_CAPTURE_JOURNAL_UNCONFIRMED"
		err = s.commitLocked(persist, r, revision, nil, "network.android_capture_journal_unconfirmed", captureGap(r, "android_native_journal_unconfirmed"))
	}
	if _, nativeUncertainty := cause.(*androidCaptureNativeReadError); nativeUncertainty && err == nil {
		return r.Capture, &androidCaptureUncertainty{cause: cause}
	}
	return r.Capture, errors.Join(cause, err)
}

// This is a directional source frontier, not a successful HTTP response. Both
// copy owners must finish before retirement, and the original client must reach
// natural EOF before any local close. Stop/cancel and write failures cannot qualify.
func nativeNaturalTCPRetirement(e vpntunnel.Event) bool {
	if e.Kind != "tcp_retired" || e.Error != "" || !e.RetainableClientStream() || e.Relay == nil ||
		!e.ClientStream.ReadEOF || !e.ClientStream.ReadEOFBeforeLocalClose || e.ClientStream.ReadError != "" ||
		e.Relay.Cancelled || e.Relay.RetirementReason != "none" {
		return false
	}
	// The producer normalizes ENOTCONN only after both original copies reached
	// EOF and joined. Keep its peer_already_closed outcome and original error;
	// this proves a directional frontier, never a remote ACK or HTTP success.
	return nativeTCPRetirementComplete(e.Relay) && e.Relay.DeviceToCarrier.Bytes == e.ClientStream.ReadBytes
}

type nativeTCPRetirementEvidence struct {
	store.NetworkTransportIdentity
	Owner        contracts.NativeNetworkCaptureOwner   `json:"owner"`
	Ownership    androidCaptureOwnership               `json:"ownership"`
	PlanHash     string                                `json:"planHash"`
	NativeEvents []contracts.NativeNetworkCaptureEvent `json:"nativeEvents"`
}

// Journal rows, cursor, original gap and successful directional receipts share
// one import transaction. No later reader manufactures proof for an older row.
func (s *AndroidCaptureService) publishNativePage(ctx context.Context, r androidCaptureRecord, docs []store.Doc, event string, data map[string]any, nativeEvents []contracts.NativeNetworkCaptureEvent) error {
	c := r.Capture
	var gapEvents, retired []contracts.NativeNetworkCaptureEvent
	for _, raw := range nativeEvents {
		var native vpntunnel.Event
		if err := contracts.DecodeJSON([]byte(raw.EventJson), &native); err != nil {
			return err
		}
		if captureNativeGap(raw.EventJson) != "" && nativePreapplicationRetainable(native) {
			gapEvents = append(gapEvents, raw)
		}
		if nativeNaturalTCPRetirement(native) {
			retired = append(retired, raw)
		}
	}
	if len(retired) == 0 {
		return s.n.publishNativePreapplicationGap(ctx, c.WorkspaceID, c.BindingID, docs, data, gapEvents)
	}
	failure := func(cause error) error {
		gap := maps.Clone(data)
		if event != "network.capture_gap" {
			gap = captureGap(r, "android_native_retirement_publication_unconfirmed")
		}
		gap["nativePreapplicationPublicationError"] = cause.Error()
		return errors.Join(cause, s.n.DB.Batch(ctx, docs, "network.capture_gap", c.BindingID, gap))
	}
	var binding contracts.Binding
	if _, err := s.n.DB.GetInWorkspace(ctx, "binding", c.BindingID, c.WorkspaceID, &binding); err != nil {
		return failure(err)
	}
	if binding.SessionID != c.SessionID || binding.DeviceID != c.Owner.DeviceID || binding.BindingID != c.BindingID ||
		r.Ownership.BindingID != c.BindingID || binding.OwnerScope == "run" && (r.Ownership.Kind != "attempt" || binding.OwnerID != r.Ownership.RunID || binding.AttemptID != r.Ownership.AttemptID) ||
		binding.OwnerScope == "manual" && r.Ownership.Kind != "manual" {
		return failure(errors.New("NETWORK_TRANSPORT_OWNER_CHANGED: android_capture_journal.publishNativePage.1"))
	}
	identity := store.NetworkTransportIdentity{WorkspaceID: c.WorkspaceID, SessionID: c.SessionID, BindingID: c.BindingID,
		DeviceID: c.Owner.DeviceID, Generation: binding.Revision, OwnerScope: binding.OwnerScope, OwnerID: binding.OwnerID, AttemptID: binding.AttemptID}
	raw, err := json.Marshal(nativeTCPRetirementEvidence{NetworkTransportIdentity: identity, Owner: c.Owner, Ownership: r.Ownership, PlanHash: r.Plan.PlanHash, NativeEvents: retired})
	if err != nil {
		return failure(err)
	}
	writes := []evidence.StageWrite{{Kind: "network_native_tcp_retirement", Body: raw}}
	published := maps.Clone(data)
	if len(gapEvents) != 0 {
		published["bindingRevision"] = binding.Revision
		gap, err := json.Marshal(published)
		if err != nil {
			return failure(err)
		}
		body, err := json.Marshal(nativePreapplicationEvidence{Gap: gap, NativeEvents: gapEvents})
		if err != nil {
			return failure(err)
		}
		writes = append(writes, evidence.StageWrite{Kind: "network_native_preapplication_gap", Body: body})
	}
	_, release, err := s.n.Evidence.PutStagePinned(ctx, c.WorkspaceID, writes, func(items []contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
		if len(gapEvents) != 0 {
			published["nativePreapplicationEvidenceRef"], published["nativePreapplicationSha256"] = items[1].EvidenceID, items[1].Hash
		}
		events := []store.EventData{{Workspace: c.WorkspaceID, Kind: event, Subject: c.BindingID, Data: published}}
		for _, raw := range retired {
			var native vpntunnel.Event
			if err := contracts.DecodeJSON([]byte(raw.EventJson), &native); err != nil {
				return nil, nil, err
			}
			record := store.NetworkTransportEvidenceRecord{NetworkTransportIdentity: identity, Kind: "native_tcp_retirement", StreamLayer: transportLayerTCP,
				MetadataHash: items[0].Hash, EvidenceRefs: []string{items[0].EvidenceID}, ExpiresAt: items[0].ExpiresAt,
				CaptureID: c.CaptureID, CaptureGeneration: c.Owner.Generation, NativeEventSequence: raw.Sequence}
			record.NativeConnectionID = native.Destination.NativeConnectionID
			events = append(events, store.EventData{Workspace: c.WorkspaceID, Kind: store.NetworkTCPNativeRetiredEvent, Subject: c.BindingID, Data: record})
		}
		return append(docs, preapplicationBindingGuard(c.WorkspaceID, binding)), events, nil
	})
	if err != nil {
		return failure(err)
	}
	release()
	return nil
}
