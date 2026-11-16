package harmony

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func (p *Provider) closeOwnedNativeProcess(ctx context.Context, r contracts.PreparationRecord) (string, error) {
	return p.closeOwnedNativeProcessOn(ctx, r, r.BaseDevice)
}

// Final preparation disposal is separate from reusable session.stop/open.
// A retained Runner can finish gracefully. After host loss, independent OS
// retirement must prove each remote producer exited before releasing its owner.
func (p *Provider) closeOwnedNativeProcessOn(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device) (string, error) {
	if err := p.validateOwnedNativeSource(ctx, r, carrier); err != nil {
		return "", err
	}
	if err := confirmedNativeSourceStartup(r); err != nil {
		return "", err
	}
	var disposed string
	var err error
	select {
	case <-p.Registry.Processes.ExitSignal(providers.ProcessKey(r)):
		disposed, err = p.closePreparedNativeSourceOS(ctx, r, carrier)
	default:
		disposed, err = p.disposePreparedNativeSource(ctx, r, carrier)
	}
	if err != nil {
		return "", err
	}
	launcher, err := p.closeNativeSourceLauncher(ctx, r)
	if err != nil {
		return "", err
	}
	rows, err := p.nativeSourceProcessTable(ctx, carrier)
	if err != nil {
		return "", err
	}
	if nativeSourceAppPresent(rows) {
		return "", errors.New("HARMONY_OWNED_RUNNER_PROCESS_STILL_PRESENT")
	}
	// Host exit alone cannot prove that the remote aa/sh producer retired.
	if err := p.confirmNativeLaunchersAbsent(ctx, r, carrier, rows); err != nil {
		return "", err
	}
	if providers.BindingString(r, "harmonyUiTestBackend") == "public-api26" {
		if err := p.confirmPublicUiTestClosed(ctx, r, carrier); err != nil {
			return "", err
		}
	}
	rows, err = p.nativeSourceProcessTable(ctx, carrier)
	if err != nil {
		return "", err
	}
	if nativeSourceAppPresent(rows) {
		return "", errors.New("HARMONY_OWNED_RUNNER_PROCESS_STILL_PRESENT")
	}
	if err := p.confirmNativeLaunchersAbsent(ctx, r, carrier, rows); err != nil {
		return "", err
	}
	if err := p.verifyDeviceIdentity(ctx, carrier); err != nil {
		return "", err
	}
	return "owned-harmony-executor-bundle-closed:" + r.PreparationID + ":" + disposed + ":" + launcher, nil
}
