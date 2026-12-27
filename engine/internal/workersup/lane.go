package workersup

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/vilox-io/vilox-device/processgroup"
)

var ErrWorkerSupervisorClosed = errors.New("WORKER_SUPERVISOR_CLOSED")

type workerLane struct {
	cmd       *exec.Cmd
	control   *os.File
	responses chan map[string]any
	faults    chan error
	done      chan struct{}
	waited    chan struct{}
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

func (s *Supervisor) deviceExecution(ctx context.Context, deviceID string) (func(), error) {
	s.deviceMu.Lock()
	if s.closed {
		s.deviceMu.Unlock()
		return nil, ErrWorkerSupervisorClosed
	}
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
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	release := func() { <-guard }
	s.deviceMu.Lock()
	closed := s.closed
	s.deviceMu.Unlock()
	if closed {
		release()
		return nil, ErrWorkerSupervisorClosed
	}
	if err := ctx.Err(); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

func (s *Supervisor) startLane(values map[string]string) (*workerLane, error) {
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
	// Unblock Node's pending fd 3 read before requesting process exit.
	_ = lane.control.Close()
	select {
	case <-lane.waited:
	default:
		_ = processgroup.Signal(lane.cmd.Process.Pid, syscall.SIGTERM)
		timer := time.NewTimer(250 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-lane.waited:
		case <-timer.C:
			_ = processgroup.Signal(lane.cmd.Process.Pid, syscall.SIGKILL)
		}
	}
	<-lane.done
}

func (s *Supervisor) executeLane(ctx context.Context, d Definition, snapshot, workspaceRoot, testID, attemptID, deviceID, platform, runtimeKind, workspace, appID string, timeout time.Duration) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	releaseDevice, err := s.deviceExecution(ctx, deviceID)
	if err != nil {
		return nil, workerContextError(ctx, err)
	}
	defer releaseDevice()
	// The device slot survives, but JS listeners, timers and process.env belong
	// to this attempt. Join the process before handing the slot to another one.
	lane, err := s.startLane(d.Env)
	if err != nil {
		return nil, workerContextError(ctx, err)
	}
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
	lane.stop()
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

// Close prevents new attempts and waits for the active device slots to drain.
func (s *Supervisor) Close(ctx context.Context) error {
	s.deviceMu.Lock()
	s.closed = true
	guards := s.deviceLane
	s.deviceMu.Unlock()
	for _, guard := range guards {
		select {
		case guard <- struct{}{}:
			<-guard
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}
