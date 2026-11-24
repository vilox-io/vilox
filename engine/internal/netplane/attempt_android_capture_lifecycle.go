package netplane

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// AttemptCaptureRequired classifies the exact admitted capture source. A caller
// may retain this classification while its own wait budget expires; a platform
// alone cannot distinguish a host capture from a native VPN journal.
func (n *Netplane) AttemptCaptureRequired(ctx context.Context, workspace, bindingID string) (bool, error) {
	var binding contracts.Binding
	if _, err := n.DB.GetInWorkspace(ctx, "binding", bindingID, workspace, &binding); err != nil {
		return false, err
	}
	var sourceSession Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", binding.SessionID, workspace, &sourceSession); err != nil {
		return false, err
	}
	if source, _, err := n.hostRouteAttempt(ctx, workspace, binding.AttemptID); err == nil {
		if source.BindingID != "" && source.BindingID != bindingID {
			return true, errors.New("HOST_ROUTE_ATTEMPT_OWNER_CHANGED")
		}
		return true, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return true, err
	}
	if isHostRouteCapture(sourceSession) {
		return true, errors.New("HOST_ROUTE_ATTEMPT_OWNER_CHANGED")
	}
	if isExplicitProxyCapture(sourceSession) {
		if binding.BindingID != bindingID || binding.OwnerScope != "run" || binding.OwnerID == "" ||
			binding.AttemptID == "" || binding.DeviceID != sourceSession.DeviceID || binding.EndpointID != "" {
			return false, errors.New("EXPLICIT_PROXY_ATTEMPT_OWNER_CHANGED")
		}
		return false, nil
	}
	var endpoint contracts.NetworkAttemptEndpoint
	if _, err := n.DB.GetInWorkspace(ctx, "network_endpoint", binding.EndpointID, workspace, &endpoint); err != nil {
		return false, err
	}
	var route contracts.ProxyRoute
	if _, err := n.DB.GetInWorkspace(ctx, "proxy_route", endpoint.RouteID, workspace, &route); err != nil {
		return false, err
	}
	if binding.BindingID != bindingID || binding.OwnerScope != "run" || binding.OwnerID == "" || binding.AttemptID == "" || endpoint.EndpointID != binding.EndpointID || endpoint.WorkspaceID != workspace || endpoint.BindingID != bindingID || endpoint.RunID != binding.OwnerID || endpoint.AttemptID != binding.AttemptID || endpoint.SessionID != binding.SessionID || endpoint.DeviceID != binding.DeviceID || route.EndpointID != endpoint.EndpointID || route.RunID != endpoint.RunID || route.AttemptID != endpoint.AttemptID || route.SessionID != endpoint.SessionID || route.DeviceID != endpoint.DeviceID || route.WorkspaceID != workspace {
		return false, errors.New("ANDROID_CAPTURE_ATTEMPT_OWNER_CHANGED")
	}
	if isHostCapture(sourceSession) {
		return true, nil
	}
	var index androidAttemptCapture
	_, err := n.DB.GetInWorkspace(ctx, "android_attempt_capture", binding.AttemptID, workspace, &index)
	if err == nil {
		o := index.Ownership
		if o.Kind != "attempt" || o.RunID != binding.OwnerID || o.AttemptID != binding.AttemptID || o.BindingID != bindingID || o.EndpointID != endpoint.EndpointID {
			return false, errors.New("ANDROID_CAPTURE_ATTEMPT_OWNER_CHANGED")
		}
		// A changed route cannot turn an existing native capture obligation
		// into a platform with no barrier.
		if o.RouteID != route.RouteID || route.Platform != "android" {
			return false, errors.New("ANDROID_CAPTURE_ROUTE_CHANGED")
		}
		return true, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return false, err
	}
	var harmony struct {
		CaptureID string `json:"captureId"`
		BindingID string `json:"bindingId"`
		RunID     string `json:"runId"`
	}
	_, err = n.DB.GetInWorkspace(ctx, "harmony_attempt_capture", binding.AttemptID, workspace, &harmony)
	if err == nil {
		if n.HarmonyCapture == nil {
			return true, errors.New("HARMONY_CAPTURE_UNAVAILABLE")
		}
		r, _, readErr := n.HarmonyCapture.record(ctx, workspace, harmony.CaptureID)
		if readErr != nil {
			return true, readErr
		}
		if harmony.BindingID != bindingID || harmony.RunID != binding.OwnerID || r.AttemptID != binding.AttemptID || r.BindingID != bindingID || r.Plan.Owner.RouteID != route.RouteID || route.Platform != "harmony" {
			return true, errors.New("HARMONY_CAPTURE_ATTEMPT_OWNER_CHANGED")
		}
		return true, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return false, err
	}
	return route.Platform == "android" || route.Platform == "harmony" || route.Platform == "ios" && isIOSPacketCapture(sourceSession), nil
}

// SyncAttemptCapture reads the original native operation once, then drains
// its observed finite watermark. It never starts or replays a mutation.
func (n *Netplane) SyncAttemptCapture(ctx context.Context, workspace, bindingID string) error {
	if handled, err := n.syncExplicitProxyCapture(ctx, workspace, bindingID); handled || err != nil {
		return err
	}
	required, err := n.AttemptCaptureRequired(ctx, workspace, bindingID)
	if err != nil || !required {
		return err
	}
	var binding contracts.Binding
	if _, err := n.DB.GetInWorkspace(ctx, "binding", bindingID, workspace, &binding); err != nil {
		return err
	}
	session, err := captureCurrentSession(ctx, n, workspace, binding.SessionID)
	if err != nil {
		return err
	}
	if isHostCapture(session) {
		return n.syncHostCaptureAttempt(ctx, session, binding)
	}
	if source, _, err := n.hostRouteAttempt(ctx, workspace, binding.AttemptID); err == nil {
		return n.syncHostRouteAttempt(ctx, workspace, binding, source)
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	var endpoint contracts.NetworkAttemptEndpoint
	if _, err := n.DB.GetInWorkspace(ctx, "network_endpoint", binding.EndpointID, workspace, &endpoint); err != nil {
		return err
	}
	var route contracts.ProxyRoute
	if _, err := n.DB.GetInWorkspace(ctx, "proxy_route", endpoint.RouteID, workspace, &route); err != nil {
		return err
	}
	if route.Platform == "harmony" {
		if n.HarmonyCapture == nil {
			return errors.New("HARMONY_CAPTURE_UNAVAILABLE")
		}
		return n.HarmonyCapture.SyncAttempt(ctx, workspace, bindingID)
	}
	if route.Platform == "ios" {
		if n.IOSPacketCapture == nil || !isIOSPacketCapture(session) {
			return errors.New("IOS_PACKET_CAPTURE_UNAVAILABLE")
		}
		return n.IOSPacketCapture.SyncAttempt(ctx, workspace, bindingID)
	}
	if n.AndroidCapture == nil {
		return errors.New("ANDROID_CAPTURE_UNAVAILABLE")
	}
	return n.AndroidCapture.SyncAttempt(ctx, workspace, bindingID)
}

// SyncAttemptCaptureThrough drains a host producer only to the finite journal
// boundary returned by its recording checkpoint. Unlike SyncAttemptCapture it
// cannot consume source facts from resumed capture beyond that boundary.
func (n *Netplane) SyncAttemptCaptureThrough(ctx context.Context, workspace, bindingID string, through uint64) error {
	if through == 0 {
		return errors.New("HOST_CAPTURE_SOURCE_THROUGH_REQUIRED")
	}
	var binding contracts.Binding
	if _, err := n.DB.GetInWorkspace(ctx, "binding", bindingID, workspace, &binding); err != nil {
		return err
	}
	session, err := captureCurrentSession(ctx, n, workspace, binding.SessionID)
	if err != nil {
		return err
	}
	if !isHostCapture(session) {
		return errors.New("HOST_CAPTURE_SOURCE_REQUIRED")
	}
	return n.syncHostCaptureAttemptThrough(ctx, session, binding, through)
}

func (s *AndroidCaptureService) SyncAttempt(ctx context.Context, workspace, bindingID string) error {
	var binding contracts.Binding
	if _, err := s.n.DB.GetInWorkspace(ctx, "binding", bindingID, workspace, &binding); err != nil {
		return err
	}
	s.n.mu.Lock()
	r, err := s.attemptRecord(ctx, workspace, binding.OwnerID, binding.AttemptID, bindingID)
	if err == nil {
		_, err = s.operationGuardsLocked(ctx, r, false)
	}
	s.n.mu.Unlock()
	if err != nil {
		return err
	}
	c, err := s.waitStatus(ctx, workspace, r.Capture.CaptureID, r.LastRequestID)
	if err != nil {
		return err
	}
	// This is the watermark of the actual status read, including a receipt
	// whose native operation has not been observed as completed. No idle
	// transport fact can stand in for a successful capture admission.
	if c.State != "running" || c.NativeResult.State != "active" || c.NativeResult.Operation.RequestID != r.LastRequestID || c.NativeResult.Operation.State != "completed" || c.ErrorCode != "" || c.NativeResult.Error != "" {
		return errors.New("ANDROID_CAPTURE_NOT_RUNNING")
	}
	// This observation owns one finite native prefix. Pagination can report
	// later producer events; those do not move this original status target.
	target := c.EventHigh
	targetHigh, err := captureSequence(target)
	if err != nil {
		return err
	}
	after, err := captureSequence(c.EventAfter)
	if err != nil {
		return err
	}
	if after > targetHigh {
		return errors.New("ANDROID_CAPTURE_EVENT_HIGH_REGRESSED")
	}
	if after < targetHigh {
		c, err = s.drain(ctx, workspace, c.CaptureID, target)
		if err != nil {
			return err
		}
		after, err = captureSequence(c.EventAfter)
		if err != nil {
			return err
		}
		if after < targetHigh {
			return errors.New("ANDROID_CAPTURE_JOURNAL_UNCONFIRMED")
		}
	}
	s.n.mu.Lock()
	defer s.n.mu.Unlock()
	return s.confirmAttemptSyncLocked(ctx, workspace, binding.OwnerID, binding.AttemptID, bindingID, r.LastRequestID)
}

// Revalidate the current ledger as well as its owner after native IO. Another
// observer or Stop may have replaced the earlier active receipt in between.
func (s *AndroidCaptureService) confirmAttemptSyncLocked(ctx context.Context, workspace, run, attempt, bindingID, requestID string) error {
	r, err := s.attemptRecord(ctx, workspace, run, attempt, bindingID)
	if err == nil && (r.Pending || r.LastRequestID != requestID || r.Capture.StopIntent.RequestID != "" || r.Capture.NativeResult.Operation.RequestID != requestID) {
		err = errors.New("ANDROID_CAPTURE_RECONCILIATION_REQUIRED")
	}
	if err == nil {
		err = attemptRunning(r.Capture)
	}
	if err == nil {
		_, err = s.operationGuardsLocked(ctx, r, false)
	}
	return err
}

// CloseAttempt completes native Stop, the final journal and the shared owner
// release before the caller retires the exact endpoint's route/listener. Even
// after process recovery this uses only the originally admitted native IDs.
func (s *AndroidCaptureService) CloseAttempt(ctx context.Context, workspace, run, attempt, bindingID string) error {
	s.n.mu.Lock()
	r, err := s.attemptRecord(ctx, workspace, run, attempt, bindingID)
	if errors.Is(err, store.ErrNotFound) {
		s.n.mu.Unlock()
		return nil // Prepare did not commit; there is no native admission.
	}
	if err == nil && r.Capture.State == "closed" {
		err = s.attemptClosedProof(ctx, r)
		s.n.mu.Unlock()
		return err
	}
	if err == nil {
		_, err = s.operationGuardsLocked(ctx, r, true)
	}
	s.n.mu.Unlock()
	if err != nil {
		return err
	}
	return s.closeCapture(ctx, r)
}

func (s *AndroidCaptureService) attemptClosedProof(ctx context.Context, r androidCaptureRecord) error {
	var closure contracts.ResourceClosure
	if _, err := s.n.DB.GetInWorkspace(ctx, "closure", r.Capture.ResourceID, r.Capture.WorkspaceID, &closure); err != nil {
		return err
	}
	want := captureResource(r)
	if r.Capture.ProofRef == "" || closure.Kind != want.Kind || closure.OwnerScope != want.OwnerScope || closure.OwnerID != want.OwnerID || closure.DeviceID != want.DeviceID || captureHash(closure.Metadata) != captureHash(want.Metadata) || closure.Status != "closed" || closure.ProofRef != r.Capture.ProofRef {
		return errors.New("ANDROID_CAPTURE_CLEANUP_REQUIRED")
	}
	return nil
}
