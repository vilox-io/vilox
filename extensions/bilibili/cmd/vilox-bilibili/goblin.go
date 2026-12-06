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
	"sort"
	"strconv"
	"strings"
	"time"

	"dev.vilox/engine/extensions/bilibili/internal/bilibili/appsdk"
	"dev.vilox/engine/internal/toolchain"
)

// goblinDeviceInput is the device route one in-app GoblinX call targets.
type goblinDeviceInput struct {
	DeviceID    string `json:"deviceId"`
	Platform    string `json:"platform"`
	Kind        string `json:"kind"`
	DebugTarget string `json:"debugTarget"`
	AppID       string `json:"appId"`
}

// goblinInput is the v2 flat shape: the device route beside the invocation.
type goblinInput struct {
	Device goblinDeviceInput `json:"device"`
	Tool   string            `json:"tool"`
	Args   map[string]any    `json:"args"`
}

func parseGoblinInput(data []byte) (goblinInput, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) != 0 && trimmed[0] == '{' {
		var probe struct {
			Input json.RawMessage `json:"input"`
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		if decoder.Decode(&probe) == nil && len(probe.Input) != 0 && string(probe.Input) != "null" {
			return goblinInput{}, errors.New("GOBLIN_INPUT_MIGRATION_REQUIRED: pass device plus flat tool/args; the nested input object was removed in plugin 1.4.0")
		}
	}
	var input goblinInput
	if err := parse(data, &input); err != nil {
		return goblinInput{}, err
	}
	return input, nil
}

type goblinRoute struct {
	address string
	close   func() error
}

func callGoblin(ctx context.Context, input goblinInput) (map[string]any, error) {
	if input.Tool == "" {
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
	raw, err := client.Invoke(ctx, id+"-invoke", input.Tool, input.Args)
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

// executable resolves a regular executable file, mirroring the Engine's own
// candidate acceptance.
func executable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0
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
		if path, err := toolchain.ManagedADBPath(); err == nil {
			candidates = append(candidates, path)
		}
	case "hdc":
		// hdc is resolved ahead of the generic candidates: it needs the
		// vendor validation and API-version ordering the Engine uses, not
		// first-hit PATH semantics.
		if path, err := resolveHDC(); err == nil {
			return path
		}
		return name
	case "iproxy":
		candidates = append(candidates, "/opt/homebrew/bin/iproxy", "/usr/local/bin/iproxy")
	}
	for _, candidate := range candidates {
		if executable(candidate) {
			return candidate
		}
	}
	if path, err := exec.LookPath(name); err == nil {
		return path
	}
	return name
}

// resolveHDC mirrors the Engine's official hdc discovery: an explicit
// OHOS_BASE_SDK_HOME is authoritative and fails closed; HDC_HOME remains a
// legacy input pointing directly at the directory containing hdc; automatic
// discovery considers the known SDK roots plus the managed toolchain and
// selects the newest valid API version.
func resolveHDC() (string, error) {
	if root := os.Getenv("OHOS_BASE_SDK_HOME"); root != "" {
		return hdcFromSDKRoot(root)
	}
	if root := os.Getenv("HDC_HOME"); root != "" {
		path := filepath.Join(root, "hdc")
		if toolchain.ValidateOpenHarmonyHDC(path) != nil {
			return "", errors.New("OpenHarmony hdc tool unavailable")
		}
		return path, nil
	}
	home, _ := os.UserHomeDir()
	candidates := []string{}
	for _, root := range []string{
		os.Getenv("DEVECO_SDK_HOME"),
		os.Getenv("SDK_HOME"),
		"/Applications/DevEco-Studio.app/Contents/sdk",
		filepath.Join(home, "Library/Huawei/Sdk/openharmony"),
	} {
		if root != "" {
			candidates = append(candidates, hdcSDKCandidates(root)...)
		}
	}
	if path, err := exec.LookPath("hdc"); err == nil {
		candidates = append(candidates, path)
	}
	if path, err := toolchain.ManagedHDCPath(); err == nil {
		candidates = append(candidates, path)
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		return compareVersions(hdcVersion(candidates[i]), hdcVersion(candidates[j])) > 0
	})
	for _, path := range candidates {
		if toolchain.ValidateOpenHarmonyHDC(path) == nil {
			return path, nil
		}
	}
	return "", errors.New("OpenHarmony hdc tool unavailable")
}

func hdcFromSDKRoot(root string) (string, error) {
	candidates := hdcSDKCandidates(root)
	sort.SliceStable(candidates, func(i, j int) bool {
		return compareVersions(hdcVersion(candidates[i]), hdcVersion(candidates[j])) > 0
	})
	for _, path := range candidates {
		if toolchain.ValidateOpenHarmonyHDC(path) == nil {
			return path, nil
		}
	}
	return "", errors.New("OpenHarmony hdc tool unavailable")
}

// hdcSDKCandidates enumerates hdc copies inside one OpenHarmony SDK root.
// DevEco embeds default/openharmony; standalone OpenHarmony SDKs carry
// numeric API-version directories.
func hdcSDKCandidates(root string) []string {
	candidates := []string{}
	for _, layout := range []string{
		filepath.Join(root, "default", "openharmony", "toolchains", "hdc"),
	} {
		candidates = append(candidates, layout)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return candidates
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		candidates = append(candidates, filepath.Join(root, entry.Name(), "toolchains", "hdc"))
	}
	return candidates
}

// hdcVersion extracts the dotted numeric version embedded in the path's API
// directory, or zero for paths without one. It is a lexicographic-free
// ordering key for comparing SDK generations.
func hdcVersion(path string) []int {
	parts := strings.Split(filepath.ToSlash(path), "/")
	for _, part := range parts {
		segments := strings.Split(part, ".")
		if len(segments) < 2 {
			continue
		}
		version := make([]int, 0, len(segments))
		ok := true
		for _, segment := range segments {
			value, err := strconv.Atoi(segment)
			if err != nil {
				ok = false
				break
			}
			version = append(version, value)
		}
		if ok {
			return version
		}
	}
	return []int{0}
}

func compareVersions(a, b []int) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return a[i] - b[i]
		}
	}
	return len(a) - len(b)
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
