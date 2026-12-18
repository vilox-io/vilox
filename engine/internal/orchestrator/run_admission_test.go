package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/authority"
	"github.com/vilox-io/vilox/engine/internal/casepkg"
	"github.com/vilox-io/vilox/engine/internal/errs"
	"github.com/vilox-io/vilox/engine/internal/occupy"
	"github.com/vilox-io/vilox/engine/internal/providers"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	"github.com/vilox-io/vilox/engine/internal/store"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

const (
	admissionCasePath = "cases/admission.vilox.ts"
	admissionTestID   = "test_admission"
)

type admissionGate struct {
	entered   chan struct{}
	release   chan struct{}
	enterOnce sync.Once
	openOnce  sync.Once
}

func newAdmissionGate() *admissionGate {
	return &admissionGate{entered: make(chan struct{}), release: make(chan struct{})}
}

func admissionTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("resolve temp dir: %v", err)
	}
	return resolved
}

func (g *admissionGate) arrive() {
	g.enterOnce.Do(func() { close(g.entered) })
	<-g.release
}

func (g *admissionGate) open() {
	g.openOnce.Do(func() { close(g.release) })
}

type admissionProvider struct {
	*queueCancelProvider
	mu            sync.Mutex
	calls         int
	onDiscover    func(call int)
	offlineOnCall int
	discoverErr   error
	devices       []contracts.Device
}

func (p *admissionProvider) nextLockedAdmissionCall() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls + 2
}

func (p *admissionProvider) Discover(context.Context, ...contracts.Device) (providers.Discovery, error) {
	p.mu.Lock()
	p.calls++
	call := p.calls
	p.mu.Unlock()
	if p.onDiscover != nil {
		p.onDiscover(call)
	}
	if call == p.offlineOnCall {
		return providers.Discovery{}, nil
	}
	if p.discoverErr != nil {
		return providers.Discovery{}, p.discoverErr
	}
	if len(p.devices) > 0 {
		return providers.Discovery{Devices: p.devices}, nil
	}
	return providers.Discovery{Devices: []contracts.Device{p.device}}, nil
}

func newAdmissionOrchestrator(t *testing.T, workspaceRoot, workspaceID string, provider providers.Provider) *Orchestrator {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	workspace := contracts.Workspace{
		WorkspaceID: workspaceID,
		Name:        "admission",
		Root:        workspaceRoot,
		Apps:        map[string]string{"android": "dev.example.under_test"},
		Policy:      map[string]any{},
		Evidence:    map[string]any{},
	}
	if err := db.Put(context.Background(), "workspace", workspaceID, workspaceID, workspace); err != nil {
		t.Fatalf("put workspace: %v", err)
	}

	auth := authority.New([]providers.Provider{provider})
	o := New(db, auth, nil, nil, &workersup.Supervisor{Store: db})
	o.Providers = map[string]providers.Provider{provider.Platform(): provider}
	return o
}

func writeAdmissionReplayRun(t *testing.T, workspaceRoot, deviceID string) string {
	t.Helper()
	caseData := []byte("export default {}\n")
	sourceRun, err := rundir.Create(workspaceRoot, rundir.Plan{
		Repeat: 1,
		Cases: []rundir.Case{{
			CaseID: admissionCasePath + "#" + admissionTestID,
			Path:   admissionCasePath,
			TestID: admissionTestID,
		}},
		Devices: []string{deviceID},
		App:     rundir.App{Platform: "android"},
	})
	if err != nil {
		t.Fatalf("create replay run: %v", err)
	}

	snapshotRaw, err := json.Marshal(workersup.Snapshot{
		Manifest: []workersup.ManifestTest{{
			TestID: admissionTestID,
			Title:  "admission",
			File:   admissionCasePath,
		}},
		Config: map[string]any{},
	})
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	snapshotPath := filepath.Join(t.TempDir(), "snapshot.json")
	if err := os.WriteFile(snapshotPath, snapshotRaw, 0600); err != nil {
		t.Fatalf("write snapshot: %v", err)
	}
	if err := rundir.WriteInputsSnapshot(sourceRun.Dir(), snapshotPath); err != nil {
		t.Fatalf("archive snapshot: %v", err)
	}
	if err := rundir.WriteInputsFile(sourceRun.Dir(), admissionCasePath, caseData); err != nil {
		t.Fatalf("archive case: %v", err)
	}
	if err := rundir.WriteInputsManifest(sourceRun.Dir(), []rundir.InputsFile{{
		Path:   admissionCasePath,
		Source: admissionCasePath,
		Kind:   casepkg.KindCase,
		Size:   int64(len(caseData)),
		SHA256: rundir.HashBytes(caseData),
	}}); err != nil {
		t.Fatalf("archive manifest: %v", err)
	}
	if err := rundir.StageInputsWorkspace(sourceRun.Dir()); err != nil {
		t.Fatalf("stage replay inputs: %v", err)
	}
	if err := rundir.WriteBindings(sourceRun, contracts.RunBindings{
		Plugins:   []contracts.CatalogEntryRef{},
		Resources: []contracts.ResourceBinding{},
		Cases:     []contracts.CatalogEntryRef{},
	}); err != nil {
		t.Fatalf("write replay bindings: %v", err)
	}
	return sourceRun.ID()
}

func TestStartFilesAdmissionExcludesFileChanges(t *testing.T) {
	ctx := context.Background()
	const workspaceID = "workspace_admission"
	const deviceID = "device_admission"

	collecting := newAdmissionGate()
	queued := newAdmissionGate()
	provider := &admissionProvider{
		queueCancelProvider: &queueCancelProvider{device: contracts.Device{
			DeviceID:            deviceID,
			Platform:            "android",
			Kind:                "simulator",
			PlatformIdentityRef: "android:emulator-test",
		}},
		onDiscover: func(call int) {
			switch call {
			case 1:
				collecting.arrive()
			case 2:
				queued.arrive()
			}
		},
	}
	workspaceRoot := admissionTempDir(t)
	o := newAdmissionOrchestrator(t, workspaceRoot, workspaceID, provider)
	sourceRunID := writeAdmissionReplayRun(t, workspaceRoot, deviceID)

	type startResult struct {
		runID string
		err   error
	}
	started := make(chan startResult, 1)
	go func() {
		runID, err := o.StartFiles(ctx, workspaceID, RunRequest{
			Cases:   []string{admissionCasePath},
			Devices: []string{deviceID},
			RerunOf: sourceRunID,
			Mode:    "reproduce",
		})
		started <- startResult{runID: runID, err: err}
	}()

	startPending := true
	defer func() {
		collecting.open()
		queued.open()
		if startPending {
			<-started
		}
		o.closeDeviceQueues()
	}()

	<-collecting.entered
	if !o.WorkspaceBusy(workspaceID) {
		t.Fatal("workspace must be busy while StartFiles is collecting")
	}
	mutations := 0
	mutate := func() error {
		mutations++
		return nil
	}
	if err := o.WorkspaceExclusive(workspaceID, mutate); err == nil || err.Error() != "WORKSPACE_BUSY" {
		t.Fatalf("WorkspaceExclusive during collection must return WORKSPACE_BUSY, got %v", err)
	}
	if mutations != 0 {
		t.Fatal("WorkspaceExclusive ran its mutation during collection")
	}

	collecting.open()
	result := <-started
	startPending = false
	if result.err != nil {
		t.Fatalf("StartFiles failed: %v", result.err)
	}
	if result.runID == "" {
		t.Fatal("StartFiles returned no run ID")
	}

	<-queued.entered
	if !o.WorkspaceBusy(workspaceID) {
		t.Fatal("workspace must stay busy after the run is registered")
	}
	if err := o.WorkspaceExclusive(workspaceID, mutate); err == nil || err.Error() != "WORKSPACE_BUSY" {
		t.Fatalf("WorkspaceExclusive while the run is queued must return WORKSPACE_BUSY, got %v", err)
	}
	if mutations != 0 {
		t.Fatal("WorkspaceExclusive ran its mutation while the run was queued")
	}

	queued.open()
	o.closeDeviceQueues()
	if err := o.WorkspaceExclusive(workspaceID, mutate); err != nil {
		t.Fatalf("WorkspaceExclusive after the run settles failed: %v", err)
	}
	if mutations != 1 {
		t.Fatalf("expected one exclusive mutation after the run settles, got %d", mutations)
	}
}

func TestStartFilesAdmissionReleasesOnDiscoveryFailure(t *testing.T) {
	ctx := context.Background()
	const workspaceID = "workspace_admission_failure"
	const deviceID = "device_admission_failure"

	discovering := newAdmissionGate()
	discoverErr := errors.New("ADMISSION_TEST_DISCOVERY_FAILED")
	provider := &admissionProvider{
		queueCancelProvider: &queueCancelProvider{device: contracts.Device{
			DeviceID:            deviceID,
			Platform:            "android",
			Kind:                "simulator",
			PlatformIdentityRef: "android:emulator-test",
		}},
		onDiscover: func(call int) {
			if call == 1 {
				discovering.arrive()
			}
		},
		discoverErr: discoverErr,
	}
	workspaceRoot := admissionTempDir(t)
	o := newAdmissionOrchestrator(t, workspaceRoot, workspaceID, provider)
	sourceRunID := writeAdmissionReplayRun(t, workspaceRoot, deviceID)

	started := make(chan error, 1)
	go func() {
		_, err := o.StartFiles(ctx, workspaceID, RunRequest{
			Cases:   []string{admissionCasePath},
			Devices: []string{deviceID},
			RerunOf: sourceRunID,
			Mode:    "reproduce",
		})
		started <- err
	}()

	pending := true
	defer func() {
		discovering.open()
		if pending {
			<-started
		}
	}()

	<-discovering.entered
	if !o.WorkspaceBusy(workspaceID) {
		t.Fatal("workspace must be busy while StartFiles is collecting")
	}
	mutations := 0
	mutate := func() error {
		mutations++
		return nil
	}
	if err := o.WorkspaceExclusive(workspaceID, mutate); err == nil || err.Error() != "WORKSPACE_BUSY" {
		t.Fatalf("WorkspaceExclusive during collection must return WORKSPACE_BUSY, got %v", err)
	}
	if mutations != 0 {
		t.Fatal("WorkspaceExclusive ran its mutation during collection")
	}

	discovering.open()
	err := <-started
	pending = false
	if !errors.Is(err, discoverErr) {
		t.Fatalf("StartFiles error = %v, want %v", err, discoverErr)
	}
	if err := o.WorkspaceExclusive(workspaceID, mutate); err != nil {
		t.Fatalf("WorkspaceExclusive after failed admission failed: %v", err)
	}
	if mutations != 1 {
		t.Fatalf("expected one exclusive mutation after failed admission, got %d", mutations)
	}
}

func admissionFailure(t *testing.T, err error, code string) deviceAdmissionData {
	t.Helper()
	if !errs.HasCode(err, code) {
		t.Fatalf("error = %v, want code %s", err, code)
	}
	var carrier interface{ OutcomeData() any }
	if !errors.As(err, &carrier) {
		t.Fatalf("error %v has no structured outcome data", err)
	}
	data, ok := carrier.OutcomeData().(deviceAdmissionData)
	if !ok {
		t.Fatalf("outcome data = %#v, want deviceAdmissionData", carrier.OutcomeData())
	}
	return data
}

func admissionRunCount(t *testing.T, workspaceRoot string) int {
	t.Helper()
	runs, err := rundir.List(workspaceRoot)
	if err != nil {
		t.Fatalf("list runs: %v", err)
	}
	return len(runs)
}

func newIdleAdmissionOrchestrator(t *testing.T, workspaceID, deviceID string, offline bool) (*Orchestrator, *admissionProvider, string) {
	t.Helper()
	device := contracts.Device{
		DeviceID:            deviceID,
		Platform:            "android",
		Kind:                "simulator",
		PlatformIdentityRef: "android:emulator-test",
	}
	if offline {
		device = contracts.Device{}
	}
	return newIdleAdmissionOrchestratorWithDevices(t, workspaceID, device)
}

func newIdleAdmissionOrchestratorWithDevices(t *testing.T, workspaceID string, devices ...contracts.Device) (*Orchestrator, *admissionProvider, string) {
	t.Helper()
	first := contracts.Device{}
	if len(devices) > 0 {
		first = devices[0]
	}
	provider := &admissionProvider{
		queueCancelProvider: &queueCancelProvider{device: first},
		devices:             devices,
	}
	workspaceRoot := admissionTempDir(t)
	o := newAdmissionOrchestrator(t, workspaceRoot, workspaceID, provider)
	t.Cleanup(o.closeDeviceQueues)
	return o, provider, workspaceRoot
}

func TestStartFilesRequireDevicesIdleRejectsBusyDevice(t *testing.T) {
	ctx := context.Background()
	const workspaceID = "workspace_idle_busy"
	const deviceID = "device_idle_busy"

	o, _, workspaceRoot := newIdleAdmissionOrchestrator(t, workspaceID, deviceID, false)
	if _, err := o.Authority.PrepareDevice(ctx, deviceID, providers.Preparation{WorkspaceID: workspaceID}); err != nil {
		t.Fatalf("prepare device: %v", err)
	}
	release, err := o.Authority.AcquireDevice(deviceID, "other-run")
	if err != nil {
		t.Fatalf("occupy device: %v", err)
	}
	defer release()
	sourceRunID := writeAdmissionReplayRun(t, workspaceRoot, deviceID)
	before := admissionRunCount(t, workspaceRoot)

	runID, err := o.StartFiles(ctx, workspaceID, RunRequest{
		Cases:              []string{admissionCasePath},
		Devices:            []string{deviceID},
		RerunOf:            sourceRunID,
		Mode:               "reproduce",
		RequireDevicesIdle: true,
	})
	if runID != "" {
		t.Fatalf("StartFiles returned run ID %q for a busy device", runID)
	}
	data := admissionFailure(t, err, "DEVICE_BUSY")
	if !errors.Is(err, occupy.ErrBusy) {
		t.Fatalf("busy rejection must preserve occupy.ErrBusy, got %v", err)
	}
	if data.DeviceID != deviceID || data.Platform != "android" || data.Reason != "busy" || data.OccupiedBy != "other-run" {
		t.Fatalf("unexpected busy admission data: %#v", data)
	}
	if got := admissionRunCount(t, workspaceRoot); got != before {
		t.Fatalf("busy rejection created a run: before=%d after=%d", before, got)
	}
	if o.WorkspaceBusy(workspaceID) {
		t.Fatal("busy rejection leaked workspace admission")
	}
	if owner := o.Authority.OccupiedBy(deviceID); owner != "other-run" {
		t.Fatalf("busy rejection changed the existing owner to %q", owner)
	}
}

func TestStartFilesRequireDevicesIdleRejectsDeviceClaimedDuringResolution(t *testing.T) {
	ctx := context.Background()
	const workspaceID = "workspace_idle_race"
	const deviceID = "device_idle_race"

	o, provider, workspaceRoot := newIdleAdmissionOrchestrator(t, workspaceID, deviceID, false)
	if _, err := o.Authority.PrepareDevice(ctx, deviceID, providers.Preparation{WorkspaceID: workspaceID}); err != nil {
		t.Fatalf("prepare device: %v", err)
	}
	var releaseOther func()
	var claimErr error
	provider.onDiscover = func(int) {
		if releaseOther != nil || claimErr != nil {
			return
		}
		releaseOther, claimErr = o.Authority.AcquireDevice(deviceID, "other-run")
	}
	sourceRunID := writeAdmissionReplayRun(t, workspaceRoot, deviceID)
	before := admissionRunCount(t, workspaceRoot)

	runID, err := o.StartFiles(ctx, workspaceID, RunRequest{
		Cases:              []string{admissionCasePath},
		Devices:            []string{deviceID},
		RerunOf:            sourceRunID,
		Mode:               "reproduce",
		RequireDevicesIdle: true,
	})
	if releaseOther == nil {
		t.Fatalf("provider did not claim the device during resolution: %v", claimErr)
	}
	defer releaseOther()
	if runID != "" {
		t.Fatalf("StartFiles returned run ID %q for a device claimed during resolution", runID)
	}
	data := admissionFailure(t, err, "DEVICE_BUSY")
	if data.DeviceID != deviceID || data.Reason != "busy" {
		t.Fatalf("unexpected race admission data: %#v", data)
	}
	if got := admissionRunCount(t, workspaceRoot); got != before {
		t.Fatalf("race rejection created a run: before=%d after=%d", before, got)
	}
	if owner := o.Authority.OccupiedBy(deviceID); owner != "other-run" {
		t.Fatalf("race rejection changed the existing owner to %q", owner)
	}
}

func TestStartFilesRequireDevicesIdleRejectsUnreadyDevice(t *testing.T) {
	ctx := context.Background()
	const workspaceID = "workspace_idle_unready"
	const deviceID = "device_idle_unready"

	o, _, workspaceRoot := newIdleAdmissionOrchestrator(t, workspaceID, deviceID, false)
	sourceRunID := writeAdmissionReplayRun(t, workspaceRoot, deviceID)
	before := admissionRunCount(t, workspaceRoot)

	runID, err := o.StartFiles(ctx, workspaceID, RunRequest{
		Cases:              []string{admissionCasePath},
		Devices:            []string{deviceID},
		RerunOf:            sourceRunID,
		Mode:               "reproduce",
		RequireDevicesIdle: true,
	})
	if runID != "" {
		t.Fatalf("StartFiles returned run ID %q for an unready device", runID)
	}
	data := admissionFailure(t, err, "DEVICE_NOT_PREPARED")
	if data.DeviceID != deviceID || data.Platform != "android" || data.Reason != "unready" {
		t.Fatalf("unexpected unready admission data: %#v", data)
	}
	if got := admissionRunCount(t, workspaceRoot); got != before {
		t.Fatalf("unready rejection created a run: before=%d after=%d", before, got)
	}
	if owner := o.Authority.OccupiedBy(deviceID); owner != "" {
		t.Fatalf("unready rejection leaked device owner %q", owner)
	}
	if o.WorkspaceBusy(workspaceID) {
		t.Fatal("unready rejection leaked workspace admission")
	}
}

func TestStartFilesRequireDevicesIdleRejectsUnreadyAfterResolution(t *testing.T) {
	ctx := context.Background()
	const workspaceID = "workspace_idle_unready_race"
	const deviceID = "device_idle_unready_race"

	o, provider, workspaceRoot := newIdleAdmissionOrchestrator(t, workspaceID, deviceID, false)
	prepared, err := o.Authority.PrepareDevice(ctx, deviceID, providers.Preparation{WorkspaceID: workspaceID})
	if err != nil {
		t.Fatalf("prepare device: %v", err)
	}
	lockedAdmissionCall := provider.nextLockedAdmissionCall()
	provider.onDiscover = func(call int) {
		if call == lockedAdmissionCall {
			o.Authority.InvalidateSession(prepared.Device)
		}
	}
	sourceRunID := writeAdmissionReplayRun(t, workspaceRoot, deviceID)
	before := admissionRunCount(t, workspaceRoot)

	runID, err := o.StartFiles(ctx, workspaceID, RunRequest{
		Cases:              []string{admissionCasePath},
		Devices:            []string{deviceID},
		RerunOf:            sourceRunID,
		Mode:               "reproduce",
		RequireDevicesIdle: true,
	})
	if runID != "" {
		t.Fatalf("StartFiles returned run ID %q for a device that became unready", runID)
	}
	data := admissionFailure(t, err, "DEVICE_NOT_PREPARED")
	if data.DeviceID != deviceID || data.Platform != "android" || data.Reason != "unready" {
		t.Fatalf("unexpected final re-resolution admission data: %#v", data)
	}
	if got := admissionRunCount(t, workspaceRoot); got != before {
		t.Fatalf("unready rejection created a run: before=%d after=%d", before, got)
	}
	if owner := o.Authority.OccupiedBy(deviceID); owner != "" {
		t.Fatalf("unready rejection leaked device owner %q", owner)
	}
	if o.WorkspaceBusy(workspaceID) {
		t.Fatal("unready rejection leaked workspace admission")
	}
}

func TestStartFilesRequireDevicesIdleRejectsOfflineDevice(t *testing.T) {
	ctx := context.Background()
	const workspaceID = "workspace_idle_offline"
	const deviceID = "device_idle_offline"

	o, _, workspaceRoot := newIdleAdmissionOrchestrator(t, workspaceID, deviceID, true)
	sourceRunID := writeAdmissionReplayRun(t, workspaceRoot, deviceID)
	before := admissionRunCount(t, workspaceRoot)

	runID, err := o.StartFiles(ctx, workspaceID, RunRequest{
		Cases:              []string{admissionCasePath},
		Devices:            []string{deviceID},
		RerunOf:            sourceRunID,
		Mode:               "reproduce",
		RequireDevicesIdle: true,
	})
	if runID != "" {
		t.Fatalf("StartFiles returned run ID %q for an offline device", runID)
	}
	data := admissionFailure(t, err, "DEVICE_NOT_FOUND")
	if data.DeviceID != deviceID || data.Reason != "offline" {
		t.Fatalf("unexpected offline admission data: %#v", data)
	}
	if got := admissionRunCount(t, workspaceRoot); got != before {
		t.Fatalf("offline rejection created a run: before=%d after=%d", before, got)
	}
	if o.WorkspaceBusy(workspaceID) {
		t.Fatal("offline rejection leaked workspace admission")
	}
}

func TestStartFilesRequireDevicesIdleRejectsOfflineAfterResolution(t *testing.T) {
	ctx := context.Background()
	const workspaceID = "workspace_idle_offline_race"
	const deviceID = "device_idle_offline_race"

	o, provider, workspaceRoot := newIdleAdmissionOrchestrator(t, workspaceID, deviceID, false)
	if _, err := o.Authority.PrepareDevice(ctx, deviceID, providers.Preparation{WorkspaceID: workspaceID}); err != nil {
		t.Fatalf("prepare device: %v", err)
	}
	provider.offlineOnCall = provider.nextLockedAdmissionCall()
	sourceRunID := writeAdmissionReplayRun(t, workspaceRoot, deviceID)
	before := admissionRunCount(t, workspaceRoot)

	runID, err := o.StartFiles(ctx, workspaceID, RunRequest{
		Cases:              []string{admissionCasePath},
		Devices:            []string{deviceID},
		RerunOf:            sourceRunID,
		Mode:               "reproduce",
		RequireDevicesIdle: true,
	})
	if runID != "" {
		t.Fatalf("StartFiles returned run ID %q for a device that went offline", runID)
	}
	data := admissionFailure(t, err, "DEVICE_NOT_FOUND")
	if !errors.Is(err, authority.ErrDeviceNotFound) {
		t.Fatalf("offline rejection must preserve authority.ErrDeviceNotFound, got %v", err)
	}
	if data.DeviceID != deviceID || data.Platform != "android" || data.Reason != "offline" {
		t.Fatalf("unexpected final offline admission data: %#v", data)
	}
	if got := admissionRunCount(t, workspaceRoot); got != before {
		t.Fatalf("offline rejection created a run: before=%d after=%d", before, got)
	}
	if owner := o.Authority.OccupiedBy(deviceID); owner != "" {
		t.Fatalf("offline rejection leaked device owner %q", owner)
	}
	if o.WorkspaceBusy(workspaceID) {
		t.Fatal("offline rejection leaked workspace admission")
	}
}

func TestStartFilesRequireDevicesIdleRollsBackEarlierDeviceClaims(t *testing.T) {
	ctx := context.Background()
	const workspaceID = "workspace_idle_multi"
	deviceA := contracts.Device{
		DeviceID:            "device_idle_a",
		Platform:            "android",
		Kind:                "simulator",
		PlatformIdentityRef: "android:emulator-a",
	}
	deviceB := contracts.Device{
		DeviceID:            "device_idle_b",
		Platform:            "android",
		Kind:                "simulator",
		PlatformIdentityRef: "android:emulator-b",
	}

	o, _, workspaceRoot := newIdleAdmissionOrchestratorWithDevices(t, workspaceID, deviceA, deviceB)
	for _, device := range []contracts.Device{deviceA, deviceB} {
		if _, err := o.Authority.PrepareDevice(ctx, device.DeviceID, providers.Preparation{WorkspaceID: workspaceID}); err != nil {
			t.Fatalf("prepare %s: %v", device.DeviceID, err)
		}
	}
	release, err := o.Authority.AcquireDevice(deviceB.DeviceID, "other-run")
	if err != nil {
		t.Fatalf("occupy second device: %v", err)
	}
	defer release()
	sourceRunID := writeAdmissionReplayRun(t, workspaceRoot, deviceA.DeviceID)
	before := admissionRunCount(t, workspaceRoot)

	runID, err := o.StartFiles(ctx, workspaceID, RunRequest{
		Cases:              []string{admissionCasePath},
		Devices:            []string{deviceB.DeviceID, deviceA.DeviceID},
		RerunOf:            sourceRunID,
		Mode:               "reproduce",
		RequireDevicesIdle: true,
	})
	if runID != "" {
		t.Fatalf("StartFiles returned run ID %q with a busy selected device", runID)
	}
	data := admissionFailure(t, err, "DEVICE_BUSY")
	if data.DeviceID != deviceB.DeviceID || data.Platform != "android" || data.Reason != "busy" || data.OccupiedBy != "other-run" {
		t.Fatalf("unexpected multi-device admission data: %#v", data)
	}
	if owner := o.Authority.OccupiedBy(deviceA.DeviceID); owner != "" {
		t.Fatalf("rejected admission leaked device %s claim %q", deviceA.DeviceID, owner)
	}
	if owner := o.Authority.OccupiedBy(deviceB.DeviceID); owner != "other-run" {
		t.Fatalf("rejected admission changed the existing owner to %q", owner)
	}
	if got := admissionRunCount(t, workspaceRoot); got != before {
		t.Fatalf("multi-device rejection created a run: before=%d after=%d", before, got)
	}
	if o.WorkspaceBusy(workspaceID) {
		t.Fatal("multi-device rejection leaked workspace admission")
	}
}

func TestStartFilesWithoutIdleRequirementQueuesBusyDevice(t *testing.T) {
	ctx := context.Background()
	const workspaceID = "workspace_ordinary_busy"
	const deviceID = "device_ordinary_busy"

	o, _, workspaceRoot := newIdleAdmissionOrchestrator(t, workspaceID, deviceID, false)
	if _, err := o.Authority.PrepareDevice(ctx, deviceID, providers.Preparation{WorkspaceID: workspaceID}); err != nil {
		t.Fatalf("prepare device: %v", err)
	}
	release, err := o.Authority.AcquireDevice(deviceID, "other-run")
	if err != nil {
		t.Fatalf("occupy device: %v", err)
	}
	sourceRunID := writeAdmissionReplayRun(t, workspaceRoot, deviceID)

	runID, err := o.StartFiles(ctx, workspaceID, RunRequest{
		Cases:   []string{admissionCasePath},
		Devices: []string{deviceID},
		RerunOf: sourceRunID,
		Mode:    "reproduce",
	})
	if err != nil {
		t.Fatalf("ordinary StartFiles must queue a busy device: %v", err)
	}
	if runID == "" || o.fileRunState(runID) == nil {
		t.Fatalf("ordinary StartFiles returned %q without a registered queued run", runID)
	}
	if owner := o.Authority.OccupiedBy(deviceID); owner != "other-run" {
		t.Fatalf("ordinary admission changed the existing owner to %q", owner)
	}
	o.closeDeviceQueues()
	release()
}

func TestStartFilesRequireDevicesIdleReleasesClaimsAfterEnqueue(t *testing.T) {
	ctx := context.Background()
	const workspaceID = "workspace_idle_enqueue"
	const deviceID = "device_idle_enqueue"

	o, _, workspaceRoot := newIdleAdmissionOrchestrator(t, workspaceID, deviceID, false)
	if _, err := o.Authority.PrepareDevice(ctx, deviceID, providers.Preparation{WorkspaceID: workspaceID}); err != nil {
		t.Fatalf("prepare device: %v", err)
	}
	sourceRunID := writeAdmissionReplayRun(t, workspaceRoot, deviceID)

	runID, err := o.StartFiles(ctx, workspaceID, RunRequest{
		Cases:              []string{admissionCasePath},
		Devices:            []string{deviceID},
		RerunOf:            sourceRunID,
		Mode:               "reproduce",
		RequireDevicesIdle: true,
	})
	if err != nil {
		t.Fatalf("strict StartFiles on an idle device failed: %v", err)
	}
	if runID == "" {
		t.Fatal("strict StartFiles returned no run ID")
	}
	if owner := o.Authority.OccupiedBy(deviceID); owner == "run.start" {
		t.Fatal("strict admission kept its device claim after StartFiles returned")
	}
	o.closeDeviceQueues()
	if owner := o.Authority.OccupiedBy(deviceID); owner != "" {
		t.Fatalf("queued run left device owner %q after queues drained", owner)
	}
	if o.WorkspaceBusy(workspaceID) {
		t.Fatal("drained strict run left workspace admission active")
	}
}
