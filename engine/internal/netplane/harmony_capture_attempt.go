package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

type harmonyAttemptCaptureCleanupKey struct{}

func (r harmonyCaptureRecord) attemptCleanup(ctx context.Context) bool {
	owner, ok := ctx.Value(harmonyAttemptCaptureCleanupKey{}).(contracts.NativeNetworkCaptureOwner)
	return ok && r.AttemptID != "" && r.SourceRetirement == nil && owner == r.Plan.Owner
}

func (s *HarmonyCaptureService) guards(ctx context.Context, r harmonyCaptureRecord, stopping bool) ([]store.Doc, error) {
	var session Session
	sr, err := s.n.DB.GetInWorkspace(ctx, "network_session", r.Plan.Owner.NetworkSessionID, r.WorkspaceID, &session)
	if err != nil {
		return nil, err
	}
	if session.SessionID != r.Plan.Owner.NetworkSessionID || session.DeviceID != r.Device.DeviceID || sessionPrincipal(session) != r.PrincipalID {
		return nil, errors.New("HARMONY_CAPTURE_SESSION_OWNER_CHANGED")
	}
	docs := []store.Doc{{Kind: "network_session", ID: session.SessionID, Workspace: r.WorkspaceID, ReadOnly: true, Expected: &sr}}
	sourceGuards, err := s.n.captureNativeOwnerGuards(ctx, r.WorkspaceID, r.Device, r.Plan.Owner)
	if err != nil {
		return nil, err
	}
	docs = append(docs, sourceGuards...)
	var owner harmonyCaptureOwner
	or, err := s.n.DB.Get(ctx, "harmony_capture_owner", r.Device.DeviceID, &owner)
	if err != nil || owner.DeviceID != r.Device.DeviceID || owner.CaptureID != r.Plan.Owner.CaptureID || owner.WorkspaceID != r.WorkspaceID {
		return nil, errors.New("HARMONY_CAPTURE_DEVICE_OWNER_CHANGED")
	}
	var resource contracts.ResourceClosure
	cr, err := s.n.DB.GetInWorkspace(ctx, "closure", harmonyCaptureResource(r).ResourceID, r.WorkspaceID, &resource)
	want := harmonyCaptureResource(r)
	if err != nil || resource.Kind != want.Kind || resource.OwnerScope != want.OwnerScope || resource.OwnerID != want.OwnerID || resource.DeviceID != want.DeviceID || captureHash(resource.Metadata) != captureHash(want.Metadata) || resource.Status == "closed" {
		return nil, errors.New("HARMONY_CAPTURE_CLOSURE_OWNER_CHANGED")
	}
	docs = append(docs, store.Doc{Kind: "harmony_capture_owner", ID: r.Device.DeviceID, ReadOnly: true, Expected: &or}, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: r.WorkspaceID, ReadOnly: true, Expected: &cr})
	if stopping {
		if cleanup, ok := ctx.Value(preparationCaptureObservationKey{}).(preparationCaptureObservation); ok {
			cleanupGuards, err := s.preparationCaptureCleanupGuards(ctx, r, cleanup)
			if err != nil {
				return nil, err
			}
			docs = append(docs, cleanupGuards...)
		}
		return docs, nil
	}
	if session.Capture.Scope.DeviceIdentity != r.Device.PlatformIdentityRef || session.Capture.Scope.BootIdentity != r.Device.BootIdentity {
		return nil, errors.New("NETWORK_CAPTURE_DEVICE_IDENTITY_CHANGED")
	}
	carrier, err := s.n.captureControlDevice(ctx, r.Device)
	if err != nil {
		return nil, err
	}
	docs = append(docs, captureDeviceGuard(carrier))
	var route contracts.ProxyRoute
	rr, err := s.n.DB.GetInWorkspace(ctx, "proxy_route", r.Route.RouteID, r.WorkspaceID, &route)
	if err != nil || route.State != "ready" || route.ProofRef == "" || captureHash(route) != captureHash(r.Route) {
		return nil, errors.New("HARMONY_CAPTURE_ROUTE_CHANGED")
	}
	docs = append(docs, store.Doc{Kind: "proxy_route", ID: route.RouteID, Workspace: r.WorkspaceID, ReadOnly: true, Expected: &rr})
	var binding contracts.Binding
	bindingID := r.BindingID
	if r.AttemptID == "" {
		bindingID = session.BindingID
	}
	br, err := s.n.DB.GetInWorkspace(ctx, "binding", bindingID, r.WorkspaceID, &binding)
	if err != nil || binding.SessionID != session.SessionID || binding.DeviceID != r.Device.DeviceID || binding.BindingID != bindingID || binding.State != "active" || !binding.Ready {
		return nil, errors.New("HARMONY_CAPTURE_BINDING_CHANGED")
	}
	if bindingID != r.BindingID {
		var link store.NetworkBindingSource
		id := store.NetworkBindingSourceID(r.WorkspaceID, bindingID, captureRootSourceID(r.Plan.Owner.CaptureID, r.Plan.Owner.Generation))
		lr, e := s.n.DB.GetInWorkspace(ctx, "network_binding_source", id, r.WorkspaceID, &link)
		if e != nil || link.SourceBindingID != r.BindingID || link.CaptureID != r.Plan.Owner.CaptureID || link.SourceGeneration != r.Plan.Owner.Generation || link.State != "active" || link.RulesGeneration != binding.Revision {
			return nil, errors.Join(e, errors.New("NETWORK_SOURCE_ASSOCIATION_CHANGED"))
		}
		docs = append(docs, store.Doc{Kind: "network_binding_source", ID: id, Workspace: r.WorkspaceID, Expected: &lr, ReadOnly: true})
	}
	docs = append(docs, store.Doc{Kind: "binding", ID: binding.BindingID, Workspace: r.WorkspaceID, ReadOnly: true, Expected: &br})
	if r.AttemptID == "" {
		if session.Owner.Kind != "manual" || session.State != "active" || binding.OwnerScope != "manual" || binding.OwnerID != session.SessionID {
			return nil, errors.New("HARMONY_CAPTURE_SESSION_OWNER_CHANGED")
		}
		return docs, nil
	}
	if session.Owner.Kind != "run" || session.Owner.RunID != r.RunID || session.Capture.GrantedRunID != r.RunID || session.Capture.Grant.ScopeHash != session.Capture.ScopeHash || binding.OwnerScope != "run" || binding.OwnerID != r.RunID || binding.AttemptID != r.AttemptID || binding.EndpointID != r.EndpointID {
		return nil, errors.New("HARMONY_CAPTURE_ATTEMPT_OWNER_CHANGED")
	}
	var endpoint contracts.NetworkAttemptEndpoint
	er, err := s.n.DB.GetInWorkspace(ctx, "network_endpoint", r.EndpointID, r.WorkspaceID, &endpoint)
	if err != nil || endpoint.State != "active" || endpoint.BindingID != r.BindingID || endpoint.SessionID != session.SessionID || endpoint.DeviceID != r.Device.DeviceID || endpoint.RunID != r.RunID || endpoint.AttemptID != r.AttemptID || endpoint.RouteID != r.Plan.Owner.RouteID || endpoint.HostAddress != r.HostProxyAddress || endpoint.DefinitionHash != session.Owner.DefinitionHash || len(r.Plan.AppIDs) != 1 || r.Plan.AppIDs[0] != endpoint.AppID {
		return nil, errors.New("HARMONY_CAPTURE_ATTEMPT_OWNER_CHANGED")
	}
	docs = append(docs, store.Doc{Kind: "network_endpoint", ID: endpoint.EndpointID, Workspace: r.WorkspaceID, ReadOnly: true, Expected: &er})
	var attempt contracts.Attempt
	ar, err := s.n.DB.GetInWorkspace(ctx, "attempt", r.AttemptID, r.WorkspaceID, &attempt)
	if err != nil || attempt.RunID != r.RunID || attempt.DeviceID != r.Device.DeviceID || attempt.DefinitionHash != session.Owner.DefinitionHash || attempt.Lifecycle != "running" || attempt.SealedAt != "" {
		return nil, errors.New("HARMONY_CAPTURE_ATTEMPT_SEALED")
	}
	var run contracts.Run
	_, err = s.n.DB.GetInWorkspace(ctx, "run", r.RunID, r.WorkspaceID, &run)
	if err != nil || run.WorkspaceID != r.WorkspaceID || run.DefinitionHash != session.Owner.DefinitionHash || run.Lifecycle != "running" || run.SealedAt != "" || run.CancelRequested || slices.Contains(run.CancelledDeviceIDs, r.Device.DeviceID) || !slices.Contains(run.DeviceIDs, r.Device.DeviceID) {
		return nil, errors.New("ATTEMPT_CANCELLED")
	}
	docs = append(docs, store.Doc{Kind: "attempt", ID: attempt.AttemptID, Workspace: r.WorkspaceID, ReadOnly: true, Expected: &ar}, runAttemptAdmissionGuard(run, r.Device.DeviceID, r.Plan.Owner.NetworkSessionID))
	return docs, nil
}

func (s *HarmonyCaptureService) preparationCaptureCleanupGuards(ctx context.Context, r harmonyCaptureRecord, cleanup preparationCaptureObservation) ([]store.Doc, error) {
	var prep contracts.PreparationRecord
	_, err := s.n.DB.GetInWorkspace(ctx, "preparation", cleanup.Record.PreparationID, cleanup.Record.WorkspaceID, &prep)
	if err != nil {
		return nil, err
	}
	d := cleanup.Device
	if prep.State != "closing" || captureHash(prep) != captureHash(cleanup.Record) || prep.PreparationID != d.PreparationID || prep.DeviceID != d.DeviceID ||
		r.Plan.Owner.DeviceID != d.DeviceID || r.Device.PreparationID != d.PreparationID ||
		r.Device.PlatformIdentityRef != d.PlatformIdentityRef || r.Device.BootIdentity == "" || r.Device.BootIdentity != d.BootIdentity {
		return nil, errors.New("HARMONY_CAPTURE_CLEANUP_OWNER_CHANGED")
	}
	checkDevice := func(raw json.RawMessage) error {
		var current contracts.Device
		if err := contracts.DecodeJSON(raw, &current); err != nil {
			return err
		}
		if current.DeviceID != d.DeviceID || current.Platform != "harmony" || current.Kind != d.Kind ||
			current.PreparationID != d.PreparationID || current.SessionID != d.SessionID || current.ConnectionGeneration != d.ConnectionGeneration ||
			current.BootIdentity != d.BootIdentity || current.PlatformIdentityRef != d.PlatformIdentityRef || current.DebugTarget != d.DebugTarget ||
			!current.Fenced || current.Presence.Status != "present" || current.HoldID != d.HoldID || current.ActiveInputID != "" {
			return errors.New("HARMONY_CAPTURE_CLEANUP_OWNER_CHANGED")
		}
		return nil
	}
	var current json.RawMessage
	if _, err := s.n.DB.Get(ctx, "device", d.DeviceID, &current); err != nil {
		return nil, err
	}
	if err := checkDevice(current); err != nil {
		return nil, err
	}
	sourceGuards, err := s.n.captureNativeOwnerGuards(ctx, r.WorkspaceID, d, r.Plan.Owner)
	if err != nil {
		return nil, err
	}
	// The exact preparation hash above is the cleanup caller's frozen record;
	// sourceGuards retain both that carrier revision and its native source.
	return append(sourceGuards, store.Doc{Kind: "device", ID: d.DeviceID, ReadOnly: true, Check: checkDevice}), nil
}

func (n *Netplane) startHarmonyAttemptCapture(ctx context.Context, workspace string, b contracts.Binding) (bool, error) {
	var session Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", b.SessionID, workspace, &session); err != nil {
		return false, err
	}
	if session.Capture.Facts.Platform != "harmony" {
		return false, nil
	}
	var device contracts.Device
	if _, err := n.DB.Get(ctx, "device", session.DeviceID, &device); err != nil {
		return true, err
	}
	if device.Kind == "simulator" {
		return true, errors.New("HARMONY_CAPTURE_PHYSICAL_DEVICE_REQUIRED")
	}
	if n.HarmonyCapture == nil {
		return true, errors.New("HARMONY_CAPTURE_UNAVAILABLE")
	}
	s := n.HarmonyCapture
	r, err := s.attemptRecord(ctx, workspace, b.BindingID, b.AttemptID)
	if errors.Is(err, store.ErrNotFound) {
		var e contracts.NetworkAttemptEndpoint
		if _, err = n.DB.GetInWorkspace(ctx, "network_endpoint", b.EndpointID, workspace, &e); err != nil {
			return true, err
		}
		if session.Capture.Scope.Requested.Kind != "apps" || !slices.Contains(session.Capture.Scope.Requested.AppIDs, e.AppID) {
			return true, errors.New("NETWORK_CAPTURE_APP_SCOPE_REQUIRED")
		}
		r, err = s.Prepare(ctx, session, b, []string{e.AppID})
	}
	if err != nil {
		return true, err
	}
	r, _, err = s.record(ctx, workspace, r.Plan.Owner.CaptureID)
	if err != nil {
		return true, err
	}
	if _, err = s.guards(ctx, r, false); err != nil {
		return true, err
	}
	if r.Closed || r.StopRequestID != "" {
		return true, errors.New("HARMONY_CAPTURE_ATTEMPT_RETIRED")
	}
	if r.Pending {
		if r.LastKind == "consent" {
			r, err = s.awaitConsent(ctx, r)
		} else {
			r, err = s.status(ctx, r)
		}
		if err != nil {
			return true, err
		}
	}
	if r.Result.State == "active" {
		return true, s.running(ctx, r)
	}
	if r.Pending || r.ErrorCode != "" {
		return true, errors.New("HARMONY_CAPTURE_RECONCILIATION_REQUIRED")
	}
	if r.Result.Permission != "granted" {
		// Product scope was approved once. Public Extension admission is an
		// actual platform operation; it may reveal revoked system permission.
		if r.LastKind == "consent" {
			return true, errors.New("HARMONY_CAPTURE_PERMISSION_UNCONFIRMED")
		}
		r, err = s.mutate(ctx, r, "consent", store.ID("capture_consent"))
		if err != nil {
			return true, err
		}
	}
	r, err = s.awaitConsent(ctx, r)
	if err != nil {
		return true, err
	}
	if r.Pending || r.Result.Permission != "granted" {
		return true, errors.New("HARMONY_CAPTURE_PERMISSION_UNCONFIRMED")
	}
	if r.LastKind == "start" {
		return true, errors.New("HARMONY_CAPTURE_NOT_RUNNING")
	}
	r, err = s.mutate(ctx, r, "start", store.ID("capture_start"))
	if err != nil {
		return true, err
	}
	return true, s.running(ctx, r)
}

func (n *Netplane) closeHarmonySessionCapture(ctx context.Context, workspace, id string, shutdown bool) error {
	var session Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", id, workspace, &session); err != nil {
		return err
	}
	if session.Capture.Facts.Platform != "harmony" {
		return nil
	}
	if !shutdown && session.Owner.Kind == "run" {
		return errors.New("SESSION_BORROWED")
	}
	if session.Capture.Facts.NativeCaptureID == "" {
		return nil
	}
	if n.HarmonyCapture == nil {
		return errors.New("HARMONY_CAPTURE_CLEANUP_REQUIRED")
	}
	// Fence first, so a concurrent Prepare cannot claim the device after the
	// old native owner retires but before the Session listener closes.
	if session.State != "unresolved" {
		previous := session
		session.State = "unresolved"
		if _, err := n.saveCaptureTransition(ctx, previous, session, "network.harmony_capture_session_closing"); err != nil {
			return err
		}
	}
	return n.HarmonyCapture.Close(ctx, workspace, session.Capture.Facts.NativeCaptureID)
}
