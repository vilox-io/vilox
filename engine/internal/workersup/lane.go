package workersup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/processgroup"
	"dev.vilox/engine/internal/store"
)

var ErrWorkerSupervisorClosed = errors.New("WORKER_SUPERVISOR_CLOSED")

type laneSlot struct {
	guard  chan struct{}
	worker *workerLane
}

type workerLane struct {
	cmd       *exec.Cmd
	control   *os.File
	responses chan map[string]any
	faults    chan error
	done      chan struct{}
	waited    chan struct{}
	stopOnce  sync.Once
	err       error
	groupErr  error
}

func (s *Supervisor) runtimePaths() (string, string, error) {
	bootstrap, err := filepath.Abs(s.Bootstrap)
	if err != nil || s.Bootstrap == "" {
		return "", "", errors.New("RUNTIME_BOOTSTRAP_UNAVAILABLE")
	}
	node, err := exec.LookPath(s.Node)
	if err == nil {
		node, err = filepath.Abs(node)
	}
	if err != nil {
		return "", "", errors.New("NODE_RUNTIME_UNAVAILABLE")
	}
	return node, bootstrap, nil
}

func (s *Supervisor) lane(ctx context.Context, deviceID string) (*laneSlot, func(), error) {
	s.poolMu.Lock()
	if s.poolClosed {
		s.poolMu.Unlock()
		return nil, nil, ErrWorkerSupervisorClosed
	}
	if s.lanes == nil {
		s.lanes = map[string]*laneSlot{}
	}
	slot := s.lanes[deviceID]
	if slot == nil {
		slot = &laneSlot{guard: make(chan struct{}, 1)}
		s.lanes[deviceID] = slot
	}
	s.poolMu.Unlock()
	select {
	case slot.guard <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	release := func() { <-slot.guard }
	s.poolMu.Lock()
	closed := s.poolClosed
	s.poolMu.Unlock()
	if closed {
		release()
		return nil, nil, ErrWorkerSupervisorClosed
	}
	if err := ctx.Err(); err != nil {
		release()
		return nil, nil, err
	}
	return slot, release, nil
}

func (s *Supervisor) startLane(ctx context.Context, deviceID string) (*workerLane, error) {
	if err := s.recovery.check(ctx, s.Store); err != nil {
		return nil, err
	}
	release, err := s.admission.acquire(ctx, false)
	if err != nil {
		return nil, err
	}
	started := false
	defer func() {
		if !started {
			release()
		}
	}()
	node, bootstrap, err := s.runtimePaths()
	if err != nil {
		return nil, err
	}
	controlR, controlW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer controlR.Close()
	resultR, resultW, err := os.Pipe()
	if err != nil {
		controlW.Close()
		return nil, err
	}
	defer resultW.Close()
	outputR, outputW, err := os.Pipe()
	if err != nil {
		controlW.Close()
		resultR.Close()
		return nil, err
	}
	defer outputW.Close()
	cmd := exec.Command(node, bootstrap, "lane")
	cmd.Dir = filepath.Dir(bootstrap)
	cmd.Env = workerEnvironment([]string{"VILOX_WORKER_IPC=1"})
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.ExtraFiles = []*os.File{controlR, resultW}
	cmd.Stdout, cmd.Stderr = outputW, outputW
	id := store.ID("worker-lane")
	closure := contracts.ResourceClosure{ResourceID: id, Kind: "worker_process", OwnerScope: "studio", OwnerID: id, DeviceID: deviceID, Critical: true, Status: "pending", Metadata: map[string]any{"operation": "lane", "deviceId": deviceID}}
	if s.Store != nil {
		if err = s.Store.Batch(ctx, []store.Doc{{Kind: "closure", ID: id, Value: closure, CreateOnly: true}}, "worker.start_planned", id, nil); err != nil {
			controlW.Close()
			resultR.Close()
			outputR.Close()
			return nil, err
		}
	}
	startErr := cmd.Start()
	if startErr != nil {
		controlW.Close()
		resultR.Close()
		outputR.Close()
		if s.Store != nil {
			closure, _ = workerRetirementClosure(closure, startErr, nil, nil)
			persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			err = s.Store.Batch(persist, []store.Doc{{Kind: "closure", ID: id, Value: closure}}, "worker.retired", id, nil)
			cancel()
		}
		return nil, errors.Join(errors.New("WORKER_EXECUTION_FAILED"), err)
	}
	started = true
	outputW.Close()
	resultW.Close()
	controlR.Close()
	lane := &workerLane{cmd: cmd, control: controlW, responses: make(chan map[string]any, 1), faults: make(chan error, 1), done: make(chan struct{}), waited: make(chan struct{})}
	outputDone := make(chan error, 1)
	go func() { _, err := io.Copy(io.Discard, outputR); outputDone <- err }()
	resultDone := make(chan error, 1)
	go func() {
		for {
			frame, err := readWorkerFrame(resultR)
			if err != nil {
				if !errors.Is(err, io.EOF) {
					lane.faults <- err
					// Keep the fd's EOF obligation after a protocol failure. A
					// detached descendant retaining this pipe remains unresolved.
					_, err = io.Copy(io.Discard, resultR)
				} else {
					err = nil
				}
				resultDone <- err
				return
			}
			select {
			case lane.responses <- frame:
			default:
				lane.faults <- errors.New("WORKER_INVALID_RESULT")
				_, err := io.Copy(io.Discard, resultR)
				resultDone <- err
				return
			}
		}
	}()
	closure.Metadata["processGroupId"] = cmd.Process.Pid
	if s.Store != nil {
		err = s.Store.Batch(ctx, []store.Doc{{Kind: "closure", ID: id, Value: closure}}, "worker.started", id, nil)
	}
	go func() {
		defer close(lane.done)
		defer controlW.Close()
		defer outputR.Close()
		defer resultR.Close()
		waitErr := cmd.Wait()
		close(lane.waited)
		groupErr := processgroup.Retire(cmd.Process.Pid, cmd.ProcessState)
		_, outputErr := drainWorkerOutput(outputR, outputDone)
		_, resultErr := drainWorkerOutput(resultR, resultDone)
		lane.groupErr = errors.Join(groupErr, outputErr, resultErr)
		lane.err = errors.Join(waitErr, lane.groupErr)
		if s.Store != nil {
			closure, _ = workerRetirementClosure(closure, nil, cmd.ProcessState, lane.groupErr)
			persist, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			writeErr := s.Store.Batch(persist, []store.Doc{{Kind: "closure", ID: id, Value: closure}}, "worker.retired", id, nil)
			cancel()
			lane.groupErr = errors.Join(lane.groupErr, writeErr)
			lane.err = errors.Join(lane.err, writeErr)
		}
		if lane.groupErr == nil {
			release()
		}
	}()
	if err != nil {
		lane.stop()
		<-lane.done
		if lane.groupErr != nil {
			return lane, &workerGroupError{cause: errors.Join(ErrWorkerGroupUnconfirmed, err, lane.err)}
		}
		return lane, errors.Join(err, lane.err)
	}
	return lane, nil
}

func (lane *workerLane) stop() {
	lane.stopOnce.Do(func() {
		select {
		case <-lane.waited:
			return
		default:
		}
		_ = processgroup.Signal(lane.cmd.Process.Pid, syscall.SIGTERM)
		go func() {
			timer := time.NewTimer(250 * time.Millisecond)
			defer timer.Stop()
			select {
			case <-lane.waited:
				return
			case <-timer.C:
				_ = processgroup.Signal(lane.cmd.Process.Pid, syscall.SIGKILL)
			}
		}()
	})
}

func (s *Supervisor) executeLane(ctx context.Context, snapshot, testID, attemptID, deviceID, platform, workspace, token string, debug bool, timeout time.Duration) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	slot, release, err := s.lane(ctx, deviceID)
	if err != nil {
		return nil, workerContextError(ctx, err)
	}
	defer release()
	if slot.worker != nil {
		select {
		case <-slot.worker.done:
			if slot.worker.groupErr != nil {
				return nil, &workerGroupError{cause: errors.Join(ErrWorkerGroupUnconfirmed, slot.worker.groupErr)}
			}
			slot.worker = nil
		default:
		}
	}
	if slot.worker == nil {
		slot.worker, err = s.startLane(ctx, deviceID)
		if err != nil {
			return nil, workerContextError(ctx, err)
		}
	}
	lane := slot.worker
	closure := contracts.ResourceClosure{ResourceID: attemptID + ":worker", Kind: "worker_context", OwnerScope: "attempt", OwnerID: attemptID, DeviceID: deviceID, Critical: true, RequiredForVerdict: true, Status: "pending", Metadata: map[string]any{"processGroupId": lane.cmd.Process.Pid}}
	if s.Store != nil {
		if err = s.Store.Batch(ctx, []store.Doc{{Kind: "closure", ID: closure.ResourceID, Workspace: workspace, Value: closure, CreateOnly: true}}, "worker.context_planned", attemptID, nil); err != nil {
			return nil, err
		}
	}
	request := map[string]any{"type": "attempt", "attemptId": attemptID, "testId": testID, "snapshotPath": snapshot, "deviceId": deviceID, "platform": platform, "debug": debug, "workspaceId": workspace, "token": token, "socket": s.Socket}
	err = writeWorkerFrame(lane.control, request)
	var frame map[string]any
	if err == nil {
		select {
		case frame = <-lane.responses:
		case err = <-lane.faults:
		case <-lane.done:
			err = errors.New("WORKER_CONTEXT_CRASHED")
		case <-ctx.Done():
			_ = writeWorkerFrame(lane.control, map[string]any{"type": "cancel", "attemptId": attemptID})
			err = ctx.Err()
		}
	}
	threadID, validThread := contracts.JSONInteger(frame["threadId"])
	pid, validPID := contracts.JSONInteger(frame["pid"])
	if err == nil && (frame["type"] != "attemptResult" || frame["attemptId"] != attemptID || !validPID || pid != int64(lane.cmd.Process.Pid) || !validThread || threadID <= 0) {
		err = errors.New("WORKER_INVALID_RESULT")
	}
	retire, validRetire := frame["retireLane"].(bool)
	if err == nil && !validRetire {
		err = errors.New("WORKER_INVALID_RESULT")
	}
	// Cancellation wins even if a result and the cancellation became ready
	// together. A canceled attempt never leaves its producer lane reusable.
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil || retire {
		lane.stop()
		<-lane.done
		if lane.groupErr != nil {
			err = &workerGroupError{cause: errors.Join(ErrWorkerGroupUnconfirmed, lane.groupErr, err)}
		}
		if lane.groupErr == nil {
			slot.worker = nil
		}
	}
	closure.Status = "closed"
	closure.ProofRef = fmt.Sprintf("worker-context-retired:%s:%d:%d", attemptID, lane.cmd.Process.Pid, threadID)
	if threadID > 0 {
		closure.Metadata["contextThreadId"] = threadID
	}
	if err != nil || retire {
		if lane.groupErr == nil {
			closure.ProofRef = "worker-group-retired:" + attemptID
		} else {
			closure.Status, closure.ProofRef, closure.Reason = "unresolved", "", ErrWorkerGroupUnconfirmed.Error()
		}
	}
	if s.Store != nil {
		persist, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		writeErr := s.Store.Batch(persist, []store.Doc{{Kind: "closure", ID: closure.ResourceID, Workspace: workspace, Value: closure}}, "worker.context_retired", attemptID, nil)
		stop()
		if writeErr != nil {
			// Unpublished cleanup cannot be followed by another context on this
			// lane. Close its process even though the isolate already exited.
			lane.stop()
			<-lane.done
			err = errors.Join(err, writeErr)
			if lane.groupErr == nil {
				slot.worker = nil
			}
		}
	}
	result, _ := frame["result"].(map[string]any)
	if err == nil {
		if code, _ := frame["error"].(string); code != "" {
			author, envelopeErr := authorEnvelope(frame, "registration")
			if envelopeErr != nil {
				err = envelopeErr
			} else if author != nil && author.Phase == "registration" && code == author.Code {
				err = author
			} else {
				err = errors.New(code)
			}
		}
	}
	return result, workerContextError(ctx, err)
}

func workerContextError(ctx context.Context, err error) error {
	if errors.Is(err, ErrWorkerGroupUnconfirmed) {
		return err
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return ErrWorkerTimedOut
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return context.Canceled
	}
	return err
}

// Close joins every owned lane and its process-group retirement. Engine calls
// this after canceling/joining runs, before checking persistent closure sources.
func (s *Supervisor) Close(ctx context.Context) error {
	s.poolMu.Lock()
	s.poolClosed = true
	slots := make([]*laneSlot, 0, len(s.lanes))
	for _, slot := range s.lanes {
		slots = append(slots, slot)
	}
	s.poolMu.Unlock()
	var result error
	for _, slot := range slots {
		select {
		case slot.guard <- struct{}{}:
		case <-ctx.Done():
			return errors.Join(result, ctx.Err())
		}
		lane := slot.worker
		if lane != nil {
			lane.stop()
			select {
			case <-lane.done:
				result = errors.Join(result, lane.groupErr)
			case <-ctx.Done():
				<-slot.guard
				return errors.Join(result, ctx.Err())
			}
		}
		<-slot.guard
	}
	return result
}

// CleanupAttempt removes only disposable execution files. Call only after the
// orchestrator has sealed the attempt and no context can still read the files.
func (s *Supervisor) CleanupAttempt(attemptID string) error {
	if attemptID == "" || filepath.Base(attemptID) != attemptID || attemptID == "." || attemptID == ".." {
		return errors.New("INVALID_ATTEMPT_ID")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var attempt contracts.Attempt
	if _, err := s.Store.Get(ctx, "attempt", attemptID, &attempt); err != nil {
		return err
	}
	if attempt.SealedAt == "" {
		return errors.New("ATTEMPT_NOT_SEALED")
	}
	var closure contracts.ResourceClosure
	_, err := s.Store.Get(ctx, "closure", attemptID+":worker", &closure)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if err == nil && (closure.Kind != "worker_context" || closure.OwnerScope != "attempt" || closure.OwnerID != attemptID || !workerClosureRetired(closure)) {
		return ErrWorkerGroupUnconfirmed
	}
	return os.RemoveAll(filepath.Join(s.Store.Root, "attempt-workers", attemptID))
}
