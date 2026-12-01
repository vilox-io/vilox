package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"testing"

	"dev.vilox/engine/internal/store"
)

type preparationTestProvider struct {
	*providers.PlatformProvider
	failStep bool
}

func (p *preparationTestProvider) StudioInstance() string { return "studio_test" }

func (p *preparationTestProvider) PlanPreparation(_ context.Context, r contracts.PreparationRecord, _ providers.Preparation) (contracts.PreparationRecord, error) {
	r.CandidateDevice = r.BaseDevice
	if r.CandidateDevice.SessionID == "" {
		r.CandidateDevice.SessionID = "session_exec"
	}
	if p.failStep {
		providers.AddStep(&r, "test_fail", "test_resource")
	}
	return r, nil
}

func (p *preparationTestProvider) ExecutePreparation(_ context.Context, r contracts.PreparationRecord, index int) (providers.PreparationResult, error) {
	if p.failStep && r.Steps[index].Kind == "test_fail" {
		return providers.PreparationResult{Resources: providers.FinishedResources(r, index, "failed-proof", false)}, &providers.PrepareError{Code: "TEST_STEP_FAILED", Proof: "failed-proof"}
	}
	return providers.PreparationResult{}, errors.New("unexpected preparation effect")
}

func (p *preparationTestProvider) PreparationArtifactsMatch(context.Context, contracts.PreparationRecord, providers.Preparation) (bool, error) {
	return true, nil
}

func (p *preparationTestProvider) SessionStatus(context.Context, contracts.Device) (contracts.NativeExecutionStatus, error) {
	return contracts.NativeExecutionStatus{State: "idle", SessionID: "session_exec"}, nil
}

func (p *preparationTestProvider) ProbeControl(context.Context, contracts.Device) error { return nil }

func (p *preparationTestProvider) ClosePreparationResource(context.Context, contracts.PreparationRecord, contracts.ResourceClosure) (string, error) {
	return "closed", nil
}

func androidCaptureAdmissionCompatible(d contracts.Device) bool {
	return d.Platform == "android" && !d.Fenced && d.Presence.Status == "present" &&
		d.PreparationID != "" && d.PlatformIdentityRef != "" && d.DebugTarget != "" &&
		d.BootIdentity != "" && d.ConnectionGeneration != ""
}

func TestCompletedExecutorPreparationPublishesAndReleasesControlFence(t *testing.T) {
	ctx := context.Background()
	db := testStore(t)
	a := New(db, nil, nil)
	provider := &preparationTestProvider{PlatformProvider: &providers.PlatformProvider{Name: "android"}}
	a.providers["android"] = provider

	workspace := "workspace_test"
	deviceID := "device_test"
	priorID := "prepare_prior"
	sessionID := "session_exec"
	d := contracts.Device{
		DeviceID: deviceID, Platform: "android", Kind: "simulator", Epoch: "1", Fenced: true,
		PreparationID: priorID, SessionID: sessionID, PlatformIdentityRef: "identity_test",
		DebugTarget: "emulator-5554", BootIdentity: "boot_test", ConnectionGeneration: "connection_test",
		Presence: contracts.DevicePresence{Status: "present"},
		Readiness: map[string]contracts.Readiness{
			"program": {Status: "ready", Basis: "test preparation"},
		},
		Control: contracts.DeviceControl{Status: "connected", CheckedAt: store.Now(), SessionID: sessionID},
	}
	prior := contracts.PreparationRecord{
		PreparationID: priorID, WorkspaceID: workspace, DeviceID: deviceID, Kind: "executor",
		State: "resources_closed", BaseDevice: d, CandidateDevice: d,
		Parameters: map[string]any{}, BindingProof: map[string]any{},
		Steps: []contracts.PreparationStep{}, Dependencies: []string{},
		Resources: []contracts.ResourceClosure{{
			ResourceID: priorID + ":native_transport", Kind: "native_transport", OwnerScope: "studio",
			OwnerID: priorID, DeviceID: deviceID, Critical: true, Status: "closed", ProofRef: "closed",
		}},
	}
	putTestDocument(t, db, "device", deviceID, "", d)
	putTestDocument(t, db, "preparation", priorID, workspace, prior)

	record, err := a.runPreparation(ctx, deviceID, providers.Preparation{WorkspaceID: workspace}, "executor", nil, true, &d)
	if err != nil {
		t.Fatal(err)
	}
	if !record.CandidateDevice.Fenced {
		t.Fatal("completed executor preparation did not retain its admission fence")
	}
	current, err := a.Device(ctx, deviceID)
	if err != nil {
		t.Fatal(err)
	}
	if !current.Fenced || current.PreparationID != record.PreparationID || current.HoldID != "" {
		t.Fatalf("published executor control = %#v", current)
	}

	current.HoldID = "hold_live"
	putTestDocument(t, db, "device", deviceID, "", current)
	observed, err := a.Device(ctx, deviceID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.restoreReusedPreparationFence(ctx, deviceID, observed); err != nil {
		t.Fatal(err)
	}
	current, err = a.Device(ctx, deviceID)
	if err != nil {
		t.Fatal(err)
	}
	if !current.Fenced || current.HoldID != "hold_live" {
		t.Fatalf("live hold lost its control fence: %#v", current)
	}

	current.HoldID = ""
	putTestDocument(t, db, "device", deviceID, "", current)
	observed, err = a.Device(ctx, deviceID)
	if err != nil {
		t.Fatal(err)
	}
	reused, err := a.restoreReusedPreparationFence(ctx, deviceID, observed)
	if err != nil {
		t.Fatal(err)
	}
	if reused.Fenced {
		t.Fatal("released executor preparation retained its stale fence")
	}
	if !androidCaptureAdmissionCompatible(reused) {
		t.Fatalf("reused preparation is not network-admission compatible: %#v", reused)
	}
	var stored contracts.PreparationRecord
	if _, err := db.GetInWorkspace(ctx, "preparation", record.PreparationID, workspace, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.State != "completed" || stored.CandidateDevice.Fenced {
		t.Fatalf("preparation record kept a stale fence: %#v", stored)
	}
}

func TestNativePreparationPublishesUnfencedControl(t *testing.T) {
	ctx := context.Background()
	db := testStore(t)
	a := New(db, nil, nil)
	a.providers["android"] = &preparationTestProvider{PlatformProvider: &providers.PlatformProvider{Name: "android"}}

	workspace, deviceID, priorID := "workspace_test", "device_test", "prepare_prior"
	d := contracts.Device{
		DeviceID: deviceID, Platform: "android", Kind: "simulator", Epoch: "1", Fenced: true,
		PreparationID: priorID, SessionID: "session_old", PlatformIdentityRef: "identity_test",
		DebugTarget: "emulator-5554", BootIdentity: "boot_test", ConnectionGeneration: "connection_test",
		Presence: contracts.DevicePresence{Status: "present"},
		Readiness: map[string]contracts.Readiness{
			"program": {Status: "ready", Basis: "test preparation"},
		},
		Control: contracts.DeviceControl{Status: "connected", CheckedAt: store.Now(), SessionID: "session_old"},
	}
	prior := contracts.PreparationRecord{
		PreparationID: priorID, WorkspaceID: workspace, DeviceID: deviceID, Kind: "native",
		State: "resources_closed", BaseDevice: d, CandidateDevice: d,
		Parameters: map[string]any{}, BindingProof: map[string]any{},
		Steps: []contracts.PreparationStep{}, Dependencies: []string{},
		Resources: []contracts.ResourceClosure{{
			ResourceID: priorID + ":native_transport", Kind: "native_transport", OwnerScope: "studio",
			OwnerID: priorID, DeviceID: deviceID, Critical: true, Status: "closed", ProofRef: "closed",
		}},
	}
	putTestDocument(t, db, "device", deviceID, "", d)
	putTestDocument(t, db, "preparation", priorID, workspace, prior)

	record, err := a.runPreparation(ctx, deviceID, providers.Preparation{WorkspaceID: workspace}, "native", nil, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if record.CandidateDevice.Fenced {
		t.Fatal("native preparation retained the admission fence")
	}
	current, err := a.Device(ctx, deviceID)
	if err != nil {
		t.Fatal(err)
	}
	if current.Fenced || current.HoldID != "" || current.ActiveInputID != "" {
		t.Fatalf("published native control = %#v", current)
	}
	if !androidCaptureAdmissionCompatible(current) {
		t.Fatalf("native preparation is not network-admission compatible: %#v", current)
	}
}

func TestPrepareReplacesInterruptedPreparationAcrossBootIdentity(t *testing.T) {
	ctx := context.Background()
	db := testStore(t)
	a := New(db, nil, nil)
	a.providers["android"] = &preparationTestProvider{PlatformProvider: &providers.PlatformProvider{Name: "android"}}

	workspace, deviceID, oldID := "workspace_test", "device_test", "prepare_interrupted"
	old := contracts.Device{
		DeviceID: deviceID, Platform: "android", Kind: "simulator", Epoch: "1", Fenced: true,
		PreparationID: oldID, SessionID: "session_old", PlatformIdentityRef: "identity_test",
		DebugTarget: "emulator-5554", BootIdentity: "boot_old", ConnectionGeneration: "connection_old",
		Presence:  contracts.DevicePresence{Status: "present"},
		Readiness: map[string]contracts.Readiness{"program": {Status: "ready", Basis: "old preparation"}},
		Control:   contracts.DeviceControl{Status: "connected", CheckedAt: store.Now(), SessionID: "session_old"},
	}
	current := old
	current.BootIdentity, current.ConnectionGeneration = "boot_new", "connection_new"
	record := contracts.PreparationRecord{
		PreparationID: oldID, WorkspaceID: workspace, DeviceID: deviceID, Kind: "native",
		State: "interrupted", ErrorCode: "HARMONY_UITEST_BRIDGE_SINGLETON_OWNED",
		BaseDevice: old, CandidateDevice: old,
		Parameters: map[string]any{}, BindingProof: map[string]any{},
		Steps: []contracts.PreparationStep{}, Dependencies: []string{},
		Resources: []contracts.ResourceClosure{{
			ResourceID: oldID + ":native_transport", Kind: "native_transport", OwnerScope: "studio",
			OwnerID: oldID, DeviceID: deviceID, Critical: true, Status: "pending",
		}},
	}
	putTestDocument(t, db, "device", deviceID, "", current)
	putTestDocument(t, db, "preparation", oldID, workspace, record)

	prepared, err := a.Prepare(ctx, deviceID, providers.Preparation{WorkspaceID: workspace})
	if err != nil {
		t.Fatal(err)
	}
	if prepared.Device.PreparationID == "" || prepared.Device.PreparationID == oldID || prepared.Device.Fenced {
		t.Fatalf("prepared device = %#v", prepared.Device)
	}
	stored, err := a.Device(ctx, deviceID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Fenced || stored.PreparationID != prepared.Device.PreparationID {
		t.Fatalf("stored device = %#v", stored)
	}
	var retired contracts.PreparationRecord
	if _, err = db.Get(ctx, "preparation", oldID, &retired); err != nil {
		t.Fatal(err)
	}
	if retired.State != "resources_closed" && retired.State != "superseded" {
		t.Fatalf("previous preparation state = %q", retired.State)
	}
}

func TestFailedPreparationStepLeavesDeviceUnfenced(t *testing.T) {
	ctx := context.Background()
	db := testStore(t)
	a := New(db, nil, nil)
	provider := &preparationTestProvider{PlatformProvider: &providers.PlatformProvider{Name: "android"}, failStep: true}
	a.providers["android"] = provider

	workspace, deviceID := "workspace_test", "device_test"
	d := contracts.Device{
		DeviceID: deviceID, Platform: "android", Kind: "simulator", Epoch: "1",
		PlatformIdentityRef: "identity_test", DebugTarget: "emulator-5554",
		BootIdentity: "boot_test", ConnectionGeneration: "connection_test",
		Presence:  contracts.DevicePresence{Status: "present"},
		Readiness: map[string]contracts.Readiness{"program": {Status: "needs_setup"}},
		Control:   contracts.DeviceControl{Status: "disconnected", CheckedAt: store.Now()},
	}
	putTestDocument(t, db, "device", deviceID, "", d)

	if _, err := a.Prepare(ctx, deviceID, providers.Preparation{WorkspaceID: workspace}); err == nil {
		t.Fatal("failed preparation step was reported as success")
	}
	failed, err := a.Device(ctx, deviceID)
	if err != nil {
		t.Fatal(err)
	}
	if failed.Fenced || failed.PreparationID != "" {
		t.Fatalf("failed preparation left the device fenced: %#v", failed)
	}
	rows, err := a.Preparations(ctx, workspace, deviceID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || len(rows[0].Steps) == 0 || rows[0].Steps[0].State != "failed" {
		t.Fatalf("failed preparation record = %#v", rows)
	}

	provider.failStep = false
	prepared, err := a.Prepare(ctx, deviceID, providers.Preparation{WorkspaceID: workspace})
	if err != nil {
		t.Fatal(err)
	}
	if prepared.Device.PreparationID == "" || prepared.Device.Fenced {
		t.Fatalf("retry prepared device = %#v", prepared.Device)
	}
}
