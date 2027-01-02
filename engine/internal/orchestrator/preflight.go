package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/authority"
	"github.com/vilox-io/vilox/engine/internal/casepkg"
	"github.com/vilox-io/vilox/engine/internal/netplane"
	"github.com/vilox-io/vilox/engine/internal/resources"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

// PreflightFiles shares collection and selection with StartFiles. It observes
// the current device state without acquiring leases or starting a run.
func (o *Orchestrator) PreflightFiles(ctx context.Context, workspace string, request RunRequest) (contracts.RunPreflight, error) {
	var result contracts.RunPreflight
	if err := request.normalize(); err != nil {
		return result, err
	}
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return result, err
	}
	selections, entries, err := resolveRunCases(w.Root, request.Cases)
	if err != nil {
		return result, err
	}
	entries, issues, err := o.checkEntries(ctx, w.Root, entries)
	if err != nil {
		return result, err
	}
	// Keep invalid entries for exact-cell validation without evaluating
	// their registration code or including them in ready cells.
	var invalidCases []rundir.Case
	validSelections := selections[:0]
	for _, selection := range selections {
		issue, invalid := issues[selection.Path]
		if !invalid {
			validSelections = append(validSelections, selection)
			continue
		}
		id := selection.Path
		if selection.Test != "" {
			id += "#" + selection.Test
		}
		invalidCases = append(invalidCases, rundir.Case{CaseID: id, Path: selection.Path, Title: selection.Path})
		result.Checks = append(result.Checks, contracts.RunPreflightCheck{
			Code: "CASE_DIAGNOSTICS", Level: "blocked", CaseID: id,
			Message: fmt.Sprintf("%s 第 %d 行：%s", selection.Path, issue.Line, issue.Message),
		})
	}
	var definition workersup.Definition
	var cases []rundir.Case
	if len(entries) > 0 {
		definition, err = o.collectTypeScript(ctx, w, entries, nil, nil, request.Project)
		if err != nil {
			return result, err
		}
		defer o.Workers.ReleaseDefinition(definition)
		cases, err = request.selectedCases(w.Root, w.Name, definition, validSelections, nil)
		if err != nil {
			return result, err
		}
	}
	if err := validateRunCells(request, append(cases, invalidCases...), false); err != nil {
		return result, err
	}
	invalid := casesByDevice(invalidCases, request)
	for _, id := range request.DeviceIDs {
		for _, item := range invalid[id] {
			result.Readiness = append(result.Readiness, contracts.RunReadiness{
				CaseID: item.CaseID, Title: item.Title, DeviceID: id, Status: "blocked", Reasons: []string{"CASE_DIAGNOSTICS"},
			})
		}
	}
	if len(entries) == 0 {
		summarizeReadiness(&result, nil, nil)
		return result, nil
	}

	pairs := []rundir.CellRef{}
	add := func(code, level, message, deviceID, caseID string) {
		result.Checks = append(result.Checks, contracts.RunPreflightCheck{
			Code: code, Level: level, Message: message, DeviceID: deviceID, CaseID: caseID,
		})
	}
	online := make([]contracts.Device, 0, len(request.DeviceIDs))
	var unavailable []string
	devices := map[string]contracts.Device{}
	for _, id := range request.DeviceIDs {
		device, err := o.Authority.LiveDevice(ctx, id)
		if err != nil || device.Kind == "unknown" {
			unavailable = append(unavailable, id)
		} else {
			online = append(online, device)
		}
		devices[id] = device
		switch {
		case errors.Is(err, authority.ErrDeviceNotFound):
			add("DEVICE_NOT_FOUND", "blocked", "请确认设备已连接并在线", id, "")
			continue
		case err != nil:
			if ctx.Err() != nil {
				return result, ctx.Err()
			}
			add(blockedReason(err, "DEVICE_DISCOVERY_FAILED"), "unknown", "无法读取设备状态", id, "")
			continue
		case device.Kind == "unknown":
			add("DEVICE_KIND_UNKNOWN", "blocked", "请在设备页确认设备类型", id, "")
			continue
		case o.Providers[device.Platform] == nil:
			add("PROVIDER_UNAVAILABLE", "blocked", "当前运行时缺少该平台的执行器", id, "")
		case device.SessionID == "":
			add("DEVICE_NOT_PREPARED", "warning", "设备尚未准备，可先在设备页检查准备结果", id, "")
		default:
			add("DEVICE_READY", "ok", "设备在线且已准备", id, "")
		}
		if o.Authority.OccupiedBy(id) != "" {
			add("DEVICE_BUSY", "warning", "设备正在使用，实际开始时间取决于队列", id, "")
		}
	}
	if len(unavailable) > 0 {
		selected := casesByDevice(cases, request)
		for _, id := range unavailable {
			for _, item := range selected[id] {
				pairs = append(pairs, rundir.CellRef{CaseID: item.CaseID, DeviceID: id})
			}
		}
	}
	matrix, err := o.planMatrix(w, request, definition, cases, online, false)
	if err != nil {
		return result, err
	}
	result.Confirmation = &matrix.confirmation
	// Build source resolution enumerates every enabled workspace plugin
	// before dispatch. Verify the installed packages without running commands.
	level := "warning"
	if o.Protocol != nil && (request.App.Build != "" || request.App.Commit != "") {
		level = "blocked"
	}
	plugins, err := matrix.providers.manager.SelectedPlugins(matrix.providers.selection, false)
	if err != nil {
		add(blockedReason(err, "PLUGIN_CHECK_FAILED"), level, "请核对工作区已启用的插件版本和本机安装状态", "", "")
	}
	hasResolver := false
	for _, plugin := range plugins {
		if plugin.Problem != "" {
			code := blockedReason(errors.New(plugin.Problem), "PLUGIN_CHECK_FAILED")
			message := fmt.Sprintf("请核对插件 %s 的版本 %s 和本机安装状态（%s）", plugin.ID, plugin.Version, code)
			add("PLUGIN_CHECK_FAILED", level, message, "", "")
			continue
		}
		hasResolver = hasResolver || plugin.ResolveApp != nil
	}
	inputs, err := o.checkRunDependencies(ctx, matrix, w.Root, entries, cases, hasResolver, &result)
	if err != nil {
		return result, err
	}
	scene, err := netplane.InspectRunScene(ctx, w.Root, request.Scene)
	if err != nil {
		add(blockedReason(err, "MOCK_SCENE_COMPILE_FAILED"), "blocked", "请检查工作区 Mock 场景配置", "", "")
	}
	if err := matrix.planCapture(ctx, scene, inputs.MocksByEntry); err != nil {
		return result, err
	}
	artifacts := map[string]error{}
	for _, device := range online {
		id := device.DeviceID
		var batch []*queuedCell
		for _, cell := range matrix.batches[id] {
			caseID := cell.caseItem.CaseID
			pair := rundir.CellRef{CaseID: caseID, DeviceID: id}
			if !cell.collected {
				pairs = append(pairs, pair)
				add("RUN_CASE_NOT_COLLECTED", "blocked", "用例未注册，请检查用例选择", id, caseID)
				continue
			}
			if !cell.applicable {
				add("PLATFORM_NOT_APPLICABLE", "warning", "用例不适用于此平台或设备类型", id, caseID)
				continue
			}
			checkCapabilities(matrix.providers.snapshots, cell.test, device.Platform, func(capability, code, level string) {
				add(code, level, capability+" 请核对工作区提供者和项目锁定配置", id, caseID)
			})
			result.Cells += request.Repeat
			pairs = append(pairs, pair)
			batch = append(batch, cell)
			if cell.capture.err != nil {
				add(blockedReason(cell.capture.err, "NETWORK_CAPTURE_INVALID"), "blocked", "请检查用例的网络环境、抓包目标和 Mock 规则", id, caseID)
			}
			if err := cell.targetErr; err != nil {
				message := "请检查应用与当前平台的包名绑定"
				if operationFailure(err) == "REINSTALL_ARTIFACT_REQUIRED" {
					message = "重装前请为此应用和设备类型声明安装包"
				}
				add(blockedReason(err, "APP_UNRESOLVED"), "blocked", message, id, caseID)
			} else if artifact := cell.target.installPath(w.Root); artifact != "" {
				if _, checked := artifacts[artifact]; !checked {
					_, artifacts[artifact] = os.Stat(artifact)
				}
				if artifacts[artifact] != nil {
					add("APP_ARTIFACT_UNAVAILABLE", "blocked", "请确认工作区配置的应用安装包可访问", id, caseID)
				}
			}
		}
		if len(batch) == 0 {
			add("PLATFORM_NOT_APPLICABLE", "warning", "所选用例均不适用于此设备", id, "")
			continue
		}
		o.preflightCapture(ctx, device, batch, &result)
	}
	o.preflightVisual(ctx, workspace, w.Root, request, cases, devices, pairs, matrix.tests, &result)
	result.Checks = append(result.Checks, o.storageChecks(ctx, w.Root, pairs, request.Repeat)...)
	summarizeReadiness(&result, cases, pairs)
	return result, ctx.Err()
}

// A binding conflict may require two valid packages. Only split the
// selection if the combined check failed, then validate the healthy subset.
func (o *Orchestrator) checkRunDependencies(ctx context.Context, matrix *runMatrix, root string, entries []string, cases []rundir.Case, hasResolver bool, result *contracts.RunPreflight) (casepkg.Collection, error) {
	selection := matrix.providers.selection
	app := matrix.confirmation.App
	// Some resolvers accept a platform alone. Preflight never executes them,
	// so it cannot treat an inferred device platform as a verified build.
	missingSelector := errors.New("BUILD_INPUT_UNCONFIRMED")
	report := func(caseID string, problem error) {
		row := contracts.RunPreflightCheck{
			CaseID: caseID, Code: blockedReason(problem, "RUN_INPUTS_INVALID"),
			Level: "blocked", Message: "请核对用例包及依赖：" + problem.Error(),
		}
		if problem == missingSelector {
			row.Level = "unknown"
			row.Message = "资源跟随构建，尚未提供构建号或源码提交，需在启动时由插件解析"
		}
		result.Checks = append(result.Checks, row)
	}
	check := func(selected []string) (casepkg.Collection, error) {
		dependencies, err := collectCaseDependencies(matrix.providers.manager, selection, root, selected)
		if err != nil {
			return casepkg.Collection{}, err
		}
		if len(dependencies.resources) > 0 {
			if err := buildInput(selection.WorkspaceID, app).Validate(); err != nil {
				return casepkg.Collection{}, err
			}
			if o.Protocol == nil || o.Protocol.Resources == nil {
				return casepkg.Collection{}, errors.New("RESOURCE_MANAGER_UNAVAILABLE")
			}
			for _, binding := range dependencies.resources {
				if binding.VersionPolicy != resources.VersionFollowBuild {
					continue
				}
				if app.Build == "" && app.Commit == "" && app.Source == "" {
					return casepkg.Collection{}, missingSelector
				}
				// Build and commit use the shared resolution from StartFiles.
				// A source-only request uses the resource manager's resolver.
				if app.Build == "" && app.Commit == "" && o.Protocol.Resources.Builds == nil {
					return casepkg.Collection{}, errors.New("BUILD_RESOLVER_NOT_CONFIGURED")
				}
				if !hasResolver && (app.Build != "" || app.Commit != "" || o.Protocol.Resources.Builds == o.Protocol) {
					return casepkg.Collection{}, errors.New("BUILD_REVISION_NOT_FOUND")
				}
			}
		}
		return collectRunInputs(root, selected, matrix.definition)
	}

	inputs, err := check(entries)
	if err != nil && len(entries) > 1 {
		problems := map[string]error{}
		valid := make([]string, 0, len(entries))
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return casepkg.Collection{}, err
			}
			single, problem := check([]string{entry})
			if problem != nil {
				problems[entry] = problem
			} else {
				valid = append(valid, entry)
				inputs = single
			}
		}
		for _, item := range cases {
			if problem := problems[item.Path]; problem != nil {
				report(item.CaseID, problem)
			}
		}
		if len(problems) > 0 {
			err = nil
			if len(valid) > 1 {
				inputs, err = check(valid)
			}
		}
	}
	if err != nil {
		report("", err)
		return casepkg.Collection{}, ctx.Err()
	}
	// A dynamic operation in the test itself is unresolved. Shared
	// fixture loaders can also receive literal paths from their callers.
	groups := map[string][]casepkg.AuthorConfirmation{}
	for _, issue := range inputs.AuthorConfirmations {
		groups[issue.File] = append(groups[issue.File], issue)
	}
	for _, file := range slices.Sorted(maps.Keys(groups)) {
		group := groups[file]
		issue := group[0]
		check := contracts.RunPreflightCheck{
			Code: "INPUT_CONFIRMATION_REQUIRED", Level: "unknown",
			Message: fmt.Sprintf("%d 处依赖需核实，首处位于 %s 第 %d 行，%s", len(group), file, issue.Line, issue.Reason),
		}
		if !strings.HasSuffix(file, ".vilox.ts") {
			unresolved := slices.ContainsFunc(group, func(v casepkg.AuthorConfirmation) bool {
				return !strings.HasPrefix(v.Reason, "dynamic data ")
			})
			if !unresolved {
				check.Level = "warning"
			}
			result.Checks = append(result.Checks, check)
			continue
		}
		for _, item := range cases {
			if item.Path == file {
				check.CaseID = item.CaseID
				result.Checks = append(result.Checks, check)
			}
		}
	}
	return inputs, ctx.Err()
}

// The proxy endpoint needs a host key, including for HTTP. Only routes
// that can intercept TLS require the device's trust. A borrowed manual
// capture activates the workspace defaults even for an optional UI test.
func (o *Orchestrator) preflightCapture(ctx context.Context, device contracts.Device, batch []*queuedCell, result *contracts.RunPreflight) {
	manual := o.Net.ManualCaptureActive(device.DeviceID)
	var active, tls bool
	for _, item := range batch {
		if manual || item.capture.required {
			active = true
			tls = tls || item.capture.requiresDeviceCA
		}
	}
	if !active {
		return
	}
	check := o.captureCheck(ctx, device, tls)
	if check.Level == "" {
		return
	}
	if check.Level == "ok" {
		result.Checks = append(result.Checks, check)
		return
	}
	for _, item := range batch {
		if !manual && !item.capture.required {
			continue
		}
		if check.Code != "HOST_CA_UNAVAILABLE" && check.Code != "CAPTURE_UNAVAILABLE" && !item.capture.requiresDeviceCA {
			continue
		}
		check.CaseID = item.caseItem.CaseID
		result.Checks = append(result.Checks, check)
	}
}

func (o *Orchestrator) captureCheck(ctx context.Context, device contracts.Device, tls bool) contracts.RunPreflightCheck {
	check := contracts.RunPreflightCheck{DeviceID: device.DeviceID}
	if o.Net == nil {
		check.Level, check.Code, check.Message = "unknown", "CAPTURE_UNAVAILABLE", "无法检查抓包配置"
		return check
	}
	trust, err := o.Net.CaptureReadiness(ctx, device, tls)
	if err != nil {
		check.Level, check.Code, check.Message = "blocked", "HOST_CA_UNAVAILABLE", "本机抓包证书不可用，请先检查 Engine 的证书文件"
		return check
	}
	if !tls {
		return check
	}
	switch trust.Status {
	case "ready":
		check.Level, check.Code, check.Message = "ok", "CA_INSTALLED", "已检测到抓包证书"
	case "needs_setup":
		check.Level, check.Code, check.Message = "blocked", "CA_NOT_INSTALLED", "请在设备页安装抓包证书，或执行 vilox capture ca --device-id "+device.DeviceID
	default:
		check.Level, check.Code, check.Message = "unknown", unconfirmedCA, "设备证书信任状态无法读取，HTTPS 抓包可能失败"
	}
	return check
}
