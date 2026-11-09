package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"unicode/utf8"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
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
		return s.n.publishNativePreapplicationGap(ctx, c.WorkspaceID, c.BindingID, docs, data, nativeProofs)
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

func (s *AndroidCaptureService) observeStatus(ctx context.Context, workspace, id, originalRequestID string, wait bool) (contracts.AndroidNetworkCapture, error) {
	s.n.mu.Lock()
	r, rev, err := s.record(ctx, workspace, id)
	if err == nil && originalRequestID != r.LastRequestID {
		err = errors.New("ANDROID_CAPTURE_ORIGINAL_REQUEST_REQUIRED")
	}
	s.n.mu.Unlock()
	if err != nil || r.Capture.State == "closed" {
		return r.Capture, err
	}
	result, callErr := s.config.Adapter.NetworkCaptureStatus(ctx, r.Device, r.Plan, contracts.NativeNetworkCaptureStatusRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: r.Plan.Owner, RequestID: originalRequestID, WaitForSettlement: wait})
	if wait && ctx.Err() != nil {
		return r.Capture, ctx.Err()
	}
	if wait && (errors.Is(callErr, context.Canceled) || errors.Is(callErr, context.DeadlineExceeded)) {
		// Abandoning an observation cannot rewrite the original operation or
		// its last durable facts as a failed mutation. Its intent stays owned.
		return r.Capture, callErr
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

func (s *AndroidCaptureService) events(ctx context.Context, workspace, id string, limit int64) (contracts.NativeNetworkCaptureEventsResult, error) {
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
	page, err := s.config.Adapter.NetworkCaptureEvents(ctx, r.Device, q)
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
	// Once producers retired, a later event is a conflicting native proof.
	if r.Capture.NativeResult.ProducersRetired && page.EventHighWatermark != r.Capture.NativeResult.EventHighWatermark {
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
			var native vpntunnel.Event
			if json.Unmarshal([]byte(event.EventJson), &native) == nil && (native.EmptyBeforeApplication() || nativePacketRetainable(native) || native.RetainableClientStream() || native.RetainableUDPRelay() || native.RetainableDNSExchange() || native.RetainableDNSRead()) {
				nativeProofs = append(nativeProofs, event)
			}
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
