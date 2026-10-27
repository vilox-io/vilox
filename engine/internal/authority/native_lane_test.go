package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type heldCapture struct {
	providers.Provider
	entered, release chan struct{}
	calls            atomic.Int32
}

type waitingContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (c *waitingContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

func TestDeviceStateWaitCancelsWithoutTakingOrReleasingAnotherOwner(t *testing.T) {
	a, _, hold := setup(t)
	lock := a.lane(hold.DeviceID)
	lock.Lock()
	defer lock.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	waiting := &waitingContext{Context: ctx, waiting: make(chan struct{})}
	finished := make(chan error, 1)
	go func() { finished <- lock.LockContext(waiting) }()
	select {
	case <-waiting.waiting:
	case <-time.After(5 * time.Second):
		t.Fatal("state request never queued")
	}
	cancel()
	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) {
			t.Fatal("state wait lost cancellation", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("state cancellation waited for the owner")
	}
	if lock.TryLock() {
		lock.Unlock()
		t.Fatal("cancelled waiter released another owner's lock")
	}
}

func TestNativeTurnCancelsAnActuallyQueuedCall(t *testing.T) {
	a, _, hold := setup(t)
	release, err := a.nativeTurn(context.Background(), hold.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	queued := &waitingContext{Context: ctx, waiting: make(chan struct{})}
	finished := make(chan error, 1)
	go func() {
		release, err := a.nativeTurn(queued, hold.DeviceID)
		if release != nil {
			release()
		}
		finished <- err
	}()
	select {
	case <-queued.waiting:
	case <-time.After(5 * time.Second):
		t.Fatal("call did not reach the occupied native queue")
	}
	cancel()
	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) {
			t.Fatal("queued cancellation lost", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("queued cancellation waited for the current native operation")
	}
}

func (p *heldCapture) Observe(ctx context.Context, d contracts.Device, projection contracts.ObservationProjection, options providers.CaptureOptions) (providers.RawObservation, error) {
	if p.calls.Add(1) == 1 {
		close(p.entered)
		select {
		case <-p.release:
		case <-ctx.Done():
			return providers.RawObservation{}, ctx.Err()
		}
	}
	return p.Provider.Observe(ctx, d, projection, options)
}

// Exercise the public capture/input entry points, not only the queue primitive.
// A queued cancellation must never become an input admission or a native call.
func TestNativeCaptureSerializesReadersAndCancelledInput(t *testing.T) {
	a, provider, hold := setup(t)
	ctx := context.Background()
	observation, err := a.Observe(ctx, "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
	if err != nil {
		t.Fatal(err)
	}
	blocked := &heldCapture{Provider: provider, entered: make(chan struct{}), release: make(chan struct{})}
	a.providers[provider.Platform()] = blocked
	var once sync.Once
	release := func() { once.Do(func() { close(blocked.release) }) }
	t.Cleanup(release)
	finished := make(chan error, 1)
	go func() {
		_, err := a.Observe(ctx, "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
		finished <- err
	}()
	select {
	case <-blocked.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("first capture did not enter the provider")
	}
	for _, operation := range []string{"observe", "candidate", "input"} {
		t.Run(operation, func(t *testing.T) {
			queued, cancel := context.WithCancel(ctx)
			defer cancel()
			result := make(chan error, 1)
			go func() {
				var err error
				switch operation {
				case "observe":
					_, err = a.Observe(queued, "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
				case "candidate":
					scope, scopeErr := a.nativeScope(queued, "w", hold.HoldID, "")
					if scopeErr != nil {
						result <- scopeErr
						return
					}
					_, err = scope.readFacts(queued, false, providers.CaptureOptions{})
				case "input":
					_, err = a.Input(queued, "w", hold.HoldID, "", "queued-input", "tap", map[string]any{"selector": map[string]any{"id": "login"}}, observation.ObsID)
				}
				result <- err
			}()
			cancel()
			select {
			case err := <-result:
				if !errors.Is(err, context.Canceled) {
					t.Fatal("queued cancellation lost", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("cancellation waited for the blocked native capture")
			}
		})
	}
	if blocked.calls.Load() != 1 {
		t.Fatal("a concurrent reader reached the provider", blocked.calls.Load())
	}
	var input contracts.NativeInput
	if _, err := a.Store.Get(ctx, "input", "queued-input", &input); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("cancelled queued input was admitted", input, err)
	}
	release()
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	if _, err := a.Observe(ctx, "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true}); err != nil {
		t.Fatal("lane did not reopen", err)
	}
}

func TestNativeTurnDoesNotBlockAnotherDeviceOrStop(t *testing.T) {
	a, _, hold := setup(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	release, err := a.nativeTurn(ctx, hold.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	other, err := a.nativeTurn(ctx, "another-device")
	if err != nil {
		t.Fatal("unrelated device queued", err)
	}
	other()
	d, err := a.Device(ctx, hold.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Stop(ctx, "w", d); err != nil {
		t.Fatal("stop waited for native UI work", err)
	}
}
