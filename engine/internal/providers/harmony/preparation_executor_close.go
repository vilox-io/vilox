package harmony

import (
	"context"
	"errors"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func (p *Provider) closeOwnedNativeProcess(ctx context.Context, r contracts.PreparationRecord) (string, error) {
	return p.closeOwnedNativeProcessOn(ctx, r, r.BaseDevice)
}

// Normal preparation closure owns this dedicated executor bundle. Its control
// server need not be healthy to stop it. Capture retirement separately requires
// the exact native actor and does not consume this bundle-closure proof.
func (p *Provider) closeOwnedNativeProcessOn(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device) (string, error) {
	if err := p.validateOwnedNativeSource(ctx, r, carrier); err != nil {
		return "", err
	}
	launcher, err := p.closeNativeSourceLauncher(ctx, r)
	if err != nil {
		return "", err
	}
	if err := confirmedNativeSourceStartup(r); err != nil {
		return "", err
	}
	rows, err := p.nativeSourceProcessTable(ctx, carrier)
	if err != nil {
		return "", err
	}
	if nativeSourceAppPresent(rows) {
		out, err := p.shell(ctx, carrier, []string{"aa", "force-stop", "dev.vilox.mobile"})
		if err != nil || strings.ToLower(strings.TrimSpace(string(out))) != "force stop process successfully." {
			return "", errors.New("HARMONY_OWNED_RUNNER_STOP_UNCONFIRMED")
		}
		rows, err = p.nativeSourceProcessTable(ctx, carrier)
		if err != nil {
			return "", err
		}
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
	return "owned-harmony-executor-bundle-closed:" + r.PreparationID + ":" + launcher, nil
}
