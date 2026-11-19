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

type iosAgentOwnerReadback struct {
	Contract         string         `json:"contract"`
	PreparationID    string         `json:"preparationId"`
	DeviceID         string         `json:"deviceId"`
	ObservedAt       string         `json:"observedAt"`
	BootstrapSHA256  string         `json:"bootstrapSha256"`
	OwnerVerified    bool           `json:"ownerVerified"`
	Closed           bool           `json:"closed"`
	CloseOperationID string         `json:"closeOperationId,omitempty"`
	ResponseSHA256   string         `json:"responseSha256,omitempty"`
	CauseCodes       []string       `json:"causeCodes,omitempty"`
	Diagnostic       map[string]any `json:"diagnostic,omitempty"`
}

// A matching open admission authorizes only its own close, not hello success.
// Persist even an unsuccessful read without changing the original hello.
func (a *Authority) readAgentBootstrapOwner(ctx context.Context, r contracts.PreparationRecord, d contracts.Device, bootstrap contracts.IOSAgentControlBootstrap, originalID string, original iosAgentOperation) error {
	provider, ok := a.providers["ios"].(providers.IOSAgentControlOwnerProvider)
	if !ok {
		return errors.New("IOS_AGENT_CONTROL_OWNER_READER_REQUIRED")
	}
	owner, readErr := provider.ReadIOSAgentControlOwner(ctx, d, bootstrap)
	readback := iosAgentOwnerReadback{Contract: "ios_agent_control_owner_readback_v1", PreparationID: r.PreparationID, DeviceID: r.DeviceID, ObservedAt: store.Now(), BootstrapSHA256: original.Request.BootstrapSHA256}
	docs := []store.Doc{}
	if readErr == nil && owner.BootstrapSHA256 != original.Request.BootstrapSHA256 {
		readErr = errors.New("IOS_AGENT_CONTROL_OWNER_CHANGED")
	}
	if readErr == nil && owner.Closed {
		id := "agent_request_" + digest.Hash([]byte(r.PreparationID+":close:"))
		var closeOperation iosAgentOperation
		revision, err := a.Store.GetInWorkspace(ctx, "ios_agent_control_operation", id, r.WorkspaceID, &closeOperation)
		q := closeOperation.Request
		response := owner.TerminalResponse
		if err != nil {
			readErr = err
		} else if contracts.Validate("IOSAgentControlRequest", q) != nil || q.Method != "close" || q.RequestID != id || !reflect.DeepEqual(q.Bootstrap, bootstrap) || q.BootstrapSHA256 != original.Request.BootstrapSHA256 || q.PayloadJson != "{}" || q.PayloadSHA256 != digest.Hash([]byte("{}")) || closeOperation.ReturnApp != "" || closeOperation.HoldID != original.HoldID || response == nil || response.RequestID != q.RequestID || response.Nonce != q.Nonce || response.PayloadSHA256 != q.PayloadSHA256 || closeOperation.Response != nil && !reflect.DeepEqual(closeOperation.Response, response) {
			readErr = errors.New("IOS_AGENT_CONTROL_OWNER_CLOSE_IDENTITY_CHANGED")
		} else {
			readback.CloseOperationID = id
			readback.ResponseSHA256, readErr = agentHash(response)
			if readErr == nil {
				closeOperation.Response = response
				docs = append(docs, store.Doc{Kind: "ios_agent_control_operation", ID: id, Workspace: r.WorkspaceID, Value: closeOperation, Expected: &revision})
			}
		}
	}
	if readErr != nil {
		readback.CauseCodes = providers.FailureCodes(readErr)
		var diagnostic interface{ IOSAgentControlReadDiagnostic() map[string]any }
		if errors.As(readErr, &diagnostic) {
			readback.Diagnostic = diagnostic.IOSAgentControlReadDiagnostic()
		}
	} else {
		readback.OwnerVerified, readback.Closed = true, owner.Closed
	}
	readbackID := store.ID("agent_owner_readback")
	docs = append(docs,
		store.Doc{Kind: "device", ID: d.DeviceID, ReadOnly: true, Check: func(raw json.RawMessage) error {
			var current contracts.Device
			if err := contracts.DecodeJSON(raw, &current); err != nil {
				return err
			}
			if current.DeviceID != d.DeviceID || current.Platform != d.Platform || current.Kind != d.Kind || current.PlatformIdentityRef != d.PlatformIdentityRef || current.Epoch != d.Epoch || current.HoldID != original.HoldID || current.ActiveInputID != "" || !reflect.DeepEqual(current.IosAgentControl, d.IosAgentControl) {
				return errors.New("IOS_AGENT_CONTROL_RESPONSE_OWNER_CHANGED")
			}
			return nil
		}},
		store.Doc{Kind: "ios_agent_control_owner", ID: r.DeviceID, ReadOnly: true, Check: func(raw json.RawMessage) error {
			var current iosAgentOwner
			if contracts.DecodeJSON(raw, &current) != nil || current.PreparationID != r.PreparationID || current.SessionID != bootstrap.NetworkSessionID || current.WorkspaceID != r.WorkspaceID {
				return errors.New("IOS_AGENT_CONTROL_OWNER_CHANGED")
			}
			return nil
		}},
		store.Doc{Kind: "ios_agent_control_operation", ID: originalID, Workspace: r.WorkspaceID, ReadOnly: true, Check: func(raw json.RawMessage) error {
			var current iosAgentOperation
			if contracts.DecodeJSON(raw, &current) != nil || !reflect.DeepEqual(current, original) {
				return errors.New("IOS_AGENT_CONTROL_ORIGINAL_OPERATION_CHANGED")
			}
			return nil
		}},
		store.Doc{Kind: "ios_agent_control_owner_readback", ID: readbackID, Workspace: r.WorkspaceID, Value: readback, CreateOnly: true},
	)
	if err := a.Store.Batch(context.WithoutCancel(ctx), docs, "device.agent_control_owner_read", r.PreparationID, map[string]any{"readbackId": readbackID, "readFailed": readErr != nil}); err != nil {
		return errors.Join(readErr, err)
	}
	if readErr != nil {
		return &iosAgentResponseReadError{readErr, readbackID}
	}
	return nil
}

type iosAgentBootstrapClosure struct {
	bootstrap   *contracts.IOSAgentControlBootstrap
	noWakeProof string
}

// Reconcile a dispatched bootstrap's own admission only after all original
// platform children joined. Never replay hello or upgrade its unknown step.
func (a *Authority) reconcileIOSAgentBootstrap(ctx context.Context, r contracts.PreparationRecord, d contracts.Device) (iosAgentBootstrapClosure, error) {
	var resolution iosAgentBootstrapClosure
	var bootstrap contracts.IOSAgentControlBootstrap
	raw, err := json.Marshal(r.BindingProof["iosAgentControlBootstrap"])
	if err != nil || contracts.DecodeJSON(raw, &bootstrap) != nil || contracts.Validate("IOSAgentControlBootstrap", bootstrap) != nil {
		return resolution, errors.New("IOS_AGENT_CONTROL_BOOTSTRAP_UNCONFIRMED")
	}
	// The Agent mailbox belongs to the physical device and frozen bootstrap,
	// not the replaceable UI Runner. Engine stop may already have retired that
	// Runner's preparation/session. CoreDevice brackets the mailbox read, while
	// the original foreground hold/epoch is checked independently below.
	if d.DeviceID != r.DeviceID || r.BaseDevice.DeviceID != d.DeviceID || d.Platform != "ios" || r.BaseDevice.Platform != d.Platform || d.Kind != "physical" || r.BaseDevice.Kind != d.Kind || d.PlatformIdentityRef == "" || r.BaseDevice.PlatformIdentityRef != d.PlatformIdentityRef || d.ActiveInputID != "" || bootstrap.ControlPreparationID != r.PreparationID || bootstrap.DeviceID != r.DeviceID || bootstrap.WorkspaceID != r.WorkspaceID || bootstrap.NetworkSessionID != providers.Parameter(r, "networkSessionId") || bootstrap.EngineIdentity != r.StudioInstance || bootstrap.PrincipalID != providers.Parameter(r, "principalId") || bootstrap.HardwareIdentity != d.PlatformIdentityRef {
		return resolution, errors.New("IOS_AGENT_CONTROL_BOOTSTRAP_OWNER_CHANGED")
	}
	var owner iosAgentOwner
	if _, err = a.Store.Get(ctx, "ios_agent_control_owner", r.DeviceID, &owner); err != nil {
		return resolution, err
	}
	if owner.PreparationID != r.PreparationID || owner.SessionID != bootstrap.NetworkSessionID || owner.WorkspaceID != r.WorkspaceID {
		return resolution, errors.New("IOS_AGENT_CONTROL_OWNER_CHANGED")
	}
	id := "agent_request_" + digest.Hash([]byte(r.PreparationID+":hello:"))
	var operation iosAgentOperation
	if _, err = a.Store.GetInWorkspace(ctx, "ios_agent_control_operation", id, r.WorkspaceID, &operation); err != nil {
		return resolution, err
	}
	bootstrapHash, err := agentHash(bootstrap)
	if err != nil {
		return resolution, err
	}
	q := operation.Request
	if contracts.Validate("IOSAgentControlRequest", q) != nil || q.RequestID != id || q.Method != "hello" || !reflect.DeepEqual(q.Bootstrap, bootstrap) || q.BootstrapSHA256 != bootstrapHash || q.PayloadJson != "{}" || q.PayloadSHA256 != digest.Hash([]byte("{}")) || operation.ReturnApp != "" || operation.HoldID == "" || operation.HoldID != d.HoldID {
		return resolution, errors.New("IOS_AGENT_CONTROL_ORIGINAL_OPERATION_CHANGED")
	}
	hold, err := a.Hold(ctx, operation.HoldID, r.WorkspaceID)
	if err != nil {
		return resolution, err
	}
	if hold.DeviceID != r.DeviceID || hold.WorkspaceID != r.WorkspaceID || hold.Epoch != d.Epoch || hold.OwnerKind != "management" || hold.OwnerID != r.PreparationID || hold.PrincipalID != bootstrap.PrincipalID || hold.State != "active" && hold.State != "needs_attention" {
		return resolution, errors.New("IOS_AGENT_CONTROL_FOREGROUND_OWNER_CHANGED")
	}
	var wakeReceipt []byte
	for _, required := range []struct{ stage, request string }{{"install", r.PreparationID + ":install"}, {"initialize", r.PreparationID + ":initialize"}, {"deliver", id}, {"wake", id}} {
		toolID := r.PreparationID + ":" + required.request + ":" + required.stage
		var tool iosAgentTool
		if _, err = a.Store.GetInWorkspace(ctx, "ios_agent_control_tool", toolID, r.WorkspaceID, &tool); err != nil {
			return resolution, err
		}
		spec := tool.Binding.Spec
		request := spec.Request.IOSAgentControl
		requestHash, err := agentHash(spec.Request)
		if err != nil {
			return resolution, err
		}
		if !tool.Dispatched || tool.Result == nil || tool.Result.Outcome != "settled_ok" || tool.Result.Proof == "" || request == nil || request.Stage != required.stage || request.RequestID != required.request || request.ControlPreparationID != r.PreparationID || spec.OperationID != toolID || spec.WorkspaceID != r.WorkspaceID || spec.PrincipalID != bootstrap.PrincipalID || spec.HoldID != hold.HoldID || spec.RequestHash != requestHash || spec.Device.DeviceID != r.DeviceID || spec.Device.PlatformIdentityRef != d.PlatformIdentityRef || spec.Request.Action != "ios-agent-control" || spec.Request.AppID != "dev.vilox.agent" {
			return resolution, errors.New("IOS_AGENT_CONTROL_BOOTSTRAP_TOOL_UNCONFIRMED")
		}
		snapshot, err := a.AppSources.Inspect(ctx, tool.Binding)
		if err != nil {
			return resolution, err
		}
		if !snapshot.Closed || snapshot.Alive || !reflect.DeepEqual(snapshot.Journal.Binding, tool.Binding) || !reflect.DeepEqual(snapshot.Journal.Result, tool.Result) {
			return resolution, errors.New("IOS_AGENT_CONTROL_TOOL_NOT_JOINED")
		}
		var closure contracts.ResourceClosure
		if _, err = a.Store.GetInWorkspace(ctx, "closure", toolID, r.WorkspaceID, &closure); err != nil {
			return resolution, err
		}
		if closure.ResourceID != toolID || closure.Kind != "ios_agent_control_tool" || closure.OwnerScope != "studio" || closure.OwnerID != r.PreparationID || closure.DeviceID != r.DeviceID || closure.Status != "closed" || closure.ProofRef != "agent-tool-terminal:"+toolID+":"+digest.Hash([]byte(tool.Result.Proof)) {
			return resolution, errors.New("IOS_AGENT_CONTROL_BOOTSTRAP_TOOL_UNCONFIRMED")
		}
		if required.stage == "wake" && len(snapshot.Journal.Commands) == 1 {
			command := snapshot.Journal.Commands[0]
			if command.ExitCode == 0 && command.FinishedAt != "" && command.OutputComplete && command.ChildrenClosed && command.Signal == "" && command.ErrorCode == "" && tool.Result.Proof == "paired-agent-control-wake:"+id+":"+digest.Hash(command.Stdout) {
				wakeReceipt = command.Stdout
			}
		}
	}
	if observer, ok := a.providers["ios"].(providers.IOSAgentControlWakeObserver); ok && operation.Response == nil && len(wakeReceipt) != 0 {
		noWake, err := observer.IOSAgentWakeNotDelivered(ctx, d, q, wakeReceipt)
		if err != nil {
			return resolution, err
		}
		if noWake {
			// The original watcher and all four platform tools are closed. Only
			// hello was attempted; no ready control binding was ever published.
			// The owner check below remains mandatory for an actual wake.
			operations, err := a.Store.List(ctx, "ios_agent_control_operation", r.WorkspaceID)
			if err != nil {
				return resolution, err
			}
			for _, raw := range operations {
				var other iosAgentOperation
				if err = contracts.DecodeJSON(raw, &other); err != nil {
					return resolution, err
				}
				if other.Request.Bootstrap.ControlPreparationID == r.PreparationID && !reflect.DeepEqual(other, operation) {
					return resolution, errors.New("IOS_AGENT_CONTROL_BOOTSTRAP_HAS_OTHER_OPERATIONS")
				}
			}
			resolution.noWakeProof = "ios-agent-control-wake-not-delivered:" + r.PreparationID + ":" + digest.Hash(wakeReceipt)
			return resolution, nil
		}
	}
	if err = a.readAgentBootstrapOwner(ctx, r, d, bootstrap, id, operation); err != nil {
		return resolution, err
	}
	// The actual owner and platform children are independently confirmed.
	// Reactivate this same hold solely for the authorized close lifecycle.
	resolution.bootstrap = &bootstrap
	return resolution, a.settleAgentControlHold(ctx, r, hold, false, true)
}
