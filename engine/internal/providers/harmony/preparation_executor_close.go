package harmony

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

var errFailedExtensionStartupNotApplicable = errors.New("HARMONY_FAILED_EXTENSION_STARTUP_NOT_APPLICABLE")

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
	if startupErr := confirmedNativeSourceStartup(r); startupErr != nil {
		proof, failedStartupErr := p.closeFailedExtensionNativeStartup(ctx, r, carrier)
		if errors.Is(failedStartupErr, errFailedExtensionStartupNotApplicable) {
			return "", startupErr
		}
		return proof, failedStartupErr
	}
	var disposed string
	var independentlyObserved bool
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
			independentlyObserved = true
		case "extension":
			disposed, err = p.closeRestartRequiredExtension(ctx, r, carrier)
			if errors.Is(err, errExtensionOSCloseNotRequired) {
				disposed, err = p.disposePreparedNativeSource(ctx, r, carrier)
			}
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
	proof := "owned-harmony-executor-bundle-closed:" + r.PreparationID + ":" + disposed + ":" + launcher
	if independentlyObserved {
		return proof, nil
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
	return proof, nil
}

// The extension Runner can exit after the platform started its test App but
// before native hello publishes a CandidateDevice. That is still an owned
// native source: bind the original launch, terminal and current absence before
// releasing only its native-process resource. The UI bridge remains a separate
// resource and is closed later in reverse order.
func (p *Provider) closeFailedExtensionNativeStartup(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device) (string, error) {
	if providers.BindingString(r, "harmonyUiTestBackend") != "extension" ||
		r.CandidateDevice.DeviceID != "" || r.CandidateDevice.SessionID != "" ||
		carrier.DeviceID != r.DeviceID || carrier.Platform != r.BaseDevice.Platform ||
		carrier.PlatformIdentityRef != r.BaseDevice.PlatformIdentityRef ||
		carrier.Kind != r.BaseDevice.Kind || carrier.DebugTarget == "" ||
		r.BaseDevice.BootIdentity == "" || carrier.BootIdentity != r.BaseDevice.BootIdentity {
		return "", errFailedExtensionStartupNotApplicable
	}
	launched, connecting := false, false
	for _, step := range r.Steps {
		switch step.Kind {
		case "launch":
			launched = step.State == "completed"
		case "native_connect":
			// Authority persists a startup failure before resource closure runs.
			// A dispatching step can still be observed while the operation is in
			// flight; a failed step is the same pre-hello startup boundary after
			// the operation has finished. Neither state proves a native session.
			connecting = step.State == "dispatching" || step.State == "failed" && step.ErrorCode == "NATIVE_LAUNCHER_EXITED_BEFORE_HELLO"
		}
	}
	if !launched || !connecting {
		return "", errFailedExtensionStartupNotApplicable
	}
	owner := diagnosticOwner(r)
	dir := p.runnerDiagnosticDir(r)
	intentRaw, err := os.ReadFile(filepath.Join(dir, "intent.json"))
	if err != nil {
		return "", err
	}
	var intent runnerDiagnosticOwner
	if err := json.Unmarshal(intentRaw, &intent); err != nil || intent != owner {
		return "", errors.Join(err, errors.New("HARMONY_FAILED_EXTENSION_STARTUP_OWNER_CHANGED"))
	}
	terminalRaw, err := os.ReadFile(filepath.Join(dir, "terminal.json"))
	if err != nil {
		return "", err
	}
	var terminal runnerTerminal
	if err := json.Unmarshal(terminalRaw, &terminal); err != nil ||
		terminal.Version != "1" || terminal.Owner != owner ||
		terminal.State != "exited" || !terminal.ProducerClosed ||
		terminal.StdoutCloseError != "" || terminal.StderrCloseError != "" {
		return "", errors.Join(err, errors.New("HARMONY_FAILED_EXTENSION_STARTUP_TERMINAL_UNCONFIRMED"))
	}
	if err := p.observeExitedExtensionRunner(ctx, r, carrier); err != nil {
		return "", err
	}
	rows, err := p.nativeSourceProcessTable(ctx, carrier)
	if err != nil {
		return "", err
	}
	if nativeSourceAppPresent(rows) {
		return "", errors.New("HARMONY_OWNED_RUNNER_PROCESS_STILL_PRESENT")
	}
	if err := p.confirmNativeLaunchersAbsent(ctx, r, carrier, rows); err != nil {
		return "", err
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
	return "extension-native-source-exited-before-connection:" + r.PreparationID + ":" + terminal.At, nil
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
