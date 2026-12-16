package workersup

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/vilox-io/vilox/engine/internal/processgroup"
)

var ErrWorkerSupervisorClosed = errors.New("WORKER_SUPERVISOR_CLOSED")

type laneSlot struct {
	guard   chan struct{}
	worker  *workerLane
	envHash string
}

type workerLane struct {
	cmd       *exec.Cmd
	control   *os.File
	responses chan map[string]any
	faults    chan error
	done      chan struct{}
	waited    chan struct{}
	stopOnce  sync.Once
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

func (s *Supervisor) lane(ctx context.Context, key string) (*laneSlot, func(), error) {
	s.poolMu.Lock()
	if s.poolClosed {
		s.poolMu.Unlock()
		return nil, nil, ErrWorkerSupervisorClosed
	}
	if s.lanes == nil {
		s.lanes = map[string]*laneSlot{}
	}
	slot := s.lanes[key]
	if slot == nil {
		slot = &laneSlot{guard: make(chan struct{}, 1)}
		s.lanes[key] = slot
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

func (s *Supervisor) deviceExecution(ctx context.Context, deviceID string) (func(), error) {
	s.deviceMu.Lock()
	if s.deviceLane == nil {
		s.deviceLane = map[string]chan struct{}{}
	}
	guard := s.deviceLane[deviceID]
	if guard == nil {
		guard = make(chan struct{}, 1)
		s.deviceLane[deviceID] = guard
	}
	s.deviceMu.Unlock()
	select {
	case guard <- struct{}{}:
		return func() { <-guard }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *Supervisor) startLane(ctx context.Context, values map[string]string) (*workerLane, error) {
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
	cmd.Env = workerEnvironmentWithValues(values, []string{"VILOX_WORKER_IPC=1"})
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.ExtraFiles = []*os.File{controlR, resultW}
	cmd.Stdout, cmd.Stderr = outputW, outputW
	startErr := cmd.Start()
	if startErr != nil {
		controlW.Close()
		resultR.Close()
		outputR.Close()
		return nil, errors.Join(errors.New("WORKER_EXECUTION_FAILED"), startErr)
	}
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
	go func() {
		defer close(lane.done)
		defer controlW.Close()
		defer outputR.Close()
		defer resultR.Close()
		_ = cmd.Wait()
		close(lane.waited)
		_ = drainWorkerOutput(outputR, outputDone)
		_ = drainWorkerOutput(resultR, resultDone)
	}()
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

func (s *Supervisor) executeLane(ctx context.Context, d Definition, snapshot, workspaceRoot, testID, attemptID, deviceID, platform, runtimeKind, workspace, appID string, timeout time.Duration) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	releaseDevice, err := s.deviceExecution(ctx, deviceID)
	if err != nil {
		return nil, workerContextError(ctx, err)
	}
	defer releaseDevice()
	laneKey := deviceID + "\x00" + workspace
	slot, release, err := s.lane(ctx, laneKey)
	if err != nil {
		return nil, workerContextError(ctx, err)
	}
	defer release()
	if slot.worker != nil {
		select {
		case <-slot.worker.done:
			slot.worker = nil
		default:
		}
	}
	if slot.worker != nil && slot.envHash != d.EnvHash {
		slot.worker.stop()
		<-slot.worker.done
		slot.worker = nil
	}
	if slot.worker == nil {
		slot.worker, err = s.startLane(ctx, d.Env)
		slot.envHash = d.EnvHash
		if err != nil {
			slot.envHash = ""
			return nil, workerContextError(ctx, err)
		}
	}
	lane := slot.worker
	deadline, _ := ctx.Deadline()
	request := map[string]any{"deadlineEpochMs": deadline.UnixMilli(), "type": "attempt", "attemptId": attemptID, "testId": testID, "snapshotPath": snapshot, "workspaceRoot": workspaceRoot, "deviceId": deviceID, "platform": platform, "runtimeKind": runtimeKind, "workspaceId": workspace, "appId": appID, "socket": s.Socket}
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
	if err == nil && (frame["type"] != "attemptResult" || frame["attemptId"] != attemptID) {
		err = errors.New("WORKER_INVALID_RESULT")
	}
	// Cancellation wins even if a result and the cancellation became ready
	// together. A canceled attempt never leaves its producer lane reusable.
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		lane.stop()
		<-lane.done
		slot.worker = nil
		slot.envHash = ""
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
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return ErrWorkerTimedOut
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return context.Canceled
	}
	return err
}

// Close joins every owned lane.
func (s *Supervisor) Close(ctx context.Context) error {
	s.poolMu.Lock()
	s.poolClosed = true
	slots := make([]*laneSlot, 0, len(s.lanes))
	for _, slot := range s.lanes {
		slots = append(slots, slot)
	}
	s.poolMu.Unlock()
	for _, slot := range slots {
		select {
		case slot.guard <- struct{}{}:
		case <-ctx.Done():
			return ctx.Err()
		}
		lane := slot.worker
		if lane != nil {
			lane.stop()
			select {
			case <-lane.done:
			case <-ctx.Done():
				<-slot.guard
				return ctx.Err()
			}
		}
		<-slot.guard
	}
	return nil
}
