package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	testdevice "dev.vilox/engine/internal/testsupport/device"
	"errors"
	"fmt"
	"reflect"
	"testing"
)

type stagedPreparation struct {
	*testdevice.Provider
	store    *store.Store
	fail     int
	executed []int
	closed   []string
	entered  chan struct{}
	resume   chan struct{}
}

func (p *stagedPreparation) PlanPreparation(ctx context.Context, r contracts.PreparationRecord, _ providers.Preparation) (contracts.PreparationRecord, error) {
	for _, step := range []string{"material", "install", "launch", "transport"} {
		providers.AddStep(&r, step, "resource_"+step)
	}
	return r, nil
}
func (p *stagedPreparation) ExecutePreparation(ctx context.Context, r contracts.PreparationRecord, index int) (providers.PreparationResult, error) {
	var durable contracts.PreparationRecord
	if _, err := p.store.Get(context.Background(), "preparation", r.PreparationID, &durable); err != nil {
		return providers.PreparationResult{}, err
	}
	if durable.Steps[index].State != "dispatching" || len(durable.Resources) != 4 {
		return providers.PreparationResult{}, errors.New("effect before durable inventory/intent")
	}
	p.executed = append(p.executed, index)
	if p.entered != nil {
		close(p.entered)
		<-p.resume
		p.entered = nil
	}
	result := providers.PreparationResult{Resources: providers.FinishedResources(r, index, "actual-effect-receipt", true)}
	if index == p.fail {
		return result, errors.New("injected platform failure after effect")
	}
	if index == 3 {
		native, e := p.Provider.ExecutePreparation(ctx, r, index)
		result.Device = native.Device
		return result, e
	}
	return result, nil
}
func (p *stagedPreparation) ClosePreparationResource(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure) (string, error) {
	p.closed = append(p.closed, resource.Kind)
	return "owned-resource-closed", nil
}
func stagedSetup(t *testing.T) (*Authority, *stagedPreparation) {
	a, p, h := setup(t)
	if e := a.Release(context.Background(), "w", h.HoldID); e != nil {
		t.Fatal(e)
	}
	staged := &stagedPreparation{Provider: p, store: a.Store, fail: -1}
	a.providers["android"] = staged
	return a, staged
}
func TestPreparationFailureMatrixOwnsEffectsAndNeverReplays(t *testing.T) {
	for failure := 0; failure < 4; failure++ {
		t.Run(fmt.Sprint(failure), func(t *testing.T) {
			a, p := stagedSetup(t)
			p.fail = failure
			ctx := context.Background()
			if _, err := a.Prepare(ctx, "fake-device", providers.Preparation{WorkspaceID: "w"}); err == nil {
				t.Fatal("failure hidden")
			}
			records, err := a.Preparations(ctx, "w", "fake-device")
			if err != nil || len(records) != 1 {
				t.Fatal(records, err)
			}
			r := records[0]
			if r.State != "needs_attention" || r.Steps[failure].State != "unknown" || len(r.Resources) != 4 {
				t.Fatal(r)
			}
			d, _ := a.Device(ctx, "fake-device")
			if !d.Fenced || d.PreparationID != r.PreparationID {
				t.Fatal(d)
			}
			if _, err = a.Prepare(ctx, d.DeviceID, providers.Preparation{WorkspaceID: "w"}); err == nil {
				t.Fatal("unknown preparation reexecuted")
			}
			if len(p.executed) != failure+1 {
				t.Fatal("replayed", p.executed)
			}
			closed, err := a.ClosePreparationResources(ctx, "w", r.PreparationID)
			if err != nil || closed.State != "resources_closed" {
				t.Fatal(closed, err)
			}
			want := []string{}
			for i := failure; i >= 0; i-- {
				want = append(want, "resource_"+[]string{"material", "install", "launch", "transport"}[i])
			}
			if !reflect.DeepEqual(p.closed, want) {
				t.Fatal("closed wrong resources/order", p.closed, want)
			}
			after, _ := a.Device(ctx, d.DeviceID)
			if after.Fenced || after.PreparationID != "" || after.ProviderInstance != "" || after.ControllerBinding != "" || after.JournalInstanceID != "" || after.ConnectionGeneration != "" || after.Control.Status != "unprepared" || after.Readiness["program"].Status != "needs_setup" {
				t.Fatal("fully closed preparation retained a published connection", after)
			}
			if closed.Steps[failure].State != "unknown" || !reflect.DeepEqual(closed.BaseDevice, r.BaseDevice) || !reflect.DeepEqual(closed.CandidateDevice, r.CandidateDevice) {
				t.Fatal("retirement rewrote historical unknown or native identity", closed)
			}
		})
	}
}
func TestLatePreparationReceiptSurvivesStopWithoutPublishing(t *testing.T) {
	a, p := stagedSetup(t)
	p.entered = make(chan struct{})
	p.resume = make(chan struct{})
	entered := p.entered
	ctx := context.Background()
	done := make(chan error, 1)
	go func() { _, err := a.Prepare(ctx, "fake-device", providers.Preparation{WorkspaceID: "w"}); done <- err }()
	<-entered
	if _, err := a.Stop(ctx, "w", capturedRecoveryDevice(t, a, ctx, "fake-device")); err != nil {
		t.Fatal(err)
	}
	stopped, _ := a.Device(ctx, "fake-device")
	close(p.resume)
	if err := <-done; err == nil || err.Error() != "PREPARATION_STATE_CHANGED" {
		t.Fatal(err)
	}
	records, _ := a.Preparations(ctx, "w", "fake-device")
	r := records[0]
	if r.State != "interrupted" || r.Steps[0].State != "completed" || r.Resources[0].ProofRef != "actual-effect-receipt" {
		t.Fatal("lost late receipt", r)
	}
	after, _ := a.Device(ctx, "fake-device")
	if !after.Fenced || after.Epoch != stopped.Epoch || len(p.executed) != 1 {
		t.Fatal("stop undone or later step executed", after, p.executed)
	}
}
func TestPreparationWriteFailurePreventsEveryPlatformEffect(t *testing.T) {
	a, p := stagedSetup(t)
	if _, e := a.Store.DB.Exec("PRAGMA query_only=ON"); e != nil {
		t.Fatal(e)
	}
	if _, err := a.Prepare(context.Background(), "fake-device", providers.Preparation{WorkspaceID: "w"}); err == nil {
		t.Fatal("durability failure hidden")
	}
	if len(p.executed) != 0 || !a.poisoned.Load() {
		t.Fatal("effect escaped failed intent", p.executed, a.poisoned.Load())
	}
}
func TestRestartPreservesUnfinishedPreparationInventoryWithoutExecution(t *testing.T) {
	a, p := stagedSetup(t)
	ctx := context.Background()
	d, _ := a.Device(ctx, "fake-device")
	r := contracts.PreparationRecord{PreparationID: "crash-operation", WorkspaceID: "w", DeviceID: d.DeviceID, BaseDevice: d, Kind: "native", State: "preparing", StudioInstance: "dead-host", Parameters: map[string]any{}, Dependencies: []string{}, CreatedAt: store.Now(), UpdatedAt: store.Now()}
	r, _ = p.PlanPreparation(ctx, r, providers.Preparation{})
	r.Steps[0].State = "dispatching"
	d.PreparationID = r.PreparationID
	d.Fenced = true
	r.BaseDevice = d
	if err := a.commitPreparation(ctx, r, 0, &d, "crash-fixture"); err != nil {
		t.Fatal(err)
	}
	ev, _ := evidence.New(a.Store)
	fresh := New(a.Store, ev, []providers.Provider{p})
	if err := fresh.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	records, _ := fresh.Preparations(ctx, "w", d.DeviceID)
	if records[0].State != "interrupted" || len(records[0].Resources) != 4 || records[0].Steps[0].State != "dispatching" || len(p.executed) != 0 {
		t.Fatal(records, p.executed)
	}
	current, err := fresh.Device(ctx, d.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fresh.completedPreparationBinding(ctx, current); err == nil {
		t.Fatal("crash published a usable binding")
	}
}
