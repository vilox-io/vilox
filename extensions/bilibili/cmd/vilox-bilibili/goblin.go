package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"dev.vilox/engine/extensions/bilibili/internal/bilibili/appsdk"
)

type goblinInput struct {
	Device struct {
		DeviceID    string `json:"deviceId"`
		Platform    string `json:"platform"`
		Kind        string `json:"kind"`
		DebugTarget string `json:"debugTarget"`
		AppID       string `json:"appId"`
	} `json:"device"`
	Input struct {
		Tool string         `json:"tool"`
		Args map[string]any `json:"args"`
	} `json:"input"`
}

type goblinRoute struct {
	address string
	close   func() error
}

func callGoblin(ctx context.Context, input goblinInput) (map[string]any, error) {
	if input.Input.Tool == "" {
		return nil, errors.New("GOBLIN_TOOL_REQUIRED")
	}
	route, err := openGoblinRoute(ctx, input.Device.Platform, input.Device.Kind, input.Device.DebugTarget, input.Device.DeviceID)
	if err != nil {
		return nil, err
	}
	defer route.close()
	if err := waitGoblinServer(ctx, route.address); err != nil {
		return nil, err
	}
	client, err := appsdk.Dial(ctx, route.address)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	id := strconv.FormatInt(time.Now().UnixNano(), 10)
	raw, err := client.Invoke(ctx, id+"-invoke", input.Input.Tool, input.Input.Args)
	if err != nil {
		return nil, err
	}
	var result any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&result); err != nil {
		return nil, err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return nil, errors.New("GOBLIN_RESULT_INVALID")
	}
	return map[string]any{"result": result}, nil
}

func openGoblinRoute(ctx context.Context, platform, kind, debugTarget, deviceID string) (goblinRoute, error) {
	target := debugTarget
	if target == "" {
		target = deviceID
	}
	switch platform {
	case "ios":
		if kind == "simulator" {
			return goblinRoute{address: net.JoinHostPort("127.0.0.1", strconv.Itoa(appsdk.DevicePort)), close: func() error { return nil }}, nil
		}
		port, err := freePort()
		if err != nil {
			return goblinRoute{}, err
		}
		command := exec.CommandContext(ctx, goblinTool("iproxy"), "-u", target, "-s", "127.0.0.1", fmt.Sprintf("%d:%d", port, appsdk.DevicePort))
		if err := command.Start(); err != nil {
			return goblinRoute{}, err
		}
		address := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
		return goblinRoute{address: address, close: func() error {
			_ = command.Process.Kill()
			return command.Wait()
		}}, nil
	case "android":
		output, err := exec.CommandContext(ctx, goblinTool("adb"), "-s", target, "forward", "tcp:0", fmt.Sprintf("tcp:%d", appsdk.DevicePort)).Output()
		if err != nil {
			return goblinRoute{}, err
		}
		port := strings.TrimSpace(string(output))
		address := net.JoinHostPort("127.0.0.1", port)
		return goblinRoute{address: address, close: func() error {
			cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			return exec.CommandContext(cleanup, goblinTool("adb"), "-s", target, "forward", "--remove", "tcp:"+port).Run()
		}}, nil
	case "harmony":
		port, err := freePort()
		if err != nil {
			return goblinRoute{}, err
		}
		local := "tcp:" + strconv.Itoa(port)
		remote := "tcp:" + strconv.Itoa(appsdk.DevicePort)
		if output, err := exec.CommandContext(ctx, goblinTool("hdc"), "-t", target, "fport", local, remote).CombinedOutput(); err != nil {
			return goblinRoute{}, fmt.Errorf("hdc fport: %s: %w", strings.TrimSpace(string(output)), err)
		}
		return goblinRoute{address: net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), close: func() error {
			cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			return exec.CommandContext(cleanup, goblinTool("hdc"), "-t", target, "fport", "rm", local, remote).Run()
		}}, nil
	default:
		return goblinRoute{}, fmt.Errorf("GOBLIN_PLATFORM_INVALID: %s", platform)
	}
}

func goblinTool(name string) string {
	if name != "hdc" {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	home, _ := os.UserHomeDir()
	candidates := []string{}
	switch name {
	case "adb":
		for _, root := range []string{os.Getenv("ANDROID_HOME"), os.Getenv("ANDROID_SDK_ROOT"), filepath.Join(home, "Android/sdk"), filepath.Join(home, "Library/Android/sdk")} {
			if root != "" {
				candidates = append(candidates, filepath.Join(root, "platform-tools/adb"))
			}
		}
	case "hdc":
		if root := os.Getenv("HDC_HOME"); root != "" {
			candidates = append(candidates, filepath.Join(root, "hdc"))
		}
		patterns := []string{
			filepath.Join(home, "Android/hamony/Sdk/*/toolchains/hdc"),
			filepath.Join(home, "Library/Huawei/Sdk/openharmony/*/toolchains/hdc"),
			"/Applications/DevEco-Studio.app/Contents/sdk/*/toolchains/hdc",
		}
		for _, pattern := range patterns {
			found, _ := filepath.Glob(pattern)
			candidates = append(candidates, found...)
		}
	case "iproxy":
		candidates = append(candidates, "/opt/homebrew/bin/iproxy", "/usr/local/bin/iproxy")
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			return candidate
		}
	}
	if path, err := exec.LookPath(name); err == nil {
		return path
	}
	return name
}

func freePort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port, nil
}

// waitGoblinServer waits until the in-app GoblinX server completes one full
// JSON-RPC round trip. A TCP connect is not evidence: adb forward accepts the
// local socket before the app process even exists, and the server only starts
// listening several seconds into a cold launch. The probe uses a read-only
// tool; any complete response — result or JSON-RPC error — proves the server
// is up, because an unknown tool is still a structured response. The window
// is bounded and a timeout fails the call instead of degrading silently.
func waitGoblinServer(ctx context.Context, address string) error {
	deadline := time.Now().Add(30 * time.Second)
	var lastErr error
	for {
		probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		client, err := appsdk.Dial(probeCtx, address)
		if err == nil {
			_, err = client.Invoke(probeCtx, "route-probe", "dd.keys", map[string]any{})
			_ = client.Close()
			if err == nil {
				cancel()
				return nil
			}
			var rpcErr *appsdk.RPCError
			if errors.As(err, &rpcErr) {
				// A structured error response is a completed round trip: the
				// server is up even when the probe tool itself is unknown.
				cancel()
				return nil
			}
		}
		cancel()
		lastErr = err
		if time.Now().After(deadline) {
			return fmt.Errorf("GOBLIN_ROUTE_UNAVAILABLE: %w", lastErr)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}
