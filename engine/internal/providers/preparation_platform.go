package providers

import (
	"context"
	"crypto/sha256"
	"dev.vilox/engine/internal/contracts"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"
)

// Single-file packages are identified by their bytes. Platforms with dependent
// products also compare those products before reusing a prepared executor.
func (p *PlatformProvider) PreparationArtifactsMatch(_ context.Context, record contracts.PreparationRecord, requested Preparation) (bool, error) {
	for _, artifact := range []struct{ path, key string }{{requested.Artifact, "artifactHash"}, {requested.TestArtifact, "testArtifactHash"}} {
		if artifact.path == "" {
			continue
		}
		hash, err := ArtifactHash(artifact.path)
		if err != nil {
			return false, err
		}
		if hash != Parameter(record, artifact.key) {
			return false, nil
		}
	}
	return true, nil
}

func (p *PlatformProvider) PlanPreparation(ctx context.Context, r contracts.PreparationRecord, prep Preparation) (contracts.PreparationRecord, error) {
	if r.Kind == "wireless" {
		return p.planWireless(ctx, r)
	}
	return r, &PrepareError{Code: "PLATFORM_PREPARATION_REQUIRED", BeforeEffect: true}
}
func (p *PlatformProvider) ExecutePreparation(ctx context.Context, r contracts.PreparationRecord, index int) (PreparationResult, error) {
	if r.Kind == "wireless" {
		return p.executeWireless(ctx, r, index)
	}
	return PreparationResult{}, errors.New("UNKNOWN_PREPARATION_STEP")
}
func PreparationDir(r *AgentRegistry, record contracts.PreparationRecord) string {
	return filepath.Join(r.Root, "preparations", record.PreparationID)
}
func (p *PlatformProvider) SetupParameters(ctx context.Context, r *contracts.PreparationRecord, prep Preparation, artifact string) error {
	if p.Registry.Workspace == nil {
		return &PrepareError{Code: "WORKSPACE_APP_SCOPE_REQUIRED", BeforeEffect: true}
	}
	workspace, err := p.Registry.Workspace(ctx, prep.WorkspaceID)
	if err != nil {
		return err
	}
	app := contracts.AppID(workspace.Apps, p.Name, r.BaseDevice.Kind)
	if app == "" {
		return &PrepareError{Code: "TARGET_APP_REQUIRED", BeforeEffect: true}
	}
	r.Parameters["artifact"] = artifact
	r.Parameters["app"] = app
	apps := []string{app}
	apps = append(apps, workspace.AllowedApps[p.Name]...)
	seen := map[string]bool{}
	allowed := []string{}
	for _, app := range apps {
		if !regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z0-9_]+)+$`).MatchString(app) {
			return errors.New("INVALID_NATIVE_APP_SCOPE")
		}
		if !seen[app] {
			allowed = append(allowed, app)
			seen[app] = true
		}
	}
	r.Parameters["allowedApps"] = allowed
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
	r.BindingProof = map[string]any{"preparationId": r.PreparationID, "platformIdentityRef": r.BaseDevice.PlatformIdentityRef, "studioInstance": r.StudioInstance, "processKey": ProcessKey(*r), "debugTarget": r.BaseDevice.DebugTarget, "artifact": artifact}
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
	if r.Kind == "wireless" {
		device.DebugTarget = Parameter(r, "address")
	}
	// Setup inherits its caller's operation lifetime (ordinary prepare RPCs
	// already own the shared preparation budget). A slow but live launcher is
	// not another deadline. Its exact exit, caller cancellation, formal close
	// and Engine shutdown all stop the same read-only readiness wait.
	readiness, stopReadiness := context.WithCancelCause(ctx)
	defer stopReadiness(nil)
	launcherExited := errors.New("NATIVE_LAUNCHER_EXITED_BEFORE_HELLO")
	for _, resource := range r.Resources {
		if resource.Kind == "native_launcher" && resource.Status != "closed" &&
			r.StudioInstance == p.Registry.InstanceID {
			exited := p.Registry.Processes.ExitSignal(ProcessKey(r))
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
			failure.Proof = "native-hello-transport-not-bound:" + r.PreparationID
			failed.Resources = FinishedResources(r, index, failure.Proof, false)
		}
		return failed, failure
	}
	agent, err := p.openAgent(ctx, device, endpoint)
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
	diagnosed := false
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
		var transport *TransportError
		if !diagnosed && p.HelloFailure != nil && readiness.Err() == nil && errors.As(err, &transport) {
			diagnosed = true
			if failure := p.HelloFailure(readiness, r, err); failure != nil {
				return PreparationResult{}, failure
			}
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
	next.SessionID = hello.Session.SessionID
	next.PreparationID = r.PreparationID
	next.Platform = p.Name
	next.DebugTarget = BindingString(r, "debugTarget")
	if next.DebugTarget == "" {
		next.DebugTarget = r.BaseDevice.DebugTarget
	}
	next.Capabilities = RuntimeCapabilities(p.Name, hello.Capabilities)
	if r.Kind == "wireless" {
		next.DebugTarget = Parameter(r, "address")
	}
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
	if err = p.Registry.Bind(next, agent); err != nil {
		return PreparationResult{Binding: binding}, err
	}
	keep = true
	return PreparationResult{Device: next, Binding: binding, Resources: FinishedResources(r, index, "native-session:"+next.SessionID, true)}, nil
}

func (p *PlatformProvider) ClosePreparationResource(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure) (string, error) {
	switch resource.Kind {
	case "native_transport":
		if r.CandidateDevice.DeviceID != "" {
			if err := p.Registry.CloseBinding(ctx, r.CandidateDevice); err != nil {
				return "", err
			}
		}
		return "host-transport-closed:" + r.PreparationID, nil
	case "private_material":
		if err := os.RemoveAll(PreparationDir(p.Registry, r)); err != nil {
			return "", err
		}
		return "private-material-deleted:" + r.PreparationID, nil
	case "native_launcher":
		if r.StudioInstance != p.Registry.InstanceID {
			return p.priorLauncherClosure(ctx, r)
		}
		if err := p.Registry.Processes.StopAndWait(ctx, ProcessKey(r)); err != nil {
			return "", err
		}
		return "owned-launcher-closed:" + r.PreparationID, nil
	case "native_forward":
		return p.ClosePreparationForward(ctx, r, BindingInt(r, "forwardPort"), BindingString(r, "forwardTarget"))
	case "wireless_connection":
		address := Parameter(r, "address")
		args := []string{"disconnect", address}
		if p.Name == "harmony" {
			args = []string{"tconn", address, "-remove"}
		}
		// OpenHarmony's official hdc guide defines tconn IP:port -remove.
		// https://gitee.com/openharmony/docs/blob/cfe2f20652890eb686ba2a5555287f465d8758bf/zh-cn/application-dev/dfx/hdc.md
		if _, err := Run(ctx, Command{Tool: p.Tool, Args: args}); err != nil {
			return "", err
		}
		return "debug-target-absent:" + address, nil
	default:
		return "", errors.New("PREPARATION_CLOSURE_KIND_UNSUPPORTED")
	}
}

// ClosePreparationForward retires one exact recorded debug-carrier mapping.
func (p *PlatformProvider) ClosePreparationForward(ctx context.Context, r contracts.PreparationRecord, port int, target string) (string, error) {
	if port < 1024 || port > 65535 {
		return "", errors.New("FORWARD_RECEIPT_REQUIRED")
	}
	local := "tcp:" + strconv.Itoa(port)
	serial := BindingString(r, "debugTarget")
	if serial == "" {
		serial = r.BaseDevice.DebugTarget
	}
	if target == "" {
		return "", errors.New("FORWARD_OWNER_REQUIRED")
	}
	args := []string{"-s", serial, "forward", "--remove", local}
	if p.Name == "harmony" {
		args = []string{"-t", serial, "fport", "rm", local, target}
	}
	if _, err := Run(ctx, Command{Tool: p.Tool, Args: args}); err != nil {
		return "", err
	}
	return "owned-forward-absent:" + serial + ":" + local, nil
}
func ArtifactHash(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() > 2<<30 {
		return "", errors.New("PREPARATION_ARTIFACT_BUDGET")
	}
	digest := sha256.New()
	count, err := io.Copy(digest, io.LimitReader(file, 2<<30+1))
	if err != nil {
		return "", err
	}
	if count > 2<<30 {
		return "", errors.New("PREPARATION_ARTIFACT_BUDGET")
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

// SystemConfigurationApps declares configuration applications whose native
// access is prepared once. This is capability, not workspace authority.
func SystemConfigurationApps(platform string) []string {
	if platform == "ios" {
		return []string{"com.apple.Preferences", "dev.vilox.agent"}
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
		return []string{"com.ohos.permissionmanager", "com.huawei.hmos.permissionmanager"}
	default:
		return nil
	}
}

func AllowedApps(r contracts.PreparationRecord) []string {
	raw, _ := json.Marshal(r.Parameters["allowedApps"])
	var apps []string
	_ = json.Unmarshal(raw, &apps)
	for _, key := range []string{"systemConfigurationApps", "systemDialogApps"} {
		systemRaw, _ := json.Marshal(r.Parameters[key])
		var system []string
		_ = json.Unmarshal(systemRaw, &system)
		for _, app := range system {
			found := false
			for _, allowed := range apps {
				if app == allowed {
					found = true
					break
				}
			}
			if !found {
				apps = append(apps, app)
			}
		}
	}
	return apps
}
