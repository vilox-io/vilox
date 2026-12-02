package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	testdevice "dev.vilox/engine/internal/testsupport/device"
	"dev.vilox/engine/internal/workersup"
)

const fakeWorkerBootstrap = `
const fs = require("fs");
const control = 3;
const result = 4;
function readExactly(fd, n) {
  const buffer = Buffer.alloc(n);
  let offset = 0;
  while (offset < n) {
    let read;
    try {
      read = fs.readSync(fd, buffer, offset, n - offset, null);
    } catch (err) {
      if (err.code === "EAGAIN") continue;
      process.exit(0);
    }
    if (read === 0) process.exit(0);
    offset += read;
  }
  return buffer;
}
function readFrame() {
  const header = readExactly(control, 4);
  const body = readExactly(control, header.readUInt32BE(0));
  return JSON.parse(body.toString("utf8"));
}
function writeFrame(value) {
  const body = Buffer.from(JSON.stringify(value));
  const header = Buffer.alloc(4);
  header.writeUInt32BE(body.length, 0);
  const frame = Buffer.concat([header, body]);
  let offset = 0;
  while (offset < frame.length) offset += fs.writeSync(result, frame, offset);
}
for (;;) {
  const frame = readFrame();
  if (frame.type === "cancel") process.exit(0);
  if (frame.type !== "attempt") continue;
  const snapshot = JSON.parse(fs.readFileSync(frame.snapshotPath, "utf8"));
  const test = snapshot.manifest.find((item) => item.testId === frame.testId);
  if (frame.deviceId === "fake-device-1" && process.env.FAKE_DISCONNECT_MARKER) {
    fs.writeFileSync(process.env.FAKE_DISCONNECT_MARKER, "started");
  }
  const delay = frame.deviceId === "fake-device-1" ? 4000 : 10;
  Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, delay);
  writeFrame({
    type: "attemptResult",
    attemptId: frame.attemptId,
    testId: frame.testId,
    hash: test.hash,
    status: "completed",
    fenced: false,
    error: "",
    threadId: 4242,
    pid: process.pid,
    retireLane: false,
    result: { testId: frame.testId, hash: test.hash, status: "completed", fenced: false, error: "" }
  });
}
`

type disconnectHarness struct {
	orchestrator *Orchestrator
	store        *store.Store
	authority    *authority.Authority
	workers      *workersup.Supervisor
	devices      *testdevice.Multi
	run          contracts.Run
	plan         RunPlan
	definition   workersup.Definition
}

func newDisconnectHarness(t *testing.T, count int) *disconnectHarness {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	db, err := store.Open(filepath.Join(root, "state"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	devices, err := testdevice.NewMulti(filepath.Join(root, "devices"), count)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(devices.Close)

	a := authority.New(db, nil, []providers.Provider{devices})
	workspace := "workspace_disconnect"
	if err := db.Put(ctx, "workspace", workspace, workspace, contracts.Workspace{
		WorkspaceID: workspace, Name: "disconnect", Root: root, Apps: map[string]string{},
		Policy: map[string]any{}, CreatedAt: store.Now(), Evidence: map[string]any{},
	}); err != nil {
		t.Fatal(err)
	}

	discovered, err := devices.Discover(ctx)
	if err != nil {
		t.Fatal(err)
	}
	targets := map[string]contracts.Device{}
	deviceIDs := []string{}
	for _, device := range discovered.Devices {
		device.Epoch = "1"
		device.Kind = "physical"
		device.Control = contracts.DeviceControl{Status: "connected", Basis: "test", CheckedAt: store.Now(), SessionID: device.SessionID}
		device.Readiness["program"] = contracts.Readiness{Status: "ready", Basis: "test"}
		preparationID := "preparation-" + device.DeviceID
		device.PreparationID = preparationID
		if err := db.Put(ctx, "device", device.DeviceID, "", device); err != nil {
			t.Fatal(err)
		}
		if err := db.Put(ctx, "preparation", preparationID, workspace, contracts.PreparationRecord{
			PreparationID: preparationID, WorkspaceID: workspace, DeviceID: device.DeviceID, Kind: "run",
			State: "completed", BaseDevice: device, CandidateDevice: device,
			BindingProof: map[string]any{"identity": "test"}, Resources: []contracts.ResourceClosure{},
			Parameters: map[string]any{}, StudioInstance: "test", CreatedAt: store.Now(), UpdatedAt: store.Now(),
			Steps: []contracts.PreparationStep{}, Dependencies: []string{},
		}); err != nil {
			t.Fatal(err)
		}
		targets[device.DeviceID] = device
		deviceIDs = append(deviceIDs, device.DeviceID)
	}

	definition, err := writeDisconnectDefinition(t, root, workspace, len(deviceIDs)*2)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Put(ctx, "definition", definition.DefinitionHash, workspace, definition); err != nil {
		t.Fatal(err)
	}

	target := contracts.RunCoverageTarget{Platform: "android", RuntimeKind: "physical"}
	run := contracts.Run{
		RunID: store.ID("run"), WorkspaceID: workspace, DefinitionHash: definition.DefinitionHash,
		DeviceIDs: deviceIDs, Kind: "draft", Lifecycle: "running", AttemptIDs: []string{},
		CreatedAt: store.Now(), CoverageTargets: []contracts.RunCoverageTarget{target},
		Cleanup: []contracts.ResourceClosure{}, Assignments: []contracts.RunCellAssignment{},
	}
	plan, err := makeRunPlan(run, definition)
	if err != nil {
		t.Fatal(err)
	}
	run.Assignments, err = initialRunAssignments(plan, deviceIDs, targets)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Put(ctx, "run", run.RunID, workspace, run); err != nil {
		t.Fatal(err)
	}
	if err := db.Put(ctx, "run_plan", run.RunID, workspace, plan); err != nil {
		t.Fatal(err)
	}
	if err := db.Put(ctx, "run_native_scope", run.RunID, workspace, emptyNativeScope(run)); err != nil {
		t.Fatal(err)
	}

	bootstrap := filepath.Join(root, "fake-worker.js")
	if err := os.WriteFile(bootstrap, []byte(fakeWorkerBootstrap), 0600); err != nil {
		t.Fatal(err)
	}
	workers := &workersup.Supervisor{Store: db, Node: "node", Bootstrap: bootstrap}
	t.Cleanup(func() { _ = workers.Close(context.Background()) })
	o := New(db, a, nil, netplane.New(db, nil), workers)
	return &disconnectHarness{orchestrator: o, store: db, authority: a, workers: workers, devices: devices, run: run, plan: plan, definition: definition}
}

func writeDisconnectDefinition(t *testing.T, root, workspace string, tests int) (workersup.Definition, error) {
	t.Helper()
	manifest := []workersup.ManifestTest{}
	manifestRaw := []map[string]any{}
	for index := 0; index < tests; index++ {
		test := workersup.ManifestTest{TestID: "test-" + string(rune('a'+index)), Title: "disconnect", File: "test.ts", LineHash: "line", Hash: "hash-" + string(rune('a'+index))}
		test.Options.Platforms = []string{"android"}
		test.Options.RuntimeKinds = []string{"physical"}
		test.Options.TimeoutMs = 5000
		manifest = append(manifest, test)
		manifestRaw = append(manifestRaw, map[string]any{
			"testId": test.TestID, "title": test.Title, "file": test.File, "lineHash": test.LineHash, "hash": test.Hash,
			"options": map[string]any{"timeoutMs": 5000, "platforms": []string{"android"}, "runtimeKinds": []string{"physical"}},
		})
	}
	snapshot := map[string]any{
		"version": "1", "protocolVersion": contracts.ProtocolVersion, "bundle": "",
		"manifest": manifestRaw, "assets": map[string]any{}, "config": map[string]any{},
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return workersup.Definition{}, err
	}
	hash, err := workersup.SnapshotHash(raw)
	if err != nil {
		return workersup.Definition{}, err
	}
	snapshot["hash"] = hash
	raw, err = json.Marshal(snapshot)
	if err != nil {
		return workersup.Definition{}, err
	}
	path := filepath.Join(root, "snapshot.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		return workersup.Definition{}, err
	}
	return workersup.Definition{
		DefinitionHash: "definition-disconnect", SnapshotHash: hash, WorkspaceID: workspace,
		SnapshotPath: path, Manifest: manifest, Config: map[string]any{}, CreatedAt: store.Now(),
	}, nil
}

func TestRunDeviceDisconnectReassignsPendingCells(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	harness := newDisconnectHarness(t, 2)
	marker := filepath.Join(t.TempDir(), "disconnect-started")
	t.Setenv("FAKE_DISCONNECT_MARKER", marker)
	disconnected := harness.run.DeviceIDs[0]
	replacement := harness.run.DeviceIDs[1]

	type result struct {
		verdicts []contracts.Verdict
		err      error
	}
	finished := make(chan result, 1)
	go func() {
		verdicts, err := harness.orchestrator.executeAssignments(ctx, harness.run, harness.definition, harness.plan)
		finished <- result{verdicts: verdicts, err: err}
	}()

	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("device lane never started")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := harness.store.DeleteDoc(ctx, "device", disconnected); err != nil {
		t.Fatal(err)
	}
	harness.orchestrator.DeviceDisconnected(disconnected)

	var execution result
	select {
	case execution = <-finished:
	case <-ctx.Done():
		t.Fatal("run did not finish after the disconnected device was removed")
	}
	for _, verdict := range execution.verdicts {
		for _, reason := range verdict.Reasons {
			if reason == "run_continued_cells_not_assignable" {
				t.Fatalf("disconnect failed the run: %#v", verdict)
			}
		}
	}

	current, err := harness.orchestrator.Status(context.Background(), harness.run.WorkspaceID, harness.run.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if current.SealedAt != "" {
		t.Fatalf("disconnect sealed the run: %#v", current.Verdict)
	}
	disconnectedCase := ""
	for _, assignment := range current.Assignments {
		if assignment.DeviceID == disconnected {
			disconnectedCase = assignment.CellID
		}
		if assignment.State == "pending" {
			t.Fatalf("cell remained pending: %#v", assignment)
		}
	}
	if disconnectedCase == "" {
		t.Fatal("the failing case is not recorded on the disconnected device")
	}
	if _, err := harness.authority.Device(context.Background(), disconnected); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("disconnected device still exists: %v", err)
	}

	var attemptID string
	for _, assignment := range current.Assignments {
		if assignment.CellID == disconnectedCase {
			if len(assignment.AttemptIDs) != 1 {
				t.Fatalf("disconnected cell attempts = %#v", assignment.AttemptIDs)
			}
			attemptID = assignment.AttemptIDs[0]
		} else if assignment.DeviceID != replacement {
			t.Fatalf("remaining cell was not reassigned to %s: %#v", replacement, assignment)
		}
	}
	var attempt contracts.Attempt
	if _, err := harness.store.Get(context.Background(), "attempt", attemptID, &attempt); err != nil {
		t.Fatal(err)
	}
	if attempt.Verdict.Headline != "fail" || attempt.Verdict.ExitCode != 1 || !contains(attempt.Verdict.Reasons, "device_disconnected") {
		t.Fatalf("disconnected attempt verdict = %#v", attempt.Verdict)
	}
}

func TestRunDeviceDisconnectSingleDeviceLeavesCellsPending(t *testing.T) {
	ctx := context.Background()
	harness := newDisconnectHarness(t, 1)
	device := harness.run.DeviceIDs[0]
	if err := harness.store.DeleteDoc(ctx, "device", device); err != nil {
		t.Fatal(err)
	}
	changed, err := harness.orchestrator.reassignDisconnectedCells(ctx, harness.run, device)
	if err != nil || changed {
		t.Fatalf("single-device reassignment = %t, %v", changed, err)
	}
	current, err := harness.orchestrator.Status(ctx, harness.run.WorkspaceID, harness.run.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if current.SealedAt != "" || current.CancelRequested {
		t.Fatalf("single-device disconnect sealed or cancelled the run: %#v", current)
	}
	for _, assignment := range current.Assignments {
		if assignment.State != "pending" || assignment.DeviceID != device || len(assignment.AttemptIDs) != 0 {
			t.Fatalf("single-device cell did not stay pending: %#v", assignment)
		}
	}
}

func TestDeviceDisconnectedCancelsOnlyThatDevicesLane(t *testing.T) {
	first, cancelFirst := context.WithCancelCause(context.Background())
	second, cancelSecond := context.WithCancelCause(context.Background())
	defer cancelSecond(nil)
	o := &Orchestrator{deviceExecutions: map[string]*deviceExecution{
		"run/first":  {cancel: cancelFirst},
		"run/second": {cancel: cancelSecond},
	}}
	o.DeviceDisconnected("first")
	if !errors.Is(context.Cause(first), errDeviceDisconnected) {
		t.Fatalf("first lane cause = %v", context.Cause(first))
	}
	if second.Err() != nil {
		t.Fatalf("unrelated lane was cancelled: %v", second.Err())
	}
}
