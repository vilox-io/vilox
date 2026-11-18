package main

import (
	"context"
	"dev.vilox/engine/internal/api"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/orchestrator"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/testsupport/device"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// The actual UDS API, author worker, authority and report pipeline run inside a
// Go test process. Android test doubles and memory credentials are unreachable
// from the production CLI/daemon; these checks are never physical acceptance.
type blackBoxHost struct {
	db                *store.Store
	auth              *authz.Auth
	authority         *authority.Authority
	network           *netplane.Netplane
	server            *api.Server
	devices           *testdevice.Multi
	desktop, cli, mcp *client.Client
	root              string
}

func newBlackBoxHost(t *testing.T, delay time.Duration) *blackBoxHost {
	t.Helper()
	return newBlackBoxHostWithProvider(t, delay, nil)
}

func newBlackBoxHostWithProvider(t *testing.T, delay time.Duration, decorate func(*testdevice.Multi) providers.Provider) *blackBoxHost {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	db, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	devices, err := testdevice.NewMulti(t.TempDir(), 3)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(devices.Close)
	for _, provider := range devices.Devices {
		if err := provider.SetDefaultInputDelay(delay); err != nil {
			t.Fatal(err)
		}
	}
	var provider providers.Provider = devices
	if decorate != nil {
		provider = decorate(devices)
	}
	a := authority.New(db, ev, []providers.Provider{provider})
	if _, err = a.List(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err = a.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	network := netplane.New(db, ev)
	t.Cleanup(func() { network.Close() })
	auth := authz.New(db)
	scopes := []string{"view", "control.manual", "run", "network.manual", "policy.admin"}
	tokens := map[string]string{}
	for _, kind := range []string{"desktop", "cli", "mcp"} {
		principal, given := kind, scopes
		if kind == "mcp" {
			principal, given = "mcp-bootstrap", []string{"view", "bootstrap.mcp"}
		}
		tokens[kind], err = auth.Client(ctx, kind, principal, given)
		if err != nil {
			t.Fatal(err)
		}
	}
	bootstrap, err := filepath.Abs("../../../worker/dist/runner.js")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(bootstrap); err != nil {
		t.Fatal("build the matching Worker before integration checks", err)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	socketRoot, err := os.MkdirTemp("/tmp", "vilox-go-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(socketRoot) })
	socket := filepath.Join(socketRoot, "engine.sock")
	supervisor := &workersup.Supervisor{Store: db, Node: node, Bootstrap: bootstrap, Socket: socket}
	orch := orchestrator.New(db, a, auth, ev, network, supervisor)
	gateway := model.New(db, ev)
	orch.SetModel(gateway)
	server := &api.Server{Store: db, Auth: auth, Authority: a, Orchestrator: orch, Net: network, Evidence: ev, Model: gateway, Socket: socket}
	lifetime, cancel := context.WithCancel(ctx)
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() { done <- server.Serve(lifetime, func() error { close(ready); return nil }) }()
	select {
	case <-ready:
	case err := <-done:
		cancel()
		t.Fatal(err)
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("UDS API did not become ready")
	}
	go a.Monitor(lifetime)
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return &blackBoxHost{db: db, auth: auth, authority: a, network: network, server: server, devices: devices, desktop: client.New(socket, tokens["desktop"]), cli: client.New(socket, tokens["cli"]), mcp: client.New(socket, tokens["mcp"]), root: root}
}
func rpcValue[T any](t *testing.T, c *client.Client, method, workspace string, params map[string]any) T {
	t.Helper()
	if params == nil {
		params = map[string]any{}
	}
	value, err := c.Call(context.Background(), method, workspace, params)
	if err != nil {
		t.Fatalf("%s failed: %v", method, err)
	}
	var parsed T
	if err = json.Unmarshal(value, &parsed); err != nil {
		t.Fatal(method, err)
	}
	return parsed
}
func (h *blackBoxHost) workspace(t *testing.T, name string) string {
	t.Helper()
	w := rpcValue[contracts.Workspace](t, h.desktop, "workspace.create", "", map[string]any{"name": name, "root": h.root, "apps": map[string]string{"android": "dev.vilox.fixture"}})
	return w.WorkspaceID
}
func (h *blackBoxHost) definition(t *testing.T, workspace string) string {
	t.Helper()
	source := `import {test,expect} from '@vilox/test';
 test('visible greeting',{requires:{greeting:'ui'}},async context=>{
  await context.app.launch();
  await expect(context.ui.getByTestId('greeting'),'greeting').toHaveText('你好，林同学');
 });`
	if err := os.WriteFile(filepath.Join(h.root, "visible-greeting.vilox.ts"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	definition := rpcValue[map[string]any](t, h.desktop, "case.collect", workspace, map[string]any{"entryPoints": []string{"visible-greeting.vilox.ts"}})
	frozen := rpcValue[contracts.CaseVersion](t, h.desktop, "case.freeze", workspace, map[string]any{"collectionId": definition["definitionHash"]})
	recollected := rpcValue[contracts.CaseVersion](t, h.desktop, "case.freeze", workspace, map[string]any{"collectionId": definition["definitionHash"]})

	if frozen.DefinitionHash != recollected.DefinitionHash {
		t.Fatal("identical collection changed definition identity")
	}
	return frozen.DefinitionHash
}
func (h *blackBoxHost) waitRun(t *testing.T, workspace, id string) contracts.Run {
	t.Helper()
	deadline := time.After(30 * time.Second)
	for {
		wake := h.db.Wake()
		run := rpcValue[contracts.Run](t, h.desktop, "run.status", workspace, map[string]any{"runId": id})
		if run.SealedAt != "" {
			return run
		}
		select {
		case <-wake:
		case <-deadline:
			t.Fatal("run did not seal")
		}
	}
}
func (h *blackBoxHost) start(t *testing.T, workspace, definition string) (contracts.Run, []string) {
	t.Helper()
	for id := range h.devices.Devices {
		if _, err := h.authority.Prepare(context.Background(), id, providers.Preparation{WorkspaceID: workspace}); err != nil {
			t.Fatal("prepare test execution session", err)
		}
	}
	devices := rpcValue[[]contracts.Device](t, h.desktop, "device.list", "", nil)
	ids := []string{}
	for _, device := range devices {
		ids = append(ids, device.DeviceID)
	}
	if len(ids) != 3 {
		t.Fatal("three test transports required")
	}
	return rpcValue[contracts.Run](t, h.desktop, "run.start", workspace, map[string]any{"definitionHash": definition, "deviceIds": ids, "kind": "regression"}), ids
}

func TestBlackBoxEngineWorkerAndFencing(t *testing.T) {
	h := newBlackBoxHost(t, 0)
	w := h.workspace(t, "isolated Go integration")
	definition := h.definition(t, w)
	second := h.workspace(t, "independent ownership")
	if h.definition(t, second) == definition {
		t.Fatal("definition ownership collided across workspaces")
	}
	run, ids := h.start(t, w, definition)
	run = h.waitRun(t, w, run.RunID)
	if run.Verdict.Headline != "pass" || len(run.AttemptIDs) != 3 {
		t.Fatal("three real author workers did not produce the expected UI verdict", run.Verdict)
	}
	report := rpcValue[struct{ Attempts []contracts.Attempt }](t, h.desktop, "report.get", w, map[string]any{"runId": run.RunID})
	if len(report.Attempts) != 3 || len(report.Attempts[0].Checks) == 0 || report.Attempts[0].Checks[0].Source != "ui" {
		t.Fatal("UI check evidence omitted")
	}
	archive, err := h.desktop.Call(context.Background(), "report.export", w, map[string]any{"runId": run.RunID})
	if err != nil {
		t.Fatal(err)
	}
	path, err := downloadReportContext(context.Background(), h.desktop, w, archive, filepath.Join(t.TempDir(), "report.zip"))
	if err != nil {
		t.Fatal("real RPC archive download", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	brief := rpcValue[struct{ Path string }](t, h.desktop, "report.brief", w, map[string]any{"runId": run.RunID})
	if _, err := os.Stat(brief.Path); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(brief.Path, ".vilox/briefs/") {
		t.Fatal("brief escaped its project directory")
	}
	checks, _, _ := mcpReplies(t, mcpMessage(1, "initialize", nil)+mcpMessage(2, "tools/list", nil)+mcpTool(3, "run.list", map[string]any{"params": map[string]any{}})+mcpMessage(4, "tools/list", nil), w, func() (*client.Client, error) { return h.mcp, nil })
	if !toolNames(t, checks[4])["report.brief"] || toolNames(t, checks[4])["vilox_policy_update"] || hasText(checks[3], "isError\":true") {
		t.Fatal("MCP scope contract failed")
	}
	manual := rpcValue[contracts.Hold](t, h.desktop, "manual.open", w, map[string]any{"deviceId": ids[0]})
	observation := rpcValue[contracts.Observation](t, h.desktop, "manual.observe", w, map[string]any{"holdId": manual.HoldID})
	if err := h.devices.Devices[ids[0]].SetInputFault("uncertain-test-input", "disconnect"); err != nil {
		t.Fatal(err)
	}
	input := map[string]any{"holdId": manual.HoldID, "operationId": "uncertain-test-input", "operation": "tap", "params": map[string]any{"selector": map[string]any{"id": "save"}}, "observationId": observation.ObsID}
	if _, err := h.desktop.Call(context.Background(), "manual.input", w, input); err == nil || !strings.Contains(err.Error(), "NATIVE_EXECUTION_INTERRUPTED") {
		t.Fatal("lost response did not interrupt the current execution", err)
	}
	original := rpcValue[contracts.Device](t, h.desktop, "device.readiness", w, map[string]any{"deviceId": ids[0]})
	if !original.Fenced {
		t.Fatal("interrupted execution remained admitted")
	}
	reset := rpcValue[contracts.Device](t, h.desktop, "device.resetExecution", w, map[string]any{"deviceId": ids[0], "holdId": manual.HoldID})
	if reset.Fenced || reset.SessionID == original.SessionID {
		t.Fatal("session was not replaced", reset)
	}
	rpcValue[any](t, h.desktop, "manual.close", w, map[string]any{"holdId": manual.HoldID})
	commands := h.devices.Devices[ids[0]].Commands()
	count := 0
	for _, command := range commands {
		if command.RequestID == "uncertain-test-input" {
			count++
		}
	}
	if count != 1 {
		t.Fatal("interrupted input replayed", count)
	}
	t.Log("actual UDS/Worker/report/MCP paths verified; Android transport is an internal test double, physicalDevices=false")
}

type completedBlackBoxInput struct {
	device contracts.Device
	reply  contracts.NativeExecutionReply
}

type heldBlackBoxInputResponses struct {
	*testdevice.Multi
	entered chan completedBlackBoxInput
	release chan struct{}
	once    sync.Once
}

func (p *heldBlackBoxInputResponses) Execute(ctx context.Context, device contracts.Device, command contracts.NativeCommand) (contracts.NativeExecutionReply, error) {
	receipt, err := p.Multi.Execute(ctx, device, command)
	if err != nil || command.Operation != "launch" {
		return receipt, err
	}
	select {
	case <-p.release:
		return receipt, nil
	default:
	}
	// The SDK fixture has completed. Withhold only its response; session stop
	// must remain independent from the transport response lifetime.
	p.entered <- completedBlackBoxInput{device: device, reply: receipt}
	<-p.release
	return receipt, nil
}

func (p *heldBlackBoxInputResponses) releaseInputs() {
	p.once.Do(func() { close(p.release) })
}

func TestBlackBoxDeviceLocalCancel(t *testing.T) {
	held := &heldBlackBoxInputResponses{entered: make(chan completedBlackBoxInput, 3), release: make(chan struct{})}
	h := newBlackBoxHostWithProvider(t, 0, func(devices *testdevice.Multi) providers.Provider {
		held.Multi = devices
		return held
	})
	// Function defers run before host t.Cleanup, including on a failed gate.
	defer held.releaseInputs()
	w := h.workspace(t, "device-local cancellation")
	run, ids := h.start(t, w, h.definition(t, w))
	gate, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	entered := map[string]completedBlackBoxInput{}
	target := ""
	for len(entered) < 2 {
		select {
		case completed := <-held.entered:
			entered[completed.device.DeviceID] = completed
			if target == "" {
				target = completed.device.DeviceID
			}
		case <-gate.Done():
			t.Fatalf("parallel workers did not complete inputs on two distinct lanes: entered=%v: %v", entered, gate.Err())
		}
	}
	for id, completed := range entered {
		if completed.reply.Status != "completed" || completed.reply.SessionID != completed.device.SessionID {
			t.Fatal("held response is not an actual completed SDK reply", id, completed.reply)
		}
		device := rpcValue[contracts.Device](t, h.desktop, "device.readiness", w, map[string]any{"deviceId": id})
		if device.ActiveInputID != completed.reply.RequestID || device.HoldID == "" {
			t.Fatal("completed response was not held at the owned active input", device)
		}
	}
	type cancelResult struct {
		value json.RawMessage
		err   error
	}
	cancelled := make(chan cancelResult, 1)
	go func() {
		value, err := h.desktop.Call(gate, "run.cancelDevice", w, map[string]any{"runId": run.RunID, "deviceId": target})
		cancelled <- cancelResult{value: value, err: err}
	}()
	select {
	case result := <-cancelled:
		if result.err != nil {
			t.Fatal("device cancellation failed while input responses were held", result.err)
		}
		var stopped contracts.Run
		if err := json.Unmarshal(result.value, &stopped); err != nil {
			t.Fatal("device cancellation response", err)
		}
		if stopped.CancelRequested || len(stopped.CancelledDeviceIDs) != 1 || stopped.CancelledDeviceIDs[0] != target {
			t.Fatal("device cancellation did not identify the held target", stopped)
		}
	case <-gate.Done():
		t.Fatalf("device cancellation did not return before releasing input responses: target=%s entered=%v: %v", target, entered, gate.Err())
	}
	held.releaseInputs()
	run = h.waitRun(t, w, run.RunID)
	report := rpcValue[struct{ Attempts []contracts.Attempt }](t, h.desktop, "report.get", w, map[string]any{"runId": run.RunID})
	outcomes := map[string]string{}
	for _, attempt := range report.Attempts {
		outcomes[attempt.DeviceID] = attempt.Verdict.Headline
	}
	if len(report.Attempts) != 3 || len(outcomes) != 3 || run.CancelRequested || len(run.CancelledDeviceIDs) != 1 || run.CancelledDeviceIDs[0] != target {
		t.Fatal("device cancellation changed another test transport", outcomes)
	}
	for _, id := range ids {
		expected := "pass"
		if id == target {
			expected = "incomplete"
		}
		if outcomes[id] != expected {
			t.Fatal("device cancellation changed another test transport", id, outcomes)
		}
	}
	for _, device := range rpcValue[[]contracts.Device](t, h.desktop, "device.list", w, nil) {
		if device.HoldID != "" || device.Fenced {
			t.Fatal("settled test transport remained owned", device.DeviceID)
		}
	}
	t.Log("device-local cancellation isolated across three internal test transports; physicalDevices=false")
}

func TestProgramExecUsesScopedRevocableCredential(t *testing.T) {
	h := newBlackBoxHost(t, 0)
	w := h.workspace(t, "Program command")
	run, _ := h.start(t, w, h.definition(t, w))
	run = h.waitRun(t, w, run.RunID)
	sdk, err := filepath.Abs("../../../worker/dist/index.js")
	if err != nil {
		t.Fatal(err)
	}
	sdkJSON, _ := json.Marshal(sdk)
	script := "import fs from 'node:fs';import assert from 'node:assert/strict';const {report,createEnginePort}=await import(" + string(sdkJSON) + ");const r=await report(process.argv[2]);assert.equal(r.workspaceId,process.env.VILOX_WORKSPACE_ID);assert.equal(r.run.runId,process.argv[2]);assert.ok(r.manifestHash);assert.equal(process.env.VILOX_ATTEMPT_TOKEN,undefined);const p=createEnginePort();await assert.rejects(p.call({method:'report.get',workspaceId:'outside-project',params:{runId:process.argv[2]}}));await assert.rejects(p.call({method:'manual.open',params:{deviceId:'fake-device-1'}}));fs.writeFileSync(process.argv[3],JSON.stringify({token:process.env.VILOX_ENGINE_TOKEN,workspaceId:r.workspaceId,runId:r.run.runId}),{mode:0o600});"
	file, proof := filepath.Join(t.TempDir(), "report.mjs"), filepath.Join(t.TempDir(), "proof.json")
	if err = os.WriteFile(file, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("VILOX_ATTEMPT_TOKEN", "must-not-be-forwarded")
	program, err := parseProgramCommand(w, []string{node, file, run.RunID, proof})
	if err != nil {
		t.Fatal(err)
	}
	if code := runProgramCommand(context.Background(), h.cli, w, program); code != 0 {
		t.Fatal("Program command failed", code)
	}
	raw, err := os.ReadFile(proof)
	if err != nil {
		t.Fatal(err)
	}
	var receipt struct{ Token, WorkspaceID, RunID string }
	if err = json.Unmarshal(raw, &receipt); err != nil {
		t.Fatal(err)
	}
	if receipt.WorkspaceID != w || receipt.RunID != run.RunID || receipt.Token == "" {
		t.Fatal("Program report identity missing")
	}
	if _, err = h.auth.Authenticate(context.Background(), "Bearer "+receipt.Token); err == nil {
		t.Fatal("child credential survived command completion")
	}
	principals, err := h.db.List(context.Background(), "principal", w)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, raw := range principals {
		var p authz.Principal
		if json.Unmarshal(raw, &p) != nil || p.Kind != "program" {
			continue
		}
		found = true
		if p.ParentID != "cli" || !p.Revoked || len(p.Workspaces) != 1 || p.Workspaces[0] != w || len(p.Scopes) != 1 || !p.Has("view", w) || p.Has("run", w) || p.Has("control.manual", w) {
			t.Fatal("Program credential exceeded exact delegated scope")
		}
	}
	if !found {
		t.Fatal("no actual program delegation recorded")
	}
}
