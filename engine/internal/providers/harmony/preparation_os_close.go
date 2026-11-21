package harmony

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

type preparationOSCloseScopeBasis string

const (
	osCloseOriginalIncarnation preparationOSCloseScopeBasis = "original_incarnation"
	osCloseIdleSamePackage     preparationOSCloseScopeBasis = "idle_same_package"
	osCloseAlreadyExited       preparationOSCloseScopeBasis = "already_exited"
	osCloseExtensionRestart    preparationOSCloseScopeBasis = "extension_restart_required"
)

type preparationOSCloseIntent struct {
	SDKInventory         []uiTestArguments                        `json:"sdkInventory"`
	SDKInventoryComplete bool                                     `json:"sdkInventoryComplete"`
	ScopeBasis           preparationOSCloseScopeBasis             `json:"scopeBasis"`
	ScopeAuthorization   *providers.SourceRetirementAuthorization `json:"scopeAuthorization,omitempty"`
	Owner                runnerDiagnosticOwner                    `json:"owner"`
	OperationID          string                                   `json:"operationId"`
	SourceResourceID     string                                   `json:"sourceResourceId"`
	ConnectionGeneration string                                   `json:"connectionGeneration"`
	OriginalBootIdentity string                                   `json:"originalBootIdentity"`
	OriginalSource       publicUiTestSession                      `json:"originalSource"`
	Extension            *extensionOSCloseSource                  `json:"extension,omitempty"`
	ObservedSDK          *uiTestProcess                           `json:"observedSdk,omitempty"`
	Scope                providers.ExecutorReplacementScope       `json:"scope"`
	StopRequired         bool                                     `json:"stopRequired"`
}

type preparationOSCloseDispatch struct {
	OperationID string `json:"operationId"`
	State       string `json:"state"`
	Error       string `json:"error,omitempty"`
}

type preparationOSCloseObservation struct {
	SDKInventory           []uiTestArguments            `json:"sdkInventory,omitempty"`
	SDKInventoryComplete   bool                         `json:"sdkInventoryComplete"`
	IntentHash             string                       `json:"intentHash"`
	Source                 harmonyReplacementSource     `json:"source"`
	Stop                   *harmonyReplacementCommand   `json:"stop,omitempty"`
	StopState              string                       `json:"stopState"`
	StopError              string                       `json:"stopError,omitempty"`
	Dispatch               *preparationOSCloseDispatch  `json:"dispatch,omitempty"`
	DispatchReceiptError   string                       `json:"dispatchReceiptError,omitempty"`
	CommandGateReceipt     string                       `json:"commandGateReceipt"`
	CommandGateFenced      bool                         `json:"commandGateFenced"`
	CommandHostInventory   string                       `json:"commandHostInventory"`
	CommandRemoteInventory string                       `json:"commandRemoteInventory"`
	CommandProducersClosed bool                         `json:"commandProducersClosed"`
	LauncherRetirement     *aaObserverRetirement        `json:"launcherRetirement,omitempty"`
	Extension              *extensionOSCloseObservation `json:"extension,omitempty"`
	ObservedAt             string                       `json:"observedAt"`
	Error                  string                       `json:"error,omitempty"`
}

func createPreparationOSCloseIntent(path string, intent preparationOSCloseIntent) error {
	return createRunnerReceipt(path, intent)
}

type preparationOSClosePreflightStage struct {
	Attempted bool   `json:"attempted"`
	Complete  bool   `json:"complete"`
	Error     string `json:"error,omitempty"`
}
type preparationOSClosePreflight struct {
	SourceRequestID      string                                      `json:"sourceRequestId,omitempty"`
	CaptureID            string                                      `json:"captureId,omitempty"`
	RunID                string                                      `json:"runId,omitempty"`
	HoldID               string                                      `json:"holdId,omitempty"`
	DiagnosticID         string                                      `json:"diagnosticId"`
	Owner                runnerDiagnosticOwner                       `json:"owner"`
	Carrier              contracts.Device                            `json:"carrier"`
	SourceResourceID     string                                      `json:"sourceResourceId"`
	ConnectionGeneration string                                      `json:"connectionGeneration"`
	OriginalBootIdentity string                                      `json:"originalBootIdentity"`
	OriginalSource       *publicUiTestSession                        `json:"originalSource,omitempty"`
	Installed            *harmonyInstalledIdentityObservation        `json:"installed,omitempty"`
	App                  *harmonyPackageProcessesObservation         `json:"app,omitempty"`
	SDK                  *harmonySDKProcessesObservation             `json:"sdk,omitempty"`
	ObservedSDK          []uiTestProcess                             `json:"observedSdk,omitempty"`
	Stages               map[string]preparationOSClosePreflightStage `json:"stages"`
	Error                string                                      `json:"error,omitempty"`
	ObservedAt           string                                      `json:"observedAt"`
}

// This shares the replacement adapter's OS identities, census and durable
// command receipts. It does not admit a replacement or uninstall the package.
func (p *Provider) prepareNativeOSClose(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device) (intent preparationOSCloseIntent, resultErr error) {
	preflight := preparationOSClosePreflight{DiagnosticID: store.ID("os_preflight"), Owner: diagnosticOwner(r), Carrier: carrier, SourceResourceID: r.PreparationID + ":harmony_native_process", ConnectionGeneration: r.CandidateDevice.ConnectionGeneration, OriginalBootIdentity: providers.BindingString(r, "bootIdentity"), Stages: map[string]preparationOSClosePreflightStage{"original": {}, "installed": {}, "app": {}, "sdk": {}, "sdkIdentity": {}, "hardware": {}}}
	if authorization, ok := providers.SourceRetirementAuthorizationFrom(ctx); ok {
		preflight.SourceRequestID, preflight.CaptureID, preflight.RunID, preflight.HoldID = authorization.RequestID, authorization.CaptureID, authorization.RunID, authorization.HoldID
	}
	currentStage := "original"
	defer func() {
		preflight.ObservedAt = store.Now()
		if resultErr != nil {
			preflight.Error = resultErr.Error()
			stage := preflight.Stages[currentStage]
			stage.Error = resultErr.Error()
			preflight.Stages[currentStage] = stage
		}
		body, marshalErr := json.Marshal(preflight)
		if marshalErr != nil {
			resultErr = errors.Join(resultErr, marshalErr)
			return
		}
		writeErr := createRunnerReceipt(filepath.Join(p.runnerDiagnosticDir(r), preflight.DiagnosticID+".json"), preflight)
		if resultErr != nil || writeErr != nil {
			resultErr = &providers.CaptureSourceDiagnosticError{Cause: errors.Join(resultErr, writeErr), Diagnostic: providers.PreparationDiagnostic{Kind: "harmony-os-close-preflight", Bytes: body, Metadata: map[string]string{"diagnosticId": preflight.DiagnosticID, "preparationId": r.PreparationID, "deviceId": r.DeviceID, "processKey": providers.ProcessKey(r)}}}
		}
	}()
	currentStage = "original"
	preflight.Stages["original"] = preparationOSClosePreflightStage{Attempted: true}
	saved, exists := r.BindingProof["harmonyPublicSession"]
	if !exists {
		return intent, errors.New("HARMONY_OS_CLOSE_ORIGINAL_SOURCE_REQUIRED")
	}
	raw, err := json.Marshal(saved)
	var original publicUiTestSession
	if err != nil || contracts.DecodeJSON(raw, &original) != nil || original.AppPID < 1 || original.AppStart == "" || original.PID < 1 || original.Start == "" || original.Arguments == "" || original.Token == "" {
		return intent, errors.New("HARMONY_OS_CLOSE_ORIGINAL_SOURCE_REQUIRED")
	}
	preflight.OriginalSource = &original
	boot := providers.BindingString(r, "bootIdentity")
	if !validBootIdentity(boot) || r.CandidateDevice.BootIdentity != boot {
		return intent, errors.New("HARMONY_NATIVE_SOURCE_BOOT_UNCONFIRMED")
	}
	preflight.Stages["original"] = preparationOSClosePreflightStage{Attempted: true, Complete: true}
	currentStage = "installed"
	preflight.Stages["installed"] = preparationOSClosePreflightStage{Attempted: true}
	installed, err := p.observeReplacementInstalledIdentity(ctx, carrier)
	preflight.Installed = &installed
	if err != nil {
		return intent, err
	}
	facts, user := *installed.Facts, *installed.UserID
	if strconv.Itoa(facts.UID) != original.AppUID {
		return intent, errors.New("HARMONY_OS_CLOSE_PACKAGE_OWNER_CHANGED")
	}
	preflight.Stages["installed"] = preparationOSClosePreflightStage{Attempted: true, Complete: true}
	// Both censuses are read-only and independently retained after package UID
	// qualification. Preserve the original App error priority while retaining
	// the SDK facts needed to inspect a changed current incarnation.
	app, appErr := p.observeReplacementPackageProcesses(ctx, carrier, facts.UID)
	preflight.App = &app
	appStage := preparationOSClosePreflightStage{Attempted: true, Complete: appErr == nil}
	if appErr != nil {
		appStage.Error = appErr.Error()
	}
	preflight.Stages["app"] = appStage
	sdkObservation, sdkErr := p.observeReplacementSDKProcesses(ctx, carrier, facts.UID)
	preflight.SDK = &sdkObservation
	sdkStage := preparationOSClosePreflightStage{Attempted: true, Complete: sdkErr == nil}
	if sdkErr != nil {
		sdkStage.Error = sdkErr.Error()
	}
	preflight.Stages["sdk"] = sdkStage
	currentStage = "app"
	if appErr != nil {
		return intent, appErr
	}
	processes := app.Processes
	matched, originalPresent := false, false
	for _, process := range processes {
		if process.PID == original.AppPID && process.Start == original.AppStart {
			originalPresent = true
		}
		if process.PID == original.AppPID && process.Start == original.AppStart && process.Name == "dev.vilox.mobile" {
			matched = true
		}
	}
	basis := osCloseAlreadyExited
	var scopeAuthorization *providers.SourceRetirementAuthorization
	if len(processes) != 0 {
		basis = osCloseOriginalIncarnation
		if !matched {
			if originalPresent {
				return intent, errors.New("HARMONY_OS_CLOSE_APP_SOURCE_CHANGED")
			}
			authorization, ok := providers.SourceRetirementAuthorizationFrom(ctx)
			if !ok || !validOSCloseRunAuthorization(r, carrier, authorization) {
				return intent, errors.New("HARMONY_OS_CLOSE_APP_SOURCE_CHANGED")
			}
			for _, process := range processes {
				if process.Name != "dev.vilox.mobile" && !strings.HasPrefix(process.Name, "dev.vilox.mobile:") {
					return intent, errors.New("HARMONY_OS_CLOSE_APP_SOURCE_CHANGED")
				}
			}
			if sdkErr != nil {
				return intent, sdkErr
			}
			if len(sdkObservation.Inventory) != 0 || len(sdkObservation.Processes) != 0 {
				return intent, errors.New("HARMONY_OS_CLOSE_SDK_SOURCE_CHANGED")
			}
			basis, scopeAuthorization = osCloseIdleSamePackage, &authorization
		}
	}
	currentStage = "sdk"
	if sdkErr != nil {
		return intent, sdkErr
	}
	sdk := sdkObservation.Processes
	if basis == osCloseAlreadyExited && len(sdk) != 0 {
		return intent, errors.New("HARMONY_OS_CLOSE_SDK_SOURCE_CHANGED")
	}
	currentStage = "sdkIdentity"
	preflight.Stages["sdkIdentity"] = preparationOSClosePreflightStage{Attempted: true}
	for _, process := range sdk {
		if process.PID != original.PID || process.Start != original.Start || process.Token != original.Token {
			return intent, errors.New("HARMONY_OS_CLOSE_SDK_SOURCE_CHANGED")
		}
		identity, err := p.uiTestProcessIdentity(ctx, carrier, process.PID)
		if err != nil {
			return intent, err
		}
		preflight.ObservedSDK = append(preflight.ObservedSDK, identity)
		if identity.Start != original.Start || identity.Arguments != original.Arguments {
			return intent, errors.New("HARMONY_OS_CLOSE_SDK_SOURCE_CHANGED")
		}
		intent.ObservedSDK = &identity
	}
	preflight.Stages["sdkIdentity"] = preparationOSClosePreflightStage{Attempted: true, Complete: true}
	facts.PackageProcesses, facts.ProcessInventoryComplete = processes, true
	facts.SDKProcesses, facts.SDKInventoryComplete = sdk, true
	observedSDK := intent.ObservedSDK
	intent = preparationOSCloseIntent{
		ScopeBasis: basis, ScopeAuthorization: scopeAuthorization,
		SDKInventory: sdkObservation.Inventory, SDKInventoryComplete: sdkObservation.InventoryComplete,
		Owner: diagnosticOwner(r), OperationID: store.ID("source_close"),
		SourceResourceID:     r.PreparationID + ":harmony_native_process",
		ConnectionGeneration: r.CandidateDevice.ConnectionGeneration,
		OriginalBootIdentity: boot, OriginalSource: original,
		ObservedSDK:  observedSDK,
		Scope:        providers.ExecutorReplacementScope{Device: carrier, PreparationID: r.PreparationID, Hardware: carrier.PlatformIdentityRef, UserID: user, TransportID: carrier.DebugTarget, PackageID: "dev.vilox.mobile", Harmony: &facts},
		StopRequired: len(processes) != 0,
	}
	currentStage = "hardware"
	preflight.Stages["hardware"] = preparationOSClosePreflightStage{Attempted: true}
	resultErr = p.verifyDeviceIdentity(ctx, carrier)
	if resultErr == nil {
		preflight.Stages["hardware"] = preparationOSClosePreflightStage{Attempted: true, Complete: true}
	}
	return intent, resultErr
}

// Only the already admitted original run/hold cleanup may normally stop a
// newer Agent incarnation. An absent SDK source defines this narrow idle scope.
func validOSCloseRunAuthorization(r contracts.PreparationRecord, carrier contracts.Device, a providers.SourceRetirementAuthorization) bool {
	return a.OSRetirement && a.RunID != "" && a.HoldID != "" && a.HoldID == carrier.HoldID && carrier.Fenced &&
		carrier.DeviceID == r.DeviceID && carrier.Platform == "harmony" && a.WorkspaceID == r.WorkspaceID &&
		a.PreparationID == r.PreparationID && a.SourceResourceID == r.PreparationID+":harmony_native_process" && a.ConnectionGeneration == carrier.ConnectionGeneration &&
		a.RequestID != "" && a.CaptureID != "" && a.SessionID != "" && a.Generation != "" && a.PlanHash != "" && a.FenceProofRef == ""
}

func validatePreparationOSCloseIntent(r contracts.PreparationRecord, carrier contracts.Device, intent preparationOSCloseIntent) error {
	if !intent.SDKInventoryComplete || intent.Owner != diagnosticOwner(r) || intent.OperationID == "" || intent.SourceResourceID != r.PreparationID+":harmony_native_process" || intent.ConnectionGeneration != r.CandidateDevice.ConnectionGeneration || intent.OriginalBootIdentity != providers.BindingString(r, "bootIdentity") || intent.Scope.PreparationID != r.PreparationID || intent.Scope.Hardware != carrier.PlatformIdentityRef || intent.Scope.Device.DeviceID != r.DeviceID || intent.Scope.Device.DebugTarget != carrier.DebugTarget || intent.Scope.PackageID != "dev.vilox.mobile" || intent.Scope.Harmony == nil || !intent.Scope.Harmony.ProcessInventoryComplete || !intent.Scope.Harmony.SDKInventoryComplete {
		return errors.New("HARMONY_OS_CLOSE_OWNER_CHANGED")
	}
	if intent.ScopeBasis == osCloseExtensionRestart {
		return validateExtensionOSCloseIntent(r, carrier, intent)
	}
	if intent.Extension != nil {
		return errors.New("HARMONY_OS_CLOSE_OWNER_CHANGED")
	}
	saved, err := json.Marshal(r.BindingProof["harmonyPublicSession"])
	var original publicUiTestSession
	if err != nil || contracts.DecodeJSON(saved, &original) != nil || original != intent.OriginalSource || original.AppUID != strconv.Itoa(intent.Scope.Harmony.UID) || intent.StopRequired != (len(intent.Scope.Harmony.PackageProcesses) != 0) {
		return errors.New("HARMONY_OS_CLOSE_OWNER_CHANGED")
	}
	matched, originalPresent := false, false
	for _, process := range intent.Scope.Harmony.PackageProcesses {
		if process.PID == original.AppPID && process.Start == original.AppStart {
			originalPresent = true
		}
		if process.PID == original.AppPID && process.Start == original.AppStart && process.Name == "dev.vilox.mobile" {
			matched = true
		}
	}
	switch intent.ScopeBasis {
	case osCloseOriginalIncarnation:
		if !intent.StopRequired || !matched || intent.ScopeAuthorization != nil {
			return errors.New("HARMONY_OS_CLOSE_OWNER_CHANGED")
		}
		for _, process := range intent.Scope.Harmony.SDKProcesses {
			if process.PID != original.PID || process.Start != original.Start || process.Token != original.Token {
				return errors.New("HARMONY_OS_CLOSE_SDK_SOURCE_CHANGED")
			}
		}
	case osCloseIdleSamePackage:
		if !intent.StopRequired || originalPresent || len(intent.SDKInventory) != 0 || len(intent.Scope.Harmony.SDKProcesses) != 0 || intent.ScopeAuthorization == nil || !validOSCloseRunAuthorization(r, intent.Scope.Device, *intent.ScopeAuthorization) {
			return errors.New("HARMONY_OS_CLOSE_OWNER_CHANGED")
		}
		for _, process := range intent.Scope.Harmony.PackageProcesses {
			if process.Name != "dev.vilox.mobile" && !strings.HasPrefix(process.Name, "dev.vilox.mobile:") {
				return errors.New("HARMONY_OS_CLOSE_OWNER_CHANGED")
			}
		}
	case osCloseAlreadyExited:
		if intent.StopRequired || len(intent.Scope.Harmony.SDKProcesses) != 0 || intent.ScopeAuthorization != nil {
			return errors.New("HARMONY_OS_CLOSE_OWNER_CHANGED")
		}
	default:
		return errors.New("HARMONY_OS_CLOSE_SCOPE_BASIS_REQUIRED")
	}
	return nil
}

func (p *Provider) dispatchPreparationOSClose(ctx context.Context, r contracts.PreparationRecord, intent preparationOSCloseIntent) (string, error) {
	// Revalidate the exact qualified processes immediately before admitting the
	// bundle stop. The platform command is package scoped, never a PID signal.
	if err := p.replacementPackageScope(ctx, intent.Scope, true); err != nil {
		return "not_dispatched", err
	}
	current, err := p.replacementPackageProcesses(ctx, intent.Scope.Device, intent.Scope.Harmony.UID)
	if err != nil {
		return "not_dispatched", err
	}
	if !reflect.DeepEqual(current, intent.Scope.Harmony.PackageProcesses) {
		return "not_dispatched", errors.New("HARMONY_OS_CLOSE_APP_SOURCE_CHANGED")
	}
	if err = p.verifyDeviceIdentity(ctx, intent.Scope.Device); err != nil {
		return "not_dispatched", err
	}
	if intent.ScopeBasis == osCloseIdleSamePackage {
		sdk, err := p.uiTestProcesses(ctx, intent.Scope.Device)
		if err != nil {
			return "not_dispatched", err
		}
		if len(sdk) != 0 {
			return "not_dispatched", errors.New("HARMONY_OS_CLOSE_SDK_SOURCE_CHANGED")
		}
	}
	if intent.Extension != nil {
		if err := p.confirmExtensionInstallation(ctx, intent); err != nil {
			return "not_dispatched", err
		}
		bridge, err := p.observeBoundExtensionBridge(ctx, r, intent.Scope.Device, intent.Extension.Bridge)
		if err != nil || bridge.PID != 0 && bridge != intent.Extension.Bridge {
			return "not_dispatched", errors.Join(err, errors.New("HARMONY_UITEST_PROCESS_OWNER_CHANGED"))
		}
		hello, err := p.extensionCloseHello(ctx, r, intent.Scope.Device)
		if err != nil || hello.Session.State != intent.Extension.SessionState {
			return "not_dispatched", errors.Join(err, errors.New("HARMONY_EXTENSION_OS_CLOSE_SOURCE_UNCONFIRMED"))
		}
	}
	if err = ctx.Err(); err != nil {
		return "not_dispatched", err
	}
	dir := word(harmonyReplacementDirectory(intent.Scope))
	owner := word(harmonyReplacementHash(intent.Scope))
	// The gate and original stop files use the existing OS command protocol.
	// A lost command reply can only be inspected, never dispatched again.
	script := "umask 077\nmkdir " + dir + " || exit 72\nprintf '%s' " + owner + " > " + dir + "/owner || exit 73\n"
	if intent.Extension != nil {
		// Bind the effect to the proc incarnations in the original boot's
		// hello, including if HDC schedules the script after the host read.
		script += extensionProcessGuard(intent.Extension)
	}
	script += "aa force-stop dev.vilox.mobile > " + dir + "/stop.out 2>&1\nprintf '%s' \"$?\" > " + dir + "/stop.exit.tmp || exit 73\nmv " + dir + "/stop.exit.tmp " + dir + "/stop.exit || exit 73\nprintf 'VILOX_PREPARATION_STOP_RECORDED\\n'"
	raw, err := p.shell(ctx, intent.Scope.Device, []string{"sh", "-c", script})
	if err != nil || string(raw) != "VILOX_PREPARATION_STOP_RECORDED\n" {
		return "unknown", errors.Join(errors.New("HARMONY_OS_CLOSE_STOP_UNCONFIRMED"), err)
	}
	return "dispatched", nil
}

// A lost HDC reply can leave both a host sender and a remote command alive.
// Prove host senders absent first, then remote scripts absent, before reading
// native source exit. Otherwise a delayed command could stop a future source.
func (p *Provider) confirmOSCloseCommandProducers(ctx context.Context, intent preparationOSCloseIntent, observation *preparationOSCloseObservation) error {
	marker := harmonyReplacementDirectory(intent.Scope)
	if intent.StopRequired {
		// Claim the same gate if the original sender has not reached it. A late
		// original request then fails mkdir before stop. An existing gate must
		// carry the original owner; it is never removed or opened again.
		dir, owner := word(marker), word(harmonyReplacementHash(intent.Scope))
		script := "umask 077\nif mkdir " + dir + " 2>/dev/null; then\n  printf '%s' " + owner + " > " + dir + "/owner || exit 73\n  printf 'retired_before_effect\\n' > " + dir + "/dispatch-fenced || exit 73\nfi\n[ -d " + dir + " ] && [ \"$(cat " + dir + "/owner)\" = " + owner + " ] || exit 74\nprintf 'VILOX_PREPARATION_STOP_GATE_FENCED\\n'"
		raw, err := p.shell(ctx, intent.Scope.Device, []string{"sh", "-c", script})
		observation.CommandGateReceipt = string(raw)
		if err != nil || string(raw) != "VILOX_PREPARATION_STOP_GATE_FENCED\n" {
			return errors.Join(errors.New("HARMONY_OS_CLOSE_COMMAND_GATE_UNCONFIRMED"), err)
		}
		observation.CommandGateFenced = true
	}
	raw, err := observeHostCommandsAbsent(ctx, marker)
	observation.CommandHostInventory = string(raw)
	if err != nil {
		return err
	}
	raw, err = p.shell(ctx, intent.Scope.Device, []string{"ps", "-A", "-o", "PID,NAME"})
	if err != nil {
		return err
	}
	observation.CommandRemoteInventory = string(raw)
	rows, err := completeProcessTable(raw)
	if err != nil {
		return err
	}
	if err = p.confirmNativeCommandsAbsent(ctx, intent.Scope.Device, rows, marker, errors.New("HARMONY_OS_CLOSE_REMOTE_COMMAND_STILL_PRESENT")); err != nil {
		return err
	}
	observation.CommandProducersClosed = true
	return nil
}

func observeHostCommandsAbsent(ctx context.Context, marker string) ([]byte, error) {
	raw, err := providers.Run(ctx, providers.Command{Tool: "/bin/ps", Args: []string{"-axww", "-o", "uid=,pid=,command="}, RequireEmptyStderr: true})
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 || len(raw) >= 4<<20 || raw[len(raw)-1] != '\n' {
		return raw, errors.New("HARMONY_OS_CLOSE_HOST_INVENTORY_UNCONFIRMED")
	}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			return raw, errors.New("HARMONY_OS_CLOSE_HOST_INVENTORY_UNCONFIRMED")
		}
		if _, err := strconv.ParseInt(fields[0], 10, 64); err != nil {
			return raw, errors.New("HARMONY_OS_CLOSE_HOST_INVENTORY_UNCONFIRMED")
		}
		pid, err := strconv.Atoi(fields[1])
		if err != nil || pid < 1 {
			return raw, errors.New("HARMONY_OS_CLOSE_HOST_INVENTORY_UNCONFIRMED")
		}
		if strings.Contains(strings.Join(fields[2:], " "), marker) {
			return raw, errors.New("HARMONY_OS_CLOSE_HOST_COMMAND_STILL_PRESENT")
		}
	}
	return raw, nil
}

func (p *Provider) closePreparedNativeSourceOS(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device) (string, error) {
	return p.closeNativeSourceOS(ctx, r, carrier, false)
}

func (p *Provider) closeNativeSourceOS(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device, extension bool) (string, error) {
	dir := p.runnerDiagnosticDir(r)
	path := filepath.Join(dir, "os-close-intent.json")
	var intent preparationOSCloseIntent
	raw, err := os.ReadFile(path)
	fresh := errors.Is(err, os.ErrNotExist)
	if fresh {
		if extension {
			intent, err = p.prepareExtensionOSClose(ctx, r, carrier)
		} else {
			intent, err = p.prepareNativeOSClose(ctx, r, carrier)
		}
		if err != nil {
			return "", err
		}
		if err = validatePreparationOSCloseIntent(r, carrier, intent); err != nil {
			return "", err
		}
		if err = createPreparationOSCloseIntent(path, intent); err != nil {
			return "", err
		}
	} else if err != nil {
		return "", err
	} else if err = contracts.DecodeJSON(raw, &intent); err != nil {
		return "", err
	}
	if extension != (intent.ScopeBasis == osCloseExtensionRestart) {
		return "", errors.New("HARMONY_OS_CLOSE_OWNER_CHANGED")
	}
	if err = validatePreparationOSCloseIntent(r, carrier, intent); err != nil {
		return "", err
	}
	if intent.ScopeBasis == osCloseIdleSamePackage {
		authorization, ok := providers.SourceRetirementAuthorizationFrom(ctx)
		if !ok || intent.ScopeAuthorization == nil || *intent.ScopeAuthorization != authorization || !validOSCloseRunAuthorization(r, carrier, authorization) {
			return "", errors.New("HARMONY_OS_CLOSE_AUTHORITY_REQUIRED")
		}
	}
	if fresh && intent.StopRequired {
		state, callErr := p.dispatchPreparationOSClose(ctx, r, intent)
		dispatch := preparationOSCloseDispatch{OperationID: intent.OperationID, State: state}
		if callErr != nil {
			dispatch.Error = callErr.Error()
		}
		if saveErr := writeRunnerReceipt(filepath.Join(dir, "os-close-dispatch.json"), dispatch); saveErr != nil {
			return "", errors.Join(callErr, saveErr)
		}
	}
	body, err := json.Marshal(intent)
	if err != nil {
		return "", err
	}
	observation := preparationOSCloseObservation{IntentHash: digest.Hash(body), StopState: "not_required"}
	if intent.StopRequired {
		dispatchRaw, readErr := os.ReadFile(filepath.Join(dir, "os-close-dispatch.json"))
		if readErr != nil {
			observation.DispatchReceiptError = readErr.Error()
		} else {
			var dispatch preparationOSCloseDispatch
			if err := contracts.DecodeJSON(dispatchRaw, &dispatch); err != nil {
				return "", err
			}
			if dispatch.OperationID != intent.OperationID || dispatch.State != "not_dispatched" && dispatch.State != "dispatched" && dispatch.State != "unknown" {
				return "", errors.New("HARMONY_OS_CLOSE_DISPATCH_OWNER_CHANGED")
			}
			observation.Dispatch = &dispatch
		}
		stop, stopErr := p.replacementCommand(ctx, intent.Scope, "stop")
		if stopErr != nil {
			observation.StopState, observation.StopError = "unknown", stopErr.Error()
		} else {
			observation.Stop, observation.StopState = &stop, "acknowledged"
			if stop.Exit != 0 || strings.ToLower(strings.TrimSpace(string(stop.Output))) != "force stop process successfully." {
				observation.StopState, observation.StopError = "failed", "HARMONY_OS_CLOSE_STOP_FAILED"
			}
			if err = writeRunnerReceipt(filepath.Join(dir, "os-close-stop.json"), stop); err != nil {
				return "", err
			}
		}
	}
	// This census independently requires App/UID, SDK and original aa/sh exit.
	// A bundle stop acknowledgement or a disconnected host is not its proof.
	observeErr := p.confirmOSCloseCommandProducers(ctx, intent, &observation)
	if observeErr == nil && extension {
		observation.Extension, observeErr = p.observeExtensionOSClose(ctx, r, intent)
	}
	var source harmonyReplacementSource
	if observeErr == nil {
		source, observeErr = p.replacementSource(ctx, intent.Scope)
		if !extension && errors.Is(observeErr, errHarmonyNativeLauncherStillPresent) {
			observation.LauncherRetirement, observeErr = p.retireOriginalAAObserver(ctx, r, intent, source.Processes)
			if observation.LauncherRetirement != nil && observation.LauncherRetirement.attemptedNow {
				// A newly attempted signal creates another sender. Check it and
				// the old source even if HDC did not return an acknowledgement.
				observation.CommandProducersClosed = false
				dispatchErr := observeErr
				observeErr = p.confirmOSCloseCommandProducers(ctx, intent, &observation)
				if observeErr == nil {
					source, observeErr = p.replacementSource(ctx, intent.Scope)
				}
				if errors.Is(observeErr, errHarmonyNativeLauncherStillPresent) {
					observeErr = errors.Join(dispatchErr, observeErr)
				}
			}
		}
	}
	if observeErr == nil {
		observeErr = validateHarmonyReplacementSource(intent.Scope, source, false)
	}
	if observeErr == nil {
		observeErr = p.replacementPackageScope(ctx, intent.Scope, true)
	}
	if observeErr == nil && extension {
		observeErr = p.confirmExtensionInstallation(ctx, intent)
	}
	if observeErr == nil && intent.ScopeBasis == osCloseIdleSamePackage {
		observation.SDKInventory, observeErr = p.uiTestProcesses(ctx, intent.Scope.Device)
		if observeErr == nil {
			observation.SDKInventoryComplete = true
			if len(observation.SDKInventory) != 0 {
				observeErr = errors.New("HARMONY_OS_CLOSE_SDK_SOURCE_CHANGED")
			}
		}
	}
	observation.Source = source
	observation.ObservedAt = store.Now()
	if observeErr != nil {
		observation.Error = observeErr.Error()
	}
	if err = writeRunnerReceipt(filepath.Join(dir, "os-close-observation.json"), observation); err != nil {
		return "", errors.Join(observeErr, err)
	}
	if observeErr != nil {
		return "", observeErr
	}
	sealed, err := json.Marshal(observation)
	if err != nil {
		return "", err
	}
	return "harmony-preparation-os-source-retired:" + r.PreparationID + ":" + digest.Hash(sealed), nil
}
