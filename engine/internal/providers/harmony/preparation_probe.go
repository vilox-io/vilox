package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"errors"
	"strconv"
	"strings"
	"time"
)

// This bundle is installed by this exact preparation and is a dedicated signed
// runner. No target App, global UiTest daemon, or unrelated process is stopped.
// Force-stop acknowledgement and exact process inventory are separate facts.
func (p *Provider) closeOwnedNativeProcess(ctx context.Context, r contracts.PreparationRecord) (string, error) {
	return p.closeOwnedNativeProcessOn(ctx, r, r.BaseDevice)
}

func (p *Provider) closeOwnedNativeProcessOn(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device) (string, error) {
	if err := p.validateOwnedNativeSource(ctx, r, carrier); err != nil {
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
	if !nativeSourceAppPresent(rows) {
		// Absence is final only after the original launch was observed and
		// every host/remote producer which could still launch it has retired.
		if err := confirmedNativeSourceStartup(r); err != nil {
			return "", err
		}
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
		return "observed-owned-harmony-source-ended:" + r.PreparationID + ":" + launcher, nil
	}
	_, err = p.closeOwnedNativeProcessReceipt(ctx, r, carrier, "", false)
	if err != nil {
		return "", err
	}
	return "owned-harmony-test-process-closed:" + r.PreparationID, nil
}

func (p *Provider) TerminatePreparationCaptureSource(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, carrier contracts.Device, admit func() error) (providers.SourceTerminationReceipt, error) {
	if resource.Kind != "harmony_native_process" || resource.OwnerID != r.PreparationID || resource.DeviceID != r.DeviceID || resource.Status == "closed" || admit == nil {
		return providers.SourceTerminationReceipt{}, errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
	}
	return p.terminateOwnedNativeProcess(ctx, r, carrier, resource.ResourceID, admit)
}

func (p *Provider) closeOwnedNativeProcessReceipt(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device, sourceID string, observe bool) (providers.SourceTerminationReceipt, error) {
	receipt, err := p.terminateOwnedNativeProcess(ctx, r, carrier, sourceID, nil)
	if err != nil {
		return receipt, err
	}
	return p.observeOwnedNativeProcess(ctx, r, carrier, receipt, observe)
}

func (p *Provider) validateOwnedNativeSource(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device) error {
	if providers.BindingString(r, "harmonyRunnerBundle") != "dev.vilox.mobile" {
		return errors.New("HARMONY_CURRENT_MOBILE_INSTALLATION_BINDING_REQUIRED")
	}
	expected := providers.BindingString(r, "harmonyUDID")
	if !hardwareUDID.MatchString(expected) || carrier.PlatformIdentityRef != "harmony:"+expected {
		return errors.New("HARMONY_PREPARATION_HARDWARE_BINDING_REQUIRED")
	}
	if err := p.verifyDeviceIdentity(ctx, carrier); err != nil {
		return err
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
		return errors.New("HARMONY_OWNED_RUNNER_INSTALL_RECEIPT_REQUIRED")
	}
	return nil
}

func (p *Provider) terminateOwnedNativeProcess(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device, sourceID string, admit func() error) (providers.SourceTerminationReceipt, error) {
	receipt := providers.SourceTerminationReceipt{PreparationID: r.PreparationID, SourceResourceID: sourceID, DeviceID: r.DeviceID, PlatformIdentityRef: carrier.PlatformIdentityRef, BootIdentity: carrier.BootIdentity, BundleID: "dev.vilox.mobile", PlatformState: "unknown"}
	if err := p.validateOwnedNativeSource(ctx, r, carrier); err != nil {
		return receipt, err
	}
	if err := p.observeLiveNativeSource(ctx, r, carrier); err != nil {
		return receipt, err
	}
	if err := ctx.Err(); err != nil {
		return receipt, err
	}
	if admit != nil {
		if err := admit(); err != nil {
			return receipt, err
		}
	}
	out, err := p.shell(ctx, carrier, []string{"aa", "force-stop", "dev.vilox.mobile"})
	if err != nil || strings.ToLower(strings.TrimSpace(string(out))) != "force stop process successfully." {
		return receipt, errors.New("HARMONY_OWNED_RUNNER_STOP_UNCONFIRMED")
	}
	receipt.StopOutput = string(out)
	return receipt, nil
}

func (p *Provider) ObservePreparationCaptureSource(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, carrier contracts.Device, receipt providers.SourceTerminationReceipt) (providers.SourceTerminationReceipt, error) {
	if resource.Kind != "harmony_native_process" || resource.OwnerID != r.PreparationID || resource.DeviceID != r.DeviceID || receipt.SourceResourceID != resource.ResourceID {
		return receipt, errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
	}
	return p.observeOwnedNativeProcess(ctx, r, carrier, receipt, true)
}

// A persisted formal acknowledgement may be observed again after a lost exit
// read. This path performs no stop and never turns mere absence into an ack.
func (p *Provider) observeOwnedNativeProcess(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device, receipt providers.SourceTerminationReceipt, observe bool) (providers.SourceTerminationReceipt, error) {
	if receipt.PreparationID != r.PreparationID || receipt.DeviceID != r.DeviceID || receipt.PlatformIdentityRef != carrier.PlatformIdentityRef || receipt.BootIdentity != carrier.BootIdentity || receipt.BundleID != "dev.vilox.mobile" || strings.ToLower(strings.TrimSpace(receipt.StopOutput)) != "force stop process successfully." {
		return receipt, errors.New("HARMONY_OWNED_RUNNER_STOP_RECEIPT_INVALID")
	}
	if err := p.validateOwnedNativeSource(ctx, r, carrier); err != nil {
		return receipt, err
	}
	out, err := p.shell(ctx, carrier, []string{"ps", "-A", "-o", "PID,NAME"})
	if err != nil {
		return receipt, errors.New("HARMONY_OWNED_RUNNER_PROCESS_INVENTORY_UNAVAILABLE")
	}
	receipt.ProcessInventory = string(out)
	rows, err := completeProcessTable(out)
	if err != nil {
		return receipt, err
	}
	for _, name := range rows {
		if name == "dev.vilox.mobile" || strings.HasPrefix(name, "dev.vilox.mobile:") {
			return receipt, errors.New("HARMONY_OWNED_RUNNER_PROCESS_STILL_PRESENT")
		}
	}
	if providers.BindingString(r, "harmonyUiTestBackend") == "public-api26" {
		if err := p.confirmPublicUiTestClosed(ctx, r, carrier); err != nil {
			return receipt, err
		}
	}
	if err = p.verifyDeviceIdentity(ctx, carrier); err != nil {
		return receipt, err
	}
	receipt.ProcessExited = true
	if observe {
		raw, stateErr := p.shell(ctx, carrier, []string{"hidumper", "-s", "1155"})
		receipt.PlatformOutput = string(raw)
		if stateErr == nil {
			connected, disconnected, ended := 0, 0, false
			for _, line := range strings.Split(string(raw), "\n") {
				switch strings.TrimSpace(line) {
				case "state: connected":
					connected++
				case "state: disconnected":
					disconnected++
				case "end.":
					ended = true
				}
			}
			if ended && strings.Contains(string(raw), "Net Vpn Info:") {
				if disconnected == 1 && connected == 0 {
					receipt.PlatformState = "disconnected"
				}
				if connected == 1 && disconnected == 0 {
					receipt.PlatformState = "connected"
				}
			}
		}
	}
	receipt.ObservedAt = store.Now()
	return receipt, nil
}

// The bound Candidate/session result proves this launch reached its App.
// Qualification can still fail after that result (for example ProbeControl).
// Merely dispatching aa test does not settle its platform transaction.
func confirmedNativeSourceStartup(r contracts.PreparationRecord) error {
	d := r.CandidateDevice
	if d.DeviceID != r.DeviceID || d.Platform != "harmony" || d.PlatformIdentityRef != r.BaseDevice.PlatformIdentityRef ||
		d.PreparationID != r.PreparationID || d.SessionID == "" || d.SessionID != providers.BindingString(r, "sessionId") ||
		d.ConnectionGeneration == "" || d.ConnectionGeneration != providers.BindingString(r, "connectionGeneration") {
		return errors.New("HARMONY_NATIVE_SOURCE_STARTUP_UNCONFIRMED")
	}
	for _, step := range r.Steps {
		if step.Kind == "native_connect" && step.State != "planned" {
			return nil
		}
	}
	return errors.New("HARMONY_NATIVE_SOURCE_STARTUP_UNCONFIRMED")
}

// Authority serializes preparation closure and will not dispatch another step.
// Its reverse resource order reaches the App before native_launcher, so retire
// that exact local producer first instead of assuming it already ended.
func (p *Provider) closeNativeSourceLauncher(ctx context.Context, r contracts.PreparationRecord) (string, error) {
	var launcher *contracts.ResourceClosure
	for _, resource := range r.Resources {
		if resource.Kind != "native_launcher" {
			continue
		}
		if launcher != nil || resource.OwnerID != r.PreparationID || resource.DeviceID != r.DeviceID || resource.ResourceID != r.PreparationID+":native_launcher" {
			return "", errors.New("HARMONY_NATIVE_LAUNCHER_OWNER_UNCONFIRMED")
		}
		copy := resource
		launcher = &copy
	}
	if launcher == nil {
		return "", errors.New("HARMONY_NATIVE_LAUNCHER_OWNER_UNCONFIRMED")
	}
	return p.PlatformProvider.ClosePreparationResource(ctx, r, *launcher)
}

func (p *Provider) nativeSourceProcessTable(ctx context.Context, carrier contracts.Device) (map[int]string, error) {
	raw, err := p.shell(ctx, carrier, []string{"ps", "-A", "-o", "PID,NAME"})
	if err != nil {
		return nil, err
	}
	return completeProcessTable(raw)
}

func nativeSourceAppPresent(rows map[int]string) bool {
	for _, name := range rows {
		if name == "dev.vilox.mobile" || strings.HasPrefix(name, "dev.vilox.mobile:") {
			return true
		}
	}
	return false
}

// aa test can outlive its host HDC child while waiting for the test observer.
// Inspect full NUL-delimited argv, including shells which have not exec'd aa.
// An unreadable or vanished proc row is uncertainty, never absence. Our own
// diagnostic shell only names ps/proc files and has no preparation argument.
func (p *Provider) confirmNativeLaunchersAbsent(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device, rows map[int]string) error {
	if !uiTestPreparationID.MatchString(r.PreparationID) {
		return errors.New("HARMONY_NATIVE_LAUNCHER_OWNER_UNCONFIRMED")
	}
	for pid, name := range rows {
		if name != "aa" && name != "sh" {
			continue
		}
		raw, err := p.shell(ctx, carrier, []string{"od", "-An", "-tx1", "-v", "/proc/" + strconv.Itoa(pid) + "/cmdline"})
		if err != nil {
			return err
		}
		args, err := uiTestProcessArguments(raw)
		if err != nil {
			return err
		}
		for _, arg := range args {
			if strings.Contains(arg, r.PreparationID) {
				return errors.New("HARMONY_NATIVE_LAUNCHER_STILL_PRESENT")
			}
		}
	}
	return nil
}

// This is a fresh read through the original owned forward, independent of the
// retired host Agent. It does not bind a connection or replace a native session.
// Existing Apps require this source identity before bundle-wide official stop;
// an absent completed source uses process/producer proofs without any hello.
func (p *Provider) observeLiveNativeSource(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device) (resultErr error) {
	if err := confirmedNativeSourceStartup(r); err != nil {
		return err
	}
	d := r.CandidateDevice
	boot := providers.BindingString(r, "bootIdentity")
	if !validBootIdentity(boot) || d.BootIdentity != boot {
		return errors.New("HARMONY_NATIVE_SOURCE_BOOT_UNCONFIRMED")
	}
	port := providers.BindingInt(r, "forwardPort")
	endpoint := providers.BindingString(r, "endpoint")
	if port < 1024 || port > 65535 || port == 8899 || providers.BindingString(r, "forwardTarget") != "tcp:37191" || endpoint != "http://127.0.0.1:"+strconv.Itoa(port) {
		return errors.New("HARMONY_NATIVE_FORWARD_OWNER_UNCONFIRMED")
	}
	owned := false
	for _, resource := range r.Resources {
		if resource.Kind != "native_forward" {
			continue
		}
		if owned || resource.ResourceID != r.PreparationID+":native_forward" || resource.OwnerID != r.PreparationID || resource.DeviceID != r.DeviceID || resource.Status == "closed" {
			return errors.New("HARMONY_NATIVE_FORWARD_OWNER_UNCONFIRMED")
		}
		owned = true
	}
	if !owned {
		return errors.New("HARMONY_NATIVE_FORWARD_OWNER_UNCONFIRMED")
	}
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", carrier.DebugTarget, "fport", "ls"}})
	if err != nil {
		return err
	}
	present, err := nativeForwardPresent(raw, carrier.DebugTarget, "tcp:"+strconv.Itoa(port), "tcp:37191")
	if err != nil {
		return err
	}
	if !present {
		return errors.New("HARMONY_NATIVE_FORWARD_OWNER_UNCONFIRMED")
	}
	agent, err := providers.NewAgent(endpoint)
	if err != nil {
		return err
	}
	defer func() {
		closed, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		resultErr = errors.Join(resultErr, agent.Close(closed))
	}()
	var hello contracts.NativeHello
	if err := agent.Call(ctx, "hello", map[string]any{"deviceId": r.DeviceID}, &hello); err != nil {
		return err
	}
	if err := providers.ValidateHello(hello, d); err != nil {
		return err
	}
	if hello.Session.SessionID != d.SessionID || hello.BootIdentity != boot {
		return errors.New("HARMONY_NATIVE_SOURCE_IDENTITY_CHANGED")
	}
	return p.verifyDeviceIdentity(ctx, carrier)
}
