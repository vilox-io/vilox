package authority

import (
	"context"
	"errors"
	"reflect"

	"dev.vilox/engine/internal/contracts"
)

type iosAgentRebindHelloKey struct{}

// RebindNetworkInterfaces reads the current getifaddrs facts of an iPhone
// whose Session is rebinding to a new carrier. It reuses the Session's own
// ready Agent control (same preparation, bootstrap and source identity) and
// sends one fresh hello keyed by the rebind request, so a retry observes the
// same original response instead of dispatching again. Agent control, its
// owner slot and the persistent VPN configuration are not changed.
func (a *Authority) RebindNetworkInterfaces(ctx context.Context, expected contracts.Device, workspace, session, principal, requestID string) (contracts.Device, []contracts.NativeNetworkInterface, error) {
	if requestID == "" {
		return expected, nil, errors.New("NETWORK_ROUTE_INTERFACE_FACTS_INVALID")
	}
	var network contracts.NetworkSession
	if _, err := a.Store.GetInWorkspace(ctx, "network_session", session, workspace, &network); err != nil {
		return expected, nil, err
	}
	owner := network.Owner.PrincipalID
	if network.Owner.Kind != "manual" {
		owner = network.Handover.ManualOwner.PrincipalID
	}
	if network.State == "opening" || network.State == "ended" || network.DeviceID != expected.DeviceID || owner != principal ||
		network.Capture.Facts.RebindState != "verifying" || expected.Platform != "ios" || expected.Kind != "physical" {
		return expected, nil, errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	current, err := a.Device(ctx, expected.DeviceID)
	if err != nil {
		return current, nil, err
	}
	if err = rebindDeviceUnchanged(network, expected, current); err != nil {
		return current, nil, err
	}
	binding := current.IosAgentControl
	if current.PlatformIdentityRef != expected.PlatformIdentityRef || !reflect.DeepEqual(binding, expected.IosAgentControl) {
		return current, nil, errors.New("NETWORK_ROUTE_DEVICE_CHANGED")
	}
	if binding.ControlPreparationID == "" || binding.State != "ready" || binding.NetworkSessionID != session || binding.WorkspaceID != workspace {
		return current, nil, errors.New("IOS_AGENT_CONTROL_NOT_PREPARED")
	}
	var hello struct {
		NetworkInterfaces contracts.NativeNetworkInterfaces `json:"networkInterfaces"`
	}
	call := context.WithValue(ctx, iosAgentRebindHelloKey{}, true)
	if err = a.IOSAgentControlCall(call, current, "hello", map[string]any{"requestId": requestID}, &hello); err != nil {
		return current, nil, err
	}
	if contracts.Validate("NativeNetworkInterfaces", hello.NetworkInterfaces) != nil {
		return current, nil, errors.New("IOS_AGENT_CONTROL_INTERFACE_FACTS_INVALID")
	}
	after, err := a.Device(ctx, expected.DeviceID)
	if err != nil {
		return after, nil, err
	}
	if err = rebindDeviceUnchanged(network, expected, after); err != nil {
		return after, nil, err
	}
	if after.PlatformIdentityRef != current.PlatformIdentityRef || !reflect.DeepEqual(after.IosAgentControl, binding) {
		return after, nil, errors.New("NETWORK_ROUTE_DEVICE_CHANGED")
	}
	if hello.NetworkInterfaces.Status != "available" {
		return after, nil, errors.New("NATIVE_NETWORK_INTERFACES_UNAVAILABLE")
	}
	return after, hello.NetworkInterfaces.Interfaces, nil
}

// rebindDeviceUnchanged requires the expected device, the same frozen
// identity and boot, and the same carrier generation Begin recorded. Identity
// and boot changes carry the lifecycle's cut_pending codes.
func rebindDeviceUnchanged(network contracts.NetworkSession, expected, current contracts.Device) error {
	scope := network.Capture.Scope
	if current.DeviceID != network.DeviceID || current.PlatformIdentityRef != expected.PlatformIdentityRef ||
		scope.DeviceIdentity != "" && current.PlatformIdentityRef != scope.DeviceIdentity {
		return errors.New("DEVICE_IDENTITY_CHANGED")
	}
	if current.BootIdentity != expected.BootIdentity || scope.BootIdentity != "" && current.BootIdentity != scope.BootIdentity {
		return errors.New("DEVICE_BOOT_CHANGED")
	}
	if expected.ConnectionGeneration == "" || current.ConnectionGeneration != expected.ConnectionGeneration ||
		network.Capture.Facts.ConnectionGeneration != expected.ConnectionGeneration {
		return errors.New("NETWORK_TEST_SESSION_REBIND_CHANGED")
	}
	return nil
}
