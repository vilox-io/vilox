package main

import (
	"context"
	"dev.vilox/engine/internal/runtimecontrol"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"runtime"
)

func webCommand(root, socket string, args []string) int {
	if len(args) != 1 || args[0] != "open" {
		fmt.Fprintln(os.Stderr, "vilox web open")
		return 64
	}
	launch, err := runtimecontrol.NewLaunch(root, socket)
	if err != nil {
		writeCLIError(os.Stderr, err)
		return 69
	}
	ctx, cancel := runtimecontrol.StartupContext(context.Background())
	defer cancel()
	status, err := launch.EnsureStarted(ctx)
	if err != nil {
		writeCLIError(os.Stderr, err)
		return 69
	}
	target, err := url.Parse(status.WebURL)
	if err != nil || target.Scheme != "http" || target.User != nil || target.RawQuery != "" || target.Fragment != "" || net.ParseIP(target.Hostname()) == nil || !net.ParseIP(target.Hostname()).IsLoopback() || target.Port() == "" {
		fmt.Fprintln(os.Stderr, "RUNTIME_WEB_ENDPOINT_UNAVAILABLE")
		return 69
	}
	if err = launchBrowser(ctx, target.String()); err != nil {
		fmt.Fprintln(os.Stderr, "RUNTIME_BROWSER_OPEN_FAILED")
		return 69
	}
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"webURL": target.String(), "runtimeId": status.RuntimeID, "storeId": status.StoreID})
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
