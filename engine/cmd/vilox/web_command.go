package main

import (
	"context"
	"github.com/vilox-io/vilox/engine/internal/runtimecontrol"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"os/exec"
	"runtime"
)

func webCommand(root, socket string, stateExplicit bool, args []string) int {
	if len(args) != 1 || args[0] != "open" {
		return usageError("vilox web open")
	}
	launch, err := runtimecontrol.NewLaunch(root, socket)
	if err != nil {
		writeCLIError(os.Stderr, err)
		return 69
	}
	launch.StateExplicit = stateExplicit
	ctx, cancel := runtimecontrol.StartupContext(context.Background())
	defer cancel()
	status, err := launch.EnsureStarted(ctx)
	if err != nil {
		writeCLIError(os.Stderr, err)
		return 69
	}
	target, err := url.Parse(status.WebURL)
	if err != nil || target.Scheme != "http" || target.User != nil || target.RawQuery != "" || target.Fragment != "" || net.ParseIP(target.Hostname()) == nil || !net.ParseIP(target.Hostname()).IsLoopback() || target.Port() == "" {
		writeCLIError(os.Stderr, errors.New("RUNTIME_WEB_ENDPOINT_UNAVAILABLE"))
		return 69
	}
	if err = launchBrowser(ctx, target.String()); err != nil {
		writeCLIError(os.Stderr, errors.New("RUNTIME_BROWSER_OPEN_FAILED"))
		return 69
	}
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"webURL": target.String(), "runtimeId": status.RuntimeID})
	return 0
}

func launchBrowser(ctx context.Context, target string) error {
	program := "xdg-open"
	if runtime.GOOS == "darwin" {
		program = "/usr/bin/open"
	} else if runtime.GOOS == "windows" {
		return exec.CommandContext(ctx, "rundll32", "url.dll,FileProtocolHandler", target).Run()
	}
	return exec.CommandContext(ctx, program, target).Run()
}
