package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"syscall"

	productcli "dev.vilox/engine/internal/cli"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/runtimecontrol"
)

func studioTarget(base, page, workspace, device, run string) (string, error) {
	target, err := url.Parse(base)
	if err != nil || target.Scheme != "http" || target.User != nil || target.RawQuery != "" || target.Fragment != "" || net.ParseIP(target.Hostname()) == nil || !net.ParseIP(target.Hostname()).IsLoopback() || target.Port() == "" || (target.Path != "" && target.Path != "/") {
		return "", errors.New("RUNTIME_WEB_ENDPOINT_UNAVAILABLE")
	}
	if page != "inspect" && page != "record" && page != "debug" {
		return "", errors.New("STUDIO_PAGE_INVALID")
	}
	if workspace == "" || (page == "debug" && run == "") || (page != "debug" && device == "") {
		return "", errors.New("STUDIO_TARGET_REQUIRED")
	}
	query := url.Values{"workspaceId": {workspace}}
	if device != "" {
		query.Set("deviceId", device)
	}
	if run != "" {
		query.Set("runId", run)
	}
	return target.String() + "#/" + page + "?" + query.Encode(), nil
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

func validateStudioSelection(ctx context.Context, c productcli.Caller, workspace, device string) error {
	raw, err := c.Call(ctx, "workspace.list", "", map[string]any{})
	if err != nil {
		return err
	}
	var workspaces []contracts.Workspace
	if contracts.DecodeJSON(raw, &workspaces) != nil {
		return errors.New("WORKSPACE_RESPONSE_INVALID")
	}
	found := false
	for _, item := range workspaces {
		if item.WorkspaceID == workspace {
			found = true
			break
		}
	}
	if !found {
		return errors.New("WORKSPACE_NOT_FOUND")
	}
	if device == "" {
		return nil
	}
	raw, err = c.Call(ctx, "device.list", workspace, map[string]any{"refresh": false})
	if err != nil {
		return err
	}
	var devices []contracts.Device
	if contracts.DecodeJSON(raw, &devices) != nil {
		return errors.New("DEVICE_RESPONSE_INVALID")
	}
	for _, item := range devices {
		if item.DeviceID == device {
			return nil
		}
	}
	return errors.New("DEVICE_NOT_FOUND")
}

func openRuntimeStudio(ctx context.Context, root, socket, page, workspace, device, run string) (string, error) {
	launch, err := runtimecontrol.NewLaunch(root, socket)
	if err != nil {
		return "", err
	}
	status, err := launch.ReadStatus(ctx)
	if err != nil {
		return "", err
	}
	target, err := studioTarget(status.WebURL, page, workspace, device, run)
	if err != nil {
		return "", err
	}
	if err = launchBrowser(ctx, target); err != nil {
		return target, fmt.Errorf("RUNTIME_BROWSER_OPEN_FAILED: %w", err)
	}
	return target, nil
}

func studioCommand(root, socket, workspace, page string, args []string) int {
	device := ""
	for i := 0; i < len(args); i++ {
		key, value, assigned := strings.Cut(args[i], "=")
		if key != "--device" || device != "" {
			fmt.Fprintln(os.Stderr, "vilox", page, "--workspace ID --device ID")
			return 64
		}
		if !assigned {
			i++
			if i == len(args) {
				return 64
			}
			value = args[i]
		}
		device = value
	}
	if workspace == "" || device == "" {
		fmt.Fprintln(os.Stderr, "--workspace and --device are required")
		return 64
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	c, err := connectEngineContext(ctx, root, socket, true)
	if err != nil {
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}
	defer c.HTTP.CloseIdleConnections()
	if err = validateStudioSelection(ctx, c, workspace, device); err != nil {
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}
	target, err := openRuntimeStudio(ctx, root, socket, page, workspace, device, "")
	if err != nil {
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}
	if json.NewEncoder(os.Stdout).Encode(map[string]any{"studioURL": target, "workspaceId": workspace, "deviceId": device, "page": page}) != nil {
		return 74
	}
	return 0
}
