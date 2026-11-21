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
	backend := providers.BindingString(r, "harmonyUiTestBackend")
	if backend == "extension" {
		proof, err := p.closeRestartRequiredExtension(ctx, r, carrier)
		if !errors.Is(err, errExtensionOSCloseNotRequired) {
			return proof, err
		}
	}
	select {
	case <-p.Registry.Processes.ExitSignal(providers.ProcessKey(r)):
		switch backend {
		case "public-api26":
			disposed, err = p.closePreparedNativeSourceOS(ctx, r, carrier)
		case "extension":
			err = p.observeExitedExtensionRunner(ctx, r, carrier)
			disposed = "extension-runner-already-exited:" + r.PreparationID
		default:
			return "", errors.New("HARMONY_UITEST_BACKEND_UNCONFIRMED")
		}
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
	if backend == "public-api26" {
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

func (p *Provider) observeExitedExtensionRunner(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device) error {
	if !uiTestPreparationID.MatchString(r.PreparationID) {
		return errors.New("HARMONY_NATIVE_LAUNCHER_OWNER_UNCONFIRMED")
	}
	// Match the quoted HDC launcher argument. The preparation ID alone is also
	// present in the operator's agent stop command while this check runs.
	if _, err := observeHostCommandsAbsent(ctx, extensionLauncherMarker(r)); err != nil {
		return err
	}
	installed, _, err := p.replacementInstalledIdentity(ctx, carrier)
	if err != nil {
		return err
	}
	processes, err := p.replacementPackageProcesses(ctx, carrier, installed.UID)
	if err != nil {
		return err
	}
	if len(processes) != 0 {
		return errors.New("HARMONY_OWNED_RUNNER_PROCESS_STILL_PRESENT")
	}
	return nil
}

func extensionLauncherMarker(r contracts.PreparationRecord) string {
	return word("-s") + " " + word(extensionRunnerPreparationKey) + " " + word(r.PreparationID)
}
