package authority

import (
	"context"
	"errors"
	"reflect"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func (a *Authority) lifecycleSources(ctx context.Context, workspace, device string) ([]nativeLifecycleSource, error) {
	d, err := a.Device(ctx, device)
	if err != nil {
		return nil, err
	}
	if d.HoldID == "" {
		return nil, nil
	}
	h, err := a.Hold(ctx, d.HoldID, workspace)
	if err != nil {
		return nil, err
	}
	rows, err := a.Store.PendingRecoveryClosures(ctx, workspace, h.OwnerID)
	if err != nil {
		return nil, err
	}
	out := []nativeLifecycleSource{}
	for _, raw := range rows {
		var closure contracts.ResourceClosure
		if err = contracts.DecodeJSON(raw, &closure); err != nil {
			return nil, err
		}
		if closure.Kind != "native_lifecycle_source" || closure.DeviceID != device {
			continue
		}
		inputID, _ := closure.Metadata["inputId"].(string)
		if inputID == "" || closure.ResourceID != lifecycleClosureID(inputID) {
			return nil, errors.New("NATIVE_LIFECYCLE_CLOSURE_MISMATCH")
		}
		var input contracts.NativeInput
		if _, err = a.Store.GetInWorkspace(ctx, "input", inputID, workspace, &input); err != nil {
			return nil, err
		}
		source, err := a.nativeLifecycleSource(ctx, workspace, input)
		if err != nil {
			return nil, err
		}
		if source.Spec.HoldID != h.HoldID || source.Spec.OwnerID != h.OwnerID {
			return nil, errors.New("NATIVE_LIFECYCLE_OWNER_MISMATCH")
		}
		out = append(out, source)
	}
	return out, nil
}

func (a *Authority) originalLifecycleInput(ctx context.Context, s nativeLifecycleSource) (contracts.NativeInput, error) {
	var i contracts.NativeInput
	if _, err := a.Store.GetInWorkspace(ctx, "input", s.Spec.Command.InputID, s.Spec.WorkspaceID, &i); err != nil {
		return i, err
	}
	verified, err := a.nativeLifecycleSource(ctx, s.Spec.WorkspaceID, i)
	if err != nil {
		return i, err
	}
	if !reflect.DeepEqual(verified.Spec, s.Spec) {
		return i, errors.New("NATIVE_LIFECYCLE_SOURCE_CHANGED")
	}
	return i, nil
}

func lifecycleDeviceMatches(original, current contracts.Device) bool {
	return original.DeviceID == current.DeviceID && original.Platform == current.Platform && original.Kind == current.Kind && original.PlatformIdentityRef == current.PlatformIdentityRef && original.BootIdentity == current.BootIdentity && original.ProviderInstance == current.ProviderInstance && original.ControllerBinding == current.ControllerBinding && original.PreparationID == current.PreparationID
}

func (a *Authority) stopNativeLifecycleSources(ctx context.Context, workspace string, d contracts.Device) error {
	sources, err := a.lifecycleSources(ctx, workspace, d.DeviceID)
	if err != nil {
		return err
	}
	active := false
	for _, s := range sources {
		active = active || s.Phase != "closed"
	}
	if !active {
		return nil
	}
	// Cancel only the source calls; UI journal fencing keeps its existing
	// independent semantics. The provider must actually return before retirement.
	if err = a.closeLifecycleCalls(ctx, d.DeviceID); err != nil {
		return err
	}
	return a.retireNativeLifecycleSources(ctx, workspace, d)
}

func (a *Authority) retireNativeLifecycleSources(ctx context.Context, workspace string, expected contracts.Device) error {
	sources, err := a.lifecycleSources(ctx, workspace, expected.DeviceID)
	if err != nil {
		return err
	}
	for _, source := range sources {
		if source.Phase == "closed" {
			continue
		}
		lane := a.lane(expected.DeviceID)
		lane.Lock()
		current, readErr := a.Device(ctx, expected.DeviceID)
		if readErr == nil && (!sameRecoveryGeneration(expected, current) || !current.Fenced || current.HoldID != source.Spec.HoldID || !lifecycleDeviceMatches(source.Spec.Device, current)) {
			readErr = errors.New("NATIVE_LIFECYCLE_RECOVERY_OWNER_CHANGED")
		}
		var i contracts.NativeInput
		if readErr == nil {
			i, readErr = a.originalLifecycleInput(ctx, source)
		}
		lane.Unlock()
		if readErr != nil {
			return readErr
		}
		p, ok := a.providers[source.Spec.Device.Platform].(providers.LifecycleSource)
		if !ok {
			return errors.New("NATIVE_LIFECYCLE_SOURCE_UNAVAILABLE")
		}
		if source.Phase == "reserved" {
			if _, err = a.completeReservedLifecycle(i, source, errors.New("NATIVE_LIFECYCLE_NOT_DISPATCHED")); err != nil && err.Error() != "NATIVE_LIFECYCLE_NOT_DISPATCHED" {
				return err
			}
			continue
		}
		if _, err = a.retireLifecycleSource(ctx, i, source, p); err != nil {
			return err
		}
		saved, err := a.nativeLifecycleSource(ctx, workspace, i)
		if err != nil {
			return err
		}
		if saved.Phase != "closed" {
			return errors.New("NATIVE_LIFECYCLE_SOURCE_CLOSURE_UNCONFIRMED")
		}
	}
	return nil
}

func (a *Authority) reconcileNativeLifecycleSources(ctx context.Context, workspace string, expected contracts.Device) error {
	sources, err := a.lifecycleSources(ctx, workspace, expected.DeviceID)
	if err != nil {
		return err
	}
	active := false
	for _, s := range sources {
		active = active || s.Phase != "closed"
	}
	if !active {
		return nil
	}
	lane := a.lane(expected.DeviceID)
	lane.Lock()
	current, readErr := a.Device(ctx, expected.DeviceID)
	if readErr == nil && (!sameRecoveryGeneration(expected, current) || !current.Fenced) {
		readErr = errors.New("RECOVERY_STATE_CHANGED")
	}
	lane.Unlock()
	if readErr != nil {
		return readErr
	}
	// A read of the old operation is never a second Dispatch. Reconcile first
	// permanently closes the original gate, then imports only its original bytes.
	if err = a.closeLifecycleCalls(ctx, expected.DeviceID); err != nil {
		return err
	}
	return a.retireNativeLifecycleSources(ctx, workspace, expected)
}

func (a *Authority) recoverNativeLifecycleSources(ctx context.Context) error {
	devices, err := a.Store.ControlledDevices(ctx)
	if err != nil {
		return err
	}
	for _, device := range devices {
		var hold contracts.Hold
		if _, err = a.Store.Get(ctx, "hold", device.HoldID, &hold); err != nil {
			return err
		}
		sources, err := a.lifecycleSources(ctx, hold.WorkspaceID, device.DeviceID)
		if err != nil {
			return err
		}
		for _, source := range sources {
			i, err := a.originalLifecycleInput(ctx, source)
			if err != nil {
				return err
			}
			if source.Phase == "reserved" {
				if _, err = a.completeReservedLifecycle(i, source, errors.New("NATIVE_LIFECYCLE_NOT_DISPATCHED")); err != nil && err.Error() != "NATIVE_LIFECYCLE_NOT_DISPATCHED" {
					return err
				}
				continue
			}
			d, err := a.Device(ctx, i.DeviceID)
			if err != nil {
				return err
			}
			d.Fenced = true
			// Restart never renews a permit, resumes a composite phase or reopens the
			// author path. Only indexed unresolved owners are visited.
			if err = a.Store.Put(ctx, "device", d.DeviceID, "", d); err != nil {
				return err
			}
		}
	}
	return nil
}
