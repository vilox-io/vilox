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
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func (p *PlatformProvider) PlanPreparation(ctx context.Context, r contracts.PreparationRecord, prep Preparation) (contracts.PreparationRecord, error) {
	if r.Kind == "wireless" {
		return p.planWireless(ctx, r)
	}
	if prep.Endpoint == "" || prep.CARef == "" {
		return r, &PrepareError{Code: "EXPLICIT_NATIVE_BOOTSTRAP_REQUIRED", BeforeEffect: true}
	}
	r.Parameters["endpoint"] = prep.Endpoint
	r.Parameters["clientBundleRef"] = prep.CARef
	AddStep(&r, "native_connect", "native_transport")
	return r, nil
}
func (p *PlatformProvider) ExecutePreparation(ctx context.Context, r contracts.PreparationRecord, index int) (PreparationResult, error) {
	if r.Kind == "wireless" {
		return p.executeWireless(ctx, r, index)
	}
	if r.Steps[index].Kind != "native_connect" {
		return PreparationResult{}, errors.New("UNKNOWN_PREPARATION_STEP")
	}
	return p.ConnectPrepared(ctx, r, index, Parameter(r, "endpoint"), Parameter(r, "clientBundleRef"), "")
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
	if workspace.Apps[p.Name] == "" {
		return &PrepareError{Code: "TARGET_APP_REQUIRED", BeforeEffect: true}
	}
	r.Parameters["artifact"] = artifact
	r.Parameters["app"] = workspace.Apps[p.Name]
	apps := []string{workspace.Apps[p.Name]}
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
	r.Parameters["endpoint"] = prep.Endpoint
	r.Parameters["teamId"] = prep.TeamID
	r.BindingProof = map[string]any{"preparationId": r.PreparationID, "platformIdentityRef": r.BaseDevice.PlatformIdentityRef, "studioInstance": r.StudioInstance, "clientBundleRef": Reference(*r), "processKey": ProcessKey(*r), "debugTarget": DebugTarget(r.BaseDevice), "artifact": artifact}
	return nil
}
func (p *PlatformProvider) SaveBootstrap(r contracts.PreparationRecord, b NativeBootstrap, c ClientBundle) error {
	dir := PreparationDir(p.Registry, r)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	// Scratch private files are inside the predeclared resource root, including on generation failure.
	if err := PersistClientBundle(p.Registry, Reference(r), c); err != nil {
		return err
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	return p.Registry.Keys.Set("bootstrap/"+Reference(r), raw)
}
func (p *PlatformProvider) LoadBootstrap(r contracts.PreparationRecord) (NativeBootstrap, []byte, error) {
	var b NativeBootstrap
	raw, err := p.Registry.Keys.Get("bootstrap/" + Reference(r))
	if err != nil {
		return b, nil, err
	}
	err = json.Unmarshal(raw, &b)
	return b, raw, err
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
func (p *PlatformProvider) ConnectPrepared(ctx context.Context, r contracts.PreparationRecord, index int, endpoint, reference, controller string) (PreparationResult, error) {
	raw, err := p.Registry.Keys.Get("native/" + reference)
	if err != nil {
		return PreparationResult{}, err
	}
	var c ClientBundle
	if err = json.Unmarshal(raw, &c); err != nil {
		return PreparationResult{}, err
	}
	agent, err := NewAgent(endpoint, []byte(c.CA), []byte(c.Certificate), []byte(c.PrivateKey), c.ServerName)
	if err != nil {
		return PreparationResult{}, err
	}
	keep := false
	defer func() {
		if !keep {
			closed, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			_ = agent.Close(closed)
		}
	}()
	var hello contracts.NativeHello
	// This loop only reads the same identity. It never repeats installation, bootstrap or launch.
	deadline := time.Now().Add(30 * time.Second)
	for {
		err = agent.Call(ctx, "hello", map[string]any{"deviceId": r.DeviceID}, &hello)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			return PreparationResult{}, errors.New("NATIVE_TLS_HELLO_UNCONFIRMED")
		}
		select {
		case <-ctx.Done():
			return PreparationResult{}, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	next := hello.Device
	if hello.ProtocolVersion != contracts.ProtocolVersion || hello.SchemaHash != contracts.SchemaHash || hello.SourceHash != contracts.NativeSourceHashes[p.Name] || next.DeviceID != r.DeviceID || next.ProviderInstance == "" || next.JournalInstanceID == "" || next.ControllerBinding == "" || controller != "" && next.ControllerBinding != controller {
		return PreparationResult{}, errors.New("NATIVE_IDENTITY_MISMATCH")
	}
	if r.Kind == "wireless" && (next.ProviderInstance != r.BaseDevice.ProviderInstance || next.JournalInstanceID != r.BaseDevice.JournalInstanceID || next.ControllerBinding != r.BaseDevice.ControllerBinding) {
		return PreparationResult{}, errors.New("WIRELESS_NATIVE_IDENTITY_CHANGED")
	}
	next.Platform = p.Name
	next.PlatformIdentityRef = r.BaseDevice.PlatformIdentityRef
	next.DebugTarget = DebugTarget(r.BaseDevice)
	next.Capabilities = RuntimeCapabilities(p.Name, hello.Device.Capabilities)
	if r.Kind == "wireless" {
		next.DebugTarget = Parameter(r, "address")
		next.ConnectionGeneration = incrementGeneration(r.BaseDevice.ConnectionGeneration)
		if next.ConnectionGeneration == "" {
			return PreparationResult{}, errors.New("CONNECTION_GENERATION_EXHAUSTED")
		}
		next.Capabilities = r.BaseDevice.Capabilities
	}
	next.Readiness = map[string]contracts.Readiness{"debug": {Status: "ready", Basis: "explicit platform target and pinned native identity"}, "program": {Status: "ready", Basis: "pinned mutual TLS and matching protocol hello"}, "native": {Status: "ready", Basis: "native runtime capabilities reported; results assessed per operation"}, "proxy": {Status: "unknown", Basis: "independent traffic configuration"}}
	var observation RawObservation
	if err = agent.Call(ctx, "observe", map[string]any{"epoch": next.Epoch, "controllerBinding": next.ControllerBinding}, &observation); err != nil {
		return PreparationResult{}, err
	}
	if err = ValidateObservation(observation, next); err != nil {
		return PreparationResult{}, err
	}
	next.Capabilities["observe"] = contracts.Capability{Operation: "observe", Status: "available", Basis: "fresh native tree and screenshot over pinned TLS", ProtocolVersion: contracts.ProtocolVersion, CertaintyMode: "device_journal"}
	if err = p.Registry.Bind(next, agent); err != nil {
		return PreparationResult{}, err
	}
	keep = true
	return PreparationResult{Device: next, Binding: map[string]any{"endpoint": endpoint, "clientBundleRef": reference, "controllerBinding": next.ControllerBinding, "nativeIdentityVerified": true, "schemaHash": hello.SchemaHash, "sourceHash": hello.SourceHash}, Resources: FinishedResources(r, index, "pinned-native-hello:"+next.ProviderInstance, true)}, nil
}
func (p *PlatformProvider) ClosePreparationResource(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure) (string, error) {
	if resource.OwnerID != r.PreparationID || resource.DeviceID != r.DeviceID {
		return "", errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
	}
	switch resource.Kind {
	case "native_transport":
		if r.CandidateDevice.DeviceID != "" {
			if err := p.Registry.CloseBinding(ctx, r.CandidateDevice); err != nil {
				return "", err
			}
		}
		return "host-transport-closed:" + r.PreparationID, nil
	case "private_material":
		if err := p.Registry.Keys.Delete("native/" + Reference(r)); err != nil {
			return "", err
		}
		if err := p.Registry.Keys.Delete("bootstrap/" + Reference(r)); err != nil {
			return "", err
		}
		if err := os.RemoveAll(PreparationDir(p.Registry, r)); err != nil {
			return "", err
		}
		return "private-material-deleted:" + r.PreparationID, nil
	case "native_launcher":
		if r.StudioInstance != p.Registry.InstanceID {
			return "", errors.New("OLD_STUDIO_PRODUCER_INVENTORY_UNAVAILABLE")
		}
		if err := p.Registry.Processes.StopAndWait(ctx, ProcessKey(r)); err != nil {
			return "", err
		}
		return "owned-launcher-closed:" + r.PreparationID, nil
	case "native_forward":
		return p.closePreparationForward(ctx, r)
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
		present, err := p.debugTargetPresent(ctx, address)
		if err != nil {
			return "", err
		}
		if present {
			return "", errors.New("WIRELESS_DISCONNECT_UNCONFIRMED")
		}
		return "debug-target-absent:" + address, nil
	default:
		return "", errors.New("PREPARATION_CLOSURE_KIND_UNSUPPORTED")
	}
}
func (p *PlatformProvider) closePreparationForward(ctx context.Context, r contracts.PreparationRecord) (string, error) {
	port := BindingInt(r, "forwardPort")
	if port < 1024 || port > 65535 {
		return "", errors.New("FORWARD_RECEIPT_REQUIRED")
	}
	local := "tcp:" + strconv.Itoa(port)
	target := BindingString(r, "forwardTarget")
	serial := BindingString(r, "debugTarget")
	if serial == "" {
		serial = DebugTarget(r.BaseDevice)
	}
	if target == "" {
		return "", errors.New("FORWARD_OWNER_REQUIRED")
	}
	args := []string{"forward", "--list"}
	if p.Name == "harmony" {
		args = []string{"-t", serial, "fport", "ls"}
	}
	raw, err := Run(ctx, Command{Tool: p.Tool, Args: args})
	if err != nil {
		return "", err
	}
	found := false
	for _, line := range strings.Split(string(raw), "\n") {
		f := strings.Fields(line)
		if p.Name == "android" {
			if len(f) == 3 && f[1] == local {
				if f[0] != serial || f[2] != target {
					return "", errors.New("FORWARD_OWNERSHIP_CHANGED")
				}
				found = true
			}
		}
		if p.Name == "harmony" && strings.Contains(line, local) {
			if len(f) < 3 || f[0] != serial || f[1] != local || f[2] != target {
				return "", errors.New("FORWARD_OWNERSHIP_CHANGED")
			}
			found = true
		}
	}
	if found {
		args = []string{"-s", serial, "forward", "--remove", local}
		if p.Name == "harmony" {
			args = []string{"-t", serial, "fport", "rm", local, target}
		}
		if _, err = Run(ctx, Command{Tool: p.Tool, Args: args}); err != nil {
			return "", err
		}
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
func VerifyArtifact(r contracts.PreparationRecord) error {
	hash, err := ArtifactHash(Parameter(r, "artifact"))
	if err != nil {
		return err
	}
	if hash != Parameter(r, "artifactHash") {
		return errors.New("PREPARATION_ARTIFACT_CHANGED")
	}
	return nil
}

func AllowedApps(r contracts.PreparationRecord) []string {
	raw, _ := json.Marshal(r.Parameters["allowedApps"])
	var apps []string
	_ = json.Unmarshal(raw, &apps)
	return apps
}
