package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func (p *Provider) TerminatePreparationCaptureSource(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, carrier contracts.Device, admit func() error) (providers.SourceTerminationReceipt, error) {
	if resource.Kind != "harmony_native_process" || resource.OwnerID != r.PreparationID || resource.DeviceID != r.DeviceID || resource.Status == "closed" || admit == nil {
		return providers.SourceTerminationReceipt{}, errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
	}
	return p.terminateOwnedNativeProcess(ctx, r, carrier, resource.ResourceID, admit)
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
	if authorization, ok := providers.SourceRetirementAuthorizationFrom(ctx); ok && authorization.OSRetirement {
		if authorization.PreparationID != r.PreparationID || authorization.SourceResourceID != sourceID || authorization.FenceProofRef != "" || admit == nil {
			return receipt, errors.New("HARMONY_OS_CLOSE_AUTHORITY_REQUIRED")
		}
		if err := confirmedNativeSourceStartup(r); err != nil {
			return receipt, err
		}
		if err := admit(); err != nil {
			return receipt, err
		}
		proof, err := p.closePreparedNativeSourceOS(ctx, r, carrier)
		if err != nil {
			return receipt, err
		}
		return p.sourceOSRetirementReceipt(r, carrier, sourceID, proof)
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
	if receipt.Harmony != nil {
		if authorization, ok := providers.SourceRetirementAuthorizationFrom(ctx); !ok || !authorization.OSRetirement {
			return receipt, errors.New("NETWORK_CAPTURE_SOURCE_AUTHORITY_REQUIRED")
		}
		proof, err := p.closePreparedNativeSourceOS(ctx, r, carrier)
		if err != nil {
			return receipt, err
		}
		return p.sourceOSRetirementReceipt(r, carrier, resource.ResourceID, proof)
	}
	return p.observeOwnedNativeProcess(ctx, r, carrier, receipt)
}

// A persisted formal acknowledgement may be observed again after a lost exit
// read. This path performs no stop and never turns mere absence into an ack.
func (p *Provider) observeOwnedNativeProcess(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device, receipt providers.SourceTerminationReceipt) (providers.SourceTerminationReceipt, error) {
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
// An unreadable argv is uncertainty unless independent complete inventories
// prove that exact snapshot PID has exited. Diagnostic shells have no
// preparation argument and may exit between ps and the proc read.
var errHarmonyNativeLauncherStillPresent = errors.New("HARMONY_NATIVE_LAUNCHER_STILL_PRESENT")

func (p *Provider) confirmNativeLaunchersAbsent(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device, rows map[int]string) error {
	if !uiTestPreparationID.MatchString(r.PreparationID) {
		return errors.New("HARMONY_NATIVE_LAUNCHER_OWNER_UNCONFIRMED")
	}
	return p.confirmNativeCommandsAbsent(ctx, carrier, rows, r.PreparationID, errHarmonyNativeLauncherStillPresent)
}

// A marker is only an absence fence, never authority to signal a process.
func (p *Provider) confirmNativeCommandsAbsent(ctx context.Context, carrier contracts.Device, rows map[int]string, marker string, presentError error) error {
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
			exited, proofErr := p.nativeLauncherSnapshotPIDExited(ctx, carrier, pid)
			if proofErr != nil {
				return errors.Join(err, proofErr)
			}
			if !exited {
				return err
			}
			continue
		}
		for _, arg := range args {
			if strings.Contains(arg, marker) {
				return presentError
			}
		}
	}
	return nil
}

// Neither a failed proc read nor HDC's exit status proves process absence.
// Measure both inventories once; a present/reused PID is still uncertain.
func (p *Provider) nativeLauncherSnapshotPIDExited(ctx context.Context, carrier contracts.Device, pid int) (bool, error) {
	rows, err := p.nativeSourceProcessTable(ctx, carrier)
	if err != nil {
		return false, err
	}
	if _, present := rows[pid]; present {
		return false, nil
	}
	// Capture ls errors in the framed contents too: HDC may report a remote
	// command failure as successful transport with its error text on stdout.
	script := "if [ -r /proc ] && [ -x /proc ] && procEntries=$(ls -1 /proc 2>&1); then printf 'VILOX_PROC_ENTRIES\\n%s\\nVILOX_PROC_ENTRIES_END\\n' \"$procEntries\"; else printf 'VILOX_PROC_ENTRIES_UNAVAILABLE\\n'; fi"
	raw, err := p.shell(ctx, carrier, []string{"sh", "-c", script})
	if err != nil {
		return false, err
	}
	const prefix, suffix = "VILOX_PROC_ENTRIES\n", "\nVILOX_PROC_ENTRIES_END\n"
	if len(raw) >= 4<<20 || !strings.HasPrefix(string(raw), prefix) || !strings.HasSuffix(string(raw), suffix) {
		return false, errors.New("HARMONY_NATIVE_LAUNCHER_PROC_INVENTORY_UNCONFIRMED")
	}
	entries := strings.TrimSuffix(strings.TrimPrefix(string(raw), prefix), suffix)
	if entries == "" {
		return false, errors.New("HARMONY_NATIVE_LAUNCHER_PROC_INVENTORY_UNCONFIRMED")
	}
	present := false
	for _, entry := range strings.Split(entries, "\n") {
		if entry == "" || strings.ContainsAny(entry, " \t\r/:") {
			return false, errors.New("HARMONY_NATIVE_LAUNCHER_PROC_INVENTORY_UNCONFIRMED")
		}
		if entry == strconv.Itoa(pid) {
			present = true
		}
	}
	return !present, ctx.Err()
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
	if err := nativeForwardBinding(d, r); err != nil {
		return err
	}
	if err := p.restoreForwardMapping(ctx, carrier, providers.BindingInt(r, "forwardPort"), "tcp:37191"); err != nil {
		return err
	}
	agent, err := providers.NewAgent(providers.BindingString(r, "endpoint"))
	if err != nil {
		return err
	}
	defer func() {
		closed, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		resultErr = errors.Join(resultErr, agent.Close(closed))
	}()
	return p.verifyOwnedNativeSourceHello(ctx, r, carrier, agent)
}

func (p *Provider) verifyOwnedNativeSourceHello(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device, agent *providers.Agent) error {
	var hello contracts.NativeHello
	if err := agent.Call(ctx, "hello", map[string]any{"deviceId": r.DeviceID}, &hello); err != nil {
		return err
	}
	if err := providers.ValidateHello(hello, carrier); err != nil {
		return err
	}
	if carrier.SessionID == "" || hello.Session.SessionID != carrier.SessionID || hello.BootIdentity != carrier.BootIdentity || hello.BootIdentity != providers.BindingString(r, "bootIdentity") {
		return errors.New("HARMONY_NATIVE_SOURCE_IDENTITY_CHANGED")
	}
	return p.verifyDeviceIdentity(ctx, carrier)
}

// Only complete independent OS observations produce this receipt. The original
// interrupted native request has no acknowledgement added by this operation.
func (p *Provider) sourceOSRetirementReceipt(r contracts.PreparationRecord, carrier contracts.Device, resourceID, proof string) (providers.SourceTerminationReceipt, error) {
	var receipt providers.SourceTerminationReceipt
	intentRaw, err := os.ReadFile(filepath.Join(p.runnerDiagnosticDir(r), "os-close-intent.json"))
	if err != nil {
		return receipt, err
	}
	observationRaw, err := os.ReadFile(filepath.Join(p.runnerDiagnosticDir(r), "os-close-observation.json"))
	if err != nil {
		return receipt, err
	}
	var intent preparationOSCloseIntent
	var observation preparationOSCloseObservation
	if contracts.DecodeJSON(intentRaw, &intent) != nil || contracts.DecodeJSON(observationRaw, &observation) != nil ||
		validatePreparationOSCloseIntent(r, carrier, intent) != nil || observation.Error != "" ||
		!observation.CommandProducersClosed ||
		validateHarmonyReplacementSource(intent.Scope, observation.Source, false) != nil {
		return receipt, errors.New("HARMONY_OS_CLOSE_PROOF_UNCONFIRMED")
	}
	// Intent was written by json.Encoder (with a newline); the OS observation
	// hashes the canonical marshalled intent, not its file framing.
	canonical, err := json.Marshal(intent)
	if err != nil {
		return receipt, err
	}
	sealed, err := json.Marshal(observation)
	if err != nil {
		return receipt, err
	}
	if observation.IntentHash != sourceHash(canonical) || observation.ObservedAt == "" || proof != "harmony-preparation-os-source-retired:"+r.PreparationID+":"+sourceHash(sealed) {
		return receipt, errors.New("HARMONY_OS_CLOSE_PROOF_UNCONFIRMED")
	}
	basis := "already_exited"
	if intent.StopRequired {
		basis = "owned_os_producers_retired"
	}
	return providers.SourceTerminationReceipt{PreparationID: r.PreparationID, SourceResourceID: resourceID, DeviceID: r.DeviceID,
		PlatformIdentityRef: carrier.PlatformIdentityRef, BootIdentity: providers.BindingString(r, "bootIdentity"), BundleID: "dev.vilox.mobile",
		ProcessInventory: observation.Source.Processes, ProcessExited: true, PlatformState: "unknown", ObservedAt: observation.ObservedAt,
		Harmony: &providers.HarmonyCaptureSourceFacts{Basis: basis, Proof: proof, Intent: json.RawMessage(intentRaw), Observation: json.RawMessage(observationRaw)}}, nil
}
