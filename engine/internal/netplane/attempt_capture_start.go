package netplane

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

type attemptCaptureClosureUnconfirmed struct{ cause error }

func (e *attemptCaptureClosureUnconfirmed) Error() string { return e.cause.Error() }
func (e *attemptCaptureClosureUnconfirmed) Unwrap() error { return e.cause }

// An Android attempt's native plan belongs to its original binding. Reentry
// must not drain it into another binding before discovering its durable owner.
// Other platforms retain their existing activation semantics.
func (n *Netplane) reuseAndroidAttemptBinding(ctx context.Context, workspace string, endpoint *attemptEndpoint, revision, scopeHash string) (contracts.Binding, bool, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	b := endpoint.current
	if b == nil {
		return contracts.Binding{}, false, nil
	}
	info := b.Info
	info.Environment = cloneNetworkEnvironment(info.Environment)
	required, err := n.AttemptCaptureRequired(ctx, workspace, info.BindingID)
	if err != nil || !required {
		return info, false, err
	}
	l := n.listeners[info.SessionID]
	if n.shuttingDown || !listenerLive(l) || l.session.WorkspaceID != workspace || l.session.State != "paused" || l.session.Owner.RunID != info.OwnerID || l.current != b || l.endpoints[info.AttemptID] != endpoint || endpoint.closing || endpoint.info.State != "active" || info.State != "active" || !info.Ready || b.ctx.Err() != nil {
		return info, false, errors.New("ANDROID_CAPTURE_ACTIVE_ATTEMPT_REQUIRED")
	}
	if info.RuleRevision != revision || info.ScopeHash != scopeHash {
		return info, false, errors.New("ANDROID_CAPTURE_ATTEMPT_PROGRAM_CHANGED")
	}
	var stored contracts.Binding
	if _, err := n.DB.GetInWorkspace(ctx, "binding", info.BindingID, workspace, &stored); err != nil {
		return info, false, err
	}
	if captureHash(stored) != captureHash(info) {
		return info, false, errors.New("ANDROID_CAPTURE_BINDING_CHANGED")
	}
	return info, true, nil
}

func (n *Netplane) startAttemptCapture(ctx context.Context, workspace string, binding contracts.Binding) error {
	var sourceSession Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", binding.SessionID, workspace, &sourceSession); err != nil {
		return err
	}
	if isExplicitProxyCapture(sourceSession) {
		return n.startExplicitProxyAttempt(ctx, sourceSession, binding)
	}
	if isHostRouteCapture(sourceSession) {
		return n.startHostRouteAttempt(ctx, workspace, binding)
	}

	if handled, err := n.startIOSAttemptCapture(ctx, workspace, binding); handled || err != nil {
		return err
	}
	if handled, err := n.startHarmonyAttemptCapture(ctx, workspace, binding); handled || err != nil {
		return err
	}
	required, err := n.AttemptCaptureRequired(ctx, workspace, binding.BindingID)
	if err != nil || !required {
		return err
	}
	s := n.AndroidCapture
	if s == nil {
		return errors.New("ANDROID_CAPTURE_UNAVAILABLE")
	}
	r, err := s.attemptRecord(ctx, workspace, binding.OwnerID, binding.AttemptID, binding.BindingID)
	if err == nil {
		// Never rediscover routing while the original VPN may be active.
		// Its frozen plan is also the only permitted lost-reply locator.
		_, err = s.StartAttempt(ctx, workspace, binding.OwnerID, binding.AttemptID, binding.BindingID, AndroidAttemptCaptureRouting{DeviceID: r.Device.DeviceID, PreparationID: r.Device.PreparationID, DNSAddress: r.Plan.DNSAddress, UnderlyingNetworkHandle: r.Plan.UnderlyingNetworkHandle})
		return err
	}
	if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	adapter, ok := s.config.Adapter.(providers.NetworkCaptureRoutingAdapter)
	if !ok {
		return errors.New("ANDROID_CAPTURE_ROUTING_UNAVAILABLE")
	}
	var device contracts.Device
	if _, err := n.DB.Get(ctx, "device", binding.DeviceID, &device); err != nil {
		return err
	}
	if device.DeviceID != binding.DeviceID || device.Platform != "android" || device.PreparationID == "" {
		return errors.New("ANDROID_CAPTURE_PREPARED_DEVICE_REQUIRED")
	}
	routing, err := adapter.NetworkCaptureRouting(ctx, device, contracts.NativeNetworkCaptureRoutingRequest{ProtocolVersion: contracts.NativeProtocolVersion, DeviceID: device.DeviceID, PreparationID: device.PreparationID})
	if err != nil {
		return err
	}
	_, err = s.StartAttempt(ctx, workspace, binding.OwnerID, binding.AttemptID, binding.BindingID, AndroidAttemptCaptureRouting{DeviceID: device.DeviceID, PreparationID: device.PreparationID, DNSAddress: routing.DnsAddress, UnderlyingNetworkHandle: routing.UnderlyingNetworkHandle})
	return err
}

// Absence of this indexed admission proves there was no native Prepare. An
// existing index can be retired only by the shared native state machine.
func (n *Netplane) closeAttemptCapture(ctx context.Context, workspace string, endpoint contracts.NetworkAttemptEndpoint) (bool, error) {
	var harmony struct {
		CaptureID string `json:"captureId"`
		BindingID string `json:"bindingId"`
		RunID     string `json:"runId"`
	}
	_, harmonyErr := n.DB.GetInWorkspace(ctx, "harmony_attempt_capture", endpoint.AttemptID, workspace, &harmony)
	if harmonyErr == nil {
		if n.HarmonyCapture == nil {
			return true, errors.New("HARMONY_CAPTURE_CLEANUP_REQUIRED")
		}
		if harmony.BindingID != endpoint.BindingID || harmony.RunID != endpoint.RunID {
			return true, errors.New("HARMONY_CAPTURE_ATTEMPT_OWNER_CHANGED")
		}
		return true, n.HarmonyCapture.Close(ctx, workspace, harmony.CaptureID)
	}
	if !errors.Is(harmonyErr, store.ErrNotFound) {
		return true, harmonyErr
	}
	var index androidAttemptCapture
	_, err := n.DB.GetInWorkspace(ctx, "android_attempt_capture", endpoint.AttemptID, workspace, &index)
	if errors.Is(err, store.ErrNotFound) {
		if endpoint.RouteID == "" {
			return false, nil
		}
		var route contracts.ProxyRoute
		if _, err := n.DB.GetInWorkspace(ctx, "proxy_route", endpoint.RouteID, workspace, &route); err != nil {
			return false, err
		}
		return route.Platform == "android", nil
	}
	if err != nil {
		return true, err
	}
	if n.AndroidCapture == nil {
		return true, errors.New("ANDROID_CAPTURE_CLEANUP_REQUIRED")
	}
	return true, n.AndroidCapture.CloseAttempt(ctx, workspace, endpoint.RunID, endpoint.AttemptID, endpoint.BindingID)
}

func (n *Netplane) captureBlockedEndpoint(ctx context.Context, workspace string, endpoint *attemptEndpoint, cause error) error {
	persist, cancel := capturePersistence(ctx)
	defer cancel()
	n.mu.Lock()
	defer n.mu.Unlock()
	var stored contracts.NetworkAttemptEndpoint
	revision, err := n.DB.GetInWorkspace(persist, "network_endpoint", endpoint.info.EndpointID, workspace, &stored)
	if err != nil {
		return errors.Join(cause, err)
	}
	if captureHash(stored) != captureHash(endpoint.info) {
		return errors.Join(cause, errors.New("NETWORK_ENDPOINT_OWNER_CHANGED"))
	}
	var resource contracts.ResourceClosure
	cr, err := n.DB.GetInWorkspace(persist, "closure", stored.EndpointID, workspace, &resource)
	if err != nil {
		return errors.Join(cause, err)
	}
	want := endpointResource(stored)
	if resource.Kind != want.Kind || resource.OwnerScope != want.OwnerScope || resource.OwnerID != want.OwnerID || resource.DeviceID != want.DeviceID || resource.Status == "closed" {
		return errors.Join(cause, errors.New("NETWORK_ENDPOINT_OWNER_CHANGED"))
	}
	stored.State = "unresolved"
	resource.Status, resource.Reason = "unresolved", cause.Error()
	err = n.DB.Batch(persist, []store.Doc{{Kind: "network_endpoint", ID: stored.EndpointID, Workspace: workspace, Value: stored, Expected: &revision}, {Kind: "closure", ID: resource.ResourceID, Workspace: workspace, Value: resource, Expected: &cr}}, "network.endpoint_capture_unconfirmed", stored.EndpointID, map[string]any{"closed": false})
	if err == nil {
		endpoint.info = stored
	}
	return errors.Join(cause, err)
}

// A session shutdown must not kill the base listener or producers while an
// attempt's VPN may still use them. Fence new admissions durably first, then
// let the ordinary exact endpoint closure consume its native proof.
func (n *Netplane) closeSessionAttemptCaptures(ctx context.Context, workspace, sessionID string, shutdown bool) error {
	n.mu.Lock()
	var session Session
	revision, err := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &session)
	if err != nil {
		n.mu.Unlock()
		return err
	}
	if !shutdown && session.Owner.RunID != "" {
		n.mu.Unlock()
		return errors.New("SESSION_BORROWED")
	}
	l := n.listeners[sessionID]
	endpoints := []contracts.NetworkAttemptEndpoint{}
	if l != nil {
		for _, e := range l.endpoints {
			var index androidAttemptCapture
			_, err := n.DB.GetInWorkspace(ctx, "android_attempt_capture", e.info.AttemptID, workspace, &index)
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			if err != nil {
				n.mu.Unlock()
				return err
			}
			endpoints = append(endpoints, e.info)
		}
	}
	if len(endpoints) != 0 && session.State != "unresolved" {
		session.State = "unresolved"
		err = n.DB.Batch(ctx, []store.Doc{{Kind: "network_session", ID: sessionID, Workspace: workspace, Value: session, Expected: &revision}}, "network.capture_session_closing", sessionID, nil)
		if err == nil {
			l.session = session
		}
	}
	n.mu.Unlock()
	if err != nil {
		return err
	}
	var failures error
	for _, e := range endpoints {
		failures = errors.Join(failures, n.CloseAttempt(ctx, workspace, sessionID, e.DeviceID, e.RunID, e.AttemptID))
	}
	return failures
}
