package authority

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

type iosAgentResponseReadback struct {
	Contract                string         `json:"contract"`
	PreparationID           string         `json:"preparationId"`
	DeviceID                string         `json:"deviceId"`
	OperationID             string         `json:"operationId"`
	Method                  string         `json:"method"`
	ObservedAt              string         `json:"observedAt"`
	State                   string         `json:"state,omitempty"`
	Quiescent               bool           `json:"quiescent"`
	ResponseSHA256          string         `json:"responseSha256,omitempty"`
	HelloInterfacesVerified bool           `json:"helloInterfacesVerified,omitempty"`
	CauseCodes              []string       `json:"causeCodes,omitempty"`
	Diagnostic              map[string]any `json:"diagnostic,omitempty"`
}

type iosAgentResponseReadError struct {
	cause      error
	readbackID string
}

func (e *iosAgentResponseReadError) Error() string { return e.cause.Error() }
func (e *iosAgentResponseReadError) Unwrap() error { return e.cause }

// One original mailbox read; only pending publication returns without a durable
// observation. Error metadata is bounded by the owning provider and contains no
// command output, argv, bootstrap, request payload or credentials.
func (a *Authority) readAgentControlResponse(ctx context.Context, r contracts.PreparationRecord, d contracts.Device, id string, operation *iosAgentOperation) (contracts.IOSAgentControlResponse, error) {
	provider := a.providers["ios"].(providers.IOSAgentControlProvider)
	response, readErr := provider.ReadIOSAgentControl(ctx, d, operation.Request)
	var pending *providers.IOSAgentControlResponsePending
	if errors.As(readErr, &pending) || readErr == nil && response.State == "pending" {
		return response, readErr
	}
	readback := iosAgentResponseReadback{Contract: "ios_agent_control_response_readback_v1", PreparationID: r.PreparationID, DeviceID: r.DeviceID, OperationID: id, Method: operation.Request.Method, ObservedAt: store.Now()}
	if readErr == nil && operation.Request.Method == "hello" && response.State == "completed" && response.Quiescent {
		var hello struct {
			NetworkInterfaces contracts.NativeNetworkInterfaces `json:"networkInterfaces"`
		}
		if contracts.DecodeJSON([]byte(response.ResultJson), &hello) != nil || contracts.Validate("NativeNetworkInterfaces", hello.NetworkInterfaces) != nil {
			readErr = errors.New("IOS_AGENT_CONTROL_INTERFACE_FACTS_INVALID")
			readback.Diagnostic = map[string]any{"stage": "hello_interface_schema"}
		} else {
			readback.HelloInterfacesVerified = true
		}
	}
	if readErr != nil {
		readback.CauseCodes = providers.FailureCodes(readErr)
		var diagnostic interface{ IOSAgentControlReadDiagnostic() map[string]any }
		if errors.As(readErr, &diagnostic) {
			readback.Diagnostic = diagnostic.IOSAgentControlReadDiagnostic()
		}
	} else {
		readback.State, readback.Quiescent = response.State, response.Quiescent
		var err error
		readback.ResponseSHA256, err = agentHash(response)
		if err != nil {
			return response, err
		}
	}
	persist := context.WithoutCancel(ctx)
	var original iosAgentOperation
	revision, err := a.Store.GetInWorkspace(persist, "ios_agent_control_operation", id, r.WorkspaceID, &original)
	if err != nil {
		return response, errors.Join(readErr, err)
	}
	if !reflect.DeepEqual(original.Request, operation.Request) || original.HoldID != operation.HoldID || original.ReturnApp != operation.ReturnApp {
		return response, errors.Join(readErr, errors.New("IOS_AGENT_CONTROL_ORIGINAL_OPERATION_CHANGED"))
	}
	readbackID := store.ID("agent_readback")
	original.ReadbackID = readbackID
	if readErr == nil {
		if original.Response != nil && !reflect.DeepEqual(original.Response, &response) {
			return response, errors.New("IOS_AGENT_CONTROL_ORIGINAL_RESPONSE_CHANGED")
		}
		original.Response = &response
	}
	// A Runner handoff does not own this independent Agent mailbox. Preserve
	// the physical/control source and original foreground hold at publication.
	deviceGuard := store.Doc{Kind: "device", ID: d.DeviceID, ReadOnly: true, Check: func(raw json.RawMessage) error {
		var current contracts.Device
		if err := contracts.DecodeJSON(raw, &current); err != nil {
			return err
		}
		if current.DeviceID != d.DeviceID || current.Platform != d.Platform || current.Kind != d.Kind || current.PlatformIdentityRef != d.PlatformIdentityRef || current.Epoch != d.Epoch || current.HoldID != operation.HoldID || current.ActiveInputID != "" || !reflect.DeepEqual(current.IosAgentControl, d.IosAgentControl) {
			return errors.New("IOS_AGENT_CONTROL_RESPONSE_OWNER_CHANGED")
		}
		return nil
	}}
	err = a.Store.Batch(persist, []store.Doc{deviceGuard,
		{Kind: "ios_agent_control_readback", ID: readbackID, Workspace: r.WorkspaceID, Value: readback, CreateOnly: true},
		{Kind: "ios_agent_control_operation", ID: id, Workspace: r.WorkspaceID, Value: original, Expected: &revision},
	}, "device.agent_control_response_read", id, map[string]any{"readbackId": readbackID, "method": operation.Request.Method, "readFailed": readErr != nil})
	if err != nil {
		return response, errors.Join(readErr, err)
	}
	*operation = original
	if readErr != nil {
		return response, &iosAgentResponseReadError{readErr, readbackID}
	}
	return response, nil
}

// Reconcile only a dispatched current bootstrap's original hello. This does not
// call agentMailboxCall or any original tool dispatcher, publish ready, rewrite
// the unknown preparation step, or release its hold before normal Agent close.
func (a *Authority) reconcileIOSAgentBootstrap(ctx context.Context, r contracts.PreparationRecord, d contracts.Device) (contracts.IOSAgentControlBootstrap, error) {
	var bootstrap contracts.IOSAgentControlBootstrap
	raw, err := json.Marshal(r.BindingProof["iosAgentControlBootstrap"])
	if err != nil || contracts.DecodeJSON(raw, &bootstrap) != nil || contracts.Validate("IOSAgentControlBootstrap", bootstrap) != nil {
		return bootstrap, errors.New("IOS_AGENT_CONTROL_BOOTSTRAP_UNCONFIRMED")
	}
	// The Agent mailbox belongs to the physical device and frozen bootstrap,
	// not the replaceable UI Runner. Engine stop may already have retired that
	// Runner's preparation/session. CoreDevice brackets the mailbox read, while
	// the original foreground hold/epoch is checked independently below.
	if d.DeviceID != r.DeviceID || r.BaseDevice.DeviceID != d.DeviceID || d.Platform != "ios" || r.BaseDevice.Platform != d.Platform || d.Kind != "physical" || r.BaseDevice.Kind != d.Kind || d.PlatformIdentityRef == "" || r.BaseDevice.PlatformIdentityRef != d.PlatformIdentityRef || d.ActiveInputID != "" || bootstrap.ControlPreparationID != r.PreparationID || bootstrap.DeviceID != r.DeviceID || bootstrap.WorkspaceID != r.WorkspaceID || bootstrap.NetworkSessionID != providers.Parameter(r, "networkSessionId") || bootstrap.EngineIdentity != r.StudioInstance || bootstrap.PrincipalID != providers.Parameter(r, "principalId") || bootstrap.HardwareIdentity != d.PlatformIdentityRef {
		return bootstrap, errors.New("IOS_AGENT_CONTROL_BOOTSTRAP_OWNER_CHANGED")
	}
	var owner iosAgentOwner
	if _, err = a.Store.Get(ctx, "ios_agent_control_owner", r.DeviceID, &owner); err != nil {
		return bootstrap, err
	}
	if owner.PreparationID != r.PreparationID || owner.SessionID != bootstrap.NetworkSessionID || owner.WorkspaceID != r.WorkspaceID {
		return bootstrap, errors.New("IOS_AGENT_CONTROL_OWNER_CHANGED")
	}
	id := "agent_request_" + digest.Hash([]byte(r.PreparationID+":hello:"))
	var operation iosAgentOperation
	if _, err = a.Store.GetInWorkspace(ctx, "ios_agent_control_operation", id, r.WorkspaceID, &operation); err != nil {
		return bootstrap, err
	}
	bootstrapHash, err := agentHash(bootstrap)
	if err != nil {
		return bootstrap, err
	}
	q := operation.Request
	if contracts.Validate("IOSAgentControlRequest", q) != nil || q.RequestID != id || q.Method != "hello" || !reflect.DeepEqual(q.Bootstrap, bootstrap) || q.BootstrapSHA256 != bootstrapHash || q.PayloadJson != "{}" || q.PayloadSHA256 != digest.Hash([]byte("{}")) || operation.ReturnApp != "" || operation.HoldID == "" || operation.HoldID != d.HoldID {
		return bootstrap, errors.New("IOS_AGENT_CONTROL_ORIGINAL_OPERATION_CHANGED")
	}
	hold, err := a.Hold(ctx, operation.HoldID, r.WorkspaceID)
	if err != nil {
		return bootstrap, err
	}
	if hold.DeviceID != r.DeviceID || hold.WorkspaceID != r.WorkspaceID || hold.Epoch != d.Epoch || hold.OwnerKind != "management" || hold.OwnerID != r.PreparationID || hold.PrincipalID != bootstrap.PrincipalID || hold.State != "active" && hold.State != "needs_attention" {
		return bootstrap, errors.New("IOS_AGENT_CONTROL_FOREGROUND_OWNER_CHANGED")
	}
	for _, required := range []struct{ stage, request string }{{"install", r.PreparationID + ":install"}, {"initialize", r.PreparationID + ":initialize"}, {"deliver", id}, {"wake", id}} {
		toolID := r.PreparationID + ":" + required.request + ":" + required.stage
		var tool iosAgentTool
		if _, err = a.Store.GetInWorkspace(ctx, "ios_agent_control_tool", toolID, r.WorkspaceID, &tool); err != nil {
			return bootstrap, err
		}
		spec := tool.Binding.Spec
		request := spec.Request.IOSAgentControl
		requestHash, err := agentHash(spec.Request)
		if err != nil {
			return bootstrap, err
		}
		if !tool.Dispatched || tool.Result == nil || tool.Result.Outcome != "settled_ok" || tool.Result.Proof == "" || request == nil || request.Stage != required.stage || request.RequestID != required.request || request.ControlPreparationID != r.PreparationID || spec.OperationID != toolID || spec.WorkspaceID != r.WorkspaceID || spec.PrincipalID != bootstrap.PrincipalID || spec.HoldID != hold.HoldID || spec.RequestHash != requestHash || spec.Device.DeviceID != r.DeviceID || spec.Device.PlatformIdentityRef != d.PlatformIdentityRef || spec.Request.Action != "ios-agent-control" || spec.Request.AppID != "dev.vilox.agent" {
			return bootstrap, errors.New("IOS_AGENT_CONTROL_BOOTSTRAP_TOOL_UNCONFIRMED")
		}
		snapshot, err := a.AppSources.Inspect(ctx, tool.Binding)
		if err != nil {
			return bootstrap, err
		}
		if !snapshot.Closed || snapshot.Alive || !reflect.DeepEqual(snapshot.Journal.Binding, tool.Binding) || !reflect.DeepEqual(snapshot.Journal.Result, tool.Result) {
			return bootstrap, errors.New("IOS_AGENT_CONTROL_TOOL_NOT_JOINED")
		}
		var closure contracts.ResourceClosure
		if _, err = a.Store.GetInWorkspace(ctx, "closure", toolID, r.WorkspaceID, &closure); err != nil {
			return bootstrap, err
		}
		if closure.ResourceID != toolID || closure.Kind != "ios_agent_control_tool" || closure.OwnerScope != "studio" || closure.OwnerID != r.PreparationID || closure.DeviceID != r.DeviceID || closure.Status != "closed" || closure.ProofRef != "agent-tool-terminal:"+toolID+":"+digest.Hash([]byte(tool.Result.Proof)) {
			return bootstrap, errors.New("IOS_AGENT_CONTROL_BOOTSTRAP_TOOL_UNCONFIRMED")
		}
	}
	response, err := a.readAgentControlResponse(ctx, r, d, id, &operation)
	if err != nil {
		return bootstrap, err
	}
	if response.State != "completed" || !response.Quiescent {
		return bootstrap, errors.New("IOS_AGENT_CONTROL_ORIGINAL_OPERATION_UNCONFIRMED")
	}
	// The exact original hello and platform children have settled. Reactivate
	// this same hold only for the already-authorized close lifecycle.
	return bootstrap, a.settleAgentControlHold(ctx, r, hold, false, true)
}
