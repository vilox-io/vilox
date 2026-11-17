package authority

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"

	"dev.vilox/engine/internal/contracts"
)

// Automatic iPhone opening first persists its real session owner. Its newly
// completed independent Agent hello, not a UI Runner or historical delivery,
// supplies this session's original getifaddrs observation.
func (a *Authority) NetworkInterfaces(ctx context.Context, expected contracts.Device, workspace, session, principal string) (contracts.Device, []contracts.NativeNetworkInterface, error) {
	var planned contracts.NetworkSession
	if _, err := a.Store.GetInWorkspace(ctx, "network_session", session, workspace, &planned); err != nil {
		return expected, nil, err
	}
	if planned.State != "opening" || planned.DeviceID != expected.DeviceID || planned.Owner.Kind != "manual" || planned.Owner.PrincipalID != principal || planned.Address != "" || planned.SourceAddress != "" || expected.Platform != "ios" || expected.Kind != "physical" {
		return expected, nil, errors.New("NETWORK_ROUTE_OPENING_SESSION_REQUIRED")
	}
	prepared, err := a.PrepareIOSAgentControl(ctx, workspace, session, principal)
	if err != nil {
		return prepared, nil, err
	}
	binding := prepared.IosAgentControl
	if binding.ControlPreparationID == "" || binding.State != "ready" || binding.NetworkSessionID != session || binding.WorkspaceID != workspace {
		return prepared, nil, errors.New("IOS_AGENT_CONTROL_NOT_PREPARED")
	}
	var source contracts.PreparationRecord
	if _, err = a.Store.GetInWorkspace(ctx, "preparation", binding.ControlPreparationID, workspace, &source); err != nil {
		return prepared, nil, err
	}
	var requestID string
	if value, ok := source.BindingProof["iosAgentHelloRequestId"].(string); ok {
		requestID = value
	}
	if source.Kind != "agent_control" || source.State != "completed" || requestID == "" {
		return prepared, nil, errors.New("IOS_AGENT_CONTROL_INTERFACE_FACTS_INVALID")
	}
	var original iosAgentOperation
	if _, err = a.Store.GetInWorkspace(ctx, "ios_agent_control_operation", requestID, workspace, &original); err != nil {
		return prepared, nil, err
	}
	if original.Request.Method != "hello" || original.Request.Bootstrap.NetworkSessionID != session || original.Request.Bootstrap.ControlPreparationID != source.PreparationID || original.Request.Bootstrap.PrincipalID != principal || original.Response == nil || original.Response.State != "completed" || !original.Response.Quiescent || original.Response.BootstrapSHA256 != binding.BootstrapSHA256 || !reflect.DeepEqual(original.Response.SourceIdentity, binding.SourceIdentity) {
		return prepared, nil, errors.New("IOS_AGENT_CONTROL_INTERFACE_FACTS_INVALID")
	}
	var hello struct {
		NetworkInterfaces contracts.NativeNetworkInterfaces `json:"networkInterfaces"`
	}
	if contracts.DecodeJSON([]byte(original.Response.ResultJson), &hello) != nil || contracts.Validate("NativeNetworkInterfaces", hello.NetworkInterfaces) != nil {
		return prepared, nil, errors.New("IOS_AGENT_CONTROL_INTERFACE_FACTS_INVALID")
	}
	var currentSession contracts.NetworkSession
	if _, err = a.Store.GetInWorkspace(ctx, "network_session", session, workspace, &currentSession); err != nil {
		return prepared, nil, err
	}
	plannedBytes, marshalErr := json.Marshal(planned)
	if marshalErr != nil {
		return prepared, nil, marshalErr
	}
	currentBytes, marshalErr := json.Marshal(currentSession)
	if marshalErr != nil {
		return prepared, nil, marshalErr
	}
	current, err := a.Device(ctx, expected.DeviceID)
	if err != nil {
		return current, nil, err
	}
	if string(plannedBytes) != string(currentBytes) || current.PlatformIdentityRef != expected.PlatformIdentityRef || current.Epoch != expected.Epoch || !reflect.DeepEqual(current.IosAgentControl, binding) {
		return current, nil, errors.New("NETWORK_ROUTE_DEVICE_CHANGED")
	}
	if hello.NetworkInterfaces.Status != "available" {
		return current, nil, errors.New("NATIVE_NETWORK_INTERFACES_UNAVAILABLE")
	}
	return current, hello.NetworkInterfaces.Interfaces, nil
}
