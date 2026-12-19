package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/vilox-io/vilox/engine/internal/client"
	"github.com/vilox-io/vilox/engine/internal/runtimecontrol"
)

func connectEngineContext(ctx context.Context, root, socket string, stateExplicit, start bool) (*client.Client, error) {
	launch, err := runtimecontrol.NewLaunch(root, socket)
	if err != nil {
		return nil, err
	}
	launch.StateExplicit = stateExplicit
	startup, cancel := runtimecontrol.StartupContext(ctx)
	defer cancel()
	c, err := runtimecontrol.Connect(startup, launch, start)
	if err != nil && ctx.Err() != nil {
		return nil, errors.Join(err, ctx.Err())
	}
	return c, err
}

func engineCommand(root, socket string, stateExplicit bool, args []string) int {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(os.Stdout, "vilox engine install --runtime DIR | start [--runtime DIR] [--if-needed] | status | stop [--drain] [--wait]")
		return 0
	}
	for _, arg := range args[1:] {
		if arg == "--help" || arg == "-h" {
			fmt.Fprintln(os.Stdout, "vilox engine install --runtime DIR | start [--runtime DIR] [--if-needed] | status | stop [--drain] [--wait]")
			return 0
		}
	}
	l, err := runtimecontrol.NewLaunch(root, socket)
	if err != nil {
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}
	l.StateExplicit = stateExplicit
	paths := l.Paths
	operation, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var result any
	switch args[0] {
	case "install":
		flags := flag.NewFlagSet("engine install", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		runtime := flags.String("runtime", "", "verified payload directory to publish")
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || *runtime == "" {
			return usageError("vilox engine install --runtime DIR")
		}
		// One bounded budget covers the payload copy. A different build cannot
		// be published while an Engine owns the state directory.
		budget, cancelInstall := context.WithTimeout(operation, 5*time.Minute)
		defer cancelInstall()
		result, err = paths.Install(budget, *runtime)
	case "start":
		flags := flag.NewFlagSet("engine start", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		runtime := flags.String("runtime", "", "verified payload directory to install/reuse")
		ifNeeded := flags.Bool("if-needed", false, "bootstrap or reuse without overriding an explicit stop")
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 {
			return usageError("vilox engine start [--runtime DIR] [--if-needed]")
		}
		if *runtime != "" {
			budget, cancelStart := context.WithTimeout(operation, 5*time.Minute)
			defer cancelStart()
			if _, err = paths.Install(budget, *runtime); err != nil {
				break
			}
		}
		l, err = runtimecontrol.NewLaunch(root, socket)
		if err == nil {
			l.StateExplicit = stateExplicit
			if *ifNeeded {
				result, err = l.EnsureStarted(operation)
			} else {
				result, err = l.Start(operation)
			}
		}
	case "status":
		if len(args) != 1 {
			return usageError("vilox engine status")
		}
		var status runtimecontrol.Status
		status, err = l.ReadStatus(operation)
		if err == nil {
			err = l.ValidateStateTarget(status)
		}
		if err == nil {
			result = status
		}
	case "stop":
		flags := flag.NewFlagSet("engine stop", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		drain := flags.Bool("drain", false, "finish authorized Engine work before exiting")
		wait := flags.Bool("wait", false, "wait for the Engine process to release the state directory")
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 {
			return usageError("vilox engine stop [--drain] [--wait]")
		}
		var status runtimecontrol.Status
		status, err = l.ReadStatus(operation)
		if err != nil {
			break
		}
		if status.Phase == "stopped" {
			result = status
			break
		}
		var c *client.Client
		c, err = runtimecontrol.Connect(operation, l, false)
		if err != nil {
			break
		}
		result, err = c.Call(operation, "engine.stop", "", map[string]any{"drain": *drain})
		if err != nil || !*wait {
			break
		}
		waitCtx, cancelWait := context.WithTimeout(operation, 3*time.Minute)
		defer cancelWait()
		if l.ExplicitSocket() {
			// An explicit socket belongs to its own instance, whose runtime
			// root may differ from the one this CLI resolves; waiting on
			// paths.Lock could sleep on an unrelated engine's lock. The exact
			// confirmation is the process that accepted the stop: the receipt
			// names its PID, and it no longer answers because its socket is
			// removed before exit. The closing receipt stays the result —
			// dialing the removed socket again would only fail.
			var receipt struct {
				PID int `json:"pid"`
			}
			raw, ok := result.(json.RawMessage)
			if !ok || json.Unmarshal(raw, &receipt) != nil || receipt.PID <= 0 {
				err = errors.New("RUNTIME_STOP_RECEIPT_INVALID: engine.stop returned no process identity to confirm")
				break
			}
			err = waitProcessExit(waitCtx, receipt.PID)
			break
		}
		// The engine lock is released by the OS when the process exits; it is
		// the liveness fact, so no polling of the status record is needed.
		lock, lockErr := paths.Lock(waitCtx, "engine", true)
		if lockErr != nil {
			err = lockErr
			break
		}
		lock.Close()
		result, err = l.ReadStatus(waitCtx)
	default:
		return usageError("vilox engine install --runtime DIR | start [--runtime DIR] [--if-needed] | status | stop [--drain] [--wait]")
	}
	if err != nil {
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}
	if raw, ok := result.(json.RawMessage); ok {
		fmt.Println(string(raw))
	} else {
		_ = json.NewEncoder(os.Stdout).Encode(result)
	}
	return 0
}

func usageError(usage string) int {
	writeCLIError(os.Stderr, errors.New("INVALID_REQUEST: "+usage))
	return 64
}

// localEngineCommand names the Engine lifecycle commands that must be
// answered from the state directory instead of auto-starting an Engine.
func localEngineCommand(name string) bool {
	switch name {
	case "install", "start", "status", "stop":
		return true
	}
	return false
}
