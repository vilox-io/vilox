package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"strings"
)

// This bundle is installed by this exact preparation and is a dedicated signed
// runner. No target App, global UiTest daemon, or unrelated process is stopped.
// Force-stop acknowledgement and exact process inventory are separate facts.
func (p *Provider) closeOwnedNativeProcess(ctx context.Context, r contracts.PreparationRecord) (string, error) {
	return p.closeOwnedNativeProcessOn(ctx, r, r.BaseDevice)
}

func (p *Provider) closeOwnedNativeProcessOn(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device) (string, error) {
	if providers.BindingString(r, "harmonyRunnerBundle") != "dev.vilox.mobile" {
		return "", errors.New("HARMONY_CURRENT_MOBILE_INSTALLATION_BINDING_REQUIRED")
	}
	verify := func() error {
		expected := providers.BindingString(r, "harmonyUDID")
		if !hardwareUDID.MatchString(expected) || carrier.PlatformIdentityRef != "harmony:"+expected {
			return errors.New("HARMONY_PREPARATION_HARDWARE_BINDING_REQUIRED")
		}
		return p.verifyDeviceIdentity(ctx, carrier)
	}
	if err := verify(); err != nil {
		return "", err
	}
	installed, testInstalled := false, false
	for _, step := range r.Steps {
		if step.Kind == "install" && step.State == "completed" {
			installed = true
		}
		if step.Kind == "install_test" && step.State == "completed" {
			testInstalled = true
		}
	}
	if !installed || !testInstalled {
		return "", errors.New("HARMONY_OWNED_RUNNER_INSTALL_RECEIPT_REQUIRED")
	}
	out, err := p.shell(ctx, carrier, []string{"aa", "force-stop", "dev.vilox.mobile"})
	if err != nil || strings.ToLower(strings.TrimSpace(string(out))) != "force stop process successfully." {
		return "", errors.New("HARMONY_OWNED_RUNNER_STOP_UNCONFIRMED")
	}
	out, err = p.shell(ctx, carrier, []string{"ps", "-A", "-o", "PID,NAME"})
	if err != nil {
		return "", errors.New("HARMONY_OWNED_RUNNER_PROCESS_INVENTORY_UNAVAILABLE")
	}
	rows, err := completeProcessTable(out)
	if err != nil {
		return "", err
	}
	for _, name := range rows {
		if name == "dev.vilox.mobile" || strings.HasPrefix(name, "dev.vilox.mobile:") {
			return "", errors.New("HARMONY_OWNED_RUNNER_PROCESS_STILL_PRESENT")
		}
	}
	if providers.BindingString(r, "harmonyUiTestBackend") == "public-api26" {
		if err := p.confirmPublicUiTestClosed(ctx, r, carrier); err != nil {
			return "", err
		}
	}
	if err = verify(); err != nil {
		return "", err
	}
	return "owned-harmony-test-process-closed:" + r.PreparationID, nil
}
