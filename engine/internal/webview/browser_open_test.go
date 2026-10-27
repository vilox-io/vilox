package webview

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type browserOpenAdapter func(context.Context, contracts.Device, string, Options, Resources) (Browser, error)

func (open browserOpenAdapter) Open(ctx context.Context, device contracts.Device, app string, options Options, resources Resources) (Browser, error) {
	return open(ctx, device, app, options, resources)
}

type browserWaitContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (ctx *browserWaitContext) Done() <-chan struct{} {
	ctx.once.Do(func() { close(ctx.waiting) })
	return ctx.Context.Done()
}

func TestBrowserSetupAndRetirementAreIsolatedByScope(t *testing.T) {
	for _, boundary := range []string{"device", "attempt"} {
		t.Run(boundary, func(t *testing.T) {
			m, db, first, d1, obs1, browser1 := managerFixture(t)
			first = registerWebAttempt(t, m, first, d1, "first")
			d2, obs2, second := d1, obs1, first
			d2.DeviceID, d2.HoldID = "second-device", "second-hold"
			second.HoldID = d2.HoldID
			obs2.DeviceID, obs2.HoldID = d2.DeviceID, d2.HoldID
			for _, doc := range []store.Doc{
				{Kind: "device", ID: d2.DeviceID, Value: d2},
				{Kind: "hold", ID: d2.HoldID, Workspace: second.WorkspaceID, Value: contracts.Hold{HoldID: d2.HoldID, DeviceID: d2.DeviceID, OwnerID: second.OwnerID, State: "active"}},
			} {
				if err := db.Put(context.Background(), doc.Kind, doc.ID, doc.Workspace, doc.Value); err != nil {
					t.Fatal(err)
				}
			}
			second = registerWebAttempt(t, m, second, d2, "second")
			browser2 := &browserDouble{page: &protocolDouble{}, owner: browser1.owner}
			entered, release := make(chan struct{}), make(chan struct{})
			var releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(release) }) }
			t.Cleanup(unblock)
			var firstOpens atomic.Int32
			m.adapters[d1.Platform] = browserOpenAdapter(func(ctx context.Context, device contracts.Device, _ string, _ Options, _ Resources) (Browser, error) {
				if device.DeviceID == d1.DeviceID {
					if firstOpens.Add(1) == 1 {
						close(entered)
					}
					select {
					case <-ctx.Done():
						return nil, ctx.Err()
					case <-release:
					}
					return browser1, nil
				}
				return browser2, nil
			})
			firstDone := make(chan error, 1)
			go func() { _, err := m.Targets(context.Background(), first, d1, obs1); firstDone <- err }()
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				t.Fatal("first platform setup did not start")
			}
			// Another caller for the same browser waits cancellably and must not
			// create a second forward while the original setup is in progress.
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			waiting := &browserWaitContext{Context: ctx, waiting: make(chan struct{})}
			waiter := make(chan error, 1)
			go func() { _, err := m.browser(waiting, first, d1, false); waiter <- err }()
			select {
			case <-waiting.waiting:
			case <-time.After(2 * time.Second):
				t.Fatal("same-scope caller did not wait for the existing setup")
			}
			cancel()
			select {
			case err := <-waiter:
				if !errors.Is(err, context.Canceled) || firstOpens.Load() != 1 {
					t.Fatal("same-scope setup ignored cancellation or duplicated its producer", err, firstOpens.Load())
				}
			case <-time.After(2 * time.Second):
				t.Fatal("same-scope setup waiter could not cancel")
			}
			independent := make(chan error, 1)
			go func() {
				if _, err := m.Targets(context.Background(), second, d2, obs2); err != nil {
					independent <- err
					return
				}
				if boundary == "attempt" {
					independent <- m.CloseAttempt(context.Background(), second.WorkspaceID, second.AttemptID)
				} else {
					_, err := m.CloseDeviceOwner(context.Background(), second.WorkspaceID, second.OwnerID, d2.DeviceID)
					independent <- err
				}
			}()
			select {
			case err := <-independent:
				if err != nil || !browser2.closed {
					t.Fatal("independent browser did not open and retire", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("another device's blocked setup stalled this scope")
			}
			// Closing the original scope may cancel its wait, but may not report
			// success while an adapter can still return a live browser.
			cancelled, stop := context.WithCancel(context.Background())
			stop()
			closeFirst := func(ctx context.Context) error {
				if boundary == "attempt" {
					return m.CloseAttempt(ctx, first.WorkspaceID, first.AttemptID)
				}
				_, err := m.CloseDeviceOwner(ctx, first.WorkspaceID, first.OwnerID, d1.DeviceID)
				return err
			}
			if err := closeFirst(cancelled); !errors.Is(err, context.Canceled) {
				t.Fatal("pending setup was reported closed", err)
			}
			unblock()
			select {
			case err := <-firstDone:
				if err == nil {
					t.Fatal("a read was published after its scope closed")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("released platform setup did not finish")
			}
			if err := closeFirst(context.Background()); err != nil || !browser1.closed || browser1.closeCount != 1 {
				t.Fatal("original setup was not retired exactly once", err, browser1.closeCount)
			}
			m.mu.Lock()
			pending := len(m.openings)
			m.mu.Unlock()
			if pending != 0 {
				t.Fatal("completed setup remained registered", pending)
			}
		})
	}
}
