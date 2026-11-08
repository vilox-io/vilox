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
	"dev.vilox/engine/internal/runtimecontrol"
)

func connectEngineContext(ctx context.Context, root, socket string, start bool) (*client.Client, error) {
	launch, err := runtimecontrol.NewLaunch(root, socket)
	if err != nil {
		return nil, err
	}
	startup, cancel := runtimecontrol.StartupContext(ctx)
	defer cancel()
	c, err := runtimecontrol.Connect(startup, launch, start)
	if err != nil && ctx.Err() != nil {
		return nil, errors.Join(err, ctx.Err())
	}
	return c, err
}

func engineCommand(root, socket string, args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "vilox engine install --runtime DIR | start [--runtime DIR] [--if-needed] | recover --runtime-id ID [--runtime DIR] | status | stop [--drain] [--wait]")
		return 64
	}
	l, err := runtimecontrol.NewLaunch(root, socket)
	if err != nil {
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}
	paths := l.Paths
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
		ifNeeded := flags.Bool("if-needed", false, "bootstrap or reuse without overriding an explicit stop")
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
			if *ifNeeded {
				result, err = l.EnsureStarted(operation)
			} else {
				result, err = l.Start(operation)
			}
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
		var c *client.Client
		c, err = runtimecontrol.Connect(ctx, l, false)
		if err != nil {
			break
		}
		result, err = c.Call(ctx, "engine.stop", "", map[string]any{"expectedRuntimeId": status.RuntimeID, "drain": *drain})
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
		return cliErrorExit(err)
	}
	if raw, ok := result.(json.RawMessage); ok {
		fmt.Println(string(raw))
	} else {
		_ = json.NewEncoder(os.Stdout).Encode(result)
	}
	return 0
}
