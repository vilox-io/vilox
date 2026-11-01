package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func debugFixture(t *testing.T) *Orchestrator {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	o := &Orchestrator{Store: db, Authority: authority.New(db, nil, nil)}
	run := contracts.Run{RunID: "run", WorkspaceID: "w", Debug: true, DeviceIDs: []string{"device-first", "device-second"}, AttemptIDs: []string{"first", "second"}}
	docs := []store.Doc{{Kind: "run", ID: "run", Workspace: "w", Value: run}, {Kind: "attempt", ID: "first", Workspace: "w", Value: contracts.Attempt{AttemptID: "first", RunID: "run", DeviceID: "device-first"}}, {Kind: "attempt", ID: "second", Workspace: "w", Value: contracts.Attempt{AttemptID: "second", RunID: "run", DeviceID: "device-second"}}}
	if err := db.Batch(context.Background(), docs, "test.debug", "", nil); err != nil {
		t.Fatal(err)
	}
	return o
}

type debugResult struct {
	reply contracts.DebugCheckpointReply
	err   error
}

func pausedDebug(t *testing.T, o *Orchestrator, ctx context.Context, attempt string) (<-chan debugResult, contracts.DebugCheckpoint) {
	t.Helper()
	done := make(chan debugResult, 1)
	go func() {
		reply, err := o.DebugCheckpoint(ctx, "w", attempt, map[string]any{"operation": "tap", "params": map[string]any{"inputId": "author-action", "selector": map[string]any{"id": "button"}}})
		done <- debugResult{reply, err}
	}()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for {
		wake := o.Store.Wake()
		status, err := o.DebugStatus(context.Background(), "w", "run")
		if err != nil {
			t.Fatal(err)
		}
		for _, checkpoint := range status.Checkpoints {
			if checkpoint.AttemptID == attempt && checkpoint.Status == "paused" {
				return done, checkpoint
			}
		}
		select {
		case <-wake:
		case result := <-done:
			t.Fatal("checkpoint returned without pausing", result)
		case <-deadline.C:
			t.Fatal("checkpoint never paused")
		}
	}
}
func debugCompletion(t *testing.T, done <-chan debugResult) debugResult {
	t.Helper()
	select {
	case result := <-done:
		return result
	case <-time.After(5 * time.Second):
		t.Fatal("checkpoint did not finish")
		return debugResult{}
	}
}
func TestDebugStepAndContinueBindExactAttemptCheckpoint(t *testing.T) {
	o := debugFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first, a := pausedDebug(t, o, ctx, "first")
	second, b := pausedDebug(t, o, ctx, "second")
	if _, err := o.DebugResume(ctx, "w", "run", "first", b.CheckpointID, "continue"); err == nil {
		t.Fatal("cross-attempt resume accepted")
	}
	if _, err := o.DebugResume(ctx, "other", "run", "first", a.CheckpointID, "step"); err == nil {
		t.Fatal("cross-workspace resume accepted")
	}
	result, err := o.DebugResume(ctx, "w", "run", "first", a.CheckpointID, "step")
	if err != nil || !result.Resumed {
		t.Fatal(result, err)
	}
	if completed := debugCompletion(t, first); completed.err != nil || !completed.reply.Allowed || completed.reply.Mode != "step" {
		t.Fatal(completed)
	}
	again, c := pausedDebug(t, o, ctx, "first")
	if c.CheckpointID == a.CheckpointID {
		t.Fatal("step reused old checkpoint")
	}
	if _, err := o.DebugResume(ctx, "w", "run", "first", a.CheckpointID, "continue"); err == nil {
		t.Fatal("stale checkpoint resumed a new operation")
	}
	if _, err := o.DebugResume(ctx, "w", "run", "first", c.CheckpointID, "continue"); err != nil {
		t.Fatal(err)
	}
	if completed := debugCompletion(t, again); completed.err != nil || completed.reply.Mode != "continue" {
		t.Fatal(completed)
	}
	reply, err := o.DebugCheckpoint(ctx, "w", "first", map[string]any{"operation": "type", "params": map[string]any{"text": "later"}})
	if err != nil || !reply.Allowed || reply.Mode != "continue" || reply.CheckpointID != c.CheckpointID {
		t.Fatal(reply, err)
	}
	select {
	case result := <-second:
		t.Fatal("continue released another attempt", result)
	default:
	}
	o.StopDebugRun("run")
	if completed := debugCompletion(t, second); !errors.Is(completed.err, context.Canceled) || completed.reply.Allowed {
		t.Fatal("stop admitted operation", completed)
	}
}
func TestDebugCancellationAndPersistedStalePauseNeverAdmit(t *testing.T) {
	o := debugFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	done, checkpoint := pausedDebug(t, o, ctx, "first")
	cancel()
	if result := debugCompletion(t, done); !errors.Is(result.err, context.Canceled) || result.reply.Allowed {
		t.Fatal(result)
	}
	if _, err := o.DebugResume(context.Background(), "w", "run", "first", checkpoint.CheckpointID, "continue"); err == nil {
		t.Fatal("cancelled checkpoint resumed")
	}
	checkpoint.Status = "paused"
	if err := o.Store.Put(context.Background(), "debug_checkpoint", "first", "w", checkpoint); err != nil {
		t.Fatal(err)
	}
	restarted := &Orchestrator{Store: o.Store}
	status, err := restarted.DebugStatus(context.Background(), "w", "run")
	if err != nil || status.Checkpoints[0].Status != "unavailable" {
		t.Fatal(status, err)
	}
	if _, err := restarted.DebugResume(context.Background(), "w", "run", "first", checkpoint.CheckpointID, "continue"); err == nil {
		t.Fatal("persisted pause without live gate resumed")
	}
}
func TestDebugResumeWriteFailureLeavesOperationPaused(t *testing.T) {
	o := debugFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done, checkpoint := pausedDebug(t, o, ctx, "first")
	_, err := o.Store.DB.Exec(`CREATE TRIGGER reject_debug_resume BEFORE UPDATE ON docs WHEN NEW.kind='debug_checkpoint' AND json_extract(NEW.body,'$.status')='released' BEGIN SELECT RAISE(ABORT,'debug resume rejected'); END`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.DebugResume(ctx, "w", "run", "first", checkpoint.CheckpointID, "continue"); err == nil {
		t.Fatal("rejected write admitted operation")
	}
	select {
	case result := <-done:
		t.Fatal("operation released before durable decision", result)
	default:
	}
	cancel()
	result := debugCompletion(t, done)
	if result.reply.Allowed {
		t.Fatal(result)
	}
}

func TestDebugCancelDeviceVersusResumeUsesPersistedCancellation(t *testing.T) {
	for iteration := 0; iteration < 12; iteration++ {
		t.Run(fmt.Sprint(iteration), func(t *testing.T) {
			o := debugFixture(t)
			ctx := context.Background()
			run, err := o.Status(ctx, "w", "run")
			if err != nil {
				t.Fatal(err)
			}
			deviceCtx, finish, err := o.deviceExecutionContext(ctx, run, "device-first")
			if err != nil {
				t.Fatal(err)
			}
			defer finish()
			first, checkpoint := pausedDebug(t, o, deviceCtx, "first")
			secondCtx, cancelSecond := context.WithCancel(ctx)
			defer cancelSecond()
			second, _ := pausedDebug(t, o, secondCtx, "second")
			start := make(chan struct{})
			cancelled, resumed := make(chan error, 1), make(chan error, 1)
			go func() { <-start; _, err := o.CancelDevice(ctx, "w", "run", "device-first"); cancelled <- err }()
			go func() {
				<-start
				_, err := o.DebugResume(ctx, "w", "run", "first", checkpoint.CheckpointID, "continue")
				resumed <- err
			}()
			close(start)
			if err := <-cancelled; err != nil {
				t.Fatal(err)
			}
			<-resumed // Either transaction may win; the durable cancellation is final.
			result := debugCompletion(t, first)
			if result.err != nil && result.reply.Allowed {
				t.Fatal(result)
			}
			if deviceCtx.Err() == nil {
				t.Fatal("production device execution was not cancelled")
			}
			fresh, err := o.DebugCheckpoint(ctx, "w", "first", map[string]any{"operation": "tap", "params": map[string]any{}})
			if err == nil || fresh.Allowed {
				t.Fatal("cancelled device admitted a later operation", fresh, err)
			}
			if _, err := o.DebugResume(ctx, "w", "run", "first", checkpoint.CheckpointID, "continue"); err == nil {
				t.Fatal("cancelled device resumed")
			}
			o.debug.mu.Lock()
			_, retained := o.debug.modes[debugAttemptKey{"run", "first"}]
			o.debug.mu.Unlock()
			if retained {
				t.Fatal("cancelled device retained its continue decision")
			}
			select {
			case result := <-second:
				t.Fatal("device cancellation released another device", result)
			default:
			}
			cancelSecond()
			debugCompletion(t, second)
		})
	}
}
