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
		fmt.Fprintln(os.Stderr, "vilox engine install --runtime DIR | start [--runtime DIR] [--if-needed] | status | stop [--drain] [--wait]")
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
	var result any
	switch args[0] {
	case "install":
		flags := flag.NewFlagSet("engine install", flag.ContinueOnError)
		runtime := flags.String("runtime", "", "verified payload directory to install: stop, replace and start")
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || *runtime == "" {
			return 64
		}
		// One bounded budget covers the copy, the drain of the running Engine
		// and the new process's readiness; install never returns before the
		// replacement owns the state directory.
		budget, cancelInstall := context.WithTimeout(operation, 5*time.Minute)
		defer cancelInstall()
		result, err = paths.Install(budget, *runtime)
	case "start":
		flags := flag.NewFlagSet("engine start", flag.ContinueOnError)
		runtime := flags.String("runtime", "", "verified payload directory to install/reuse")
		ifNeeded := flags.Bool("if-needed", false, "bootstrap or reuse without overriding an explicit stop")
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 {
			return 64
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
			if *ifNeeded {
				result, err = l.EnsureStarted(operation)
			} else {
				result, err = l.Start(operation)
			}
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
