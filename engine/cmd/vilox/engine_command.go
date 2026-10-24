package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/payload"
	"dev.vilox/engine/internal/runtimecontrol"
)

func connectEngine(root, socket string, start bool) (*client.Client, error) {
	launch, err := runtimecontrol.NewLaunch(root, socket)
	if err != nil {
		return nil, err
	}
	ctx, cancel := runtimecontrol.StartupContext(context.Background())
	defer cancel()
	return connectEngineLaunch(ctx, launch, start)
}

func connectEngineLaunch(ctx context.Context, launch runtimecontrol.Launch, start bool) (*client.Client, error) {
	var status runtimecontrol.Status
	var err error
	if start {
		status, err = launch.EnsureStarted(ctx)
	} else {
		status, err = launch.ReadStatus(ctx)
	}
	if err != nil {
		// Connecting does not reopen admission. A verified live instance still
		// owns its resources while closing; the server decides which RPCs enter.
		if !start || err.Error() != "ENGINE_CLOSING" || status.Phase != "closing" && status.Phase != "needs_attention" {
			return nil, err
		}
		// EnsureStarted returns before checking the active payload in this phase.
		manifestPath := launch.Payload
		if manifestPath == "" && launch.Binary == "" {
			var installed runtimecontrol.Installed
			if err = launch.Paths.Read("active", &installed); err == nil {
				manifestPath = installed.Manifest
			} else if !os.IsNotExist(err) {
				return nil, err
			}
		}
		if manifestPath != "" {
			manifest, err := payload.Load(manifestPath)
			if err != nil {
				return nil, err
			}
			if manifest.InstallationID == "" || manifest.InstallationID != status.PayloadID {
				return nil, errors.New("RUNTIME_PAYLOAD_CONFLICT")
			}
		}
	}
	if status.Phase == "stopped" {
		return nil, errors.New("ENGINE_STOPPED")
	}
	if status.Phase != "ready" && status.Phase != "closing" && status.Phase != "needs_attention" {
		return nil, errors.New("ENGINE_CLOSING")
	}
	var record runtimecontrol.Instance
	if err := launch.Paths.Read("instance", &record); err != nil {
		return nil, err
	}
	if record.RuntimeID != status.RuntimeID || record.StoreID != status.StoreID || record.StateRoot != status.StateRoot || record.Socket != status.Socket || record.OperatorSocket != status.OperatorSocket || record.PID != status.PID || record.PayloadID != status.PayloadID || record.ProtocolVersion != status.ProtocolVersion || record.SchemaHash != status.SchemaHash {
		return nil, errors.New("RUNTIME_IDENTITY_MISMATCH")
	}
	if launch.Socket != "" && launch.Socket != status.Socket {
		return nil, errors.New("RUNTIME_SOCKET_CONFLICT")
	}
	c := client.New(status.OperatorSocket, "")
	c.RestrictedSocket = status.Socket
	return c, nil
}

func engineCommand(root, socket string, args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "vilox engine install --runtime DIR | start [--runtime DIR] | recover --runtime-id ID [--runtime DIR] | status | stop [--drain] [--wait]")
		return 64
	}
	paths, err := runtimecontrol.DefaultPaths()
	if err != nil {
		writeCLIError(os.Stderr, err)
		return 69
	}
	l := runtimecontrol.Launch{Paths: paths, State: root, Socket: socket}
	operation, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := runtimecontrol.StartupContext(operation)
	defer cancel()
	var result any
	switch args[0] {
	case "install":
		flags := flag.NewFlagSet("engine install", flag.ContinueOnError)
		runtime := flags.String("runtime", "", "verified payload directory to install without starting")
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || *runtime == "" {
			return 64
		}
		result, err = paths.Install(operation, *runtime)
	case "start":
		flags := flag.NewFlagSet("engine start", flag.ContinueOnError)
		runtime := flags.String("runtime", "", "verified payload directory to install/reuse")
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 {
			return 64
		}
		if *runtime != "" {
			if _, err = paths.Install(operation, *runtime); err != nil {
				break
			}
		}
		l, err = runtimecontrol.NewLaunch(root, socket)
		if err == nil {
			result, err = l.EnsureStarted(operation)
		}
	case "status":
		if len(args) != 1 {
			return 64
		}
		result, err = l.ReadStatus(ctx)
	case "recover":
		flags := flag.NewFlagSet("engine recover", flag.ContinueOnError)
		expected := flags.String("runtime-id", "", "exact exited Engine instance to recover in the same state directory")
		runtime := flags.String("runtime", "", "candidate runtime to install for this recovery")
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || *expected == "" {
			return 64
		}
		l, err = runtimecontrol.NewLaunch(root, socket)
		if err == nil {
			result, err = l.Recover(operation, *expected, *runtime)
		}
	case "stop":
		flags := flag.NewFlagSet("engine stop", flag.ContinueOnError)
		drain := flags.Bool("drain", false, "close authorized Engine work normally")
		wait := flags.Bool("wait", false, "wait for this instance to exit")
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 {
			return 64
		}
		var status runtimecontrol.Status
		status, err = l.ReadStatus(ctx)
		if err != nil {
			break
		}
		if status.Phase == "stopped" {
			result = status
			break
		}
		result, err = client.New(status.OperatorSocket, "").Call(ctx, "engine.stop", "", map[string]any{"expectedRuntimeId": status.RuntimeID, "drain": *drain})
		if err != nil || !*wait {
			break
		}
		waitCtx, stop := context.WithTimeout(operation, 3*time.Minute)
		defer stop()
		for waitCtx.Err() == nil {
			next, readErr := l.ReadStatus(waitCtx)
			if readErr == nil {
				if next.RuntimeID != status.RuntimeID {
					err = errors.New("RUNTIME_ID_MISMATCH")
					break
				}
				result = next
				if next.Phase == "stopped" {
					break
				}
				if next.Phase == "needs_attention" || next.Phase == "interrupted" {
					err = errors.New("RESOURCE_CLOSURE_REQUIRED")
					break
				}
			}
			timer := time.NewTimer(100 * time.Millisecond)
			select {
			case <-waitCtx.Done():
			case <-timer.C:
			}
			timer.Stop()
		}
		if waitCtx.Err() != nil {
			err = errors.New("RUNTIME_EXIT_UNCONFIRMED")
		}
	default:
		return 64
	}
	if err != nil {
		writeCLIError(os.Stderr, err)
		return 69
	}
	if raw, ok := result.(json.RawMessage); ok {
		fmt.Println(string(raw))
	} else {
		_ = json.NewEncoder(os.Stdout).Encode(result)
	}
	return 0
}
