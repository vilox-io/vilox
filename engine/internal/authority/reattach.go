package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"errors"
)

func (a *Authority) Reattach(ctx context.Context, workspace, device string) (contracts.Device, error) {
	d, e := a.Device(ctx, device)
	if e != nil {
		return d, e
	}
	if e = a.preparationBindingReady(ctx, d); e != nil {
		return d, e
	}
	if d.HoldID != "" {
		if _, e = a.Hold(ctx, d.HoldID, workspace); e != nil {
			return d, e
		}
	}
	provider, ok := a.providers[d.Platform].(interface {
		Reattach(context.Context, contracts.Device, map[string]any) (contracts.Device, error)
	})
	if !ok {
		return d, errors.New("NATIVE_REATTACH_UNSUPPORTED")
	}
	var binding map[string]any
	if _, e = a.Store.Get(ctx, "native_binding", device, &binding); e != nil {
		return d, e
	}
	attached, e := provider.Reattach(ctx, d, binding)
	if e != nil {
		return d, e
	}
	lock := a.lane(device)
	lock.Lock()

	current, e := a.Device(ctx, device)
	if e != nil {
		lock.Unlock()
		return current, e
	}
	if !sameControlIdentity(d, current) || current.ProviderInstance != attached.ProviderInstance || current.ControllerBinding != attached.ControllerBinding {
		lock.Unlock()
		return current, errors.New("NATIVE_OWNER_CHANGED")
	}
	current.Readiness["program"] = attached.Readiness["program"]
	current.Control = readyControl(current, "same executor reattached through its pinned native connection")
	err := a.Store.Put(ctx, "device", device, "", current)
	lock.Unlock()
	if err != nil {
		return current, err
	}
	if current.Fenced {
		if err = a.Stop(ctx, workspace, device); err != nil {
			return current, err
		}
		return a.Device(ctx, device)
	}
	return current, nil
}
