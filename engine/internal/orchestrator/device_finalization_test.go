package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/testsupport/device"
	"errors"
	"reflect"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type completionBarrier struct {
	entered, release chan struct{}
	used             atomic.Bool
	once             sync.Once
}

func newCompletionBarrier(t *testing.T) *completionBarrier {
	t.Helper()
	b := &completionBarrier{entered: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(b.open)
	return b
}
func (b *completionBarrier) open() { b.once.Do(func() { close(b.release) }) }
func (b *completionBarrier) wait(ctx context.Context) error {
	if b == nil || !b.used.CompareAndSwap(false, true) {
		return nil
	}
	close(b.entered)
	select {
	case <-b.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type completionProvider struct {
	providers.Provider
	device                 string
	fence, journal, attach atomic.Pointer[completionBarrier]
	fences, journals       atomic.Int32
	reattaches             atomic.Int32
}

// The isolated provider has no separate connection transport. Its reattach
// boundary still passes through Authority's original-generation bookends.
func (p *completionProvider) Reattach(ctx context.Context, d contracts.Device, _ contracts.PreparationRecord) (contracts.Device, error) {
	p.reattaches.Add(1)
	return d, p.attach.Load().wait(ctx)
}

func (p *completionProvider) Fence(ctx context.Context, d contracts.Device, epoch string) (contracts.JournalProof, error) {
	p.fences.Add(1)
	if p.device == "" || p.device == d.DeviceID {
		if err := p.fence.Load().wait(ctx); err != nil {
			return contracts.JournalProof{}, err
		}
	}
	return p.Provider.Fence(ctx, d, epoch)
}
func (p *completionProvider) Journal(ctx context.Context, d contracts.Device) (contracts.JournalProof, error) {
	p.journals.Add(1)
	if p.device == "" || p.device == d.DeviceID {
		if err := p.journal.Load().wait(ctx); err != nil {
			return contracts.JournalProof{}, err
		}
	}
	return p.Provider.Journal(ctx, d)
}

func completionSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(3 * time.Second):
		t.Fatal("completion producer did not reach its barrier")
	}
}

// This waits for an actual admission fact, not a scheduling sleep. The native
// producer remains blocked on its channel until both operations own references.
func completionUsers(t *testing.T, o *Orchestrator, run contracts.Run, device string, count int) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		o.runMu.Lock()
		gate := o.deviceGates[runDeviceKey{run.WorkspaceID, run.RunID, device}]
		users := 0
		if gate != nil {
			users = gate.users
		}
		o.runMu.Unlock()
		if users == count {
			return
		}
		select {
		case <-deadline:
			t.Fatalf("completion gate users=%d, want %d", users, count)
		default:
			runtime.Gosched()
		}
	}
}

func completionGatesEmpty(t *testing.T, o *Orchestrator) {
	t.Helper()
	o.runMu.Lock()
	defer o.runMu.Unlock()
	if len(o.deviceGates) != 0 {
		t.Fatal("retired runs retained completion gates", len(o.deviceGates))
	}
}

func completionRun(t *testing.T, o *Orchestrator, devices ...string) (contracts.Run, map[string]contracts.Hold) {
	return completionRunSource(t, o, true, devices...)
}

func completionRunSource(t *testing.T, o *Orchestrator, retired bool, devices ...string) (contracts.Run, map[string]contracts.Hold) {
	t.Helper()
	ctx := context.Background()
	run := contracts.Run{RunID: store.ID("completion"), WorkspaceID: "w", DeviceIDs: devices, Lifecycle: "running", AttemptIDs: []string{}}
	_, _, finish, err := o.admitRun(ctx, "w", run.RunID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(finish)
	if err = o.Store.Put(ctx, "run", run.RunID, "w", run); err != nil {
		t.Fatal(err)
	}
	holds := map[string]contracts.Hold{}
	for _, device := range devices {
		d, err := o.Authority.Device(ctx, device)
		if err != nil {
			t.Fatal(err)
		}
		d.PreparationID = store.ID("prepare")
		prepared := contracts.PreparationRecord{PreparationID: d.PreparationID, WorkspaceID: "w", DeviceID: d.DeviceID, Kind: "native", State: "completed", BaseDevice: d, CandidateDevice: d, BindingProof: map[string]any{"fixture": true}}
		if err = o.Store.Batch(ctx, []store.Doc{{Kind: "device", ID: d.DeviceID, Value: d}, {Kind: "preparation", ID: prepared.PreparationID, Workspace: "w", Value: prepared}}, "test.prepared", d.DeviceID, nil); err != nil {
			t.Fatal(err)
		}
		hold, err := o.Authority.Acquire(ctx, "w", device, run.RunID, "run")
		if err != nil {
			t.Fatal(err)
		}
		if retired {
			if err = o.retireDeviceExecution(ctx, "w", hold); err != nil {
				t.Fatal(err)
			}
		}
		holds[device] = hold
	}
	return run, holds
}

func completionReleased(t *testing.T, o *Orchestrator, hold contracts.Hold, resources []contracts.ResourceClosure) {
	t.Helper()
	if runCleanupUnresolved(resources) {
		t.Fatal("completed producer retained unresolved resources", resources)
	}
	current, err := o.Authority.Hold(context.Background(), hold.HoldID, hold.WorkspaceID)
	if err != nil || current.State != "released" || current.ReleaseProof == "" {
		t.Fatal("original hold did not get its actual release receipt", current, err)
	}
	device, err := o.Authority.Device(context.Background(), hold.DeviceID)
	if err != nil || device.HoldID != "" || device.Fenced {
		t.Fatal("released device remains owned or fenced", device, err)
	}
}

func TestDeviceFinalizationWaitsForActualStopFenceBeforeRelease(t *testing.T) {
	var provider *completionProvider
	o, _, _, _, _ := shutdownProviderFixture(t, func(p *testdevice.Provider) providers.Provider {
		provider = &completionProvider{Provider: p}
		return provider
	})
	run, holds := completionRun(t, o, "fake-device")
	hold := holds["fake-device"]
	barrier := newCompletionBarrier(t)
	provider.fence.Store(barrier)
	stopped := make(chan error, 1)
	go func() { stopped <- o.stopOwnedRunHold(context.Background(), "w", hold) }()
	completionSignal(t, barrier.entered)
	closed := make(chan []contracts.ResourceClosure, 1)
	go func() { closed <- o.closeRunDevices(context.Background(), run, holds) }()
	completionUsers(t, o, run, hold.DeviceID, 2)
	select {
	case resources := <-closed:
		t.Fatal("owner was finalized before its actual fence returned", resources)
	default:
	}
	barrier.open()
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	completionReleased(t, o, hold, <-closed)
	if provider.fences.Load() != 1 {
		t.Fatal("cleanup issued a second stop instead of waiting", provider.fences.Load())
	}
	completionGatesEmpty(t, o)
}

func TestDeviceFinalizationReleasesBeforeRejectingQueuedOldStop(t *testing.T) {
	var provider *completionProvider
	o, _, _, _, _ := shutdownProviderFixture(t, func(p *testdevice.Provider) providers.Provider {
		provider = &completionProvider{Provider: p}
		return provider
	})
	run, holds := completionRun(t, o, "fake-device")
	hold := holds["fake-device"]
	ctx := context.Background()
	if err := o.stopOwnedRunHold(ctx, "w", hold); err != nil {
		t.Fatal(err)
	}
	barrier := newCompletionBarrier(t)
	provider.journal.Store(barrier)
	closed := make(chan []contracts.ResourceClosure, 1)
	go func() { closed <- o.closeRunDevices(ctx, run, holds) }()
	completionSignal(t, barrier.entered)
	stopped := make(chan error, 1)
	go func() { stopped <- o.stopOwnedRunHold(ctx, "w", hold) }()
	completionUsers(t, o, run, hold.DeviceID, 2)
	barrier.open()
	completionReleased(t, o, hold, <-closed)
	if err := <-stopped; err == nil || err.Error() != "STOP_OWNER_CHANGED" {
		t.Fatal("queued old stop was not checked after owner release", err)
	}
	if _, err := o.Authority.Acquire(ctx, "w", hold.DeviceID, "replacement", "manual"); err != nil {
		t.Fatal(err)
	}
	before, _ := o.Authority.Device(ctx, hold.DeviceID)
	fences, journals := provider.fences.Load(), provider.journals.Load()
	if err := o.stopOwnedRunHold(ctx, "w", hold); err == nil {
		t.Fatal("retired gate granted access to a replacement owner")
	}
	after, _ := o.Authority.Device(ctx, hold.DeviceID)
	if !reflect.DeepEqual(before, after) || provider.fences.Load() != fences || provider.journals.Load() != journals {
		t.Fatal("late original hold changed or queried the replacement owner")
	}
	completionGatesEmpty(t, o)
}

func TestDeviceFinalizationCanceledWaitNeverReleasesOwner(t *testing.T) {
	o, _, _, _, _ := shutdownFixture(t)
	run, holds := completionRun(t, o, "fake-device")
	hold := holds["fake-device"]
	leave, err := o.enterDeviceFinalization(context.Background(), "w", run.RunID, hold.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	defer leave()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	closed := make(chan []contracts.ResourceClosure, 1)
	go func() { closed <- o.closeRunDevices(ctx, run, holds) }()
	completionUsers(t, o, run, hold.DeviceID, 2)
	cancel()
	resources := <-closed
	if len(resources) != 2 || resources[0].Status != "unresolved" || !resources[0].Critical || resources[0].ProofRef != "" || resources[1].Kind != "closure_inventory" || resources[1].Status != "unresolved" {
		t.Fatal("canceled gate wait fabricated completion", resources)
	}
	current, err := o.Authority.Hold(context.Background(), hold.HoldID, "w")
	if err != nil || current.State != "active" || current.ReleaseProof != "" {
		t.Fatal("canceled cleanup released its owner", current, err)
	}
	completionUsers(t, o, run, hold.DeviceID, 1)
	leave()
	completionGatesEmpty(t, o)
	if err = o.stopOwnedRunHold(ctx, "w", hold); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled stop was admitted", err)
	}
	completionGatesEmpty(t, o)
}

func TestDeviceFinalizationConcurrentCancellationDrainsAndRetiresGates(t *testing.T) {
	var provider *completionProvider
	o, _, _, _, _ := shutdownProviderFixture(t, func(p *testdevice.Provider) providers.Provider {
		provider = &completionProvider{Provider: p}
		return provider
	})
	run, holds := completionRun(t, o, "fake-device")
	barrier := newCompletionBarrier(t)
	provider.fence.Store(barrier)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var group sync.WaitGroup
	for index := 0; index < 16; index++ {
		group.Add(1)
		go func(index int) {
			defer group.Done()
			var err error
			if index%2 == 0 {
				_, err = o.Cancel(ctx, "w", run.RunID)
			} else {
				_, err = o.CancelDevice(ctx, "w", run.RunID, "fake-device")
			}
			if err != nil {
				t.Error(err)
			}
		}(index)
	}
	completionSignal(t, barrier.entered)
	closed := make(chan []contracts.ResourceClosure, 1)
	go func() { closed <- o.closeRunDevices(ctx, run, holds) }()
	barrier.open()
	group.Wait()
	completionReleased(t, o, holds["fake-device"], <-closed)
	completionGatesEmpty(t, o)
	// Historical run IDs cannot accumulate a gate table after all users leave.
	for index := 0; index < 100; index++ {
		leave, err := o.enterDeviceFinalization(ctx, "w", store.ID("retired"), "fake-device")
		if err != nil {
			t.Fatal(err)
		}
		leave()
		leave()
	}
	completionGatesEmpty(t, o)
}

func TestDeviceFinalizationBlockedNativeStopDoesNotBlockAnotherDevice(t *testing.T) {
	var provider *completionProvider
	o, _, _, _, _ := shutdownProviderFixture(t, func(p *testdevice.Provider) providers.Provider {
		second, err := testdevice.NewDevice(t.TempDir(), "another-device")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { second.Close() })
		multi := &testdevice.Multi{Devices: map[string]*testdevice.Provider{"fake-device": p, "another-device": second}}
		provider = &completionProvider{Provider: multi, device: "fake-device"}
		return provider
	})
	run, holds := completionRun(t, o, "fake-device", "another-device")
	barrier := newCompletionBarrier(t)
	provider.fence.Store(barrier)
	stopped := make(chan error, 1)
	go func() { stopped <- o.stopOwnedRunHold(context.Background(), "w", holds["fake-device"]) }()
	completionSignal(t, barrier.entered)
	otherDone := make(chan []contracts.ResourceClosure, 1)
	go func() {
		o.stopOwnedDevice(context.Background(), run, "another-device")
		otherDone <- o.closeRunDevices(context.Background(), run, map[string]contracts.Hold{"another-device": holds["another-device"]})
	}()
	select {
	case resources := <-otherDone:
		completionReleased(t, o, holds["another-device"], resources)
	case <-time.After(3 * time.Second):
		t.Fatal("one device's native I/O blocked another device's completion")
	}
	barrier.open()
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	resources := o.closeRunDevices(context.Background(), run, holds)
	completionReleased(t, o, holds["fake-device"], resources)
	completionGatesEmpty(t, o)
}

func TestRunDeviceReconciliationRetiresExecutionBeforeQueuedCleanup(t *testing.T) {
	var provider *completionProvider
	o, _, _, _, _ := shutdownProviderFixture(t, func(p *testdevice.Provider) providers.Provider {
		provider = &completionProvider{Provider: p}
		return provider
	})
	ctx := context.Background()
	run, holds := completionRunSource(t, o, false, "fake-device")
	hold := holds["fake-device"]
	d, err := o.Authority.Device(ctx, hold.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	execution, finishExecution, err := o.deviceExecutionContext(ctx, run, hold.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	defer finishExecution()
	retire := newCompletionBarrier(t)
	retired := make(chan error, 1)
	closed := make(chan []contracts.ResourceClosure, 1)
	go func() {
		<-execution.Done()
		if err := retire.wait(ctx); err != nil {
			retired <- err
			return
		}
		// This is the production ordering: a returned device execution retires
		// its source before entering final cleanup's device completion gate.
		err := o.retireDeviceExecution(ctx, "w", hold)
		retired <- err
		closed <- o.closeRunDevices(ctx, run, holds)
	}()
	attach := newCompletionBarrier(t)
	provider.attach.Store(attach)
	reconciled := make(chan error, 1)
	go func() { reconciled <- o.ReconcileRunDevice(ctx, "w", d, hold) }()
	completionSignal(t, retire.entered)
	completionSignal(t, attach.entered)
	retire.open()
	if err = <-retired; err != nil {
		t.Fatal(err)
	}
	completionUsers(t, o, run, hold.DeviceID, 2)
	select {
	case resources := <-closed:
		t.Fatal("cleanup released the owner during its explicit reattach", resources)
	default:
	}
	attach.open()
	if err = <-reconciled; err != nil {
		t.Fatal(err)
	}
	completionReleased(t, o, hold, <-closed)
	if provider.fences.Load() != 1 || provider.reattaches.Load() != 1 {
		t.Fatal("recovery repeated its stop or connection reattach", provider.fences.Load(), provider.reattaches.Load())
	}
	completionGatesEmpty(t, o)
}

func TestRunDeviceReconciliationRejectsAlreadyFinalizedOriginalOwner(t *testing.T) {
	var provider *completionProvider
	o, _, _, _, _ := shutdownProviderFixture(t, func(p *testdevice.Provider) providers.Provider {
		provider = &completionProvider{Provider: p}
		return provider
	})
	ctx := context.Background()
	run, holds := completionRun(t, o, "fake-device")
	hold := holds["fake-device"]
	d, err := o.Authority.Device(ctx, hold.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	if err = o.stopOwnedRunHold(ctx, "w", hold); err != nil {
		t.Fatal(err)
	}
	barrier := newCompletionBarrier(t)
	provider.journal.Store(barrier)
	closed := make(chan []contracts.ResourceClosure, 1)
	go func() { closed <- o.closeRunDevices(ctx, run, holds) }()
	completionSignal(t, barrier.entered)
	reconciled := make(chan error, 1)
	go func() { reconciled <- o.ReconcileRunDevice(ctx, "w", d, hold) }()
	completionUsers(t, o, run, hold.DeviceID, 2)
	barrier.open()
	completionReleased(t, o, hold, <-closed)
	var failure *RunDeviceReconcileError
	if err = <-reconciled; !errors.As(err, &failure) || failure.Stage != RunDeviceReattach {
		t.Fatal("late recovery did not reject its released original owner", err)
	}
	if _, err = o.Authority.Acquire(ctx, "w", hold.DeviceID, "replacement", "manual"); err != nil {
		t.Fatal(err)
	}
	before, _ := o.Authority.Device(ctx, hold.DeviceID)
	fences, journals := provider.fences.Load(), provider.journals.Load()
	if err = o.ReconcileRunDevice(ctx, "w", d, hold); !errors.As(err, &failure) || failure.Stage != RunDeviceReattach {
		t.Fatal("late recovery adopted a replacement", err)
	}
	after, _ := o.Authority.Device(ctx, hold.DeviceID)
	if !reflect.DeepEqual(before, after) || provider.fences.Load() != fences || provider.journals.Load() != journals || provider.reattaches.Load() != 0 {
		t.Fatal("released recovery touched a new owner")
	}
	completionGatesEmpty(t, o)
}

func TestRunDeviceReconciliationCanceledWaitDoesNotTouchNativeOwner(t *testing.T) {
	var provider *completionProvider
	o, _, _, _, _ := shutdownProviderFixture(t, func(p *testdevice.Provider) providers.Provider {
		provider = &completionProvider{Provider: p}
		return provider
	})
	run, holds := completionRun(t, o, "fake-device")
	hold := holds["fake-device"]
	d, err := o.Authority.Device(context.Background(), hold.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	leave, err := o.enterDeviceFinalization(context.Background(), "w", run.RunID, hold.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	defer leave()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- o.ReconcileRunDevice(ctx, "w", d, hold) }()
	completionUsers(t, o, run, hold.DeviceID, 2)
	cancel()
	var failure *RunDeviceReconcileError
	if err = <-done; !errors.Is(err, context.Canceled) || !errors.As(err, &failure) || failure.Stage != RunDeviceReattach {
		t.Fatal("cancelled wait did not retain its failed stage", err)
	}
	after, _ := o.Authority.Device(context.Background(), hold.DeviceID)
	if !reflect.DeepEqual(d, after) || provider.fences.Load() != 0 || provider.journals.Load() != 0 || provider.reattaches.Load() != 0 {
		t.Fatal("cancelled recovery claimed or touched its native owner")
	}
	leave()
	completionGatesEmpty(t, o)
}

func TestRunDeviceReconciliationDoesNotRefreshCapturedNativeBinding(t *testing.T) {
	var provider *completionProvider
	o, _, _, _, _ := shutdownProviderFixture(t, func(p *testdevice.Provider) providers.Provider {
		provider = &completionProvider{Provider: p}
		return provider
	})
	ctx := context.Background()
	run, holds := completionRun(t, o, "fake-device")
	hold := holds["fake-device"]
	original, err := o.Authority.Device(ctx, hold.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	leave, err := o.enterDeviceFinalization(ctx, "w", run.RunID, hold.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	defer leave()
	done := make(chan error, 1)
	go func() { done <- o.ReconcileRunDevice(ctx, "w", original, hold) }()
	completionUsers(t, o, run, hold.DeviceID, 2)
	changed := original
	changed.ControllerBinding = "different-native-binding"
	if err = o.Store.Put(ctx, "device", changed.DeviceID, "", changed); err != nil {
		t.Fatal(err)
	}
	leave()
	var failure *RunDeviceReconcileError
	if err = <-done; !errors.As(err, &failure) || failure.Stage != RunDeviceReattach {
		t.Fatal("recovery adopted the current binding instead of its captured identity", err)
	}
	after, _ := o.Authority.Device(ctx, hold.DeviceID)
	if !reflect.DeepEqual(changed, after) || provider.reattaches.Load() != 0 || provider.journals.Load() != 0 || provider.fences.Load() != 0 {
		t.Fatal("late original identity reached the replacement native binding")
	}
	completionGatesEmpty(t, o)
}
