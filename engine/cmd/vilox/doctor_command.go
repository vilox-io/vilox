package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/vilox-io/vilox-device/providers"
	"github.com/vilox-io/vilox/engine/internal/client"
	"github.com/vilox-io/vilox/engine/internal/extensions"
	"github.com/vilox-io/vilox/engine/internal/hoststorage"
	"github.com/vilox-io/vilox/engine/internal/netplane"
	"github.com/vilox-io/vilox/engine/internal/runtimecontrol"
	"github.com/vilox-io/vilox/engine/internal/toolchain"
)

type doctorCheck struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Detail string `json:"detail"`
	Fix    string `json:"fix"`
}

type doctorDevice struct {
	DeviceID   string `json:"deviceId"`
	Name       string `json:"name"`
	Platform   string `json:"platform"`
	Kind       string `json:"kind"`
	Connection string `json:"connection"`
	State      string `json:"state"`
	Proxy      struct {
		Address string `json:"address"`
		Mode    string `json:"mode"`
		Hint    string `json:"hint"`
	} `json:"proxy"`
	CA struct {
		Status string `json:"status"`
		Basis  string `json:"basis"`
	} `json:"ca"`
}

type doctorDeviceList struct {
	Devices  []doctorDevice `json:"devices"`
	Failures []struct {
		Platform    string `json:"platform"`
		DebugTarget string `json:"debugTarget"`
		Source      string `json:"source"`
		Code        string `json:"code"`
		Message     string `json:"message"`
	} `json:"failures"`
}

var doctorToolFixes = map[string]string{
	"xcrun":  "运行 vilox status --fix 触发 Xcode Command Line Tools 安装",
	"simctl": "运行 vilox status --fix 触发 Xcode Command Line Tools 安装",
	"adb":    "运行 vilox status --fix 自动安装 Android Platform-Tools，或设置 ANDROID_HOME",
	"hdc":    "运行 vilox status --fix 安装受管 OpenHarmony toolchains；若已设置 OHOS_BASE_SDK_HOME，它必须指向含 toolchains/hdc 的 OpenHarmony SDK 根目录",
	"go":     "运行 vilox status --fix 自动安装受管 Go 1.26.0 工具链，或自行安装 Go 1.26.0+",
}

const doctorStatusUsage = "vilox status [--platform android|ios|harmony] [--fix]"

const doctorStatusHelp = doctorStatusUsage + "\n" +
	"  Check local tools, Engine, devices and the Mac system proxy; --platform limits tool checks and device reporting to one platform; --fix installs missing tools in scope: adb, hdc, the managed Go toolchain and Xcode Command Line Tools. Prints JSON."

func statusCommand(root, socket string, args []string) int {
	fix := false
	platform := ""
	platformSet := false
	for index := 0; index < len(args); index++ {
		arg := args[index]
		switch {
		case arg == "--help" || arg == "-h":
			fmt.Fprintln(os.Stdout, doctorStatusHelp)
			return 0
		case arg == "--fix":
			fix = true
		case arg == "--platform":
			if index+1 >= len(args) {
				return usageError(doctorStatusUsage)
			}
			index++
			platform = args[index]
			platformSet = true
		case strings.HasPrefix(arg, "--platform="):
			platform = strings.TrimPrefix(arg, "--platform=")
			platformSet = true
		default:
			return usageError(doctorStatusUsage)
		}
	}
	if platformSet {
		switch platform {
		case "android", "ios", "harmony":
		default:
			return usageError(doctorStatusUsage)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var checks []doctorCheck
	if fix {
		initialTools := doctorToolChecks(ctx, doctorPlatformToolNames(platform))
		fixes := doctorApplyToolFixes(ctx, initialTools)
		checks = doctorChecks(ctx, root, socket, platform)
		checks = append(checks, fixes...)
	} else {
		checks = doctorChecks(ctx, root, socket, platform)
	}
	result := map[string]any{"checks": checks}
	if platform != "" {
		result["platform"] = platform
		for i := range checks {
			checks[i].Fix = strings.ReplaceAll(checks[i].Fix, "vilox status --fix", "vilox status --platform "+platform+" --fix")
		}
	}
	if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
		return 1
	}
	for _, check := range checks {
		if check.Status != "ok" {
			return 1
		}
	}
	return 0
}

func doctorPlatformToolNames(platform string) []string {
	switch platform {
	case "android":
		return []string{"adb"}
	case "ios":
		return []string{"xcrun", "simctl"}
	case "harmony":
		return []string{"hdc"}
	default:
		return []string{"xcrun", "simctl", "adb", "hdc", "go"}
	}
}

func doctorToolChecks(ctx context.Context, names []string) []doctorCheck {
	checks := make([]doctorCheck, 0, len(names))
	for _, name := range names {
		checks = append(checks, doctorToolCheck(ctx, name))
	}
	return checks
}

func doctorApplyToolFixes(ctx context.Context, checks []doctorCheck) []doctorCheck {
	unavailable := map[string]bool{}
	for _, check := range checks {
		unavailable[check.ID] = check.Status != "ok"
	}
	fixes := []doctorCheck{}
	if unavailable["tool.adb"] {
		fmt.Fprintln(os.Stderr, "补齐 Android Platform-Tools")
		path, err := toolchain.EnsureADB(ctx, os.Stderr)
		fixes = append(fixes, doctorFixResult("fix.adb", path, err))
	}
	if unavailable["tool.hdc"] {
		fmt.Fprintln(os.Stderr, "补齐 OpenHarmony toolchains")
		path, err := toolchain.EnsureHDC(ctx, os.Stderr)
		fixes = append(fixes, doctorFixResult("fix.hdc", path, err))
	}
	if unavailable["tool.go"] {
		fmt.Fprintln(os.Stderr, "补齐 Go 工具链")
		path, err := toolchain.EnsureGo(ctx, os.Stderr)
		if err == nil {
			_, err = extensions.ProbeGoToolchain(ctx, path)
		}
		fixes = append(fixes, doctorFixResult("fix.go", path, err))
	}
	if unavailable["tool.xcrun"] || unavailable["tool.simctl"] {
		fmt.Fprintln(os.Stderr, "等待 Xcode Command Line Tools 安装")
		err := toolchain.EnsureXcodeCLT(ctx)
		fixes = append(fixes, doctorFixResult("fix.xcode", "Xcode Command Line Tools 可用", err))
	}
	return fixes
}

func doctorFixResult(id, detail string, err error) doctorCheck {
	if err != nil {
		return doctorCheck{id, "unavailable", "补齐失败：" + err.Error(), "检查网络或系统安装状态后重试 vilox status --fix"}
	}
	return doctorCheck{id, "ok", detail, ""}
}

func doctorChecks(ctx context.Context, root, socket, platform string) []doctorCheck {
	checks := make([]doctorCheck, 0, 8)
	checks = append(checks, doctorToolChecks(ctx, doctorPlatformToolNames(platform))...)
	engineRunning := false
	launch, err := runtimecontrol.NewLaunch(root, socket)
	if err != nil {
		checks = append(checks, doctorCheck{"engine", "unavailable", "无法读取 Engine 状态：" + err.Error(), "检查 state 目录权限"})
	} else {
		statusCtx, cancelStatus := context.WithTimeout(ctx, 10*time.Second)
		status, statusErr := launch.ReadStatus(statusCtx)
		cancelStatus()
		if statusErr != nil || status.Phase != "ready" && status.Phase != "closing" {
			fix := "需要 Engine 的命令会按需启动它；可用 vilox service status 查看登录服务状态"
			if statusErr == nil && status.Phase == "stopped" {
				fix = "Engine 已停止，确认恢复使用后运行 vilox engine start"
			}
			checks = append(checks, doctorCheck{"engine", "needs_setup", "Engine 未运行", fix})
		} else {
			clientCtx, cancelClient := context.WithTimeout(ctx, 10*time.Second)
			c, connectErr := runtimecontrol.Connect(clientCtx, launch, false)
			cancelClient()
			if connectErr != nil {
				checks = append(checks, doctorCheck{"engine", "needs_setup", "Engine 无法连接：" + connectErr.Error(), "运行 vilox engine status 核对实例状态"})
			} else {
				engineRunning = true
				checks = append(checks, doctorCheck{"engine", "ok", fmt.Sprintf("Engine 已运行（pid %d，%s）", status.PID, status.Phase), ""})
				checks = append(checks, doctorDeviceChecks(ctx, c, platform)...)
			}
		}
	}
	checks = append(checks, doctorMacProxyCheck(ctx, engineRunning))
	checks = append(checks, doctorStateDiskCheck(root))
	return checks
}

func doctorStateDiskCheck(root string) doctorCheck {
	available, err := hoststorage.Available(root)
	if err != nil {
		return doctorCheck{"state.disk", "unavailable", "无法读取 state 盘可用空间：" + err.Error(), "检查 state 目录所在磁盘的挂载与权限"}
	}
	if available <= 0 {
		return doctorCheck{"state.disk", "unavailable", "state 盘空间已用尽", "释放磁盘空间后再运行"}
	}
	return doctorCheck{"state.disk", "ok", fmt.Sprintf("state 盘可用 %d 字节（%s）", available, doctorByteSize(available)), ""}
}

func doctorByteSize(bytes int64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	value := float64(bytes)
	for _, suffix := range []string{"KiB", "MiB", "GiB", "TiB"} {
		value /= unit
		if value < unit {
			return fmt.Sprintf("%.1f %s", value, suffix)
		}
	}
	return fmt.Sprintf("%.1f PiB", value)
}

func doctorToolCheck(ctx context.Context, name string) doctorCheck {
	path, version, err := doctorProbeTool(ctx, name)
	if err != nil {
		return doctorCheck{"tool." + name, "unavailable", "不可用：" + err.Error(), doctorToolFixes[name]}
	}
	detail := "可用：" + path
	if version != "" {
		detail += "（" + version + "）"
	}
	return doctorCheck{"tool." + name, "ok", detail, ""}
}

func doctorProbeTool(ctx context.Context, name string) (string, string, error) {
	if name == "go" {
		return doctorProbeGo(ctx)
	}
	var path string
	var args []string
	switch name {
	case "simctl":
		xcrun, err := doctorExecutable("xcrun")
		if err != nil {
			return "", "", err
		}
		path, args = xcrun, []string{"simctl", "--version"}
	case "hdc":
		// Engine and doctor admit the same OpenHarmony toolchain.
		found, err := providers.InstalledToolE("hdc")
		if err != nil {
			return "", "", err
		}
		path, args = found, []string{"-v"}
	default:
		found, err := doctorExecutable(name)
		if err != nil {
			return "", "", err
		}
		path = found
		switch name {
		case "xcrun":
			args = []string{"--version"}
		case "adb":
			args = []string{"version"}
		}
	}
	commandCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	output, err := exec.CommandContext(commandCtx, path, args...).CombinedOutput()
	if err != nil {
		return path, "", fmt.Errorf("%s 执行失败", path)
	}
	return path, doctorVersion(name, string(output)), nil
}

func doctorProbeGo(ctx context.Context) (string, string, error) {
	return extensions.SelectGoToolchain(ctx)
}

func doctorExecutable(name string) (string, error) {
	path, err := providers.InstalledToolE(name)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(path) {
		resolved, lookupErr := exec.LookPath(path)
		if lookupErr != nil {
			return "", fmt.Errorf("%s 不在 PATH 中", name)
		}
		return resolved, nil
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return "", fmt.Errorf("%s 不可执行", path)
	}
	return path, nil
}

func doctorVersion(name, output string) string {
	lines := strings.Split(output, "\n")
	pick := func(prefix string) string {
		for _, line := range lines {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, prefix) {
				return strings.TrimSpace(strings.TrimPrefix(line, prefix))
			}
		}
		return ""
	}
	switch name {
	case "hdc":
		if version := pick("Ver:"); version != "" {
			return version
		}
	case "adb":
		if version := pick("Version "); version != "" {
			return version
		}
	}
	for _, line := range lines {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}

func doctorDeviceChecks(ctx context.Context, c *client.Client, platform string) []doctorCheck {
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	body, err := c.Call(callCtx, "device.list", "", map[string]any{})
	if err != nil {
		return []doctorCheck{{"device.list", "unavailable", "读取设备列表失败：" + err.Error(), "vilox device list"}}
	}
	var list doctorDeviceList
	if err := json.Unmarshal(body, &list); err != nil {
		return []doctorCheck{{"device.list", "unavailable", "设备列表格式无法读取", "vilox device list"}}
	}
	checks := make([]doctorCheck, 0, len(list.Devices)+1)
	details := make([]string, 0, len(list.Failures))
	for _, failure := range list.Failures {
		if platform == "" || failure.Platform == platform {
			details = append(details, failure.Platform+" "+failure.Source+"："+failure.Code)
		}
	}
	if len(details) > 0 {
		checks = append(checks, doctorCheck{"device.discovery", "unavailable", "部分设备发现失败：" + strings.Join(details, "；"), "vilox device list"})
	}
	for _, device := range list.Devices {
		if platform != "" && device.Platform != platform {
			continue
		}
		checks = append(checks, doctorDeviceCheck(device))
	}
	if len(checks) == 0 {
		if platform != "" {
			checks = append(checks, doctorCheck{"device." + platform, "needs_setup", "未发现已连接的 " + platform + " 设备", doctorNoDeviceFix(platform)})
		} else {
			checks = append(checks, doctorCheck{"device.list", "ok", "未发现已连接设备", ""})
		}
	}
	return checks
}

func doctorNoDeviceFix(platform string) string {
	manager := map[string]string{
		"android": "Android Studio 的 Device Manager",
		"ios":     "Xcode 的 Open Developer Tool → Simulator",
		"harmony": "DevEco Studio 的设备管理器",
	}
	return "从" + manager[platform] + "启动模拟器，再运行 vilox status --platform " + platform
}

func doctorDeviceCheck(device doctorDevice) doctorCheck {
	kind := map[string]string{"simulator": "模拟器", "physical": "真机"}[device.Kind]
	if kind == "" {
		kind = device.Kind
	}
	executor := map[string]string{
		"idle":         "就绪",
		"running":      "就绪（运行中）",
		"needsPrepare": "待准备",
		"error":        "出错",
	}[device.State]
	if executor == "" {
		executor = device.State
	}
	ca := map[string]string{
		"ready":       "已安装",
		"needs_setup": "未安装",
		"unavailable": "不可用",
		"unknown":     "未知",
		"offline":     "离线",
	}[device.CA.Status]
	if ca == "" {
		ca = "未知"
	}
	facts := []string{device.Platform + " " + kind, "执行器" + executor, "CA " + ca}
	if device.Proxy.Hint != "" {
		facts = append(facts, device.Proxy.Hint)
	} else if device.Proxy.Address != "" {
		facts = append(facts, "代理 "+device.Proxy.Address)
	}
	detail := device.Name
	if detail == "" {
		detail = device.DeviceID
	}
	detail += "（" + strings.Join(facts, " · ") + "）"
	check := doctorCheck{"device." + device.DeviceID, "ok", detail, ""}
	switch {
	case device.State == "error":
		check.Status = "unavailable"
		check.Fix = "在 Vilox Studio 设备页查看执行器诊断"
	case device.CA.Status == "needs_setup", device.CA.Status == "unavailable":
		check.Status = "needs_setup"
		check.Fix = "vilox capture ca --device-id " + device.DeviceID
	case device.State == "needsPrepare":
		check.Status = "needs_setup"
		check.Fix = "在 Vilox Studio 设备页准备这台设备"
	}
	return check
}

func doctorMacProxyCheck(ctx context.Context, engineRunning bool) doctorCheck {
	proxyCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	httpEndpoint, httpsEndpoint, socksEndpoint, err := netplane.LiveSystemProxy(proxyCtx)
	if err != nil {
		return doctorCheck{"mac.proxy", "unavailable", "无法读取 Mac 系统代理", "在终端运行 scutil --proxy 检查"}
	}
	endpoints := make([]string, 0, 3)
	if httpEndpoint != "" {
		endpoints = append(endpoints, "HTTP "+httpEndpoint)
	}
	if httpsEndpoint != "" {
		endpoints = append(endpoints, "HTTPS "+httpsEndpoint)
	}
	if socksEndpoint != "" {
		endpoints = append(endpoints, "SOCKS "+socksEndpoint)
	}
	if len(endpoints) == 0 {
		return doctorCheck{"mac.proxy", "ok", "Mac 系统未启用 HTTP/HTTPS/SOCKS 代理", ""}
	}
	detail := "Mac 系统代理指向 " + strings.Join(endpoints, "，")
	viloxOwned := doctorViloxProxy(httpEndpoint) || doctorViloxProxy(httpsEndpoint) || doctorViloxProxy(socksEndpoint)
	if !engineRunning && viloxOwned {
		return doctorCheck{"mac.proxy", "needs_setup", detail + "，但 Engine 未运行", "在 系统设置 > 网络 > 代理 中检查并移除仍指向 Vilox 的代理项"}
	}
	thirdParty := ""
	for _, endpoint := range []string{httpEndpoint, httpsEndpoint, socksEndpoint} {
		if endpoint != "" && !doctorViloxProxy(endpoint) {
			thirdParty = endpoint
			break
		}
	}
	if engineRunning && viloxOwned && thirdParty != "" {
		return doctorCheck{"mac.proxy", "ok", detail + "；检测到第三方代理共存，vilox 已接管级联入口，原代理作为上游继续使用", ""}
	}
	return doctorCheck{"mac.proxy", "ok", detail, ""}
}

func doctorViloxProxy(endpoint string) bool {
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return false
	}
	host, port, err := net.SplitHostPort(parsed.Host)
	if err != nil {
		return false
	}
	return (host == "127.0.0.1" || host == "localhost") && port == strconv.Itoa(netplane.MacProxyPort)
}
