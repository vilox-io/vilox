package authority

import (
	"context"
	"crypto/rand"
	"dev.vilox/engine/internal/appsource"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"
)

type iosAgentNativeTurnKey struct{}
type iosAgentClosingKey struct{}
type iosAgentSourceFenceKey struct{}

type iosAgentOwner struct{ PreparationID, SessionID, WorkspaceID string }
type iosAgentOperation struct {
	Request    contracts.IOSAgentControlRequest   `json:"request"`
	Response   *contracts.IOSAgentControlResponse `json:"response,omitempty"`
	ReturnApp  string                             `json:"returnApp"`
	HoldID     string                             `json:"holdId"`
	ReadbackID string                             `json:"readbackId,omitempty"`
}
type iosAgentTool struct {
	Binding    appsource.Binding `json:"binding"`
	Dispatched bool              `json:"dispatched"`
	Result     *appsource.Result `json:"result,omitempty"`
}

func agentCanonical(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var object any
	if err = json.Unmarshal(raw, &object); err != nil {
		return nil, err
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err = enc.Encode(object); err != nil {
		return nil, err
	}
	return []byte(strings.TrimSuffix(b.String(), "\n")), nil
}
func agentHash(v any) (string, error) { raw, err := agentCanonical(v); return digest.Hash(raw), err }
func agentNonce() (string, error) {
	raw := make([]byte, 32)
	_, err := rand.Read(raw)
	return hex.EncodeToString(raw), err
}

// This is the typed subordinate of network.prepare. It never publishes a UI
// preparation/session or clears a UI fence, hold or unresolved native input.
func (a *Authority) PrepareIOSAgentControl(ctx context.Context, workspace, session, principal string) (result contracts.Device, resultErr error) {
	if _, ok := ctx.Deadline(); !ok {
		bounded, cancel := context.WithTimeout(ctx, a.lifecycleSettle)
		defer cancel()
		ctx = bounded
	}
	var network contracts.NetworkSession
	if _, err := a.Store.GetInWorkspace(ctx, "network_session", session, workspace, &network); err != nil {
		return contracts.Device{}, err
	}
	device := network.DeviceID
	lane := a.lane(device)
	lane.Lock()
	d, err := a.Device(ctx, device)
	if err != nil {
		lane.Unlock()
		return d, err
	}
	if d.Platform != "ios" || d.Kind != "physical" || d.ActiveInputID != "" {
		lane.Unlock()
		return d, errors.New("IOS_AGENT_CONTROL_DEVICE_BUSY")
	}
	if d.IosAgentControl.ControlPreparationID != "" && d.IosAgentControl.State == "ready" && d.IosAgentControl.NetworkSessionID == session && d.IosAgentControl.WorkspaceID == workspace {
		lane.Unlock()
		return d, nil
	}
	var retained iosAgentOwner
	ownerRevision, err := a.Store.Get(ctx, "ios_agent_control_owner", device, &retained)
	ownerSlot := store.Doc{Kind: "ios_agent_control_owner", ID: device, CreateOnly: errors.Is(err, store.ErrNotFound)}
	if err == nil && retained != (iosAgentOwner{}) {
		lane.Unlock()
		return d, errors.New("IOS_AGENT_CONTROL_PREPARATION_UNCONFIRMED")
	}
	if err == nil {
		ownerSlot.Expected = &ownerRevision
	} else if !ownerSlot.CreateOnly {
		lane.Unlock()
		return d, err
	}
	var source struct {
		CaptureID string `json:"captureId"`
	}
	if _, e := a.Store.Get(ctx, "ios_packet_capture_owner", device, &source); e == nil && source.CaptureID != "" {
		lane.Unlock()
		return d, errors.New("IOS_AGENT_CONTROL_ORIGINAL_SOURCE_STILL_OWNED")
	} else if e != nil && !errors.Is(e, store.ErrNotFound) {
		lane.Unlock()
		return d, e
	}
	provider, ok := a.providers["ios"].(providers.IOSAgentControlProvider)
	if !ok {
		lane.Unlock()
		return d, errors.New("IOS_AGENT_CONTROL_UNAVAILABLE")
	}
	now := store.Now()
	r := contracts.PreparationRecord{PreparationID: store.ID("prepare"), WorkspaceID: workspace, DeviceID: device, Kind: "agent_control", State: "preparing", BaseDevice: d, CandidateDevice: d, Parameters: map[string]any{"networkSessionId": session}, Resources: []contracts.ResourceClosure{}, Steps: []contracts.PreparationStep{}, Dependencies: []string{}, StudioInstance: a.studioInstance, KeepFenced: true, CreatedAt: now, UpdatedAt: now}
	r, err = provider.PlanIOSAgentControl(ctx, r, principal)
	if err != nil {
		lane.Unlock()
		return d, err
	}
	if err = lifecycle.Validate(r); err != nil {
		lane.Unlock()
		return d, err
	}
	ownerSlot.Value = iosAgentOwner{r.PreparationID, session, workspace}
	docs := []store.Doc{{Kind: "preparation", ID: r.PreparationID, Workspace: workspace, Value: r, CreateOnly: true}, ownerSlot, store.DeviceBindingGuard(d)}
	for _, resource := range r.Resources {
		docs = append(docs, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: workspace, Value: resource, CreateOnly: true})
	}
	err = a.Store.Batch(ctx, docs, "device.agent_control_planned", r.PreparationID, nil)
	lane.Unlock()
	if err != nil {
		return d, err
	}
	hold, temporary, err := a.claimAgentControlHold(ctx, r, principal, false)
	if err != nil {
		return d, err
	}
	preparationSettled := false
	defer func() {
		resultErr = errors.Join(resultErr, a.settleAgentControlHold(context.WithoutCancel(ctx), r, hold, temporary, preparationSettled))
		if preparationSettled && resultErr == nil {
			result, resultErr = a.Device(context.WithoutCancel(ctx), device)
		}
	}()
	releaseNative, err := a.nativeTurn(ctx, r.DeviceID)
	if err != nil {
		return d, err
	}
	defer releaseNative()
	ctx = context.WithValue(ctx, iosAgentNativeTurnKey{}, r.DeviceID)
	// Material creation has no remote effects; its exact bootstrap is frozen
	// before the first owned installer/launch/file-transfer source is admitted.
	r, err = a.agentPreparationStep(ctx, r, 0, func() (map[string]any, error) {
		bootstrap, e := provider.InitializeIOSAgentControl(ctx, r)
		return map[string]any{"iosAgentControlBootstrap": bootstrap, "configurationPreparationId": r.PreparationID}, e
	})
	if err != nil {
		return d, err
	}
	raw, err := json.Marshal(r.BindingProof["iosAgentControlBootstrap"])
	if err != nil {
		return d, err
	}
	var bootstrap contracts.IOSAgentControlBootstrap
	if err = contracts.DecodeJSON(raw, &bootstrap); err != nil {
		return d, err
	}
	material := filepath.Join(providers.Parameter(r, "agentControlProducts"), "vilox-ios-agent-delivery.json")
	if material == "vilox-ios-agent-delivery.json" { // The sole frozen product root is owned by this preparation.
		if rooted, ok := a.providers["ios"].(interface {
			IOSAgentControlMaterial(contracts.PreparationRecord) string
		}); ok {
			material = rooted.IOSAgentControlMaterial(r)
		} else {
			return d, errors.New("IOS_AGENT_CONTROL_MATERIAL_REQUIRED")
		}
	}
	r, err = a.agentPreparationStep(ctx, r, 1, func() (map[string]any, error) {
		if prior := r.BaseDevice.PreparationID; prior != "" {
			var original contracts.PreparationRecord
			if _, e := a.Store.Get(ctx, "preparation", prior, &original); e != nil {
				return nil, e
			}
			proof, e := provider.VerifyProvisionedIOSAgent(ctx, r, original)
			if e != nil {
				return nil, e
			}
			if proof != "" {
				return map[string]any{"iosAgentReusedProvisioning": prior, "iosAgentReusedInventory": proof}, nil
			}
		}
		if e := a.agentToolCall(ctx, r, principal, "install", providers.AppRequest{Action: "ios-agent-control", AppID: "dev.vilox.agent", IOSAgentControl: &providers.IOSAgentControlTool{Stage: "install", ControlPreparationID: r.PreparationID, RequestID: r.PreparationID + ":install", Source: material, SHA256: providers.Parameter(r, "artifactHash")}}); e != nil {
			return nil, e
		}
		var installed iosAgentTool
		if _, e := a.Store.GetInWorkspace(ctx, "ios_agent_control_tool", r.PreparationID+":"+r.PreparationID+":install:install", r.WorkspaceID, &installed); e != nil {
			return nil, e
		}
		if installed.Result == nil || installed.Result.Outcome != "settled_ok" || installed.Result.Proof == "" {
			return nil, errors.New("IOS_AGENT_CONTROL_INSTALL_UNCONFIRMED")
		}
		return map[string]any{"iosAgentInstallation": map[string]any{"preparationId": r.PreparationID, "deviceId": device, "artifactHash": providers.Parameter(r, "artifactHash"), "bundleId": "dev.vilox.agent", "state": "installed", "toolProof": installed.Result.Proof, "observedAt": store.Now()}}, nil
	})
	if err != nil {
		return d, err
	}
	r, err = a.agentPreparationStep(ctx, r, 2, func() (map[string]any, error) {
		if e := a.agentToolCall(ctx, r, principal, "initialize", providers.AppRequest{Action: "ios-agent-control", AppID: "dev.vilox.agent", IOSAgentControl: &providers.IOSAgentControlTool{Stage: "initialize", ControlPreparationID: r.PreparationID, RequestID: r.PreparationID + ":initialize"}}); e != nil {
			return nil, e
		}
		response, e := a.agentMailboxCall(ctx, r, bootstrap, "hello", map[string]any{}, "", nil)
		if e != nil {
			return nil, e
		}
		// The shared response reader validated the hello interface schema before
		// persisting its independent readback and original operation response.
		var hello struct {
			NetworkInterfaces contracts.NativeNetworkInterfaces `json:"networkInterfaces"`
		}
		if e = contracts.DecodeJSON([]byte(response.ResultJson), &hello); e != nil {
			return nil, e
		}
		binding := contracts.IOSAgentControlBinding{ControlPreparationID: r.PreparationID, DeviceID: device, WorkspaceID: workspace, NetworkSessionID: session, EngineIdentity: r.StudioInstance, BootstrapSHA256: response.BootstrapSHA256, AgentIncarnationID: response.AgentIncarnationID, SourceIdentity: response.SourceIdentity, State: "ready", ObservedAt: response.ObservedAt}
		return map[string]any{"iosAgentControl": binding, "iosPacketTunnelSourceIdentity": response.SourceIdentity, "iosAgentNetworkInterfaces": hello.NetworkInterfaces, "iosAgentHelloRequestId": response.RequestID}, nil
	})
	if err != nil {
		return d, err
	}
	raw, err = json.Marshal(r.BindingProof["iosAgentControl"])
	if err != nil {
		return d, err
	}
	var binding contracts.IOSAgentControlBinding
	if err = contracts.DecodeJSON(raw, &binding); err != nil {
		return d, err
	}
	lane.Lock()
	defer lane.Unlock()
	d, err = a.Device(ctx, device)
	if err != nil {
		return d, err
	}
	revision, err := a.Store.GetInWorkspace(ctx, "preparation", r.PreparationID, workspace, &r)
	if err != nil {
		return d, err
	}
	r, err = lifecycle.Complete(r, store.Now())
	if err != nil {
		return d, err
	}
	d.IosAgentControl = binding
	r.CandidateDevice = d
	err = a.Store.Batch(ctx, []store.Doc{{Kind: "preparation", ID: r.PreparationID, Workspace: workspace, Value: r, Expected: &revision}, {Kind: "device", ID: device, Value: d}}, "device.agent_control_ready", r.PreparationID, nil)
	preparationSettled = err == nil
	return d, err
}
func (a *Authority) agentPreparationStep(ctx context.Context, r contracts.PreparationRecord, index int, perform func() (map[string]any, error)) (contracts.PreparationRecord, error) {
	revision, err := a.Store.GetInWorkspace(ctx, "preparation", r.PreparationID, r.WorkspaceID, &r)
	if err != nil {
		return r, err
	}
	begun, err := lifecycle.Begin(r, index, store.Now())
	if err != nil {
		return r, err
	}
	if err = a.Store.Batch(ctx, []store.Doc{{Kind: "preparation", ID: r.PreparationID, Workspace: r.WorkspaceID, Value: begun, Expected: &revision}}, "device.agent_control_step_intent", r.PreparationID, nil); err != nil {
		return r, err
	}
	binding, effectErr := perform()
	revision, err = a.Store.GetInWorkspace(context.WithoutCancel(ctx), "preparation", r.PreparationID, r.WorkspaceID, &r)
	if err != nil {
		return r, errors.Join(effectErr, err)
	}
	var failure *lifecycle.StepFailure
	if effectErr != nil {
		failure = &lifecycle.StepFailure{Code: "IOS_AGENT_CONTROL_PREPARATION_UNCONFIRMED"}
		var readFailure *iosAgentResponseReadError
		if errors.As(effectErr, &readFailure) {
			failure.Code = "IOS_AGENT_CONTROL_RESPONSE_READ_FAILED"
			r.BindingProof["iosAgentControlReadbackId"] = readFailure.readbackID
		}
	}
	r, err = lifecycle.Receipt(r, index, nil, contracts.Device{}, binding, failure, store.Now())
	if err == nil {
		err = a.Store.Batch(context.WithoutCancel(ctx), []store.Doc{{Kind: "preparation", ID: r.PreparationID, Workspace: r.WorkspaceID, Value: r, Expected: &revision}}, "device.agent_control_step_observed", r.PreparationID, nil)
	}
	return r, errors.Join(effectErr, err)
}

// The existing AppSource owns command admission, process/stdio joins and the
// exact terminal receipt. A recorded dispatch is inspection-only on re-entry.
func (a *Authority) agentToolCall(ctx context.Context, r contracts.PreparationRecord, principal, stage string, request providers.AppRequest) error {
	if a.AppSources == nil {
		return errors.New("APP_EXECUTION_SOURCE_UNAVAILABLE")
	}
	var current contracts.PreparationRecord
	if _, err := a.Store.GetInWorkspace(ctx, "preparation", r.PreparationID, r.WorkspaceID, &current); err != nil {
		return err
	}
	admissionClosed := current.State == "resources_closed" || current.State == "closing" && ctx.Value(iosAgentClosingKey{}) != r.PreparationID
	id := r.PreparationID + ":" + request.IOSAgentControl.RequestID + ":" + stage
	var retained iosAgentTool
	revision, err := a.Store.GetInWorkspace(ctx, "ios_agent_control_tool", id, r.WorkspaceID, &retained)
	if errors.Is(err, store.ErrNotFound) {
		if admissionClosed {
			return errors.New("IOS_AGENT_CONTROL_ADMISSION_CLOSED")
		}
		hash, e := agentHash(request)
		if e != nil {
			return e
		}
		deadline, ok := ctx.Deadline()
		if !ok {
			deadline = time.Now().Add(a.lifecycleSettle)
		}
		d, e := a.Device(ctx, r.DeviceID)
		if e != nil {
			return e
		}
		hold := d.HoldID
		if hold == "" {
			return errors.New("IOS_AGENT_CONTROL_REAL_HOLD_REQUIRED")
		}
		held, holdErr := a.Hold(ctx, hold, r.WorkspaceID)
		if holdErr != nil {
			return holdErr
		}
		cleanupFence := ctx.Value(iosAgentSourceFenceKey{}) == true
		usableHold := held.State == "active" || cleanupFence && held.State == "needs_attention"
		if !usableHold || held.DeviceID != d.DeviceID || held.Epoch != d.Epoch {
			return errors.New("IOS_AGENT_CONTROL_REAL_HOLD_REQUIRED")
		}
		spec := appsource.Spec{SourceID: "app_source_" + digest.Hash([]byte(id))[:32], OperationID: id, WorkspaceID: r.WorkspaceID, PrincipalID: principal, HoldID: hold, RequestHash: hash, Deadline: deadline.UTC().Format(time.RFC3339Nano), Device: d, Request: request}
		retained.Binding, e = a.AppSources.Prepare(ctx, spec)
		if e != nil {
			return e
		}
		err = a.Store.Batch(ctx, []store.Doc{store.DeviceBindingGuard(d), {Kind: "ios_agent_control_tool", ID: id, Workspace: r.WorkspaceID, Value: retained, CreateOnly: true}, {Kind: "closure", ID: id, Workspace: r.WorkspaceID, Value: contracts.ResourceClosure{ResourceID: id, Kind: "ios_agent_control_tool", OwnerScope: "studio", OwnerID: r.PreparationID, DeviceID: r.DeviceID, Critical: true, Status: "pending"}, CreateOnly: true}}, "device.agent_control_tool_prepared", id, nil)
		if err != nil {
			closed, closeErr := a.AppSources.Close(context.WithoutCancel(ctx), retained.Binding, nil)
			if !closed.Closed {
				closeErr = errors.Join(closeErr, errors.New("IOS_AGENT_CONTROL_UNADMITTED_SOURCE_UNCONFIRMED"))
			}
			return errors.Join(err, closeErr)
		}
		revision, err = a.Store.GetInWorkspace(ctx, "ios_agent_control_tool", id, r.WorkspaceID, &retained)
		if err != nil {
			return err
		}
		retained.Dispatched = true
		if err = a.Store.Batch(ctx, []store.Doc{{Kind: "ios_agent_control_tool", ID: id, Workspace: r.WorkspaceID, Value: retained, Expected: &revision}}, "device.agent_control_tool_dispatch", id, nil); err != nil {
			return err
		}
		if err = a.AppSources.Dispatch(ctx, retained.Binding); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if !reflect.DeepEqual(retained.Binding.Spec.Request, request) {
		return errors.New("IOS_AGENT_CONTROL_TOOL_ID_REUSED")
	}
	original, e := a.AppSources.Inspect(ctx, retained.Binding)
	if e != nil {
		return e
	}
	if original.Gate == "prepared" && !original.Closed {
		if admissionClosed {
			return errors.New("IOS_AGENT_CONTROL_ADMISSION_CLOSED")
		}
		// Dispatch changes only this exact AppSource's prepared permission gate.
		// Its atomic gate is idempotent for permitted/dispatched; no command replay.
		if e = a.AppSources.Dispatch(ctx, retained.Binding); e != nil {
			return e
		}
	}
	for {
		snapshot, e := a.AppSources.Inspect(ctx, retained.Binding)
		if e != nil {
			return e
		}
		if snapshot.Closed {
			if snapshot.Journal.Result == nil || snapshot.Journal.Result.Outcome == "unknown" {
				return errors.New("IOS_AGENT_CONTROL_TOOL_UNCONFIRMED")
			}
			closed, e := a.AppSources.Close(ctx, retained.Binding, nil)
			if e != nil || !closed.Closed {
				return errors.Join(e, errors.New("IOS_AGENT_CONTROL_TOOL_NOT_JOINED"))
			}
			retained.Result = snapshot.Journal.Result
			revision, e = a.Store.GetInWorkspace(ctx, "ios_agent_control_tool", id, r.WorkspaceID, &iosAgentTool{})
			if e != nil {
				return e
			}
			var closure contracts.ResourceClosure
			cr, e := a.Store.GetInWorkspace(ctx, "closure", id, r.WorkspaceID, &closure)
			if e != nil {
				return e
			}
			closure.Status = "closed"
			closure.ProofRef = "agent-tool-terminal:" + id + ":" + digest.Hash([]byte(retained.Result.Proof))
			if e = a.Store.Batch(ctx, []store.Doc{{Kind: "ios_agent_control_tool", ID: id, Workspace: r.WorkspaceID, Value: retained, Expected: &revision}, {Kind: "closure", ID: id, Workspace: r.WorkspaceID, Value: closure, Expected: &cr}}, "device.agent_control_tool_closed", id, nil); e != nil {
				return e
			}
			if retained.Result.Outcome != "settled_ok" {
				if retained.Result.ErrorCode != "" {
					return errors.New(retained.Result.ErrorCode)
				}
				return errors.New("IOS_AGENT_CONTROL_TOOL_FAILED")
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func (a *Authority) IOSAgentControlCall(ctx context.Context, d contracts.Device, method string, input, output any) error {
	if _, ok := ctx.Deadline(); !ok {
		bounded, cancel := context.WithTimeout(ctx, a.lifecycleSettle)
		defer cancel()
		ctx = bounded
	}
	binding := d.IosAgentControl
	if binding.ControlPreparationID == "" || binding.State != "ready" || binding.DeviceID != d.DeviceID {
		return errors.New("IOS_AGENT_CONTROL_NOT_PREPARED")
	}
	var r contracts.PreparationRecord
	if _, err := a.Store.GetInWorkspace(ctx, "preparation", binding.ControlPreparationID, binding.WorkspaceID, &r); err != nil {
		return err
	}
	raw, err := json.Marshal(r.BindingProof["iosAgentControlBootstrap"])
	if err != nil {
		return err
	}
	var bootstrap contracts.IOSAgentControlBootstrap
	if err = contracts.DecodeJSON(raw, &bootstrap); err != nil {
		return err
	}
	returnApp := ""
	var network contracts.NetworkSession
	if _, err = a.Store.GetInWorkspace(ctx, "network_session", binding.NetworkSessionID, binding.WorkspaceID, &network); err != nil {
		return err
	}
	if network.Owner.Kind == "run" {
		var w contracts.Workspace
		if _, err = a.Store.GetInWorkspace(ctx, "workspace", r.WorkspaceID, r.WorkspaceID, &w); err != nil {
			return err
		}
		returnApp = w.Apps["ios"]
	}
	if method == "configuration-restore" && r.State == "closing" {
		request, ok := input.(contracts.NativeIOSConfigurationRestoreRequest)
		if !ok || request.LeaseID != network.SessionID || request.NetworkSessionID != network.SessionID ||
			request.ControllerPreparationID != r.PreparationID || request.PreparationID != r.PreparationID ||
			!reflect.DeepEqual(request.SourceIdentity, binding.SourceIdentity) {
			return errors.New("IOS_PACKET_CONFIGURATION_RESTORE_AUTHORITY_CHANGED")
		}
		ctx = context.WithValue(ctx, iosAgentClosingKey{}, r.PreparationID)
		returnApp = ""
	}
	if method == "status" {
		raw, e := json.Marshal(input)
		if e != nil {
			return e
		}
		var status contracts.NativeNetworkCaptureStatusRequest
		if contracts.DecodeJSON(raw, &status) != nil {
			return errors.New("NATIVE_REQUEST_SHAPE_INVALID")
		}
		var index struct {
			OperationID string `json:"operationId"`
		}
		_, e = a.Store.GetInWorkspace(ctx, "ios_agent_control_native_operation", r.PreparationID+":"+status.RequestID, r.WorkspaceID, &index)
		if e == nil {
			var original iosAgentOperation
			if _, e = a.Store.GetInWorkspace(ctx, "ios_agent_control_operation", index.OperationID, r.WorkspaceID, &original); e != nil {
				return e
			}
			if original.Request.Method == "stop" && original.HoldID == "" && original.Response == nil {
				return &providers.IOSAgentStopNotDispatched{}
			}
			if original.Response == nil || original.Response.State != "completed" || !original.Response.Quiescent {
				response, e := a.refreshAgentOriginal(ctx, r, index.OperationID, original)
				if e != nil {
					var pending *providers.IOSAgentControlResponsePending
					if original.Request.Method == "consent" && !status.WaitForSettlement && errors.As(e, &pending) {
						if observed, err := a.readAgentPendingVPNConsent(ctx, d, status, output); observed || err != nil {
							return err
						}
					}
					return e
				}
				if !reflect.DeepEqual(response.SourceIdentity, binding.SourceIdentity) {
					return errors.New("IOS_AGENT_CONTROL_SOURCE_CHANGED")
				}
				return contracts.DecodeJSON([]byte(response.ResultJson), output)
			}
		} else if !errors.Is(e, store.ErrNotFound) {
			return e
		}
	}
	if agentControlReadOnly(method, input) {
		provider := a.providers["ios"].(providers.IOSAgentControlProvider)
		return provider.ReadIOSAgentJournal(ctx, d, method, input, output)
	}
	var observePending func(context.Context, contracts.Device) (bool, error)
	pendingConsent := false
	if method == "consent" {
		request, ok := input.(contracts.NativeNetworkCaptureMutationRequest)
		if !ok {
			return errors.New("NATIVE_REQUEST_SHAPE_INVALID")
		}
		status := contracts.NativeNetworkCaptureStatusRequest{ProtocolVersion: request.ProtocolVersion, Owner: request.Owner, RequestID: request.RequestID}
		observePending = func(ctx context.Context, device contracts.Device) (bool, error) {
			observed, err := a.readAgentPendingVPNConsent(ctx, device, status, output)
			pendingConsent = observed
			return observed, err
		}
	}
	response, err := a.agentMailboxCall(ctx, r, bootstrap, method, input, returnApp, observePending)
	if err != nil {
		return err
	}
	if pendingConsent {
		return nil
	}
	if !reflect.DeepEqual(response.SourceIdentity, binding.SourceIdentity) {
		return errors.New("IOS_AGENT_CONTROL_SOURCE_CHANGED")
	}
	if response.State != "completed" || !response.Quiescent {
		return errors.New("IOS_AGENT_CONTROL_ORIGINAL_OPERATION_UNCONFIRMED")
	}
	return contracts.DecodeJSON([]byte(response.ResultJson), output)
}

// A live system prompt is a capture fact, not a terminal mailbox receipt.
// Only the same capture journal and the original consent request can publish it.
func (a *Authority) readAgentPendingVPNConsent(ctx context.Context, d contracts.Device, status contracts.NativeNetworkCaptureStatusRequest, output any) (bool, error) {
	provider := a.providers["ios"].(providers.IOSAgentControlProvider)
	var observed contracts.NativeNetworkCaptureResult
	if err := provider.ReadIOSAgentJournal(ctx, d, "consent-progress", status, &observed); err != nil {
		return false, err
	}
	if observed.State != "consent_required" || observed.Permission != "unknown" || observed.Operation.RequestID != status.RequestID ||
		observed.Operation.Kind != "consent" || observed.Operation.State != "running" || observed.SystemConsent == nil ||
		observed.SystemConsent.State != "pending" || observed.SystemConsent.RequestID != status.RequestID {
		return false, nil
	}
	result, ok := output.(*contracts.NativeNetworkCaptureResult)
	if !ok || result == nil {
		return false, errors.New("NATIVE_RESPONSE_SHAPE_INVALID")
	}
	*result = observed
	return true, nil
}

func (a *Authority) agentMailboxCall(ctx context.Context, r contracts.PreparationRecord, bootstrap contracts.IOSAgentControlBootstrap, method string, input any, returnApp string, observePending func(context.Context, contracts.Device) (bool, error)) (result contracts.IOSAgentControlResponse, resultErr error) {
	var zero contracts.IOSAgentControlResponse
	closing := method == "close" && ctx.Value(iosAgentClosingKey{}) == r.PreparationID
	restoring := method == "configuration-restore" && ctx.Value(iosAgentClosingKey{}) == r.PreparationID
	cleanup := method == "source-fence" || closing || restoring
	if cleanup {
		// Close reaches this point after the original tool sources joined and
		// the capture and configuration were restored.
		ctx = context.WithValue(ctx, iosAgentSourceFenceKey{}, true)
	}
	if held, _ := ctx.Value(iosAgentNativeTurnKey{}).(string); method == "stop" && held != r.DeviceID {
		leave, err := a.nativeTurn(ctx, r.DeviceID)
		if err != nil {
			return zero, err
		}
		defer leave()
		ctx = context.WithValue(ctx, iosAgentNativeTurnKey{}, r.DeviceID)
	}
	payload, err := json.Marshal(input)
	if err != nil {
		return zero, err
	}
	bootstrapHash, err := agentHash(bootstrap)
	if err != nil {
		return zero, err
	}
	var fields map[string]any
	if err = json.Unmarshal(payload, &fields); err != nil {
		return zero, err
	}
	nativeID, _ := fields["requestId"].(string)
	readOnly := agentControlReadOnly(method, input)
	operationID := "agent_request_" + digest.Hash([]byte(bootstrap.ControlPreparationID+":"+method+":"+nativeID))
	if readOnly {
		operationID = store.ID("agent_read")
	}

	var operation iosAgentOperation
	_, err = a.Store.GetInWorkspace(ctx, "ios_agent_control_operation", operationID, r.WorkspaceID, &operation)
	fresh := errors.Is(err, store.ErrNotFound)
	if fresh {
		nonce, e := agentNonce()
		if e != nil {
			return zero, e
		}
		request := contracts.IOSAgentControlRequest{ProtocolVersion: "1", Bootstrap: bootstrap, BootstrapSHA256: bootstrapHash, RequestID: operationID, Nonce: nonce, Method: method, PayloadSHA256: digest.Hash(payload), PayloadJson: string(payload)}
		operation = iosAgentOperation{Request: request, ReturnApp: returnApp}
		docs := []store.Doc{{Kind: "ios_agent_control_operation", ID: operationID, Workspace: r.WorkspaceID, Value: operation, CreateOnly: true}}
		// A close can carry the completed VPN restore ID as its correlation.
		// Native status must keep resolving that ID to the restore operation.
		if !readOnly && nativeID != "" && method != "close" {
			docs = append(docs, store.Doc{Kind: "ios_agent_control_native_operation", ID: r.PreparationID + ":" + nativeID, Workspace: r.WorkspaceID, Value: map[string]string{"operationId": operationID}, CreateOnly: true})
		}
		if e = a.Store.Batch(ctx, docs, "device.agent_control_operation_admitted", operationID, nil); e != nil {
			return zero, e
		}
	} else if err != nil {
		return zero, err
	}
	if operation.Request.Method != method || operation.Request.PayloadJson != string(payload) || operation.Request.BootstrapSHA256 != bootstrapHash || operation.ReturnApp != returnApp {
		return zero, errors.New("IOS_AGENT_CONTROL_OPERATION_CHANGED")
	}
	if method == "stop" && !fresh {
		// Only an original intent that never reached the foreground gate can
		// enter this path. Dispatched Stops can only be observed.
		if operation.HoldID != "" || operation.Response != nil {
			return zero, errors.New("IOS_AGENT_CONTROL_ORIGINAL_OPERATION_UNCONFIRMED")
		}
		stop, ok := input.(contracts.NativeNetworkCaptureStopRequest)
		if !ok {
			return zero, errors.New("NATIVE_REQUEST_SHAPE_INVALID")
		}
		if e := a.settleAgentConsentBeforeUndispatchedStop(ctx, r, stop); e != nil {
			return zero, e
		}
	}
	hold, temporary, err := a.claimAgentControlHold(ctx, r, bootstrap.PrincipalID, cleanup)
	if err != nil {
		return zero, err
	}
	if method == "hello" && ctx.Value(iosAgentRebindHelloKey{}) == nil {
		// Preparation keeps its management hold for the following steps; a
		// rebind hello is a single read of the current interfaces.
		temporary = false
	}
	if operation.HoldID != "" && operation.HoldID != hold.HoldID {
		return zero, errors.New("IOS_AGENT_CONTROL_FOREGROUND_OWNER_CHANGED")
	}
	operation.HoldID = hold.HoldID
	if err = a.Store.Put(ctx, "ios_agent_control_operation", operationID, r.WorkspaceID, operation); err != nil {
		return zero, err
	}

	callSettled, waitingForSystem := false, false
	defer func() {
		if (closing || restoring) && callSettled && !temporary && hold.State == "needs_attention" {
			// The run still owns its retirement. Link the control receipt to
			// cleanup without making this hold eligible for new inputs.
			return
		}
		if !waitingForSystem {
			resultErr = errors.Join(resultErr, a.settleAgentControlHold(context.WithoutCancel(ctx), r, hold, temporary, callSettled))
		}
	}()
	if held, _ := ctx.Value(iosAgentNativeTurnKey{}).(string); held != r.DeviceID {
		leave, e := a.nativeTurn(ctx, r.DeviceID)
		if e != nil {
			return zero, e
		}
		defer leave()
	}
	d, err := a.Device(ctx, r.DeviceID)
	if err != nil {
		return zero, err
	}
	if d.ActiveInputID != "" {
		return zero, errors.New("DEVICE_BUSY")
	}
	// A matching owner terminal may have settled this exact close before its
	// operation publication was readable. Do not dispatch another close wake.
	if method == "close" && operation.Response != nil {
		response := *operation.Response
		q := operation.Request
		if contracts.Validate("IOSAgentControlResponse", response) != nil || response.ControlPreparationID != r.PreparationID || response.DeviceID != d.DeviceID || response.BootstrapSHA256 != q.BootstrapSHA256 || response.RequestID != q.RequestID || response.Nonce != q.Nonce || response.PayloadSHA256 != q.PayloadSHA256 || !reflect.DeepEqual(response.SourceIdentity.Delivery, bootstrap.Delivery) || response.SourceIdentity.AppGroupID != "group.dev.vilox.agent" || response.State != "completed" || !response.Quiescent {
			return zero, errors.New("IOS_AGENT_CONTROL_CLOSURE_UNCONFIRMED")
		}
		callSettled = true
		return response, nil
	}
	{
		dir := filepath.Join(a.Store.Root, "ios-agent-control", r.PreparationID)
		if err = os.MkdirAll(dir, 0700); err != nil {
			return zero, err
		}
		file := filepath.Join(dir, operationID+".json")
		bytes, e := agentCanonical(operation.Request)
		if e != nil {
			return zero, e
		}
		f, e := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if errors.Is(e, os.ErrExist) {
			original, readErr := os.ReadFile(file)
			if readErr != nil || digest.Hash(original) != digest.Hash(bytes) {
				return zero, errors.Join(readErr, errors.New("IOS_AGENT_CONTROL_MATERIAL_CHANGED"))
			}
		} else if e != nil {
			return zero, e
		} else {
			_, writeErr := f.Write(bytes)
			syncErr := f.Sync()
			closeErr := f.Close()
			if e = errors.Join(writeErr, syncErr, closeErr); e != nil {
				return zero, e
			}
		}

		tool := &providers.IOSAgentControlTool{Stage: "deliver", ControlPreparationID: r.PreparationID, RequestID: operationID, Source: file, SHA256: digest.Hash(bytes)}
		if err = a.agentToolCall(ctx, r, bootstrap.PrincipalID, "deliver", providers.AppRequest{Action: "ios-agent-control", AppID: "dev.vilox.agent", IOSAgentControl: tool}); err != nil {
			return zero, err
		}
		// The request copy is also the durable wake marker. It lets the Agent
		// consume this exact controller/request after activation even when the
		// launch URL callback is lost.
		if err = a.agentToolCall(ctx, r, bootstrap.PrincipalID, "wake", providers.AppRequest{Action: "ios-agent-control", AppID: "dev.vilox.agent", IOSAgentControl: &providers.IOSAgentControlTool{Stage: "wake", ControlPreparationID: r.PreparationID, RequestID: operationID, Source: file, SHA256: digest.Hash(bytes)}}); err != nil {
			return zero, err
		}
	}
	var response contracts.IOSAgentControlResponse
	for {
		response, err = a.readAgentControlResponse(ctx, r, d, operationID, &operation)
		if err != nil {
			var pending *providers.IOSAgentControlResponsePending
			if !errors.As(err, &pending) {
				return response, err
			}
		}
		if err == nil && response.State != "pending" {
			break
		}
		if observePending != nil {
			observed, observeErr := observePending(ctx, d)
			if observeErr != nil {
				return response, observeErr
			}
			if observed {
				// Leave ownership intact. A later read must join the original
				// mailbox operation and its children before releasing the hold.
				waitingForSystem = true
				return response, nil
			}
		}
		// CoreDevice has no remote-file notification. These are bounded reads of
		// one original locator; none admits another copy-to, launch or VPN effect.
		select {
		case <-ctx.Done():
			return response, errors.Join(ctx.Err(), err, errors.New("IOS_AGENT_CONTROL_RESPONSE_UNCONFIRMED"))
		case <-time.After(250 * time.Millisecond):
		}
	}
	if response.State != "completed" || !response.Quiescent {
		return response, errors.New("IOS_AGENT_CONTROL_ORIGINAL_OPERATION_UNCONFIRMED")
	}
	if returnApp != "" {
		if !providers.ValidAppID(returnApp) {
			return response, errors.New("IOS_AGENT_CONTROL_RETURN_APP_INVALID")
		}
		if err = a.agentToolCall(ctx, r, bootstrap.PrincipalID, "return", providers.AppRequest{Action: "ios-agent-control", AppID: returnApp, IOSAgentControl: &providers.IOSAgentControlTool{Stage: "return", ControlPreparationID: r.PreparationID, RequestID: operationID}}); err != nil {
			return response, err
		}
	}
	callSettled = true
	return response, nil
}

// A Stop blocked before taking foreground ownership must finish observing the
// prior consent, not replace its result or acquire the phone underneath it.
func (a *Authority) settleAgentConsentBeforeUndispatchedStop(ctx context.Context, r contracts.PreparationRecord, stop contracts.NativeNetworkCaptureStopRequest) error {
	d, err := a.Device(ctx, r.DeviceID)
	if err != nil || d.HoldID == "" {
		return err
	}
	h, err := a.Hold(ctx, d.HoldID, r.WorkspaceID)
	if err != nil || h.State != "needs_attention" {
		return err
	}
	var facts contracts.NativeNetworkCaptureResult
	observer := a.providers["ios"].(providers.IOSAgentControlProvider)
	status := contracts.NativeNetworkCaptureStatusRequest{ProtocolVersion: stop.ProtocolVersion, Owner: stop.Owner}
	if err = observer.ReadIOSAgentJournal(ctx, d, "consent-progress", status, &facts); err != nil {
		return err
	}
	if facts.PlanHash != stop.PlanHash || facts.SystemConsent == nil || facts.SystemConsent.RequestID == "" {
		return errors.New("IOS_AGENT_CONTROL_FOREGROUND_OWNER_CHANGED")
	}
	var index struct {
		OperationID string `json:"operationId"`
	}
	if _, err = a.Store.GetInWorkspace(ctx, "ios_agent_control_native_operation", r.PreparationID+":"+facts.SystemConsent.RequestID, r.WorkspaceID, &index); err != nil {
		return err
	}
	var original iosAgentOperation
	if _, err = a.Store.GetInWorkspace(ctx, "ios_agent_control_operation", index.OperationID, r.WorkspaceID, &original); err != nil {
		return err
	}
	var consent contracts.NativeNetworkCaptureMutationRequest
	if original.HoldID != h.HoldID || original.Request.Method != "consent" ||
		contracts.DecodeJSON([]byte(original.Request.PayloadJson), &consent) != nil || consent.Owner != stop.Owner ||
		consent.PlanHash != stop.PlanHash || consent.RequestID != facts.SystemConsent.RequestID {
		return errors.New("IOS_AGENT_CONTROL_FOREGROUND_OWNER_CHANGED")
	}
	_, err = a.refreshAgentOriginal(ctx, r, index.OperationID, original)
	return err
}

// Network operations may use only their own run/manual hold. A temporary
// management hold is a real persisted owner, never a synthetic Spec string.
func (a *Authority) claimAgentControlHold(ctx context.Context, r contracts.PreparationRecord, principal string, allowNeedsAttention bool) (contracts.Hold, bool, error) {
	lane := a.lane(r.DeviceID)
	lane.Lock()
	defer lane.Unlock()
	d, err := a.Device(ctx, r.DeviceID)
	if err != nil {
		return contracts.Hold{}, false, err
	}
	if d.ActiveInputID != "" {
		return contracts.Hold{}, false, errors.New("DEVICE_BUSY")
	}
	var session contracts.NetworkSession
	if _, err = a.Store.GetInWorkspace(ctx, "network_session", providers.Parameter(r, "networkSessionId"), r.WorkspaceID, &session); err != nil {
		return contracts.Hold{}, false, err
	}
	if session.State == "ended" {
		return contracts.Hold{}, false, errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	ownerPrincipal := session.Owner.PrincipalID
	if session.Owner.Kind != "manual" {
		ownerPrincipal = session.Handover.ManualOwner.PrincipalID
	}
	if ownerPrincipal != principal || session.DeviceID != d.DeviceID {
		return contracts.Hold{}, false, errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	if d.HoldID != "" {
		h, e := a.Hold(ctx, d.HoldID, r.WorkspaceID)
		if e != nil {
			return h, false, e
		}
		ownsState := h.State == "active" || allowNeedsAttention && h.State == "needs_attention"
		owns := h.DeviceID == d.DeviceID && h.WorkspaceID == r.WorkspaceID && h.Epoch == d.Epoch && ownsState
		owns = owns && (h.OwnerKind == "run" && session.Owner.Kind == "run" && h.OwnerID == session.Owner.RunID || h.OwnerKind == "manual" && session.Owner.Kind == "manual" && h.PrincipalID == principal || h.OwnerKind == "management" && h.OwnerID == r.PreparationID)
		if !owns {
			return h, false, errors.New("IOS_AGENT_CONTROL_FOREGROUND_OWNER_CHANGED")
		}
		return h, h.OwnerKind == "management", nil
	}
	if d.Fenced && d.PreparationID != "" {
		var source contracts.PreparationRecord
		if _, err = a.Store.Get(ctx, "preparation", d.PreparationID, &source); err != nil {
			return contracts.Hold{}, false, err
		}
		if source.State != "resources_closed" {
			return contracts.Hold{}, false, errors.New("IOS_AGENT_CONTROL_UI_SOURCE_UNCONFIRMED")
		}
	}
	h := contracts.Hold{HoldID: store.ID("hold"), DeviceID: d.DeviceID, WorkspaceID: r.WorkspaceID, OwnerKind: "management", OwnerID: r.PreparationID, PrincipalID: principal, Epoch: d.Epoch, SessionID: d.SessionID, State: "active", RenewedAt: store.Now()}
	d.HoldID = h.HoldID
	err = a.Store.Batch(ctx, []store.Doc{{Kind: "hold", ID: h.HoldID, Workspace: r.WorkspaceID, Value: h, CreateOnly: true}, {Kind: "device", ID: d.DeviceID, Value: d}}, "device.agent_control_foreground_owned", r.PreparationID, nil)
	return h, true, err
}
func (a *Authority) settleAgentControlHold(ctx context.Context, r contracts.PreparationRecord, h contracts.Hold, temporary bool, settled bool) error {
	lane := a.lane(r.DeviceID)
	lane.Lock()
	defer lane.Unlock()
	d, err := a.Device(ctx, r.DeviceID)
	if err != nil {
		return err
	}
	var current contracts.Hold
	hr, err := a.Store.GetInWorkspace(ctx, "hold", h.HoldID, r.WorkspaceID, &current)
	if err != nil {
		return err
	}
	if d.HoldID != h.HoldID || current.OwnerID != h.OwnerID || current.OwnerKind != h.OwnerKind {
		return errors.New("IOS_AGENT_CONTROL_FOREGROUND_OWNER_CHANGED")
	}
	if !settled {
		current.State = "needs_attention"
	} else if temporary {
		current.State = "released"
		current.ReleaseProof = "agent-control-foreground-settled:" + r.PreparationID
		d.HoldID = ""
	} else {
		current.State = "active"
	}
	return a.Store.Batch(ctx, []store.Doc{{Kind: "hold", ID: h.HoldID, Workspace: r.WorkspaceID, Value: current, Expected: &hr}, {Kind: "device", ID: d.DeviceID, Value: d}}, "device.agent_control_foreground_observed", r.PreparationID, nil)
}

// Session closure calls this only after capture and configuration restoration.
// It retires control admission, not the Agent process or the extension process.
func (a *Authority) CloseIOSAgentControl(ctx context.Context, workspace, session string) error {
	var network contracts.NetworkSession
	if _, err := a.Store.GetInWorkspace(ctx, "network_session", session, workspace, &network); err != nil {
		return err
	}
	var owner iosAgentOwner
	_, err := a.Store.Get(ctx, "ios_agent_control_owner", network.DeviceID, &owner)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if owner.SessionID != session {
		return nil
	}
	if owner.WorkspaceID != workspace {
		return errors.New("IOS_AGENT_CONTROL_OWNER_CHANGED")
	}
	var r contracts.PreparationRecord
	if _, err = a.Store.GetInWorkspace(ctx, "preparation", owner.PreparationID, workspace, &r); err != nil {
		return err
	}
	_, err = a.closeIOSAgentControlPreparation(ctx, r)
	return err
}

func (a *Authority) closeIOSAgentTool(ctx context.Context, binding appsource.Binding) (appsource.Snapshot, error) {
	snapshot, err := a.AppSources.Close(ctx, binding, nil)
	spec := binding.Spec
	control := spec.Request.IOSAgentControl
	if err == nil || control == nil || control.Stage != "return" && control.Stage != "install" {
		return snapshot, err
	}
	command, proofErr := appsource.OriginalFailureCommand(snapshot)
	if proofErr != nil {
		return snapshot, err
	}
	provider, ok := a.providers["ios"].(providers.AppFailureInterpreter)
	if !ok {
		return snapshot, err
	}
	terminal, proofErr := provider.InterpretAppFailure(spec.Device, spec.Request,
		providers.Command{Tool: command.Tool, Args: command.Args}, command.Stdout, command.Stderr)
	if proofErr != nil || terminal == nil {
		return snapshot, err
	}
	return a.AppSources.ResolveFailure(ctx, binding, command, appsource.Result{
		Outcome: "settled_error", ErrorCode: terminal.Code, Proof: terminal.Proof, At: command.FinishedAt})
}

func (a *Authority) agentControlCloseRequest(ctx context.Context, r contracts.PreparationRecord) (map[string]any, string, error) {
	prefix := r.PreparationID + ":close:"
	originalID := "agent_request_" + digest.Hash([]byte(prefix))
	payload := map[string]any{}
	var original iosAgentOperation
	_, err := a.Store.GetInWorkspace(ctx, "ios_agent_control_operation", originalID, r.WorkspaceID, &original)
	if errors.Is(err, store.ErrNotFound) {
		return payload, originalID, nil
	}
	if err != nil {
		return nil, "", err
	}
	response := original.Response
	if response == nil || response.ErrorCode != "IOS_AGENT_CONTROL_CONFIGURATION_STILL_OWNED" {
		return payload, originalID, nil
	}
	// The native close checks this precondition before revoking admission.
	// Keep that refusal and bind the newly eligible close to the actual return
	// of the very configuration lease that prevented it.
	session := providers.Parameter(r, "networkSessionId")
	var lease struct {
		Closed           bool                                           `json:"closed"`
		RestoreRequestID string                                         `json:"restoreRequestId"`
		RestoreResult    *contracts.NativeIOSConfigurationRestoreResult `json:"restoreResult"`
	}
	if _, err := a.Store.GetInWorkspace(ctx, "ios_packet_configuration_lease", session, r.WorkspaceID, &lease); err != nil {
		return nil, "", err
	}
	result := lease.RestoreResult
	if !lease.Closed || result == nil || !result.ConfigurationRestored || result.Operation.State != "completed" ||
		lease.RestoreRequestID == "" || result.RequestID != lease.RestoreRequestID ||
		result.DeviceID != r.DeviceID || result.LeaseID != session || result.NetworkSessionID != session ||
		!reflect.DeepEqual(result.SourceIdentity, response.SourceIdentity) {
		return nil, "", errors.New("IOS_AGENT_CONTROL_CONFIGURATION_STILL_OWNED")
	}
	payload["requestId"] = result.RequestID
	return payload, "agent_request_" + digest.Hash([]byte(prefix+result.RequestID)), nil
}

func (a *Authority) closeIOSAgentControlPreparation(ctx context.Context, r contracts.PreparationRecord) (contracts.PreparationRecord, error) {
	if r.Kind != "agent_control" {
		return r, errors.New("IOS_AGENT_CONTROL_PREPARATION_REQUIRED")
	}
	if r.State == "resources_closed" {
		return r, nil
	}
	if held, _ := ctx.Value(iosAgentNativeTurnKey{}).(string); held != r.DeviceID {
		leave, e := a.nativeTurn(ctx, r.DeviceID)
		if e != nil {
			return r, e
		}
		defer leave()
		ctx = context.WithValue(ctx, iosAgentNativeTurnKey{}, r.DeviceID)
	}
	ctx = context.WithValue(ctx, iosAgentClosingKey{}, r.PreparationID)
	revision, e := a.Store.GetInWorkspace(ctx, "preparation", r.PreparationID, r.WorkspaceID, &r)
	if e != nil {
		return r, e
	}
	r.State = "closing"
	r.UpdatedAt = store.Now()
	if e = a.Store.Batch(ctx, []store.Doc{{Kind: "preparation", ID: r.PreparationID, Workspace: r.WorkspaceID, Value: r, Expected: &revision}}, "device.agent_control_closing", r.PreparationID, nil); e != nil {
		return r, e
	}
	neverDispatched := true
	closedTools := []string{}
	// Every original platform child must be joined before control can close or
	// its immutable input files can be removed. An absent result stays unknown.
	tools, err := a.Store.List(ctx, "ios_agent_control_tool", r.WorkspaceID)
	if err != nil {
		return r, err
	}
	for _, raw := range tools {
		var tool iosAgentTool
		if err = contracts.DecodeJSON(raw, &tool); err != nil {
			return r, err
		}
		if tool.Binding.Spec.Request.IOSAgentControl == nil || tool.Binding.Spec.Request.IOSAgentControl.ControlPreparationID != r.PreparationID {
			continue
		}
		snapshot, e := a.closeIOSAgentTool(ctx, tool.Binding)
		if e != nil || !snapshot.Closed {
			return r, errors.Join(e, errors.New("IOS_AGENT_CONTROL_TOOL_UNCONFIRMED"))
		}
		noDispatch := snapshot.Gate == "closed" && len(snapshot.Journal.Commands) == 0 && snapshot.Journal.Installation == nil && snapshot.Journal.Result == nil
		if !noDispatch {
			neverDispatched = false
			if snapshot.Resolution == nil && (snapshot.Journal.Result == nil || snapshot.Journal.Result.Outcome == "unknown") {
				return r, errors.New("IOS_AGENT_CONTROL_TOOL_UNCONFIRMED")
			}
		}
		closedTools = append(closedTools, tool.Binding.Spec.OperationID)

	}
	d, err := a.Device(ctx, r.DeviceID)
	if err != nil {
		return r, err
	}
	unstarted := d.IosAgentControl.ControlPreparationID != r.PreparationID
	// No capture/configuration resource is released based on a control receipt.
	// The real Agent close separately scans its native lease/source journals.
	resources, err := a.Store.List(ctx, "closure", r.WorkspaceID)
	if err != nil {
		return r, err
	}
	for _, raw := range resources {
		var c contracts.ResourceClosure
		if err = contracts.DecodeJSON(raw, &c); err != nil {
			return r, err
		}
		if c.DeviceID != r.DeviceID || c.OwnerID != providers.Parameter(r, "networkSessionId") || !c.Critical || c.Status == "closed" {
			continue
		}
		// These host resources stay live until Netplane finishes closing the
		// phone's control and configuration. Netplane closes them afterward.
		if c.Kind == "transport_binding" || c.Kind == "proxy_route" {
			continue
		}
		return r, errors.New("IOS_AGENT_CONTROL_NETWORK_RESOURCE_UNRESOLVED")
	}
	var controlProof string
	for _, c := range r.Resources {
		if c.Kind != "ios_agent_control" || c.Status != "closed" {
			continue
		}
		var published contracts.ResourceClosure
		if _, err = a.Store.GetInWorkspace(ctx, "closure", c.ResourceID, r.WorkspaceID, &published); err != nil {
			return r, err
		}
		if !reflect.DeepEqual(c, published) || c.ProofRef == "" {
			return r, errors.New("IOS_AGENT_CONTROL_CLOSURE_UNCONFIRMED")
		}
		controlProof = c.ProofRef
	}
	// A published admission closure is authoritative. Complete local cleanup
	// without sending another close or asking the phone to prove it again.
	if controlProof == "" {
		var bootstrap *contracts.IOSAgentControlBootstrap
		if unstarted && !neverDispatched {
			// Installing and launching the Agent cannot establish this
			// bootstrap. Its hello is persisted before any mailbox dispatch.
			id := "agent_request_" + digest.Hash([]byte(r.PreparationID+":hello:"))
			var hello iosAgentOperation
			if _, err := a.Store.GetInWorkspace(ctx, "ios_agent_control_operation", id, r.WorkspaceID, &hello); err == nil {
				original, err := a.reconcileIOSAgentBootstrap(ctx, r, d)
				if err != nil {
					return r, err
				}
				bootstrap = &original
			} else if !errors.Is(err, store.ErrNotFound) {
				return r, err
			}
		}

		controlProof = "ios-agent-control-not-dispatched:" + r.PreparationID + ":" + digest.Hash([]byte(strings.Join(closedTools, "\n")))
		if !unstarted || bootstrap != nil {
			payload, operationID, closeErr := a.agentControlCloseRequest(ctx, r)
			if closeErr != nil {
				return r, closeErr
			}
			if bootstrap != nil {
				// The original owner is independently confirmed. Close its exact
				// bootstrap without changing hello or publishing a ready binding.
				if _, err = a.agentMailboxCall(ctx, r, *bootstrap, "close", payload, "", nil); err != nil {
					return r, err
				}
			} else {
				var closed map[string]any
				if err = a.IOSAgentControlCall(ctx, d, "close", payload, &closed); err != nil {
					return r, err
				}
			}
			var operation iosAgentOperation
			if _, err = a.Store.GetInWorkspace(ctx, "ios_agent_control_operation", operationID, r.WorkspaceID, &operation); err != nil {
				return r, err
			}
			if operation.Response == nil || operation.Response.State != "completed" || !operation.Response.Quiescent {
				return r, errors.New("IOS_AGENT_CONTROL_CLOSURE_UNCONFIRMED")
			}
			proof, err := agentHash(operation.Response)
			if err != nil {
				return r, err
			}
			controlProof = "ios-agent-control-closed:" + r.PreparationID + ":" + proof
		}
		// Close control first. Local material closure below requires this receipt.
		revision, err = a.Store.GetInWorkspace(ctx, "preparation", r.PreparationID, r.WorkspaceID, &r)
		if err != nil {
			return r, err
		}
		docs := []store.Doc{}
		for i, c := range r.Resources {
			if c.Kind != "ios_agent_control" {
				continue
			}
			var prior contracts.ResourceClosure
			cr, e := a.Store.GetInWorkspace(ctx, "closure", c.ResourceID, r.WorkspaceID, &prior)
			if e != nil {
				return r, e
			}
			c.Status = "closed"
			c.ProofRef = controlProof
			r.Resources[i] = c
			docs = append(docs, store.Doc{Kind: "closure", ID: c.ResourceID, Workspace: r.WorkspaceID, Value: c, Expected: &cr})
		}
		r.State = "closing"
		r.UpdatedAt = store.Now()
		docs = append(docs, store.Doc{Kind: "preparation", ID: r.PreparationID, Workspace: r.WorkspaceID, Value: r, Expected: &revision})
		if err = a.Store.Batch(ctx, docs, "device.agent_control_admission_closed", r.PreparationID, nil); err != nil {
			return r, err
		}
	}
	closer, ok := a.providers["ios"].(interface {
		CloseIOSAgentControlMaterial(context.Context, contracts.PreparationRecord, contracts.ResourceClosure) (string, error)
	})
	if !ok {
		return r, errors.New("IOS_AGENT_CONTROL_MATERIAL_CLOSER_REQUIRED")
	}
	for i, c := range r.Resources {
		if c.Kind != "private_material" {
			continue
		}
		materialProof, e := closer.CloseIOSAgentControlMaterial(ctx, r, c)
		if e != nil {
			return r, e
		}
		c.Status = "closed"
		c.ProofRef = materialProof
		r.Resources[i] = c
	}
	if err = os.RemoveAll(filepath.Join(a.Store.Root, "ios-agent-control", r.PreparationID)); err != nil {
		return r, err
	}
	lane := a.lane(r.DeviceID)
	lane.Lock()
	defer lane.Unlock()
	d, err = a.Device(ctx, r.DeviceID)
	if err != nil {
		return r, err
	}
	if !unstarted && d.IosAgentControl.ControlPreparationID != r.PreparationID {
		return r, errors.New("IOS_AGENT_CONTROL_OWNER_CHANGED")
	}
	var holdUpdate *store.Doc
	if d.HoldID != "" {
		var h contracts.Hold
		hr, e := a.Store.GetInWorkspace(ctx, "hold", d.HoldID, r.WorkspaceID, &h)
		if e != nil {
			return r, e
		}
		if h.OwnerKind == "management" && h.OwnerID == r.PreparationID {
			if h.DeviceID != d.DeviceID || h.Epoch != d.Epoch || h.State == "released" && h.ReleaseProof != controlProof {
				return r, errors.New("IOS_AGENT_CONTROL_FOREGROUND_OWNER_CHANGED")
			}
			if d.ActiveInputID != "" {
				return r, errors.New("DEVICE_BUSY")
			}
			h.State = "released"
			h.ReleaseProof = controlProof
			holdUpdate = &store.Doc{Kind: "hold", ID: h.HoldID, Workspace: r.WorkspaceID, Value: h, Expected: &hr}
			d.HoldID = ""
		} else if unstarted && neverDispatched && h.HoldID == r.BaseDevice.HoldID && h.Epoch == d.Epoch && h.DeviceID == d.DeviceID && h.PrincipalID == providers.Parameter(r, "principalId") {
			h.State = "active"
			holdUpdate = &store.Doc{Kind: "hold", ID: h.HoldID, Workspace: r.WorkspaceID, Value: h, Expected: &hr}
		}
	}
	revision, err = a.Store.GetInWorkspace(ctx, "preparation", r.PreparationID, r.WorkspaceID, &contracts.PreparationRecord{})
	if err != nil {
		return r, err
	}
	if !unstarted {
		d.IosAgentControl.State = "closed"
	}
	r.CandidateDevice = d
	r.State = "resources_closed"
	r.UpdatedAt = store.Now()
	docs := []store.Doc{{Kind: "preparation", ID: r.PreparationID, Workspace: r.WorkspaceID, Value: r, Expected: &revision}, {Kind: "device", ID: d.DeviceID, Value: d}}
	if holdUpdate != nil {
		docs = append(docs, *holdUpdate)
	}
	var owner iosAgentOwner
	or, e := a.Store.Get(ctx, "ios_agent_control_owner", d.DeviceID, &owner)
	if e != nil || owner.PreparationID != r.PreparationID || owner.SessionID != providers.Parameter(r, "networkSessionId") || owner.WorkspaceID != r.WorkspaceID {
		return r, errors.Join(e, errors.New("IOS_AGENT_CONTROL_OWNER_CHANGED"))
	}
	// Keep a single global slot, like the capture owner indexes. Clearing the
	// slot, releasing its hold and publishing the resource state are atomic.
	docs = append(docs, store.Doc{Kind: "ios_agent_control_owner", ID: d.DeviceID, Expected: &or, Value: iosAgentOwner{}})
	for _, id := range closedTools {
		var c contracts.ResourceClosure
		cr, e := a.Store.GetInWorkspace(ctx, "closure", id, r.WorkspaceID, &c)
		if e != nil {
			return r, e
		}
		c.Status = "closed"
		c.ProofRef = controlProof
		docs = append(docs, store.Doc{Kind: "closure", ID: id, Workspace: r.WorkspaceID, Value: c, Expected: &cr})
	}
	for _, c := range r.Resources {
		var old contracts.ResourceClosure
		cr, e := a.Store.GetInWorkspace(ctx, "closure", c.ResourceID, r.WorkspaceID, &old)
		if e != nil {
			return r, e
		}
		docs = append(docs, store.Doc{Kind: "closure", ID: c.ResourceID, Workspace: r.WorkspaceID, Value: c, Expected: &cr})
	}
	err = a.Store.Batch(ctx, docs, "device.agent_control_resources_closed", r.PreparationID, nil)
	return r, err
}

func (a *Authority) refreshAgentOriginal(ctx context.Context, r contracts.PreparationRecord, id string, operation iosAgentOperation) (contracts.IOSAgentControlResponse, error) {
	d, err := a.Device(ctx, r.DeviceID)
	if err != nil {
		return contracts.IOSAgentControlResponse{}, err
	}
	response, err := a.readAgentControlResponse(ctx, r, d, id, &operation)
	if err != nil {
		return response, err
	}
	if response.State != "completed" || !response.Quiescent {
		return response, errors.New("IOS_AGENT_CONTROL_ORIGINAL_OPERATION_UNCONFIRMED")
	}
	tools, err := a.Store.List(ctx, "ios_agent_control_tool", r.WorkspaceID)
	if err != nil {
		return response, err
	}
	for _, raw := range tools {
		var tool iosAgentTool
		if err = contracts.DecodeJSON(raw, &tool); err != nil {
			return response, err
		}
		q := tool.Binding.Spec.Request.IOSAgentControl
		if q == nil || q.RequestID != id || q.ControlPreparationID != r.PreparationID {
			continue
		}
		if !tool.Dispatched {
			return response, errors.New("IOS_AGENT_CONTROL_DISPATCH_UNCONFIRMED")
		}
		if err = a.agentToolCall(ctx, r, operation.Request.Bootstrap.PrincipalID, q.Stage, tool.Binding.Spec.Request); err != nil {
			return response, err
		}
	}
	if operation.HoldID == "" || d.HoldID != operation.HoldID {
		return response, errors.New("IOS_AGENT_CONTROL_FOREGROUND_OWNER_CHANGED")
	}
	h, err := a.Hold(ctx, operation.HoldID, r.WorkspaceID)
	if err != nil {
		return response, err
	}
	if h.DeviceID != r.DeviceID || d.ActiveInputID != "" || h.State != "active" && h.State != "needs_attention" {
		return response, errors.New("IOS_AGENT_CONTROL_FOREGROUND_OWNER_CHANGED")
	}
	temporary := h.OwnerKind == "management" && h.OwnerID == r.PreparationID
	// The original Agent task and all dispatched platform children are joined.
	// This restores only the exact hold that this original operation retained.
	if err = a.settleAgentControlHold(ctx, r, h, false, true); err != nil {
		return response, err
	}
	if operation.ReturnApp != "" {
		if err = a.agentToolCall(ctx, r, operation.Request.Bootstrap.PrincipalID, "return", providers.AppRequest{Action: "ios-agent-control", AppID: operation.ReturnApp, IOSAgentControl: &providers.IOSAgentControlTool{Stage: "return", ControlPreparationID: r.PreparationID, RequestID: id}}); err != nil {
			return response, err
		}
	}
	return response, a.settleAgentControlHold(ctx, r, h, temporary, true)
}

func agentControlReadOnly(method string, input any) bool {
	if method == "status" || method == "events" || method == "source-observe" || method == "source-events" {
		return true
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return false
	}
	var fields map[string]any
	if json.Unmarshal(raw, &fields) != nil {
		return false
	}
	query, _ := fields["queryOnly"].(bool)
	kind, _ := fields["observationKind"].(string)
	return method == "routing" && (kind == "source-identity" || query) || method == "configuration-restore" && query
}
