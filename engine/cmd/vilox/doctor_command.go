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

	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/runtimecontrol"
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
	"xcrun":  "xcode-select --install",
	"simctl": "xcode-select --install",
	"adb":    "安装 Android SDK Platform-Tools，并把 ANDROID_HOME 指向 SDK 根目录",
	"hdc":    "设置 HDC_HOME 指向 DevEco Studio 或 OpenHarmony SDK 的 toolchains 目录",
}

func doctorCommand(root, socket string, args []string) int {
	for _, arg := range args {
		if arg == "--help" || arg == "-h" {
			fmt.Fprintln(os.Stdout, "vilox doctor\n  Check local tools, Engine, devices and the Mac system proxy; prints JSON.")
			return 0
		}
	}
	if len(args) > 0 {
		return usageError("vilox doctor")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	checks := make([]doctorCheck, 0, 8)
	for _, name := range []string{"xcrun", "simctl", "adb", "hdc"} {
		checks = append(checks, doctorToolCheck(ctx, name))
	}
	engineRunning := false
	launch, err := runtimecontrol.NewLaunch(root, socket)
	if err != nil {
		checks = append(checks, doctorCheck{"engine", "unavailable", "无法读取 Engine 状态：" + err.Error(), "检查 state 目录权限"})
	} else {
		statusCtx, cancelStatus := context.WithTimeout(ctx, 10*time.Second)
		status, statusErr := launch.ReadStatus(statusCtx)
		cancelStatus()
		if statusErr != nil || status.Phase != "ready" && status.Phase != "closing" {
			checks = append(checks, doctorCheck{"engine", "needs_setup", "Engine 未运行", "vilox engine start"})
		} else {
			clientCtx, cancelClient := context.WithTimeout(ctx, 10*time.Second)
			c, connectErr := runtimecontrol.Connect(clientCtx, launch, false)
			cancelClient()
			if connectErr != nil {
				checks = append(checks, doctorCheck{"engine", "needs_setup", "Engine 无法连接：" + connectErr.Error(), "vilox engine start"})
			} else {
				engineRunning = true
				checks = append(checks, doctorCheck{"engine", "ok", fmt.Sprintf("Engine 已运行（pid %d，%s）", status.PID, status.Phase), ""})
				checks = append(checks, doctorDeviceChecks(ctx, c)...)
			}
		}
	}
	checks = append(checks, doctorMacProxyCheck(ctx, engineRunning))
	if err := json.NewEncoder(os.Stdout).Encode(map[string]any{"checks": checks}); err != nil {
		return 1
	}
	for _, check := range checks {
		if check.Status != "ok" {
			return 1
		}
	}
	return 0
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

func doctorDeviceChecks(ctx context.Context, c *client.Client) []doctorCheck {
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
	if len(list.Failures) > 0 {
		details := make([]string, 0, len(list.Failures))
		for _, failure := range list.Failures {
			details = append(details, failure.Platform+" "+failure.Source+"："+failure.Code)
		}
		checks = append(checks, doctorCheck{"device.discovery", "unavailable", "部分设备发现失败：" + strings.Join(details, "；"), "vilox device list"})
	}
	for _, device := range list.Devices {
		checks = append(checks, doctorDeviceCheck(device))
	}
	if len(checks) == 0 {
		checks = append(checks, doctorCheck{"device.list", "ok", "未发现已连接设备", ""})
	}
	return checks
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
		return doctorCheck{"mac.proxy", "needs_setup", detail + "，但 Engine 未运行", "在 系统设置 > 网络 > 代理 中关闭 HTTP/HTTPS/SOCKS 代理，或运行 vilox engine start"}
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
