package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/authority"
	"github.com/vilox-io/vilox/engine/internal/casepkg"
	"github.com/vilox-io/vilox/engine/internal/extensions"
	"github.com/vilox-io/vilox/engine/internal/model"
	"github.com/vilox-io/vilox/engine/internal/netplane"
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
	definition, err := o.Collect(ctx, workspace, entries, nil, request.Project)
	if err != nil {
		return result, err
	}
	defer o.Workers.ReleaseDefinition(definition)
	cases, err := request.selectedCases(w.Root, w.Name, definition, selections, nil)
	if err != nil {
		return result, err
	}
	if err := validateRunCells(request, cases); err != nil {
		return result, err
	}

	tests := make(map[string]workersup.ManifestTest, len(definition.Manifest))
	for _, test := range definition.Manifest {
		tests[test.TestID] = test
	}
	pairs := []rundir.CellRef{}
	add := func(code, level, message, deviceID, caseID string) {
		result.Checks = append(result.Checks, contracts.RunPreflightCheck{
			Code: code, Level: level, Message: message, DeviceID: deviceID, CaseID: caseID,
		})
	}
	// Build source resolution enumerates every enabled workspace plugin
	// before dispatch. Verify the installed packages without running commands.
	manager := extensions.Manager{Root: o.Store.Root, WorkspaceStore: o.Store, Kind: "cli"}
	if _, err := manager.WorkspacePlugins(ctx, workspace); err != nil {
		level := "warning"
		if o.Protocol != nil && (request.App.Build != "" || request.App.Commit != "") {
			level = "blocked"
		}
		add(blockedReason(err, "PLUGIN_CHECK_FAILED"), level, "请核对工作区已启用的插件版本和本机安装状态", "", "")
	}
	inputs, err := collectRunInputs(w.Root, entries, definition)
	if err != nil {
		add(blockedReason(err, "RUN_INPUTS_INVALID"), "blocked", "请检查用例依赖文件和资源路径", "", "")
	} else {
		baselines := 0
		for _, file := range inputs.Files {
			if file.Kind == casepkg.KindBaseline {
				baselines++
			}
		}
		if baselines > 0 {
			add("BASELINE_INPUTS", "ok", fmt.Sprintf("找到 %d 个基线文件，设备渲染配置在执行时匹配", baselines), "", "")
		}
		if issues := inputs.AuthorConfirmations; len(issues) > 0 {
			first := issues[0]
			add("INPUT_CONFIRMATION_REQUIRED", "unknown", fmt.Sprintf("%d 处依赖需核实，首处位于 %s 第 %d 行，%s", len(issues), first.File, first.Line, first.Reason), "", "")
		}
	}
	sceneName, _ := request.Scene["name"].(string)
	scene, err := netplane.PreviewRunScene(ctx, w.Root, sceneName)
	if err != nil {
		add(blockedReason(err, "MOCK_SCENE_COMPILE_FAILED"), "blocked", "请检查工作区 Mock 场景配置", "", "")
	}
	state := &fileRun{workspace: workspace, sceneRules: scene}
	checked := map[string]bool{}
	for _, id := range request.Devices {
		device, err := o.Authority.LiveDevice(ctx, id)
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
		var batch []*queuedCell
		checkedApps := map[string]bool{}
		for _, item := range cases {
			pair := rundir.CellRef{CaseID: item.CaseID, DeviceID: id}
			if !cellInSet(request.Cells, item.CaseID, id) {
				continue
			}
			test, ok := tests[item.TestID]
			if !ok {
				add("RUN_CASE_NOT_COLLECTED", "blocked", "用例未注册，请检查用例选择", id, item.CaseID)
				continue
			}
			if !runTestApplies(test, device) {
				continue
			}
			result.Cells += int64(request.Repeat)
			pairs = append(pairs, pair)
			batch = append(batch, &queuedCell{state: state, test: test})
			if !checked[test.TestID] {
				checked[test.TestID] = true
				if _, err := networkRules(ctx, definition, test); err != nil {
					add(blockedReason(err, "MOCK_SCOPE_INVALID"), "blocked", "请检查用例的 Mock 规则和变量", "", item.CaseID)
				}
			}
			if checkedApps[item.AppID] {
				continue
			}
			checkedApps[item.AppID] = true
			appID, err := resolveRunApp(definition, device, item.AppID)
			if err != nil {
				add(blockedReason(err, "APP_UNRESOLVED"), "blocked", "请检查应用与当前平台的包名绑定", id, item.CaseID)
				continue
			}
			artifact := resetArtifact(definition, device, w.Root, request.App.Path, appID)
			if artifact != "" {
				if _, err := os.Stat(artifact); err != nil {
					add("APP_ARTIFACT_UNAVAILABLE", "blocked", "请确认工作区配置的应用安装包可访问", id, item.CaseID)
				}
			}
		}
		if len(batch) == 0 {
			add("PLATFORM_NOT_APPLICABLE", "warning", "所选用例均不适用于此设备", id, "")
			continue
		}
		if check := o.captureCheck(ctx, device, batch); check != nil {
			result.Checks = append(result.Checks, *check)
		}
	}
	if o.Model != nil {
		// Start only resolves configuration. It makes no model request.
		if _, err := o.Model.Start(ctx, workspace, model.VisionCapability); err != nil {
			add(blockedReason(err, "MODEL_CONFIGURATION_UNKNOWN"), "warning", "视觉模型不可用，仅影响调用模型评审的用例", "", "")
		} else {
			add("MODEL_CONFIGURED", "ok", "视觉模型已配置，服务连通性在使用时验证", "", "")
		}
	}
	result.Checks = append(result.Checks, o.storageChecks(w.Root, pairs, int64(request.Repeat))...)
	return result, ctx.Err()
}

func (o *Orchestrator) captureCheck(ctx context.Context, device contracts.Device, batch []*queuedCell) *contracts.RunPreflightCheck {
	if o.Net == nil {
		return &contracts.RunPreflightCheck{DeviceID: device.DeviceID, Level: "unknown", Code: "CAPTURE_UNAVAILABLE", Message: "无法检查抓包配置"}
	}
	needed, err := batchCaptureInUse(ctx, o.Net, device.DeviceID, batch)
	if err != nil {
		return &contracts.RunPreflightCheck{DeviceID: device.DeviceID, Level: "unknown", Code: blockedReason(err, "CAPTURE_CHECK_FAILED"), Message: "无法读取抓包配置"}
	}
	if !needed {
		return nil
	}
	check := &contracts.RunPreflightCheck{DeviceID: device.DeviceID}
	switch o.Net.CAReadiness(ctx, device).Status {
	case "ready":
		check.Level, check.Code, check.Message = "ok", "CA_INSTALLED", "已检测到抓包证书"
	case "needs_setup":
		check.Level, check.Code, check.Message = "blocked", "CA_NOT_INSTALLED", "请在设备页安装抓包证书，或执行 vilox capture ca --device-id "+device.DeviceID
	default:
		check.Level, check.Code, check.Message = "unknown", "CA_READINESS_UNKNOWN", "无法读取信任状态，请在设备上确认已安装 Vilox CA"
	}
	return check
}
