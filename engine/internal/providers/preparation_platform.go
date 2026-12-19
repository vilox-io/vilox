package providers

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
)

func PreparationDir(r *AgentRegistry, record contracts.PreparationRecord) string {
	return filepath.Join(r.Root, "preparations", record.PreparationID)
}

// PreparationDirectories records a device's preparation directory and removes
// the ones a completed preparation supersedes.
type PreparationDirectories interface {
	RecordPreparation(deviceID, preparationID string) error
	CompletePreparation(deviceID, preparationID string)
}

func (p *PlatformProvider) RecordPreparation(deviceID, preparationID string) error {
	return p.Registry.RecordPreparation(deviceID, preparationID)
}

func (p *PlatformProvider) CompletePreparation(deviceID, preparationID string) {
	p.Registry.CompletePreparation(deviceID, preparationID)
}

func (p *PlatformProvider) SetupParameters(ctx context.Context, r *contracts.PreparationRecord, prep Preparation, artifact string) error {
	r.Parameters["artifact"] = artifact
	// Execution scope and fixed OS configuration capability are distinct.
	// The native bootstrap needs both; Authority grants business callers only
	// their workspace/definition scope, never this preparation capability.
	if system := SystemConfigurationApps(p.Name); len(system) > 0 {
		r.Parameters["systemConfigurationApps"] = system
	}
	if system := SystemDialogApps(p.Name); len(system) > 0 {
		r.Parameters["systemDialogApps"] = system
	}
	r.Parameters["teamId"] = prep.TeamID
	r.Bindings = map[string]any{"preparationId": r.PreparationID, "platformIdentityRef": r.BaseDevice.PlatformIdentityRef, "processKey": ProcessKey(*r), "debugTarget": r.BaseDevice.DebugTarget, "artifact": artifact}
	return nil
}
func (p *PlatformProvider) SaveBootstrap(r contracts.PreparationRecord, b NativeBootstrap) error {
	dir := PreparationDir(p.Registry, r)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "connection.json"), raw, 0600)
}
func (p *PlatformProvider) LoadBootstrap(r contracts.PreparationRecord) (NativeBootstrap, []byte, error) {
	var b NativeBootstrap
	raw, err := os.ReadFile(filepath.Join(PreparationDir(p.Registry, r), "connection.json"))
	if err != nil {
		return b, nil, err
	}
	err = json.Unmarshal(raw, &b)
	return b, raw, err
}

// verifyNativeEndpoint validates the address the prepared executor dials.
func (p *PlatformProvider) verifyNativeEndpoint(_ context.Context, d contracts.Device, endpoint string) error {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "http" || u.Hostname() == "" || u.Port() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("NATIVE_DEBUG_CARRIER_ENDPOINT_REQUIRED")
	}
	if (p.Name != "ios" || d.Kind != "physical") && (net.ParseIP(u.Hostname()) == nil || !net.ParseIP(u.Hostname()).IsLoopback()) {
		return errors.New("NATIVE_LOOPBACK_FORWARD_REQUIRED")
	}
	return nil
}
func FreePort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := listener.Addr().(*net.TCPAddr).Port
	err = listener.Close()
	if port == 8899 {
		return 0, errors.New("RESERVED_ENDPOINT")
	}
	return port, err
}
func (p *PlatformProvider) ConnectPrepared(ctx context.Context, r contracts.PreparationRecord, index int, endpoint string) (result PreparationResult, resultErr error) {
	device := r.BaseDevice
	// Setup inherits its caller's operation lifetime (ordinary prepare RPCs
	// already own the shared preparation budget). A slow but live launcher is
	// not another deadline. Its exact exit, caller cancellation, formal close
	// and Engine shutdown all stop the same read-only readiness wait.
	readiness, stopReadiness := context.WithCancelCause(ctx)
	defer stopReadiness(nil)
	launcherExited := errors.New("NATIVE_LAUNCHER_EXITED_BEFORE_HELLO")
	var launcherExit LauncherExit
	for _, resource := range r.Resources {
		if resource.Kind == "native_launcher" {
			exited := p.Registry.Processes.ExitSignal(ProcessKey(r))
			// The execution session dies with its host launcher on every
			// platform that supports recovery: xcodebuild exiting ends the
			// XCTest channel even where a physical Runner process outlives it,
			// and adbd kills the instrumentation when its host shell dies.
			// Harmony is excluded because no reprepare path exists for it yet:
			// binding the exit there would hide a session nothing can rebuild.
			if device.Platform == "ios" || device.Platform == "android" {
				launcherExit = exited
			}
			go func() {
				select {
				case <-exited:
					stopReadiness(launcherExited)
				case <-readiness.Done():
				}
			}()
			break
		}
	}
	startupFailure := func(code string, cause error, transportClosed bool) (PreparationResult, error) {
		failure := &PrepareError{Code: code, BeforeEffect: transportClosed, Cause: cause}
		failed := PreparationResult{}
		if transportClosed {
			failed.Resources = FinishedResources(r, index)
		}
		return failed, failure
	}
	var agent *Agent
	var err error
	if p.OpenPreparedAgent != nil {
		agent, err = p.OpenPreparedAgent(ctx, r, endpoint)
	} else {
		agent, err = p.openAgent(ctx, device, endpoint)
	}
	if err != nil {
		return startupFailure("NATIVE_TRANSPORT_OPEN_FAILED", err, true)
	}
	keep := false
	waitingForHello := true
	defer func() {
		if !keep {
			closed, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			closeErr := agent.Close(closed)
			if waitingForHello && resultErr != nil {
				code := resultErr.Error()
				var protocol *ProtocolError
				var preparation *PrepareError
				if errors.As(resultErr, &preparation) && preparation.Code != "" {
					code = preparation.Code
				} else if errors.As(resultErr, &protocol) && protocol.Code != "" {
					code = protocol.Code
				} else if errors.Is(context.Cause(readiness), launcherExited) {
					code = launcherExited.Error()
				} else if ctx.Err() != nil {
					code = ctx.Err().Error()
				}
				result, resultErr = startupFailure(code, errors.Join(resultErr, closeErr), closeErr == nil)
			} else if closeErr != nil {
				resultErr = errors.Join(resultErr, closeErr)
			}
		}
	}()
	var hello contracts.NativeHello
	// This loop only reads the same identity. It never repeats installation, bootstrap or launch.
	for {
		err = agent.Call(readiness, "hello", contracts.NativeHelloRequest{DeviceID: r.DeviceID}, &hello)
		if err == nil {
			// Beyond the successful hello, qualification/binding/session failures
			// keep their existing uncertainty; the startup proof cannot cover them.
			waitingForHello = false
			stopReadiness(nil)
			break
		}
		var protocol *ProtocolError
		if errors.As(err, &protocol) {
			return PreparationResult{}, err
		}
		select {
		case <-readiness.Done():
			return PreparationResult{}, context.Cause(readiness)
		case <-time.After(200 * time.Millisecond):
		}
	}
	next := r.BaseDevice
	// A fresh preparation admits current hardware, rather than claiming that
	// its predecessor's optional boot observation is still current.
	next.BootIdentity = ""
	if err := ValidateHello(hello, next); err != nil {
		return PreparationResult{}, err
	}
	if hello.Session.State != "idle" {
		return PreparationResult{}, errors.New("NATIVE_SESSION_NOT_IDLE")
	}
	if hello, err = p.qualifySDK(ctx, agent, next, hello); err != nil {
		return PreparationResult{}, err
	}
	// Hello alone never proved the execution session: it is a control-channel
	// handshake that does not touch the runner's XCTest session state, so a
	// preparation could report ok while the first real observe/act failed
	// underneath. Reading the tree forces the runner to bind this exact
	// session identity to its live accessibility/execution machinery — the
	// same machinery every later input uses — without mutating any device
	// state. A preparation whose proof read fails is not ready, whatever
	// hello said.
	var proof RawObservation
	proofErr := agent.Call(ctx, "observe", contracts.NativeObservationRequest{SessionID: hello.Session.SessionID, Projection: contracts.ObserveTree}, &proof)
	if proofErr != nil {
		return PreparationResult{}, &PrepareError{Code: "NATIVE_INPUT_CHANNEL_UNPROVEN", BeforeEffect: true, Cause: proofErr}
	}
	if proof.SessionID != hello.Session.SessionID {
		return PreparationResult{}, errors.New("NATIVE_INPUT_CHANNEL_UNPROVEN")
	}
	next.SessionID = hello.Session.SessionID
	next.PreparationID = r.PreparationID
	next.Platform = p.Name
	next.DebugTarget = BindingString(r, "debugTarget")
	if next.DebugTarget == "" {
		next.DebugTarget = r.BaseDevice.DebugTarget
	}
	next.Capabilities = RuntimeCapabilities(p.Name, hello.Capabilities)
	next.Readiness = map[string]contracts.Readiness{
		"debug":   {Status: "ready", Basis: "platform debug carrier present"},
		"program": {Status: "ready", Basis: "native execution session ready"},
		"native":  {Status: "ready", Basis: "native capabilities reported"},
		"proxy":   {Status: "unknown", Basis: "independent traffic configuration"},
	}
	binding := p.observeRuntimeBoot(ctx, &next, hello)
	binding["endpoint"], binding["sessionId"] = endpoint, next.SessionID
	if err := ctx.Err(); err != nil {
		return PreparationResult{Binding: binding}, err
	}
	if p.Name == "android" {
		agent.AndroidUserID = BindingString(r, "androidUserId")
	}
	if p.Name == "android" || p.Name == "harmony" || p.Name == "ios" {
		agent.ConfigurationPreparationID = BindingString(r, "configurationPreparationId")
		if agent.ConfigurationPreparationID == "" {
			return PreparationResult{Binding: binding}, errors.New("NATIVE_CONFIGURATION_SOURCE_REQUIRED")
		}
	}
	if launcherExit.Closed() {
		return PreparationResult{Binding: binding}, ErrNativeExecutionStopped
	}
	agent.launcherExit = launcherExit
	if err = p.Registry.Bind(next, agent); err != nil {
		return PreparationResult{Binding: binding}, err
	}
	keep = true
	return PreparationResult{Device: next, Binding: binding, Resources: FinishedResources(r, index), LauncherExit: launcherExit}, nil
}

// SystemConfigurationApps declares configuration applications whose native
// access is prepared once. This is capability, not workspace authority.
func SystemConfigurationApps(platform string) []string {
	if platform == "ios" {
		return []string{"com.apple.Preferences"}
	}
	if platform == "harmony" {
		return []string{"com.huawei.hmos.settings", "com.ohos.certmanager"}
	}
	return nil
}

// SystemDialogApps declares OS-owned popup packages whose safe dismissal may
// be authorized by the workspace systemDialogs policy. This does not grant
// general App access; the authority still limits the operation and button.
func SystemDialogApps(platform string) []string {
	switch platform {
	case "android":
		return []string{"com.android.permissioncontroller", "com.google.android.permissioncontroller", "com.android.packageinstaller", "android"}
	case "ios":
		return []string{"com.apple.springboard"}
	case "harmony":
		return []string{"com.ohos.permissionmanager", "com.huawei.hmos.permissionmanager", "com.ohos.sceneboard"}
	default:
		return nil
	}
}

// SystemDialog describes one OS-owned popup Vilox may satisfy on the user's
// behalf. Every entry names a decision, never a blind dismissal: the button
// Vilox presses is the one that keeps the App under test running and the
// user's own setup choice in force. Declining would end the test session or
// undo configuration Vilox itself just committed, so it is never automatic.
type SystemDialog struct {
	// Platform scopes the entry to one provider family.
	Platform string
	// ButtonID is the accessibility id of the button that continues the
	// interrupted flow. Id is preferred over text because button captions
	// are localized while ids are part of the OS build contract.
	ButtonID string
	// ButtonText is the English caption matching ButtonID. It is the first
	// entry of ButtonTexts and stays for readers that only ever knew the
	// single-locale contract; matching iterates ButtonTexts.
	ButtonText string
	// ButtonTexts carries every localized caption of the continuing button
	// Vilox accepts as a fallback for builds whose dialog omits
	// accessibility ids. A caption match never qualifies on its own without
	// the dialog's own TextMarker. Button captions are localized with the
	// system language, so a single English string cannot anchor the match
	// on a non-English device; the candidate set keeps the fallback exact
	// (never a substring) across every locale Vilox supports.
	ButtonTexts []string
	// TextMarker is a substring of the dialog body copy in the contract's
	// reference locale. It is the first entry of TextMarkers; matching
	// iterates TextMarkers.
	TextMarker string
	// TextMarkers carries the localized body-copy anchors, one per supported
	// locale. Any single hit anchors the button match to this one dialog:
	// the same package renders both the plain home screen and many unrelated
	// dialogs, so the presence of the button alone never proves the dialog
	// is the one Vilox may answer.
	TextMarkers []string
}

// textMarkers returns the full localized anchor set of one dialog, with the
// reference-locale marker first and no duplicates.
func (d SystemDialog) Markers() []string {
	out := []string{}
	for _, marker := range append([]string{d.TextMarker}, d.TextMarkers...) {
		if marker != "" && !slices.Contains(out, marker) {
			out = append(out, marker)
		}
	}
	return out
}

// ButtonCaptions returns the full localized caption set of the continuing
// button, reference locale first and no duplicates.
func (d SystemDialog) ButtonCaptions() []string {
	out := []string{}
	for _, caption := range append([]string{d.ButtonText}, d.ButtonTexts...) {
		if caption != "" && !slices.Contains(out, caption) {
			out = append(out, caption)
		}
	}
	return out
}

// SystemDialogs declares the OS popups each platform may answer
// automatically. Harmony's WLAN offline warning belongs here because the
// proxy capture Vilox commits is exactly what the dialog asks about: "Yes"
// keeps the user's chosen network — and the capture — alive, while the
// alternative would tear down the very state capture.start just wrote. The
// declaration stays narrow: any dialog outside this table still interrupts
// the step as OBSERVATION_SYSTEM_DIALOG for the operator or the case itself
// to answer.
func SystemDialogs(platform string) []SystemDialog {
	if platform != "harmony" {
		return nil
	}
	return []SystemDialog{
		{
			Platform:    "harmony",
			ButtonID:    "advanced_dialog_button_1",
			ButtonText:  "Yes",
			ButtonTexts: []string{"是"},
			TextMarker:  "has no Internet access",
			// The zh-Hans build renders the same warning as "当前网络不可上网，
			// 是否继续使用？"; either half anchors the match on its own.
			TextMarkers: []string{"无法上网", "不可上网", "是否继续使用"},
		},
	}
}

func SystemApps(r contracts.PreparationRecord) []string {
	apps := []string{}
	for _, key := range []string{"systemConfigurationApps", "systemDialogApps"} {
		systemRaw, _ := json.Marshal(r.Parameters[key])
		var system []string
		_ = json.Unmarshal(systemRaw, &system)
		for _, app := range system {
			if !slices.Contains(apps, app) {
				apps = append(apps, app)
			}
		}
	}
	return apps
}
