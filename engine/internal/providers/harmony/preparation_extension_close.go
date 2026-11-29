package harmony

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

var errExtensionOSCloseNotRequired = errors.New("HARMONY_EXTENSION_OS_CLOSE_NOT_REQUIRED")

type extensionInstallation struct {
	InstallTime int64 `json:"installTime"`
	UpdateTime  int64 `json:"updateTime"`
}

type extensionOSCloseSource struct {
	SessionID    string                                  `json:"sessionId"`
	SessionState string                                  `json:"sessionState"`
	Bridge       uiTestProcess                           `json:"bridge"`
	App          providers.HarmonyExecutorPackageProcess `json:"app"`
	Installation extensionInstallation                   `json:"installation"`
}

type extensionOSCloseObservation struct {
	BridgeClosed        bool   `json:"bridgeClosed"`
	LauncherProof       string `json:"launcherProof,omitempty"`
	HostInventorySHA256 string `json:"hostInventorySha256,omitempty"`
}

type extensionBridgeCloseIntent struct {
	Owner       runnerDiagnosticOwner `json:"owner"`
	OperationID string                `json:"operationId"`
	Bridge      uiTestProcess         `json:"bridge"`
}

func (p *Provider) closeRestartRequiredExtension(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device) (string, error) {
	dir := p.runnerDiagnosticDir(r)
	path := filepath.Join(dir, "os-close-intent.json")
	if _, err := os.Stat(path); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		select {
		case <-p.Registry.Processes.ExitSignal(providers.ProcessKey(r)):
			if _, err := os.Stat(filepath.Join(dir, "terminal.json")); errors.Is(err, os.ErrNotExist) {
				return p.closeAbsentExtensionSourceWithoutTerminal(ctx, r, carrier)
			} else if err != nil {
				return "", err
			}
			if err := p.observeExitedExtensionRunner(ctx, r, carrier); err == nil {
				// If disposal was already admitted, its own receipt remains
				// authoritative. Otherwise prove an exited source without
				// requiring a connection to the terminated Runner.
				if _, err := os.Stat(filepath.Join(dir, "dispose-intent.json")); err == nil {
					return "", errExtensionOSCloseNotRequired
				} else if !errors.Is(err, os.ErrNotExist) {
					return "", err
				}
				raw, err := os.ReadFile(filepath.Join(dir, "terminal.json"))
				if err != nil {
					return "", err
				}
				var terminal runnerTerminal
				if err := contracts.DecodeJSON(raw, &terminal); err != nil ||
					terminal.Version != "1" || terminal.Owner != diagnosticOwner(r) ||
					terminal.State != "exited" || !terminal.ProducerClosed ||
					terminal.StdoutCloseError != "" || terminal.StderrCloseError != "" {
					return "", errors.Join(err, errors.New("HARMONY_RUNNER_DIAGNOSTIC_TERMINAL_INVALID"))
				}
				waiter, err := p.verifyExitedExtensionSources(ctx, r, carrier)
				if err != nil {
					return "", err
				}
				if err := p.verifyDeviceIdentity(ctx, carrier); err != nil {
					return "", err
				}
				if waiter != nil {
					proof, err := json.Marshal(waiter)
					if err != nil {
						return "", err
					}
					return "harmony-extension-runner-exited-with-completion-waiter:" + r.PreparationID + ":" + digest.Hash(raw) + ":" + digest.Hash(proof), nil
				}
				return "harmony-extension-runner-already-exited:" + r.PreparationID + ":" + digest.Hash(raw), nil
			}
		default:
		}
	}
	return p.closeNativeSourceOS(ctx, r, carrier, true)
}

// A host crash can lose the Runner's terminal receipt after the source has
// already exited. Use two complete OS inventories and host launcher absence;
// preserve the missing-drain gap instead of reconstructing the receipt.
func (p *Provider) closeAbsentExtensionSourceWithoutTerminal(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device) (string, error) {
	d := r.CandidateDevice
	if providers.BindingString(r, "harmonyUiTestBackend") != "extension" ||
		confirmedNativeSourceStartup(r) != nil || d.DeviceID != r.DeviceID ||
		d.Platform != "harmony" || d.PlatformIdentityRef != carrier.PlatformIdentityRef ||
		carrier.DeviceID != r.DeviceID || carrier.Platform != "harmony" ||
		carrier.PlatformIdentityRef != d.PlatformIdentityRef ||
		!validBootIdentity(d.BootIdentity) || carrier.BootIdentity != d.BootIdentity ||
		d.ConnectionGeneration == "" {
		return "", errors.New("HARMONY_EXTENSION_TERMINAL_GAP_OWNER_CHANGED")
	}
	dir := p.runnerDiagnosticDir(r)
	intentRaw, err := os.ReadFile(filepath.Join(dir, "intent.json"))
	if err != nil {
		return "", err
	}
	var owner runnerDiagnosticOwner
	if err := contracts.DecodeJSON(intentRaw, &owner); err != nil || owner != diagnosticOwner(r) {
		return "", errors.Join(err, errors.New("HARMONY_EXTENSION_TERMINAL_GAP_OWNER_CHANGED"))
	}
	inventories := make([]string, 0, 2)
	for range 2 {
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
		if err := p.verifyDeviceIdentity(ctx, carrier); err != nil {
			return "", err
		}
		raw, err := json.Marshal(rows)
		if err != nil {
			return "", err
		}
		inventories = append(inventories, digest.Hash(raw))
	}
	hostRaw, err := observeHostCommandsAbsent(ctx, extensionLauncherMarker(r))
	if err != nil {
		return "", err
	}
	proof, err := json.Marshal(map[string]any{
		"intentSHA256":         digest.Hash(intentRaw),
		"terminal":             "missing",
		"drainCompleteness":    "unknown",
		"sourceAbsent":         true,
		"inventorySHA256":      inventories,
		"hostInventorySHA256":  digest.Hash(hostRaw),
		"deviceId":             r.DeviceID,
		"bootIdentity":         d.BootIdentity,
		"connectionGeneration": d.ConnectionGeneration,
	})
	if err != nil {
		return "", err
	}
	return "harmony-extension-runner-source-absent-terminal-gap:" + r.PreparationID + ":" + digest.Hash(proof), nil
}

// The host and app have stopped. A served aa test may still be waiting for the
// system's completion callback. Recheck the exact command and the absence of
// the app before releasing execution ownership.
func (p *Provider) verifyExitedExtensionSources(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device) (*publicAAObserver, error) {
	observe := func() (*publicAAObserver, error) {
		rows, err := p.nativeSourceProcessTable(ctx, carrier)
		if err != nil {
			return nil, err
		}
		if nativeSourceAppPresent(rows) {
			return nil, errors.New("HARMONY_OWNED_RUNNER_PROCESS_STILL_PRESENT")
		}
		err = p.confirmNativeLaunchersAbsent(ctx, r, carrier, rows)
		if !errors.Is(err, errHarmonyNativeLauncherStillPresent) {
			return nil, err
		}
		return p.observeAACompletionWaiter(ctx, r, carrier, rows)
	}
	first, err := observe()
	if err != nil {
		return nil, err
	}
	if err := p.observeExitedExtensionRunner(ctx, r, carrier); err != nil {
		return nil, err
	}
	second, err := observe()
	if err != nil {
		return nil, err
	}
	if second != nil && (first == nil || *first != *second) {
		return nil, errors.New("HARMONY_PUBLIC_RUNNER_OBSERVER_CHANGED")
	}
	return second, nil
}

func (p *Provider) extensionCloseHello(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device) (hello contracts.NativeHello, resultErr error) {
	d := r.CandidateDevice
	boot := providers.BindingString(r, "bootIdentity")
	if !validBootIdentity(boot) || d.BootIdentity != boot ||
		(carrier.BootIdentity != "" && carrier.BootIdentity != boot) {
		return hello, errors.New("HARMONY_NATIVE_SOURCE_BOOT_UNCONFIRMED")
	}
	if err := nativeForwardRetirementBinding(d, r); err != nil {
		return hello, err
	}
	port := providers.BindingInt(r, "forwardPort")
	if retiredNativeForward(r) {
		defer func() {
			closed, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			resultErr = errors.Join(resultErr, p.closeOwnedNativeForward(closed, carrier, port))
		}()
	}
	if err := p.restoreForwardMapping(ctx, carrier, port, "tcp:37191"); err != nil {
		return hello, err
	}
	agent, err := providers.NewAgent(providers.BindingString(r, "endpoint"))
	if err != nil {
		return hello, err
	}
	defer func() {
		closed, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		resultErr = errors.Join(resultErr, agent.Close(closed))
	}()
	if err = agent.Call(ctx, "hello", contracts.NativeHelloRequest{DeviceID: r.DeviceID}, &hello); err != nil {
		return hello, err
	}
	if err = providers.ValidateHello(hello, d); err != nil {
		return hello, err
	}
	if hello.Session.SessionID != d.SessionID || hello.BootIdentity != boot {
		return hello, errors.New("HARMONY_NATIVE_SOURCE_IDENTITY_CHANGED")
	}
	return hello, p.verifyDeviceIdentity(ctx, carrier)
}

func (p *Provider) prepareExtensionOSClose(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device) (preparationOSCloseIntent, error) {
	var intent preparationOSCloseIntent
	hello, err := p.extensionCloseHello(ctx, r, carrier)
	if err != nil {
		return intent, err
	}
	if hello.Session.State != "restart_required" {
		return intent, errExtensionOSCloseNotRequired
	}
	raw, err := os.ReadFile(filepath.Join(p.runnerDiagnosticDir(r), "intent.json"))
	var owner runnerDiagnosticOwner
	if err != nil || contracts.DecodeJSON(raw, &owner) != nil || owner != diagnosticOwner(r) {
		return intent, errors.Join(err, errors.New("HARMONY_RUNNER_DIAGNOSTIC_OWNER_MISMATCH"))
	}
	if _, err := extensionBridgeResource(r); err != nil {
		return intent, err
	}
	original := uiTestProcess{PID: providers.BindingInt(r, "harmonyUiTestPID"), Start: providers.BindingString(r, "harmonyUiTestProcessStart")}
	if original.PID < 1 || !validExtensionProcessStart(original.Start) {
		return intent, errors.New("HARMONY_UITEST_PROCESS_OWNER_CHANGED")
	}
	bridge, err := p.observeBoundExtensionBridge(ctx, r, carrier, original)
	if err != nil {
		return intent, err
	}
	if bridge.PID == 0 {
		bridge = original
	}
	observed, err := p.observeReplacementInstalledIdentity(ctx, carrier)
	if err != nil {
		return intent, err
	}
	installation, err := extensionInstallationIdentity(observed)
	if err != nil {
		return intent, err
	}
	facts := *observed.Facts
	apps, err := p.replacementPackageProcesses(ctx, carrier, facts.UID)
	if err != nil {
		return intent, err
	}
	var app providers.HarmonyExecutorPackageProcess
	for _, process := range apps {
		if process.Name == "dev.vilox.mobile" {
			if app.PID != 0 {
				return intent, errors.New("HARMONY_OS_CLOSE_APP_SOURCE_CHANGED")
			}
			app = process
		} else if !strings.HasPrefix(process.Name, "dev.vilox.mobile:") {
			return intent, errors.New("HARMONY_OS_CLOSE_APP_SOURCE_CHANGED")
		}
	}
	sdk, err := p.observeReplacementSDKProcesses(ctx, carrier, facts.UID)
	if err != nil {
		return intent, err
	}
	if app.PID < 1 || len(sdk.Processes) != 0 {
		return intent, errors.New("HARMONY_EXTENSION_OS_CLOSE_SOURCE_UNCONFIRMED")
	}
	facts.PackageProcesses, facts.ProcessInventoryComplete = apps, true
	facts.SDKProcesses, facts.SDKInventoryComplete = sdk.Processes, true
	operation := store.ID("source_close")
	return preparationOSCloseIntent{
		ScopeBasis: osCloseExtensionRestart, SDKInventory: sdk.Inventory, SDKInventoryComplete: sdk.InventoryComplete,
		Owner: diagnosticOwner(r), OperationID: operation, SourceResourceID: r.PreparationID + ":harmony_native_process",
		ConnectionGeneration: r.CandidateDevice.ConnectionGeneration, OriginalBootIdentity: hello.BootIdentity,
		Extension: &extensionOSCloseSource{
			SessionID: hello.Session.SessionID, SessionState: hello.Session.State, Bridge: bridge,
			App: app, Installation: installation,
		},
		Scope: providers.ExecutorReplacementScope{
			Device: carrier, PreparationID: r.PreparationID, ReplacementID: operation, Hardware: carrier.PlatformIdentityRef,
			UserID: *observed.UserID, TransportID: carrier.DebugTarget, PackageID: "dev.vilox.mobile", Harmony: &facts,
		},
		StopRequired: true,
	}, nil
}

func extensionInstallationIdentity(observed harmonyInstalledIdentityObservation) (extensionInstallation, error) {
	var install extensionInstallation
	prefix := "dev.vilox.mobile:\n"
	body, found := strings.CutPrefix(strings.ReplaceAll(string(observed.Bundle), "\r\n", "\n"), prefix)
	if !observed.Complete || !found || json.Unmarshal([]byte(body), &install) != nil || install.InstallTime < 1 || install.UpdateTime < install.InstallTime {
		return install, errors.New("HARMONY_EXTENSION_INSTALLATION_IDENTITY_UNCONFIRMED")
	}
	return install, nil
}

func validateExtensionOSCloseIntent(r contracts.PreparationRecord, carrier contracts.Device, intent preparationOSCloseIntent) error {
	source := intent.Extension
	facts := intent.Scope.Harmony
	boot := intent.OriginalBootIdentity
	if source == nil || providers.BindingString(r, "harmonyUiTestBackend") != "extension" ||
		!intent.StopRequired || intent.ScopeAuthorization != nil || !validBootIdentity(boot) ||
		r.CandidateDevice.BootIdentity != boot || carrier.DeviceID != r.DeviceID ||
		intent.Scope.Device.BootIdentity != carrier.BootIdentity ||
		intent.Scope.Device.Platform != "harmony" || intent.Scope.Device.PlatformIdentityRef != carrier.PlatformIdentityRef ||
		(carrier.BootIdentity != "" && carrier.BootIdentity != boot) ||
		intent.Scope.TransportID != carrier.DebugTarget || intent.Scope.ReplacementID != intent.OperationID ||
		source.SessionID != r.CandidateDevice.SessionID || source.SessionState != "restart_required" ||
		source.Installation.InstallTime < 1 || source.Installation.UpdateTime < source.Installation.InstallTime ||
		len(facts.SDKProcesses) != 0 || source.App.PID < 1 || source.App.UID != facts.UID || source.App.Name != "dev.vilox.mobile" {
		return errors.New("HARMONY_OS_CLOSE_OWNER_CHANGED")
	}
	name, err := uiTestBridgeName(r)
	pid, start := providers.BindingInt(r, "harmonyUiTestPID"), providers.BindingString(r, "harmonyUiTestProcessStart")
	argv, argErr := hex.DecodeString(source.Bridge.Arguments)
	if err != nil || argErr != nil || source.Bridge.PID != pid || pid < 1 || source.Bridge.Start != start ||
		!validExtensionProcessStart(start) || !validExtensionProcessStart(source.App.Start) {
		return errors.New("HARMONY_UITEST_PROCESS_OWNER_CHANGED")
	}
	if source.Bridge.Arguments != "" {
		binary, args, ok := strings.Cut(string(argv), "\x00")
		if !ok || filepath.Base(binary) != "uitest" || args != strings.Join([]string{"start-daemon", "singleness", "--extension-name", name, r.PreparationID, "37192", ""}, "\x00") {
			return errors.New("HARMONY_UITEST_PROCESS_OWNER_CHANGED")
		}
	}
	for _, app := range facts.PackageProcesses {
		if app == source.App {
			return nil
		}
	}
	return errors.New("HARMONY_OS_CLOSE_APP_SOURCE_CHANGED")
}

func validExtensionProcessStart(start string) bool {
	ticks, err := strconv.ParseUint(start, 10, 64)
	return err == nil && ticks > 0 && strconv.FormatUint(ticks, 10) == start
}

func extensionProcessGuard(source *extensionOSCloseSource) string {
	bridgePID := strconv.Itoa(source.Bridge.PID)
	appPID := strconv.Itoa(source.App.PID)
	argv, _ := hex.DecodeString(source.Bridge.Arguments) // The intent validates this exact argv.
	script := "set -f\ncheck_birth() {\n  birth=$(cat \"/proc/$1/stat\") || return 1\n  expected=$2\n  set -- ${birth##*) }\n  [ \"${20:-}\" = \"$expected\" ]\n}\n"
	if len(argv) != 0 {
		script += "if [ -e /proc/" + bridgePID + " ]; then\n" +
			"  check_birth " + bridgePID + " " + word(source.Bridge.Start) + " || exit 76\n" +
			"  bridge_args=$(sha256sum /proc/" + bridgePID + "/cmdline) || exit 76\n" +
			"  [ \"${bridge_args%% *}\" = " + word(digest.Hash(argv)) + " ] || exit 76\nfi\n"
	}
	return script + "check_birth " + appPID + " " + word(source.App.Start) + " || exit 76\n"
}

func (p *Provider) confirmExtensionInstallation(ctx context.Context, intent preparationOSCloseIntent) error {
	observed, err := p.observeReplacementInstalledIdentity(ctx, intent.Scope.Device)
	if err != nil {
		return err
	}
	actual, err := extensionInstallationIdentity(observed)
	if err != nil {
		return err
	}
	expected := intent.Scope.Harmony
	if actual != intent.Extension.Installation || *observed.UserID != intent.Scope.UserID ||
		observed.Facts.AppID != expected.AppID || observed.Facts.AppIdentifier != expected.AppIdentifier || observed.Facts.UID != expected.UID {
		return errors.New("HARMONY_REPLACEMENT_BUNDLE_IDENTITY_CHANGED")
	}
	return nil
}

func (p *Provider) observeExtensionOSClose(ctx context.Context, r contracts.PreparationRecord, intent preparationOSCloseIntent) (*extensionOSCloseObservation, error) {
	observation := &extensionOSCloseObservation{}
	carrier := intent.Scope.Device
	if err := p.confirmExtensionInstallation(ctx, intent); err != nil {
		return observation, err
	}
	processes, err := p.replacementPackageProcesses(ctx, carrier, intent.Scope.Harmony.UID)
	if err != nil || len(processes) != 0 {
		return observation, errors.Join(err, errors.New("HARMONY_OWNED_RUNNER_PROCESS_STILL_PRESENT"))
	}
	bridge, err := p.observeBoundExtensionBridge(ctx, r, carrier, intent.Extension.Bridge)
	if err != nil {
		return observation, err
	}
	if bridge.PID != 0 {
		if bridge != intent.Extension.Bridge {
			return observation, errors.New("HARMONY_UITEST_PROCESS_OWNER_CHANGED")
		}
		resource, err := extensionBridgeResource(r)
		if err != nil {
			return observation, err
		}
		if _, err := p.closeUiTestBridgeResourceWithAdmission(ctx, r, resource, carrier, func(process uiTestProcess) (bool, error) {
			if process != intent.Extension.Bridge {
				return false, errors.New("HARMONY_UITEST_PROCESS_OWNER_CHANGED")
			}
			path := filepath.Join(p.runnerDiagnosticDir(r), "os-close-bridge-intent.json")
			expected := extensionBridgeCloseIntent{intent.Owner, intent.OperationID, process}
			if err := createRunnerReceipt(path, expected); !errors.Is(err, os.ErrExist) {
				return err == nil, err
			}
			raw, err := os.ReadFile(path)
			var saved extensionBridgeCloseIntent
			if err != nil || contracts.DecodeJSON(raw, &saved) != nil || saved != expected {
				return false, errors.Join(err, errors.New("HARMONY_UITEST_PROCESS_OWNER_CHANGED"))
			}
			return false, nil
		}); err != nil {
			return observation, err
		}
	}
	bridge, err = p.observeBoundExtensionBridge(ctx, r, carrier, intent.Extension.Bridge)
	if err != nil || bridge.PID != 0 {
		return observation, errors.Join(err, errors.New("HARMONY_UITEST_PROCESS_CLOSURE_UNCONFIRMED"))
	}
	observation.BridgeClosed = true
	observation.LauncherProof, err = p.closeNativeSourceLauncher(ctx, r)
	if err != nil {
		return observation, err
	}
	raw, err := observeHostCommandsAbsent(ctx, extensionLauncherMarker(r))
	if err == nil {
		observation.HostInventorySHA256 = digest.Hash(raw)
	}
	return observation, err
}

func extensionBridgeResource(r contracts.PreparationRecord) (contracts.ResourceClosure, error) {
	var resource contracts.ResourceClosure
	for _, candidate := range r.Resources {
		if candidate.Kind != "harmony_uitest_process" {
			continue
		}
		if resource.ResourceID != "" || candidate.ResourceID != r.PreparationID+":harmony_uitest_process" ||
			candidate.OwnerID != r.PreparationID || candidate.DeviceID != r.DeviceID ||
			(candidate.Status != "pending" && candidate.Status != "unresolved") {
			return contracts.ResourceClosure{}, errors.New("HARMONY_UITEST_PROCESS_OWNER_CHANGED")
		}
		resource = candidate
	}
	if resource.ResourceID == "" {
		return resource, errors.New("HARMONY_UITEST_PROCESS_OWNER_CHANGED")
	}
	return resource, nil
}

// The extension's own watchdog can exit before retirement starts. Its exact
// recorded incarnation must be absent from an independent full process table.
func (p *Provider) observeBoundExtensionBridge(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device, original uiTestProcess) (uiTestProcess, error) {
	bridge, err := p.uiTestBridgeProcess(ctx, r, carrier)
	if err != nil {
		return bridge, err
	}
	if bridge.PID != 0 {
		if bridge.PID != original.PID || bridge.Start != original.Start || original.Arguments != "" && bridge.Arguments != original.Arguments {
			return bridge, errors.New("HARMONY_UITEST_PROCESS_OWNER_CHANGED")
		}
		return bridge, nil
	}
	rows, err := p.nativeSourceProcessTable(ctx, carrier)
	if err != nil || rows[original.PID] == "" {
		return bridge, err
	}
	start, err := p.uiTestProcessStart(ctx, carrier, original.PID)
	if err != nil || start == original.Start || rows[original.PID] == "uitest" {
		return bridge, errors.Join(err, errors.New("HARMONY_UITEST_PROCESS_CLOSURE_UNCONFIRMED"))
	}
	return bridge, nil
}
