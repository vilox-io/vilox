package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"time"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicehostroute"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/store"
)

type hostRouteAttempt struct {
	lifecycle.SourceClient
	Selection devicehostroute.Selection `json:"selection"`
	LeaseID   string                    `json:"leaseId"`
}
type hostRouteRun struct {
	ID, WorkspaceID, SessionID, DeviceID, RunID, State string
	LeaseID                                            string
	Selection                                          devicehostroute.Selection
}

func hostRouteSourceID(attempt string) string { return "host-route-source:" + attempt }
func (n *Netplane) hostRouteAttempt(ctx context.Context, workspace, attempt string) (r hostRouteAttempt, rev int64, err error) {
	rev, err = n.DB.GetInWorkspace(ctx, "host_route_attempt", hostRouteSourceID(attempt), workspace, &r)
	if err == nil && (r.SourceID != hostRouteSourceID(attempt) || r.AttemptID != attempt || r.WorkspaceID != workspace) {
		err = errors.New("HOST_ROUTE_ATTEMPT_OWNER_CHANGED")
	}
	return
}
func (n *Netplane) hostRouteRun(ctx context.Context, s Session) (r hostRouteRun, err error) {
	_, err = n.DB.GetInWorkspace(ctx, "host_route_run", s.SessionID+":"+s.Capture.GrantedRunID, s.WorkspaceID, &r)
	if err == nil && (r.WorkspaceID != s.WorkspaceID || r.SessionID != s.SessionID || r.DeviceID != s.DeviceID || r.RunID != s.Owner.RunID || r.LeaseID == "" || r.State != "claiming" && r.State != "claimed" && r.State != "retired") {
		err = errors.New("HOST_ROUTE_RUN_OWNER_CHANGED")
	}
	return
}
func (n *Netplane) borrowHostRoute(ctx context.Context, s Session, run string) error {
	n.hostRouteMu.Lock()
	defer n.hostRouteMu.Unlock()
	r, _, err := n.hostRouteRecord(ctx, s)
	if err != nil {
		return err
	}
	if n.HostRoutes == nil {
		return errors.New("HOST_ROUTE_CAPTURE_UNAVAILABLE")
	}
	owner := hostRouteRun{ID: s.SessionID + ":" + run, WorkspaceID: s.WorkspaceID, SessionID: s.SessionID, DeviceID: s.DeviceID, RunID: run, State: "claiming", LeaseID: store.ID("host_route_lease"), Selection: r.Selection}
	var previous hostRouteRun
	rev, readErr := n.DB.GetInWorkspace(ctx, "host_route_run", owner.ID, s.WorkspaceID, &previous)
	if readErr == nil {
		if previous.ID != owner.ID || previous.LeaseID == "" || previous.Selection.OwnerHash != r.Selection.OwnerHash || previous.State != "claiming" && previous.State != "claimed" {
			return errors.New("HOST_ROUTE_RUN_OWNER_CHANGED")
		}
		owner = previous
	} else if !errors.Is(readErr, store.ErrNotFound) {
		return readErr
	} else {
		if err = n.DB.Batch(ctx, []store.Doc{{Kind: "host_route_run", ID: owner.ID, Workspace: s.WorkspaceID, Value: owner, CreateOnly: true}, {Kind: "closure", ID: owner.ID, Workspace: s.WorkspaceID, Value: hostRouteRunResource(owner), CreateOnly: true}}, "network.host_route_borrow_intent", owner.ID, nil); err != nil {
			return err
		}
		rev = 1
	}
	if err = n.HostRoutes.ClaimCaptureLease(ctx, r.Selection, owner.LeaseID); err != nil {
		return err
	}
	if owner.State == "claimed" {
		return nil
	}
	owner.State = "claimed"
	return n.DB.Batch(ctx, []store.Doc{{Kind: "host_route_run", ID: owner.ID, Workspace: s.WorkspaceID, Value: owner, Expected: &rev}}, "network.host_route_borrow_claimed", owner.ID, nil)
}

// PrepareHostRouteRunRebind rotates the borrowed route and its capture lease
// before the NetworkTestSession leaves verifying. The old route is already
// retired by the caller. The Run keeps its original ID while a separate lease
// receipt follows the newly ready route, so no historical lease is rewritten
// and no input can be admitted until FinishNetworkTestRebind commits.
func (n *Netplane) PrepareHostRouteRunRebind(ctx context.Context, workspace, sessionID string, expected contracts.Device) error {
	var s Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &s); err != nil {
		return err
	}
	if !isHostRouteCapture(s) {
		return nil
	}
	if !runRebindOwner(s) || s.Capture.Facts.RebindState != "verifying" ||
		s.DeviceID != expected.DeviceID || expected.ConnectionGeneration == "" ||
		expected.ConnectionGeneration != boundConnectionGeneration(s) {
		return errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	if n.HostRoutes == nil {
		return errors.New("HOST_ROUTE_CAPTURE_UNAVAILABLE")
	}
	n.hostRouteMu.Lock()
	defer n.hostRouteMu.Unlock()
	var r hostRouteRun
	revision, err := n.DB.GetInWorkspace(ctx, "host_route_run", s.SessionID+":"+s.Capture.GrantedRunID, workspace, &r)
	if err != nil {
		return err
	}
	if r.ID != s.SessionID+":"+s.Capture.GrantedRunID || r.WorkspaceID != s.WorkspaceID ||
		r.SessionID != s.SessionID || r.DeviceID != s.DeviceID || r.RunID != s.Owner.RunID ||
		r.LeaseID == "" || r.State != "claimed" && r.State != "claiming" {
		return errors.New("HOST_ROUTE_RUN_OWNER_CHANGED")
	}
	selected, err := n.HostRoutes.SelectCapture(ctx, workspace, s.RouteID, expected)
	if err != nil {
		return err
	}
	if selected.Route.WorkspaceID != s.WorkspaceID || selected.Route.DeviceID != s.DeviceID ||
		selected.Route.RouteID != s.RouteID ||
		selected.Route.ConnectionGeneration != expected.ConnectionGeneration {
		return errors.New("HOST_ROUTE_REBIND_OWNER_CHANGED")
	}
	if selected.Route.RouteID != r.Selection.Route.RouteID || selected.OwnerHash != r.Selection.OwnerHash {
		if err = n.HostRoutes.ReleaseCaptureLease(ctx, r.Selection, r.LeaseID, ""); err != nil {
			return err
		}
		r.Selection, r.LeaseID, r.State = selected, store.ID("host_route_lease"), "claiming"
		var closure contracts.ResourceClosure
		cr, readErr := n.DB.GetInWorkspace(ctx, "closure", r.ID, workspace, &closure)
		if readErr != nil {
			return readErr
		}
		nextClosure := hostRouteRunResource(r)
		if closure.ResourceID != r.ID || closure.Kind != nextClosure.Kind ||
			closure.OwnerScope != nextClosure.OwnerScope || closure.OwnerID != nextClosure.OwnerID ||
			closure.DeviceID != nextClosure.DeviceID || closure.Status != "pending" {
			return errors.New("HOST_ROUTE_RUN_OWNER_CHANGED")
		}
		err = n.DB.Batch(ctx, []store.Doc{
			{Kind: "host_route_run", ID: r.ID, Workspace: workspace, Value: r, Expected: &revision},
			{Kind: "closure", ID: r.ID, Workspace: workspace, Value: nextClosure, Expected: &cr},
		}, "network.host_route_rebind_intent", r.ID, map[string]any{
			"sessionId": r.SessionID, "runId": r.RunID,
			"routeId": r.Selection.Route.RouteID, "ownerHash": r.Selection.OwnerHash,
		})
		if err != nil {
			return err
		}
		revision++
	}
	if err = n.HostRoutes.ClaimCaptureLease(ctx, r.Selection, r.LeaseID); err != nil {
		return err
	}
	if r.State == "claimed" {
		return nil
	}
	r.State = "claimed"
	return n.DB.Batch(ctx, []store.Doc{
		{Kind: "host_route_run", ID: r.ID, Workspace: workspace, Value: r, Expected: &revision},
	}, "network.host_route_rebind_claimed", r.ID, map[string]any{
		"sessionId": r.SessionID, "runId": r.RunID, "leaseId": r.LeaseID,
		"routeId": r.Selection.Route.RouteID, "ownerHash": r.Selection.OwnerHash,
	})
}

// PrepareAttemptSource holds admission closed; the runner owns the original
// terminate input. No proxy endpoint or App attribution is created here.
func (n *Netplane) PrepareAttemptSource(ctx context.Context, w, session, device, run, attempt string, client contracts.NetworkEndpointClient) (lifecycle.SourceClient, bool, error) {
	var s Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", session, w, &s); err != nil {
		return lifecycle.SourceClient{}, false, err
	}
	if !isHostRouteCapture(s) {
		return lifecycle.SourceClient{}, false, nil
	}
	n.hostRouteMu.Lock()
	defer n.hostRouteMu.Unlock()
	if s.Owner.Kind != "run" || s.Owner.RunID != run || s.State != "paused" || s.DeviceID != device || s.Capture.GrantedRunID != run || s.Owner.DefinitionHash != client.DefinitionHash || client.AppID == "" || client.ClientGeneration == "" {
		return lifecycle.SourceClient{}, true, errors.New("HOST_ROUTE_RUN_OWNER_CHANGED")
	}
	lease, err := n.hostRouteRun(ctx, s)
	if err != nil {
		return lifecycle.SourceClient{}, true, err
	}
	old, _, err := n.hostRouteAttempt(ctx, w, attempt)
	if err == nil {
		if old.RunID != run || old.SessionID != session || old.DeviceID != device || old.AppID != client.AppID || old.DefinitionHash != client.DefinitionHash || old.ClientGeneration != client.ClientGeneration || old.State == "closed" || old.State == "unresolved" {
			return old.SourceClient, true, errors.New("HOST_ROUTE_ATTEMPT_OWNER_CHANGED")
		}
		return old.SourceClient, true, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return lifecycle.SourceClient{}, true, err
	}
	clients, err := n.RunSourceClients(ctx, w, run, device)
	if err != nil {
		return lifecycle.SourceClient{}, true, err
	}
	for _, previous := range clients {
		if previous.State != "closed" || previous.ProofRef == "" {
			return lifecycle.SourceClient{}, true, errors.New("NETWORK_PREVIOUS_ATTEMPT_NOT_CLOSED")
		}
	}
	var a contracts.Attempt
	ar, err := n.DB.GetInWorkspace(ctx, "attempt", attempt, w, &a)
	if err != nil {
		return lifecycle.SourceClient{}, true, err
	}
	if a.RunID != run || a.DeviceID != device || a.HoldID != client.ClientGeneration || a.Lifecycle != "running" || a.SealedAt != "" {
		return lifecycle.SourceClient{}, true, errors.New("HOST_ROUTE_ATTEMPT_OWNER_CHANGED")
	}
	source := hostRouteAttempt{SourceClient: lifecycle.SourceClient{SourceID: hostRouteSourceID(attempt), WorkspaceID: w, SessionID: session, DeviceID: device, RunID: run, AttemptID: attempt, AppID: client.AppID, DefinitionHash: client.DefinitionHash, ClientGeneration: client.ClientGeneration, RouteID: lease.Selection.Route.RouteID, RouteOwnerHash: lease.Selection.OwnerHash, AttachmentID: store.ID("host_route_capture"), State: "planned", RetirementStatus: "reserved"}, Selection: lease.Selection, LeaseID: lease.LeaseID}
	resource := lifecycle.SourceClientResource(source.SourceClient)
	ownerGuards, err := n.hostRouteSourceGuards(ctx, source, false)
	if err != nil {
		return source.SourceClient, true, err
	}
	docs := append(append(n.HostRoutes.CaptureLeaseGuards(lease.Selection, lease.LeaseID), ownerGuards...), store.Doc{Kind: "attempt", ID: attempt, Workspace: w, Expected: &ar, ReadOnly: true}, store.Doc{Kind: "host_route_attempt", ID: source.SourceID, Workspace: w, Value: source, CreateOnly: true}, store.Doc{Kind: "closure", ID: source.SourceID, Workspace: w, Value: resource, CreateOnly: true})
	err = n.DB.Batch(ctx, docs, "network.host_route_attempt_planned", source.SourceID, nil)
	return source.SourceClient, true, err
}
func (n *Netplane) ConfirmAttemptSourceClient(ctx context.Context, w, id, inputID string) error {
	n.hostRouteMu.Lock()
	defer n.hostRouteMu.Unlock()
	var r hostRouteAttempt
	rev, err := n.DB.GetInWorkspace(ctx, "host_route_attempt", id, w, &r)
	if err != nil {
		return err
	}
	if r.State != "planned" && r.State != "client_retired" || r.SourceID != id || r.ClientInputID != "" && r.ClientInputID != inputID {
		return errors.New("HOST_ROUTE_CLIENT_OWNER_CHANGED")
	}
	var input contracts.NativeInput
	ir, err := n.DB.GetInWorkspace(ctx, "input", inputID, w, &input)
	if err != nil {
		return err
	}
	payload, _ := input.Payload.(map[string]any)
	if input.OwnerID != r.RunID || input.AttemptID != r.AttemptID || input.DeviceID != r.DeviceID || input.HoldID != r.ClientGeneration || input.Operation != "terminate" || payload["app"] != r.AppID || !contracts.CompletedInput(input) {
		return errors.New("HOST_ROUTE_CLIENT_RETIREMENT_UNCONFIRMED")
	}
	state, err := n.DB.InputState(ctx, r.RunID, r.DeviceID)
	if err != nil {
		return err
	}
	if state.Pending || state.AfterInput != inputID {
		return errors.New("HOST_ROUTE_CLIENT_RETIREMENT_CHANGED")
	}
	var device contracts.Device
	_, err = n.DB.Get(ctx, "device", r.DeviceID, &device)
	if err != nil {
		return err
	}
	var session Session
	sr, err := n.DB.GetInWorkspace(ctx, "network_session", r.SessionID, w, &session)
	if err != nil {
		return err
	}
	if device.HoldID != r.ClientGeneration || device.ActiveInputID != "" || device.Fenced || device.PlatformIdentityRef != r.Selection.Route.PlatformIdentityRef || device.BootIdentity != r.Selection.Route.BootIdentity || device.ConnectionGeneration != r.Selection.Route.ConnectionGeneration || input.SessionID != device.SessionID || input.Epoch != device.Epoch || input.Sequence != strconv.FormatInt(device.NativeSequence, 10) || session.Owner.RunID != r.RunID || session.Capture.GrantedRunID != r.RunID {
		return errors.New("HOST_ROUTE_CLIENT_RETIREMENT_CHANGED")
	}
	ownerGuards, err := n.hostRouteSourceGuards(ctx, r, false)
	if err != nil {
		return err
	}
	r.State, r.ClientInputID, r.ClientProofRef = "client_retired", inputID, "native-input:"+inputID
	docs := append(append(n.HostRoutes.CaptureLeaseGuards(r.Selection, r.LeaseID), ownerGuards...), store.Doc{Kind: "input", ID: inputID, Workspace: w, Expected: &ir, ReadOnly: true}, hostRouteDeviceBarrier(device), store.Doc{Kind: "network_session", ID: session.SessionID, Workspace: w, Expected: &sr, ReadOnly: true}, store.Doc{Kind: "host_route_attempt", ID: id, Workspace: w, Value: r, Expected: &rev})
	return n.DB.Batch(ctx, docs, "network.host_route_client_retired", id, nil)
}
func (n *Netplane) RunSourceClients(ctx context.Context, w, run, device string) ([]lifecycle.SourceClient, error) {
	rows, err := n.DB.List(ctx, "host_route_attempt", w)
	if err != nil {
		return nil, err
	}
	out := []lifecycle.SourceClient{}
	for _, raw := range rows {
		var r hostRouteAttempt
		if err = contracts.DecodeJSON(raw, &r); err != nil {
			return nil, err
		}
		if r.RunID == run && r.DeviceID == device {
			out = append(out, r.SourceClient)
		}
	}
	return out, nil
}
func (n *Netplane) ClaimSourceRetirementInput(ctx context.Context, w, run, device, candidate string) (string, error) {
	n.hostRouteMu.Lock()
	defer n.hostRouteMu.Unlock()
	rows, err := n.RunSourceClients(ctx, w, run, device)
	if err != nil {
		return "", err
	}
	id := candidate
	for _, r := range rows {
		if r.RetirementStatus != "reclaimable" && r.RetirementInputID != "" {
			if id != candidate && id != r.RetirementInputID {
				return "", errors.New("NETWORK_RETIREMENT_INPUT_CONFLICT")
			}
			id = r.RetirementInputID
		}
	}
	if id != candidate && candidate != "" {
		var prior contracts.NativeInput
		_, readErr := n.DB.GetInWorkspace(ctx, "input", id, w, &prior)
		if readErr != nil && !errors.Is(readErr, store.ErrNotFound) {
			return "", readErr
		}
		if contracts.NativeInputUnexecuted(prior) && prior.OwnerID == run && prior.DeviceID == device && prior.Operation == "terminate" {
			id = candidate
		}
	}
	if id == "" {
		return "", errors.New("NETWORK_RETIREMENT_INPUT_REQUIRED")
	}
	docs := []store.Doc{}
	for _, source := range rows {
		if source.RetirementStatus == "reclaimable" {
			continue
		}
		r, rev, err := n.hostRouteAttempt(ctx, w, source.AttemptID)
		if err != nil {
			return "", err
		}
		r.RetirementInputID = id
		docs = append(docs, store.Doc{Kind: "host_route_attempt", ID: r.SourceID, Workspace: w, Value: r, Expected: &rev})
	}
	return id, n.DB.Batch(ctx, docs, "network.source_retirement_input_claimed", run, nil)
}
func (n *Netplane) ReclaimSourceClients(ctx context.Context, w, run, device, inputID string) error {
	n.hostRouteMu.Lock()
	defer n.hostRouteMu.Unlock()
	sources, err := n.RunSourceClients(ctx, w, run, device)
	if err != nil {
		return err
	}
	docs := []store.Doc{}
	for _, source := range sources {
		if source.RetirementStatus == "reclaimable" {
			continue
		}
		r, rev, err := n.hostRouteAttempt(ctx, w, source.AttemptID)
		if err != nil {
			return err
		}
		if r.State != "closed" || r.ProofRef == "" || r.RetirementInputID != inputID {
			return errors.New("HOST_ROUTE_SOURCE_NOT_RETIRED")
		}
		var input contracts.NativeInput
		ir, err := n.DB.GetInWorkspace(ctx, "input", inputID, w, &input)
		if err != nil {
			return err
		}
		payload, _ := input.Payload.(map[string]any)
		if input.OwnerID != run || input.DeviceID != device || input.HoldID != r.ClientGeneration || input.Operation != "terminate" || payload["app"] != r.AppID || !contracts.CompletedInput(input) {
			return errors.New("NETWORK_APP_RETIREMENT_UNCONFIRMED")
		}
		state, e := n.DB.InputState(ctx, run, device)
		if e != nil {
			return e
		}
		if state.Pending || state.AfterInput != inputID {
			return errors.New("NETWORK_APP_RETIREMENT_UNCONFIRMED")
		}
		var current contracts.Device
		_, e = n.DB.Get(ctx, "device", device, &current)
		if e != nil {
			return e
		}
		if current.HoldID != r.ClientGeneration || current.ActiveInputID != "" {
			return errors.New("NETWORK_APP_RETIREMENT_OWNER_CHANGED")
		}
		var hold contracts.Hold
		hr, e := n.DB.GetInWorkspace(ctx, "hold", r.ClientGeneration, w, &hold)
		if e != nil {
			return e
		}
		if hold.OwnerKind != "run" || hold.OwnerID != run || hold.DeviceID != device || hold.State == "released" {
			return errors.New("NETWORK_APP_RETIREMENT_OWNER_CHANGED")
		}
		docs = append(docs, store.DeviceBindingGuard(current), store.Doc{Kind: "hold", ID: hold.HoldID, Workspace: w, Expected: &hr, ReadOnly: true})
		for _, proof := range []struct{ id, kind string }{{r.SourceID, "host_route_attempt"}, {r.AttemptID + ":worker", "worker_context"}, {r.AttemptID + ":operations", "attempt_operations"}} {
			var c contracts.ResourceClosure
			cr, e := n.DB.GetInWorkspace(ctx, "closure", proof.id, w, &c)
			if e != nil || c.OwnerScope != "attempt" || c.OwnerID != r.AttemptID || c.DeviceID != device || c.Kind != proof.kind || c.Status != "closed" || c.ProofRef == "" {
				return errors.New("NETWORK_WORKER_RETIREMENT_UNCONFIRMED")
			}
			docs = append(docs, store.Doc{Kind: "closure", ID: proof.id, Workspace: w, Expected: &cr, ReadOnly: true})
		}
		r.RetirementStatus, r.RetirementProofRef = "reclaimable", "managed-source-client-retired:"+inputID
		docs = append(docs, store.Doc{Kind: "input", ID: inputID, Workspace: w, Expected: &ir, ReadOnly: true}, store.Doc{Kind: "host_route_attempt", ID: r.SourceID, Workspace: w, Value: r, Expected: &rev})
	}
	if len(docs) == 0 {
		return nil
	}
	return n.DB.Batch(ctx, docs, "network.source_clients_retired", run, nil)
}
func (n *Netplane) MarkSourceClientRetirementUnresolved(ctx context.Context, w, run, device string) error {
	n.hostRouteMu.Lock()
	defer n.hostRouteMu.Unlock()
	sources, err := n.RunSourceClients(ctx, w, run, device)
	if err != nil {
		return err
	}
	docs := []store.Doc{}
	for _, source := range sources {
		if source.RetirementStatus == "reclaimable" {
			continue
		}
		r, rev, err := n.hostRouteAttempt(ctx, w, source.AttemptID)
		if err != nil {
			return err
		}
		r.RetirementStatus = "unresolved"
		docs = append(docs, store.Doc{Kind: "host_route_attempt", ID: r.SourceID, Workspace: w, Value: r, Expected: &rev})
	}
	if len(docs) == 0 {
		return nil
	}
	return n.DB.Batch(ctx, docs, "network.source_client_retirement_unresolved", run, nil)
}

func (n *Netplane) closeHostRouteAttempt(ctx context.Context, w, session, device, run, attempt string) (bool, error) {
	r, _, err := n.hostRouteAttempt(ctx, w, attempt)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	if r.SessionID != session || r.DeviceID != device || r.RunID != run {
		return true, errors.New("HOST_ROUTE_ATTEMPT_OWNER_CHANGED")
	}
	if r.State == "closed" && r.ProofRef != "" {
		return true, nil
	}
	n.mu.Lock()
	l := n.listeners[session]
	if l != nil {
		for _, b := range append([]*runtimeBinding{l.current}, l.pending...) {
			if b != nil && b.Info.AttemptID == attempt {
				b.fenceAdmission()
			}
		}
	}
	n.mu.Unlock()
	// The callback rejects the closing record before relay detachment begins.
	n.hostRouteMu.Lock()
	r, rev, err := n.hostRouteAttempt(ctx, w, attempt)
	if err == nil && r.State == "closed" && r.ProofRef != "" {
		n.hostRouteMu.Unlock()
		return true, nil
	}
	if err == nil {
		r.State = "closing"
		err = n.DB.Batch(ctx, []store.Doc{{Kind: "host_route_attempt", ID: r.SourceID, Workspace: w, Value: r, Expected: &rev}}, "network.host_route_attempt_closing", r.SourceID, nil)
	}
	n.hostRouteMu.Unlock()
	if err != nil {
		return true, err
	}
	var capture hostRouteCapture
	_, readErr := n.DB.GetInWorkspace(ctx, "host_route_capture", r.AttachmentID, w, &capture)
	if readErr == nil {
		var s Session
		if _, err = n.DB.GetInWorkspace(ctx, "network_session", session, w, &s); err == nil {
			s.Capture.Facts.HostRouteAttachmentID = r.AttachmentID
			err = n.closeHostRouteCapture(ctx, s)
		}
	} else if errors.Is(readErr, store.ErrNotFound) {
		err = n.HostRoutes.DetachCapture(ctx, r.Selection, r.AttachmentID)
	} else {
		err = readErr
	}
	if err == nil && l != nil {
		_, err = n.closeSelectedBindings(ctx, l, run, func(b *runtimeBinding) bool { return b != nil && b.Info.AttemptID == attempt })
	}
	if err != nil {
		return true, &attemptCaptureClosureUnconfirmed{cause: err}
	}
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	n.hostRouteMu.Lock()
	defer n.hostRouteMu.Unlock()
	r, rev, err = n.hostRouteAttempt(persist, w, attempt)
	if err != nil {
		return true, err
	}
	r.State, r.ProofRef = "closed", "host-route-attempt-producers-retired:"+r.SourceID+":"+r.RouteOwnerHash
	c := lifecycle.SourceClientResource(r.SourceClient)
	c.Status, c.ProofRef = "closed", r.ProofRef
	err = n.DB.Batch(persist, []store.Doc{{Kind: "host_route_attempt", ID: r.SourceID, Workspace: w, Value: r, Expected: &rev}, {Kind: "closure", ID: r.SourceID, Workspace: w, Value: c}}, "network.host_route_attempt_closed", r.SourceID, nil)
	return true, err
}

func (n *Netplane) hostRouteDefinitionAdmission(ctx context.Context, s Session) error {
	if !hostRouteGranted(s) || s.Capture.Scope.Authority.Kind != "definition" {
		return errors.New("NETWORK_CAPTURE_RUN_AUTHORIZATION_REQUIRED")
	}
	r, _, err := n.hostRouteRecord(ctx, s)
	if err != nil {
		return err
	}
	if r.State != "planned" && r.State != "closed" {
		return errors.New("HOST_ROUTE_CAPTURE_RECONCILIATION_REQUIRED")
	}
	for _, guard := range n.HostRoutes.CaptureGuards(r.Selection) {
		var raw json.RawMessage
		if _, err = n.DB.GetInWorkspace(ctx, guard.Kind, guard.ID, guard.Workspace, &raw); err != nil {
			return err
		}
		if guard.Check != nil {
			if err = guard.Check(raw); err != nil {
				return err
			}
		}
	}
	return nil
}
func (n *Netplane) activateHostRouteRun(ctx context.Context, w, device, run, session, attempt string, client contracts.NetworkEndpointClient, scope string, rules []Rule, environment contracts.NetworkEnvironment) (contracts.Binding, error) {
	r, _, err := n.hostRouteAttempt(ctx, w, attempt)
	if err != nil {
		return contracts.Binding{}, err
	}
	if r.SessionID != session || r.DeviceID != device || r.RunID != run || r.AppID != client.AppID || r.DefinitionHash != client.DefinitionHash || r.ClientGeneration != client.ClientGeneration || r.ClientInputID == "" || r.ClientProofRef == "" {
		return contracts.Binding{}, errors.New("HOST_ROUTE_CLIENT_RETIREMENT_UNCONFIRMED")
	}
	env, err := compileNetworkEnvironment(environment)
	if err != nil {
		return contracts.Binding{}, err
	}
	if err = ValidateRules(ctx, rules); err != nil {
		return contracts.Binding{}, err
	}
	for _, rule := range rules {
		if rule.State != nil && scope == "" {
			return contracts.Binding{}, errors.New("NETWORK_STATE_SCOPE_REQUIRED")
		}
	}
	origin, _ := json.Marshal([]string{"definition", client.DefinitionHash, "scope", scope})
	saved, err := n.materializeRules(ctx, w, string(origin), rules)
	if err != nil {
		return contracts.Binding{}, err
	}
	if r.BindingID != "" {
		n.mu.Lock()
		l := n.listeners[session]
		var info contracts.Binding
		if listenerLive(l) && l.current != nil && l.current.Info.BindingID == r.BindingID && l.current.Info.RuleRevision == saved.Revision && l.current.Info.ScopeHash == contracts.NetworkBindingScopeHash(rulesHash(rules), &env.value) {
			info = l.current.Info
		}
		n.mu.Unlock()
		if info.BindingID == "" {
			return info, errors.New("HOST_ROUTE_ATTEMPT_PROGRAM_CHANGED")
		}
		return info, n.startHostRouteAttempt(ctx, w, info)
	}
	if r.State != "client_retired" {
		return contracts.Binding{}, errors.New("HOST_ROUTE_CLIENT_RETIREMENT_UNCONFIRMED")
	}
	var sourceSession Session
	if _, err = n.DB.GetInWorkspace(ctx, "network_session", session, w, &sourceSession); err != nil {
		return contracts.Binding{}, err
	}
	if !hostRouteGranted(sourceSession) || sourceSession.Capture.GrantedRunID != run || sourceSession.Owner.RunID != run {
		return contracts.Binding{}, errors.New("NETWORK_CAPTURE_RUN_SCOPE_CHANGED")
	}
	info, err := n.activate(ctx, w, device, run, "run", session, attempt, saved.Revision, rules, nil, func(binding contracts.Binding) ([]store.Doc, error) {
		current, rev, e := n.hostRouteAttempt(ctx, w, attempt)
		if e != nil {
			return nil, e
		}
		if current.State != "client_retired" || current.ClientInputID != r.ClientInputID {
			return nil, errors.New("HOST_ROUTE_CLIENT_RETIREMENT_CHANGED")
		}
		inputState, e := n.DB.InputState(ctx, run, device)
		if e != nil {
			return nil, e
		}
		if inputState.Pending || inputState.AfterInput != current.ClientInputID {
			return nil, errors.New("HOST_ROUTE_CLIENT_RETIREMENT_CHANGED")
		}
		ownerGuards, e := n.hostRouteSourceGuards(ctx, current, false)
		if e != nil {
			return nil, e
		}
		current.BindingID, current.State = binding.BindingID, "activating"
		return append(append(n.HostRoutes.CaptureLeaseGuards(current.Selection, current.LeaseID), ownerGuards...), store.Doc{Kind: "host_route_attempt", ID: current.SourceID, Workspace: w, Value: current, Expected: &rev}), nil
	}, nil, env)
	if err != nil {
		return info, err
	}
	return info, n.startHostRouteAttempt(ctx, w, info)
}
func (n *Netplane) startHostRouteAttempt(ctx context.Context, w string, binding contracts.Binding) error {
	n.hostRouteMu.Lock()
	defer n.hostRouteMu.Unlock()
	source, rev, err := n.hostRouteAttempt(ctx, w, binding.AttemptID)
	if err != nil {
		return err
	}
	if source.BindingID != binding.BindingID || source.RunID != binding.OwnerID || source.State != "activating" && source.State != "active" {
		return errors.New("HOST_ROUTE_ATTEMPT_OWNER_CHANGED")
	}
	if source.State == "active" {
		return n.HostRoutes.CaptureAttached(ctx, source.Selection, source.AttachmentID)
	}
	var s Session
	sr, err := n.DB.GetInWorkspace(ctx, "network_session", binding.SessionID, w, &s)
	if err != nil {
		return err
	}
	if !hostRouteGranted(s) || s.Owner.RunID != source.RunID || s.State != "paused" {
		return errors.New("HOST_ROUTE_RUN_OWNER_CHANGED")
	}
	capture := hostRouteCapture{ID: source.AttachmentID, WorkspaceID: w, SessionID: s.SessionID, PreparedGeneration: s.Generation, ScopeHash: s.Capture.ScopeHash, Selection: source.Selection, LeaseID: source.LeaseID, RunID: source.RunID, AttemptID: source.AttemptID, BindingID: binding.BindingID, State: "attaching"}
	var prior hostRouteCapture
	_, captureErr := n.DB.GetInWorkspace(ctx, "host_route_capture", capture.ID, w, &prior)
	if errors.Is(captureErr, store.ErrNotFound) {
		s.Capture.Facts.HostRouteAttachmentID = capture.ID
		s.Capture.Facts.ResourceIDs = append(s.Capture.Facts.ResourceIDs, capture.ID)
		s.Capture.Facts.TrafficVerified = false
		s.Capture.Facts.ProxyVerified = false
		s.Capture.State = "ready"
		docs := append(n.HostRoutes.CaptureLeaseGuards(source.Selection, source.LeaseID), store.Doc{Kind: "host_route_capture", ID: capture.ID, Workspace: w, Value: capture, CreateOnly: true}, store.Doc{Kind: "closure", ID: capture.ID, Workspace: w, Value: hostRouteResource(capture), CreateOnly: true}, store.Doc{Kind: "network_session", ID: s.SessionID, Workspace: w, Value: s, Expected: &sr})
		docs = append(docs, captureRootSourceDoc(s, binding, capture.ID, capture.PreparedGeneration, store.NetworkSourceHostRoute))
		if err = n.DB.Batch(ctx, docs, "network.host_route_attempt_attach_intent", source.SourceID, nil); err != nil {
			return err
		}
		n.mu.Lock()
		if l := n.listeners[s.SessionID]; l != nil {
			l.session = s
		}
		n.mu.Unlock()
	} else if captureErr != nil {
		return captureErr
	} else if prior.State != "attaching" || prior.BindingID != binding.BindingID {
		return errors.New("HOST_ROUTE_ATTEMPT_OWNER_CHANGED")
	}
	if err = n.HostRoutes.AttachLeasedCapture(ctx, source.Selection, source.LeaseID, source.AttachmentID, func(c devicehostroute.CaptureConnection) (devicehostroute.CaptureStream, error) {
		return n.acceptHostRouteCapture(capture, c)
	}); err != nil {
		return err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	l := n.listeners[s.SessionID]
	var current Session
	sr, err = n.DB.GetInWorkspace(ctx, "network_session", s.SessionID, w, &current)
	if err != nil {
		return err
	}
	source, rev, err = n.hostRouteAttempt(ctx, w, binding.AttemptID)
	if err != nil {
		return err
	}
	cr, err := n.DB.GetInWorkspace(ctx, "host_route_capture", capture.ID, w, &capture)
	if err != nil {
		return err
	}
	if !listenerLive(l) || l.current == nil || l.current.Info.BindingID != binding.BindingID || source.State != "activating" || current.Owner.RunID != source.RunID || current.Capture.Facts.HostRouteAttachmentID != capture.ID {
		return errors.New("HOST_ROUTE_ATTEMPT_OWNER_CHANGED")
	}
	source.State, capture.State = "active", "active"
	current.Capture.State = "active"
	current.Capture.Facts.ConfiguredScope = current.Capture.Scope.Requested
	docs := append(n.HostRoutes.CaptureLeaseGuards(source.Selection, source.LeaseID), store.Doc{Kind: "host_route_attempt", ID: source.SourceID, Workspace: w, Value: source, Expected: &rev}, store.Doc{Kind: "host_route_capture", ID: capture.ID, Workspace: w, Value: capture, Expected: &cr}, store.Doc{Kind: "network_session", ID: current.SessionID, Workspace: w, Value: current, Expected: &sr})
	if err = n.DB.Batch(ctx, docs, "network.host_route_attempt_active", source.SourceID, map[string]any{"bindingId": binding.BindingID, "attachmentId": capture.ID, "newConnectionsOnly": true}); err == nil {
		l.session = current
	}
	return err
}
func (n *Netplane) syncHostRouteAttempt(ctx context.Context, w string, binding contracts.Binding, source hostRouteAttempt) error {
	if source.State != "active" || source.BindingID != binding.BindingID || source.RunID != binding.OwnerID || source.AttemptID != binding.AttemptID || source.DeviceID != binding.DeviceID {
		return errors.New("HOST_ROUTE_ATTEMPT_OWNER_CHANGED")
	}
	if err := n.HostRoutes.CaptureAttached(ctx, source.Selection, source.AttachmentID); err != nil {
		return err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	l := n.listeners[source.SessionID]
	if !listenerLive(l) || l.current == nil || l.current.Info.BindingID != binding.BindingID || !l.current.Info.Ready || l.current.Info.State != "active" || l.session.Owner.RunID != source.RunID {
		return errors.New("HOST_ROUTE_ATTEMPT_OWNER_CHANGED")
	}
	return nil
}

func (n *Netplane) resumeHostRouteRun(ctx context.Context, w string, expected Session) (Session, error) {
	var s Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", expected.SessionID, w, &s); err != nil {
		return s, err
	}
	if !sameSessionControl(s, expected) || s.Owner.Kind != "run" || s.State != "paused" {
		return s, store.ErrConflict
	}
	sources, err := n.RunSourceClients(ctx, w, s.Owner.RunID, s.DeviceID)
	if err != nil {
		return s, err
	}
	for _, source := range sources {
		if source.State != "closed" || source.RetirementStatus != "reclaimable" || source.RetirementProofRef == "" {
			return s, errors.New("HOST_ROUTE_CLIENT_RETIREMENT_UNCONFIRMED")
		}
	}
	lease, err := n.hostRouteRun(ctx, s)
	if err != nil {
		return s, err
	}
	n.mu.Lock()
	l := n.listeners[s.SessionID]
	live := listenerLive(l)
	n.mu.Unlock()
	if !live {
		return n.resumeRetiredHostRouteRun(ctx, s, lease)
	}
	if n.HostRoutes == nil {
		return s, errors.New("HOST_ROUTE_CAPTURE_UNAVAILABLE")
	}
	route, err := n.HostRoutes.Get(ctx, w, lease.Selection.Route.RouteID)
	if err != nil {
		return s, err
	}
	if route.State == "closed" {
		// The original carrier and relay have independent retirement proof.
		// A retained local listener cannot restore that capture lifetime.
		return n.resumeRetiredHostRouteRun(ctx, s, lease)
	}
	if err = n.closeHostRouteCapture(ctx, s); err != nil {
		return s, err
	}
	manual := s.Handover.ManualCapture
	restore := manual.Scope.Requested.Kind == "host-route" && manual.Scope.Authority.Kind == "manual" && manual.Scope.Authority.PrincipalID == sessionPrincipal(s) && manual.ScopeHash == captureHash(manual.Scope) && manual.Grant.ScopeHash == manual.ScopeHash && captureHash(manual.Grant.Scope) == manual.ScopeHash && manual.Grant.ApprovedBy == sessionPrincipal(s) && manual.Scope.Requested.HostRouteID == lease.Selection.Route.RouteID
	var principal authz.Principal
	pr, err := n.DB.Get(ctx, "principal", sessionPrincipal(s), &principal)
	if err != nil {
		return s, err
	}
	if principal.Revoked {
		restore = false
	}
	if principal.ExpiresAt != "" {
		expiry, e := time.Parse(time.RFC3339Nano, principal.ExpiresAt)
		if e != nil {
			return s, e
		}
		if !time.Now().Before(expiry) {
			restore = false
		}
	}
	var device contracts.Device
	_, err = n.DB.Get(ctx, "device", s.DeviceID, &device)
	if err != nil {
		return s, err
	}
	if route.PlatformIdentityRef != device.PlatformIdentityRef || route.DebugTarget != device.DebugTarget ||
		route.BootIdentity != device.BootIdentity || route.ConnectionGeneration != device.ConnectionGeneration {
		// The original Run finished draining its producers. Retire the old
		// mapping and release that lease instead of publishing a manual
		// binding on a carrier generation that can no longer be admitted.
		if _, err = n.HostRoutes.Close(ctx, w, route.RouteID); err != nil {
			return s, err
		}
		return n.resumeRetiredHostRouteRun(ctx, s, lease)
	}
	if manual.Scope.DeviceIdentity != device.PlatformIdentityRef || manual.Scope.BootIdentity != device.BootIdentity || boundConnectionGeneration(s) != device.ConnectionGeneration {
		restore = false
	}
	next := s
	next.State = "active"
	next.Owner = contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: sessionPrincipal(s)}
	next.Handover.DefinitionCapture = s.Handover.DefinitionCapture
	next.Handover.DefinitionCapture.GrantedRunID = ""
	next.Capture.GrantedRunID = ""
	next.Capture.State = "closed"
	next.Capture.Facts.ConfiguredScope = contracts.NetworkCaptureScope{}
	next.Capture.Facts.TrafficVerified = false
	var capture hostRouteCapture
	if restore {
		next.Capture = manual
		// The restored manual source serves the carrier this Session was last
		// rebound to; it never falls back to the frozen manual scope generation.
		next.Capture.Facts.ConnectionGeneration = s.Capture.Facts.ConnectionGeneration
		next.Capture.Facts.RebindState = ""
		next.Capture.Facts.RebindErrorCode = ""
		next.Capture.GrantedRunID = ""
		next.Capture.State = "authorization_required"
		next.Capture.Facts.TrafficVerified = false
		next.Capture.Facts.ProxyVerified = false
		next.Capture.Facts.ConfiguredScope = contracts.NetworkCaptureScope{}
		next.Capture.Facts.EvidenceRefs = []string{lease.Selection.Route.ProofRef}
		capture = hostRouteCapture{ID: store.ID("host_route_capture"), WorkspaceID: w, SessionID: s.SessionID, PreparedGeneration: s.Generation, ScopeHash: manual.ScopeHash, Selection: lease.Selection, LeaseID: lease.LeaseID, State: "planned"}
		next.Capture.Facts.HostRouteAttachmentID = capture.ID
		next.Capture.Facts.ResourceIDs = []string{capture.ID}
	}
	_, err = n.activate(ctx, w, s.DeviceID, s.SessionID, "manual", s.SessionID, s.Generation, s.RuleRevision, s.Rules, &s, func(binding contracts.Binding) ([]store.Doc, error) {
		var current Session
		rev, e := n.DB.GetInWorkspace(ctx, "network_session", s.SessionID, w, &current)
		if e != nil {
			return nil, e
		}
		if !sameSessionControl(current, s) {
			return nil, store.ErrConflict
		}
		next.BindingID = binding.BindingID
		next.MockSetID, next.MockRevision = binding.MockSetID, binding.MockRevision
		next.RuleRevision, next.MockStates = binding.RuleRevision, binding.MockStates
		docs := append(n.HostRoutes.CaptureLeaseGuards(lease.Selection, lease.LeaseID), store.Doc{Kind: "network_session", ID: next.SessionID, Workspace: w, Value: next, Expected: &rev}, store.Doc{Kind: "principal", ID: principal.ID, Expected: &pr, ReadOnly: true}, store.DeviceBindingGuard(device))
		if restore {
			docs = append(docs, store.Doc{Kind: "host_route_capture", ID: capture.ID, Workspace: w, Value: capture, CreateOnly: true}, store.Doc{Kind: "closure", ID: capture.ID, Workspace: w, Value: hostRouteResource(capture), CreateOnly: true})
		}
		return docs, nil
	}, nil, &networkEnvironment{})
	if err != nil {
		return s, err
	}
	if restore {
		next, err = n.activateHostRouteCapture(ctx, next)
		if err != nil {
			return next, err
		}
	}
	manualID := ""
	if restore {
		manualID = capture.ID
	}
	if err = n.HostRoutes.ReleaseCaptureLease(ctx, lease.Selection, lease.LeaseID, manualID); err != nil {
		rollback := next
		rollback.State = "paused"
		rollback.Owner = s.Owner
		rollback.Capture.GrantedRunID = s.Owner.RunID
		_, rollbackErr := n.saveCaptureTransition(ctx, next, rollback, "network.host_route_return_unconfirmed")
		return rollback, errors.Join(err, rollbackErr)
	}
	var stored hostRouteRun
	rev, err := n.DB.GetInWorkspace(ctx, "host_route_run", lease.ID, w, &stored)
	if err != nil {
		return next, err
	}
	stored.State = "returned"
	err = n.DB.Batch(ctx, []store.Doc{{Kind: "host_route_run", ID: stored.ID, Workspace: w, Value: stored, Expected: &rev}}, "network.host_route_manual_returned", stored.ID, map[string]any{"manualCaptureRestored": restore, "attachmentId": manualID})
	return next, err
}

func hostRouteRunResource(r hostRouteRun) contracts.ResourceClosure {
	return contracts.ResourceClosure{ResourceID: r.ID, Kind: "host_route_handover", OwnerScope: "run", OwnerID: r.RunID, DeviceID: r.DeviceID, Critical: true, RequiredForVerdict: true, Status: "pending", Metadata: map[string]any{"sessionId": r.SessionID, "leaseId": r.LeaseID, "routeId": r.Selection.Route.RouteID}}
}
func (n *Netplane) closeHostRouteRunProducers(ctx context.Context, w, session, device, run string) error {
	var r hostRouteRun
	rev, err := n.DB.GetInWorkspace(ctx, "host_route_run", session+":"+run, w, &r)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if r.ID != session+":"+run || r.WorkspaceID != w || r.SessionID != session || r.DeviceID != device || r.RunID != run || r.State != "claimed" && r.State != "retired" {
		return errors.New("HOST_ROUTE_RUN_OWNER_CHANGED")
	}
	if r.State == "retired" {
		// This receipt was published only after the original lease was idle and
		// all source producers closed. Recheck that independent proof rather
		// than asking a replacement Engine to find the retired live relay.
		docs, err := n.closedHostRouteResource(ctx, w, hostRouteRunResource(r), "host-route-run-producers-retired:"+r.ID+":"+r.Selection.OwnerHash)
		if err != nil {
			return err
		}
		docs = append(docs, store.Doc{Kind: "host_route_run", ID: r.ID, Workspace: w, Expected: &rev, ReadOnly: true})
		return n.DB.Batch(ctx, docs, "", r.ID, nil)
	}
	if err = n.HostRoutes.CaptureLeaseIdle(ctx, r.Selection, r.LeaseID); err != nil {
		return err
	}
	sources, err := n.RunSourceClients(ctx, w, run, device)
	if err != nil {
		return err
	}
	docs := []store.Doc{}
	for _, source := range sources {
		var current hostRouteAttempt
		sr, e := n.DB.GetInWorkspace(ctx, "host_route_attempt", source.SourceID, w, &current)
		if e != nil || current.State != "closed" || current.ProofRef == "" {
			return errors.New("HOST_ROUTE_SOURCE_NOT_RETIRED")
		}
		docs = append(docs, store.Doc{Kind: "host_route_attempt", ID: source.SourceID, Workspace: w, Expected: &sr, ReadOnly: true})
	}
	c := hostRouteRunResource(r)
	c.Status, c.ProofRef = "closed", "host-route-run-producers-retired:"+r.ID+":"+r.Selection.OwnerHash
	r.State = "retired"
	docs = append(docs, store.Doc{Kind: "host_route_run", ID: r.ID, Workspace: w, Value: r, Expected: &rev}, store.Doc{Kind: "closure", ID: r.ID, Workspace: w, Value: c})
	return n.DB.Batch(ctx, docs, "network.host_route_run_producers_retired", r.ID, nil)
}
func (n *Netplane) rollbackHostRouteBorrow(ctx context.Context, s Session, run string) error {
	var owner hostRouteRun
	rev, err := n.DB.GetInWorkspace(ctx, "host_route_run", s.SessionID+":"+run, s.WorkspaceID, &owner)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	var current Session
	_, err = n.DB.GetInWorkspace(ctx, "network_session", s.SessionID, s.WorkspaceID, &current)
	if err != nil {
		return err
	}
	if current.Owner.Kind != "manual" || current.Capture.ScopeHash != s.Capture.ScopeHash {
		return errors.New("HOST_ROUTE_RUN_OWNER_CHANGED")
	}
	if err = n.HostRoutes.ReleaseCaptureLease(ctx, owner.Selection, owner.LeaseID, ""); err != nil {
		return err
	}
	owner.State = "returned"
	c := hostRouteRunResource(owner)
	c.Status, c.ProofRef = "closed", "host-route-borrow-not-transferred:"+owner.ID+":"+owner.Selection.OwnerHash
	return n.DB.Batch(ctx, []store.Doc{{Kind: "host_route_run", ID: owner.ID, Workspace: s.WorkspaceID, Value: owner, Expected: &rev}, {Kind: "closure", ID: owner.ID, Workspace: s.WorkspaceID, Value: c}}, "network.host_route_borrow_returned", owner.ID, nil)
}

// All independently owned records join the same admission transaction. A live
// relay or an earlier device read cannot grant a replaced/cancelled run a socket.
func (n *Netplane) hostRouteSourceGuards(ctx context.Context, r hostRouteAttempt, bound bool) ([]store.Doc, error) {
	var s Session
	sr, err := n.DB.GetInWorkspace(ctx, "network_session", r.SessionID, r.WorkspaceID, &s)
	if err != nil {
		return nil, err
	}
	var run contracts.Run
	_, err = n.DB.GetInWorkspace(ctx, "run", r.RunID, r.WorkspaceID, &run)
	if err != nil {
		return nil, err
	}
	var hold contracts.Hold
	hr, err := n.DB.GetInWorkspace(ctx, "hold", r.ClientGeneration, r.WorkspaceID, &hold)
	if err != nil {
		return nil, err
	}
	var device contracts.Device
	_, err = n.DB.Get(ctx, "device", r.DeviceID, &device)
	if err != nil {
		return nil, err
	}
	var attempt contracts.Attempt
	ar, err := n.DB.GetInWorkspace(ctx, "attempt", r.AttemptID, r.WorkspaceID, &attempt)
	if err != nil {
		return nil, err
	}
	if s.Owner.Kind != "run" || s.Owner.RunID != r.RunID || s.Capture.GrantedRunID != r.RunID || s.State != "paused" || !hostRouteGranted(s) || s.Capture.Scope.Authority.DefinitionHash != r.DefinitionHash || s.Capture.Scope.Requested.HostRouteID != r.RouteID || run.DefinitionHash != r.DefinitionHash || run.NetworkSessions[r.DeviceID] != r.SessionID || run.CancelRequested || slices.Contains(run.CancelledDeviceIDs, r.DeviceID) || hold.OwnerKind != "run" || hold.OwnerID != r.RunID || hold.DeviceID != r.DeviceID || hold.State != "active" || device.HoldID != hold.HoldID || device.Epoch != hold.Epoch || device.Fenced || device.PlatformIdentityRef != r.Selection.Route.PlatformIdentityRef || device.BootIdentity != r.Selection.Route.BootIdentity || device.ConnectionGeneration != r.Selection.Route.ConnectionGeneration || attempt.RunID != r.RunID || attempt.DeviceID != r.DeviceID || attempt.HoldID != hold.HoldID || attempt.Lifecycle != "running" || attempt.SealedAt != "" || bound && attempt.BindingID != r.BindingID {
		return nil, errors.New("HOST_ROUTE_ATTEMPT_OWNER_CHANGED")
	}
	var principal authz.Principal
	pr, err := n.DB.Get(ctx, "principal", s.Capture.Grant.ApprovedBy, &principal)
	if err != nil {
		return nil, err
	}
	if principal.Revoked {
		return nil, errors.New("NETWORK_CAPTURE_SCOPE_APPROVAL_REQUIRED")
	}
	if principal.ExpiresAt != "" {
		expiry, e := time.Parse(time.RFC3339Nano, principal.ExpiresAt)
		if e != nil {
			return nil, e
		}
		if !time.Now().Before(expiry) {
			return nil, errors.New("NETWORK_CAPTURE_SCOPE_APPROVAL_REQUIRED")
		}
	}
	// Other devices advance this Run while a prepared source is confirmed.
	// Check its ownership in the write transaction, independently of progress.
	runGuard := store.Doc{Kind: "run", ID: r.RunID, Workspace: r.WorkspaceID, ReadOnly: true, Check: func(raw json.RawMessage) error {
		var current contracts.Run
		if err := contracts.DecodeJSON(raw, &current); err != nil {
			return err
		}
		if current.RunID != r.RunID || current.DefinitionHash != r.DefinitionHash || current.NetworkSessions[r.DeviceID] != r.SessionID || current.CancelRequested || slices.Contains(current.CancelledDeviceIDs, r.DeviceID) {
			return errors.New("HOST_ROUTE_ATTEMPT_OWNER_CHANGED")
		}
		return nil
	}}
	if bound {
		// Socket admission overlaps ordinary input settlement and Run progress.
		// Their document revisions are not ownership: recheck the same owner
		// facts against current bodies in the admission write transaction.
		return []store.Doc{
			{Kind: "network_session", ID: s.SessionID, Workspace: r.WorkspaceID, ReadOnly: true, Check: func(raw json.RawMessage) error {
				var current Session
				if err := contracts.DecodeJSON(raw, &current); err != nil {
					return err
				}
				if current.SessionID != r.SessionID || current.Owner.Kind != "run" || current.Owner.RunID != r.RunID || current.Capture.GrantedRunID != r.RunID || current.State != "paused" || !hostRouteGranted(current) || current.Capture.ScopeHash != s.Capture.ScopeHash || current.Capture.Grant.ApprovedBy != principal.ID || current.Capture.Scope.Authority.DefinitionHash != r.DefinitionHash || current.Capture.Scope.Requested.HostRouteID != r.RouteID {
					return errors.New("HOST_ROUTE_ATTEMPT_OWNER_CHANGED")
				}
				return nil
			}},
			runGuard,
			{Kind: "hold", ID: r.ClientGeneration, Workspace: r.WorkspaceID, ReadOnly: true, Check: func(raw json.RawMessage) error {
				var current contracts.Hold
				if err := contracts.DecodeJSON(raw, &current); err != nil {
					return err
				}
				if current.HoldID != r.ClientGeneration || current.OwnerKind != "run" || current.OwnerID != r.RunID || current.DeviceID != r.DeviceID || current.Epoch != hold.Epoch || current.State != "active" {
					return errors.New("HOST_ROUTE_ATTEMPT_OWNER_CHANGED")
				}
				return nil
			}},
			{Kind: "device", ID: r.DeviceID, ReadOnly: true, Check: func(raw json.RawMessage) error {
				var current contracts.Device
				if err := contracts.DecodeJSON(raw, &current); err != nil {
					return err
				}
				if current.DeviceID != r.DeviceID || current.HoldID != r.ClientGeneration || current.Epoch != hold.Epoch || current.Fenced || current.PlatformIdentityRef != r.Selection.Route.PlatformIdentityRef || current.BootIdentity != r.Selection.Route.BootIdentity || current.ConnectionGeneration != r.Selection.Route.ConnectionGeneration {
					return errors.New("HOST_ROUTE_ATTEMPT_OWNER_CHANGED")
				}
				return nil
			}},
			{Kind: "attempt", ID: r.AttemptID, Workspace: r.WorkspaceID, ReadOnly: true, Check: func(raw json.RawMessage) error {
				var current contracts.Attempt
				if err := contracts.DecodeJSON(raw, &current); err != nil {
					return err
				}
				if current.AttemptID != r.AttemptID || current.RunID != r.RunID || current.DeviceID != r.DeviceID || current.HoldID != r.ClientGeneration || current.Lifecycle != "running" || current.SealedAt != "" || current.BindingID != r.BindingID {
					return errors.New("HOST_ROUTE_ATTEMPT_OWNER_CHANGED")
				}
				return nil
			}},
			{Kind: "principal", ID: principal.ID, ReadOnly: true, Check: func(raw json.RawMessage) error {
				var current authz.Principal
				if err := contracts.DecodeJSON(raw, &current); err != nil {
					return err
				}
				if current.ID != principal.ID || current.Revoked || current.ExpiresAt != principal.ExpiresAt {
					return errors.New("NETWORK_CAPTURE_SCOPE_APPROVAL_REQUIRED")
				}
				return nil
			}},
		}, nil
	}
	return []store.Doc{{Kind: "network_session", ID: s.SessionID, Workspace: r.WorkspaceID, Expected: &sr, ReadOnly: true}, runGuard, {Kind: "hold", ID: hold.HoldID, Workspace: r.WorkspaceID, Expected: &hr, ReadOnly: true}, hostRouteDeviceBarrier(device), {Kind: "attempt", ID: attempt.AttemptID, Workspace: r.WorkspaceID, Expected: &ar, ReadOnly: true}, {Kind: "principal", ID: principal.ID, Expected: &pr, ReadOnly: true}}, nil
}

// Source preparation needs the same execution generation and input barrier,
// not the revision of independently refreshed inventory or control facts.
// Check those execution facts in the confirmation/admission write transaction;
// the sequence also detects an intervening input that has already settled.
func hostRouteDeviceBarrier(expected contracts.Device) store.Doc {
	return store.Doc{Kind: "device", ID: expected.DeviceID, ReadOnly: true, Check: func(raw json.RawMessage) error {
		var current contracts.Device
		if err := contracts.DecodeJSON(raw, &current); err != nil {
			return err
		}
		if current.DeviceID != expected.DeviceID || current.Platform != expected.Platform || current.Kind != expected.Kind || current.PlatformIdentityRef != expected.PlatformIdentityRef || current.DebugTarget != expected.DebugTarget || current.BootIdentity != expected.BootIdentity || current.ConnectionGeneration != expected.ConnectionGeneration || current.PreparationID != expected.PreparationID || current.SessionID != expected.SessionID || current.HoldID != expected.HoldID || current.Epoch != expected.Epoch || current.NativeSequence != expected.NativeSequence || current.ActiveInputID != expected.ActiveInputID || current.Fenced {
			return errors.New("HOST_ROUTE_CLIENT_RETIREMENT_CHANGED")
		}
		return nil
	}}
}

func (n *Netplane) interruptHostRouteAttempts(ctx context.Context) error {
	rows, err := n.DB.List(ctx, "host_route_attempt", "")
	if err != nil {
		return err
	}
	for _, raw := range rows {
		var r hostRouteAttempt
		if err = contracts.DecodeJSON(raw, &r); err != nil {
			return err
		}
		if r.State == "closed" && r.ProofRef != "" {
			continue
		}
		rev, err := n.DB.GetInWorkspace(ctx, "host_route_attempt", r.SourceID, r.WorkspaceID, &r)
		if err != nil {
			return err
		}
		r.State = "unresolved"
		c := lifecycle.SourceClientResource(r.SourceClient)
		c.Status, c.Reason = "unresolved", "HOST_ROUTE_CAPTURE_HOST_INTERRUPTED"
		if err = n.DB.Batch(ctx, []store.Doc{{Kind: "host_route_attempt", ID: r.SourceID, Workspace: r.WorkspaceID, Value: r, Expected: &rev}, {Kind: "closure", ID: r.SourceID, Workspace: r.WorkspaceID, Value: c}}, "network.host_route_attempt_interrupted", r.SourceID, nil); err != nil {
			return err
		}
	}
	return nil
}
