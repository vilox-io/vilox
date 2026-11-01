package authority

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"modernc.org/sqlite"
)

// Hook the isolated database's writer connection, not production code or a
// process-global driver registry. A commit hook cancels after database/sql has
// committed to calling the driver; returning zero lets that commit succeed.
func admissionWriteHook(t *testing.T, a *Authority, event string, atCommit, abortCommit bool, cancel context.CancelFunc) *atomic.Bool {
	t.Helper()
	fired, armed := new(atomic.Bool), new(atomic.Bool)
	connection, err := a.Store.DB.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	err = connection.Raw(func(raw any) error {
		hooks, ok := raw.(sqlite.HookRegisterer)
		if !ok {
			return fmt.Errorf("SQLite connection has no transaction hooks")
		}
		fire := func() {
			if fired.CompareAndSwap(false, true) && cancel != nil {
				cancel()
			}
		}
		hooks.RegisterPreUpdateHook(func(data sqlite.SQLitePreUpdateData) {
			if data.TableName != "events" {
				return
			}
			row := make([]any, data.Count())
			if err := data.New(row...); err != nil {
				t.Error(err)
				return
			}
			if row[2] != event || fired.Load() {
				return
			}
			if atCommit {
				armed.Store(true)
			} else {
				fire()
			}
		})
		hooks.RegisterCommitHook(func() int32 {
			if armed.Swap(false) && !fired.Load() {
				fire()
				if abortCommit {
					return 1
				}
			}
			return 0
		})
		return nil
	})
	connection.Close()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		connection, err := a.Store.DB.Conn(context.Background())
		if err != nil {
			t.Error(err)
			return
		}
		defer connection.Close()
		if err := connection.Raw(func(raw any) error {
			hooks := raw.(sqlite.HookRegisterer)
			hooks.RegisterPreUpdateHook(nil)
			hooks.RegisterCommitHook(nil)
			return nil
		}); err != nil {
			t.Error(err)
		}
	})
	return fired
}

func TestCancelledAdmissionDoesNotPoisonAnotherDevice(t *testing.T) {
	for _, event := range []string{"input.updated", "input.dispatching"} {
		for _, atCommit := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/commit=%t", event, atCommit), func(t *testing.T) {
				a, p, devices := monitoringSetup(t)
				first, err := a.Acquire(context.Background(), "w", devices[0].DeviceID, "first", "manual")
				if err != nil {
					t.Fatal(err)
				}
				other, err := a.Acquire(context.Background(), "w", devices[1].DeviceID, "other", "manual")
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				fired := admissionWriteHook(t, a, event, atCommit, false, cancel)
				params := map[string]any{"app": "dev.vilox.fixture"}
				input, err := a.Input(ctx, "w", first.HoldID, "", "cancel-admission", "launch", params, "")
				if !fired.Load() || !errors.Is(err, context.Canceled) || input.Settlement != "not_sent" {
					t.Fatal("cancelled admission lost its no-dispatch result", fired.Load(), input, err)
				}
				if a.poisoned.Load() || a.Store.DispatchError() != nil || len(p.Devices[first.DeviceID].Commands()) != 0 {
					t.Fatal("caller cancellation poisoned storage or entered the provider")
				}
				device := capturedDevice(t, a, context.Background(), first.DeviceID)
				if device.Fenced || device.ActiveInputID != "" {
					t.Fatal("cancelled admission stranded the device", device)
				}
				var retained contracts.NativeInput
				_, readErr := a.Store.Get(context.Background(), "input", input.InputID, &retained)
				if event == "input.updated" && !atCommit {
					if !errors.Is(readErr, store.ErrNotFound) {
						t.Fatal("rolled-back intent was published", retained, readErr)
					}
				} else {
					if readErr != nil || retained.Settlement != "not_sent" {
						t.Fatal("cancelled reservation remained running", retained, readErr)
					}
					if err := contracts.Validate("NativeInput", retained); err != nil {
						t.Fatal("cancelled reservation violated the input contract", err)
					}
					queried, queryErr := a.Input(context.Background(), "w", first.HoldID, "", input.InputID, "launch", params, "")
					if queryErr != nil || queried.Settlement != "not_sent" || len(p.Devices[first.DeviceID].Commands()) != 0 {
						t.Fatal("query replayed a cancelled reservation", queried, queryErr)
					}
				}
				continued, err := a.Input(context.Background(), "w", other.HoldID, "", "unrelated-input", "launch", params, "")
				if err != nil || continued.Settlement != "settled_ok" || len(p.Devices[other.DeviceID].Commands()) != 1 {
					t.Fatal("another device could not continue after cancellation", continued, err)
				}
			})
		}
	}
}

func TestAdmissionStorageFailureStillPoisonsEvenWithCancellation(t *testing.T) {
	for _, event := range []string{"input.updated", "input.dispatching"} {
		for _, concurrentCancel := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/cancel=%t", event, concurrentCancel), func(t *testing.T) {
				a, p, hold := setup(t)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				var injectCancel context.CancelFunc
				if concurrentCancel {
					injectCancel = cancel
				}
				fired := admissionWriteHook(t, a, event, true, true, injectCancel)
				params := map[string]any{"app": "dev.vilox.fixture"}
				if _, err := a.Input(ctx, "w", hold.HoldID, "", "failed-admission", "launch", params, ""); err == nil || !fired.Load() {
					t.Fatal("commit failure was not exercised", err, fired.Load())
				}
				if !a.poisoned.Load() || a.Store.DispatchError() == nil || len(p.Commands()) != 0 {
					t.Fatal("real commit failure was hidden by cancellation")
				}
				if _, err := a.Input(context.Background(), "w", hold.HoldID, "", "after-failure", "launch", params, ""); err == nil || err.Error() != "STUDIO_DURABILITY_UNAVAILABLE" || len(p.Commands()) != 0 {
					t.Fatal("failed storage allowed another external effect", err)
				}
			})
		}
	}
}

func TestCancelledLifecycleAdmissionClosesUnstartedSource(t *testing.T) {
	for _, atCommit := range []bool{false, true} {
		t.Run(fmt.Sprintf("commit=%t", atCommit), func(t *testing.T) {
			a, p, hold, artifact := setupLifecycle(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			fired := admissionWriteHook(t, a, "input.lifecycle_preparing", atCommit, false, cancel)
			params := map[string]any{"app": "dev.vilox.fixture", "artifact": artifact}
			input, err := a.Input(ctx, "w", hold.HoldID, "", "cancel-lifecycle-admission", "install", params, "")
			if !fired.Load() || !errors.Is(err, context.Canceled) || input.Settlement != "not_sent" {
				t.Fatal("lifecycle cancellation lost its no-dispatch result", fired.Load(), input, err)
			}
			if p.prepares != 0 || p.dispatches != 0 || p.inspects != 0 || p.retires != 0 || a.poisoned.Load() || a.Store.DispatchError() != nil {
				t.Fatal("unstarted lifecycle admission touched the external producer")
			}
			source, err := a.nativeLifecycleSource(context.Background(), "w", input)
			if err != nil || source.Phase != "closed" || source.closure().Status != "closed" {
				t.Fatal("cancelled lifecycle reservation leaked its closure", source, err)
			}
			device := capturedDevice(t, a, context.Background(), hold.DeviceID)
			if device.Fenced || device.ActiveInputID != "" {
				t.Fatal("unstarted lifecycle source stranded the device", device)
			}
			continued, err := a.Input(context.Background(), "w", hold.HoldID, "", "after-lifecycle-cancel", "launch", map[string]any{"app": "dev.vilox.fixture"}, "")
			if err != nil || continued.Settlement != "settled_ok" {
				t.Fatal("closed reservation blocked the next input", continued, err)
			}
		})
	}
}
