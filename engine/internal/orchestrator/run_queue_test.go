package orchestrator

import (
	"context"
	"testing"

	"github.com/vilox-io/vilox-device/providers"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/authority"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	"github.com/vilox-io/vilox/engine/internal/store"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

// queueCancelProvider is the smallest platform double a device batch needs:
// discovery returns one prepared-looking device, preparation injects a live
// session without device steps, and Reset/ExecuteApp record device actions so
// the test can prove which cells executed.
type queueCancelProvider struct {
	device     contracts.Device
	resets     int
	terminates int
}

func (p *queueCancelProvider) Platform() string { return "android" }

func (p *queueCancelProvider) Discover(context.Context, ...contracts.Device) (providers.Discovery, error) {
	return providers.Discovery{Devices: []contracts.Device{p.device}}, nil
}

func (p *queueCancelProvider) PlanPreparation(_ context.Context, record contracts.PreparationRecord, _ providers.Preparation) (contracts.PreparationRecord, error) {
	record.CandidateDevice.SessionID = "test-session"
	return record, nil
}

func (p *queueCancelProvider) ExecutePreparation(context.Context, contracts.PreparationRecord, int) (providers.PreparationResult, error) {
	return providers.PreparationResult{}, nil
}

func (p *queueCancelProvider) AppContext(context.Context, contracts.Device) (string, error) {
	return "", nil
}

func (p *queueCancelProvider) Observe(context.Context, contracts.Device, contracts.ObservationProjection, providers.CaptureOptions) (providers.RawObservation, error) {
	return providers.RawObservation{}, nil
}

func (p *queueCancelProvider) Execute(context.Context, contracts.Device, contracts.NativeCommand) (contracts.NativeExecutionReply, error) {
	return contracts.NativeExecutionReply{}, nil
}

func (p *queueCancelProvider) Reset(context.Context, contracts.Device, providers.ResetRequest) error {
	p.resets++
	return nil
}

func (p *queueCancelProvider) SetDeviceProxy(context.Context, contracts.Device, string) error {
	return nil
}

func (p *queueCancelProvider) ClearDeviceProxy(context.Context, contracts.Device) error {
	return nil
}

func (p *queueCancelProvider) InstallDeviceCA(context.Context, contracts.Device, string) (bool, error) {
	return false, nil
}

func (p *queueCancelProvider) ProbeControl(context.Context, contracts.Device) error {
	return nil
}

func (p *queueCancelProvider) Apps(context.Context, contracts.Device) (contracts.AppInventory, error) {
	return contracts.AppInventory{}, nil
}

func (p *queueCancelProvider) AppArtifactIdentity(context.Context, contracts.Device, string) (string, error) {
	return "", nil
}

func (p *queueCancelProvider) ExecuteApp(context.Context, contracts.Device, providers.AppRequest, providers.AppCommands) error {
	p.terminates++
	return nil
}

type queueCancelLogs struct {
	begun        int
	finished     int
	closed       bool
	onFinishOnce func()
}

func (l *queueCancelLogs) BeginAttempt(string) error {
	l.begun++
	return nil
}

func (l *queueCancelLogs) FinishAttempt(string) error {
	l.finished++
	if l.onFinishOnce != nil {
		fire := l.onFinishOnce
		l.onFinishOnce = nil
		fire()
	}
	return nil
}

func (l *queueCancelLogs) Close() map[string]bool {
	l.closed = true
	return nil
}

func queueCancelCellStatus(results []rundir.CellResult, caseID string) string {
	for _, row := range results {
		if row.CaseID == caseID {
			return row.Status
		}
	}
	return ""
}

// A cancelled run must not dispatch any further cell of a batch already in
// its execution loop: the in-flight cell finishes, the rest settle as
// cancelled without a single device action, and the batch cleanup defers
// still run.
func TestExecuteDeviceBatchCancelsUndispatchedCells(t *testing.T) {
	stateRoot := t.TempDir()
	workspaceRoot := t.TempDir()
	db, err := store.Open(stateRoot)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer db.Close()

	ctx := context.Background()
	const workspaceID = "workspace_queue_cancel"
	const deviceID = "device_queue_cancel"
	workspace := contracts.Workspace{
		WorkspaceID: workspaceID,
		Name:        "queue cancel",
		Root:        workspaceRoot,
		Apps:        map[string]string{"android": "dev.example.under_test"},
		Policy:      map[string]any{},
		Evidence:    map[string]any{},
	}
	if err := db.Put(ctx, "workspace", workspaceID, workspaceID, workspace); err != nil {
		t.Fatalf("put workspace: %v", err)
	}

	provider := &queueCancelProvider{device: contracts.Device{
		DeviceID:            deviceID,
		Platform:            "android",
		Kind:                "simulator",
		PlatformIdentityRef: "android:emulator-test",
	}}
	auth := authority.New([]providers.Provider{provider})
	if _, err := auth.PrepareDevice(ctx, deviceID, providers.Preparation{WorkspaceID: workspaceID}); err != nil {
		t.Fatalf("prepare device: %v", err)
	}

	o := New(db, auth, nil, nil, &workersup.Supervisor{Store: db})
	o.Providers = map[string]providers.Provider{"android": provider}

	test := workersup.ManifestTest{TestID: "test_queue_cancel", File: "case.spec.ts"}
	test.Options.Reset = map[string]string{"android": "restart"}
	definition := workersup.Definition{
		Manifest: []workersup.ManifestTest{test},
		Config: map[string]any{
			"workspaceSnapshot": map[string]any{
				"apps": map[string]string{"android": "dev.example.under_test"},
			},
		},
	}

	cases := []rundir.Case{
		{CaseID: "cases/first", Path: "cases/first.spec.ts", TestID: test.TestID},
		{CaseID: "cases/second", Path: "cases/second.spec.ts", TestID: test.TestID},
		{CaseID: "cases/third", Path: "cases/third.spec.ts", TestID: test.TestID},
	}
	run, err := rundir.Create(workspaceRoot, rundir.Plan{
		Repeat:  1,
		Cases:   cases,
		Devices: []string{deviceID},
	})
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	run.QueueCells(len(cases))

	state := o.registerFileRun(workspaceID, run, definition)
	logs := &queueCancelLogs{}
	// The first cell completes its attempt; its end-of-attempt log callback is
	// the deterministic boundary where the run cancel request lands.
	logs.onFinishOnce = func() { state.cancel(context.Canceled) }
	o.StartBatchLogs = func(context.Context, string, func(error)) BatchLogSession { return logs }

	matrix, err := o.planMatrix(workspace, RunRequest{DeviceIDs: []string{deviceID}}, definition, cases, []contracts.Device{provider.device}, false)
	if err != nil {
		t.Fatal(err)
	}
	batch := matrix.batches[deviceID]
	for _, cell := range batch {
		cell.state = state
	}
	o.executeDeviceBatch(deviceID, batch)

	// Dispatch evidence: binding the batch log session is what hands a cell to
	// execution. The first cell carries it; cells cancelled at the batch
	// boundary must never be dispatched at all.
	if batch[0].batchLogs == nil {
		t.Fatal("first cell must have been dispatched with the batch log session")
	}
	for index, item := range batch[1:] {
		if item.batchLogs != nil {
			t.Fatalf("cancelled cell %d must never be dispatched into the execution loop", index+2)
		}
	}

	if provider.resets != 1 {
		t.Fatalf("expected exactly the first cell to reset the app, got %d resets", provider.resets)
	}
	if logs.begun != 1 || logs.finished != 1 {
		t.Fatalf("expected one executed attempt, got begin=%d finish=%d", logs.begun, logs.finished)
	}

	results := run.Results()
	if status := queueCancelCellStatus(results, "cases/first"); status != rundir.StatusFailed {
		t.Fatalf("first cell must finish its attempt as failed (worker input absent), got %q", status)
	}
	for _, caseID := range []string{"cases/second", "cases/third"} {
		if status := queueCancelCellStatus(results, caseID); status != rundir.StatusCancelled {
			t.Fatalf("%s must settle cancelled without executing, got %q", caseID, status)
		}
	}

	// Batch teardown must survive cancellation: the log stream closes, the
	// batch's app termination runs while the device lease is held, and the
	// batch settles the whole run.
	if !logs.closed {
		t.Fatal("batch log session must close through its defer")
	}
	if provider.terminates != 1 {
		t.Fatalf("expected batch cleanup to terminate the app once, got %d", provider.terminates)
	}
	record := run.Record()
	if !rundir.Terminal(record.Status) {
		t.Fatalf("run must settle in a terminal status, got %q", record.Status)
	}
	if len(record.CleanupErrors) != 0 {
		t.Fatalf("no cleanup errors expected, got %v", record.CleanupErrors)
	}
}
