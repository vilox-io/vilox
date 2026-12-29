package agentloop

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/model"
)

// Values name changes that need a preview. Queries and operations with
// parameter-specific approvals have an empty value.
var toolWhitelist = map[string]string{
	"web.observe": "", "web.click": "", "web.fill": "", "web.scroll": "",
	"device.list": "", "device.discover": "", "device.observe": "", "device.act": "",
	"device.prepare": "", "device.logs": "", "device.rename": "重命名设备", "device.groups": "",
	"app.list": "", "app.install": "", "app.launch": "", "app.stop": "",
	"app.uninstall": "卸载应用并移除应用数据",
	"case.list":     "", "case.read": "", "case.check": "", "case.history": "",
	"case.save": "", "case.qualify": "", "case.delete": "删除用例",
	"case.reference": "更新用例参考图", "run.review": "使用模型复核历史截图", "run.reviews": "",
	"run.start": "", "run.get": "", "run.list": "", "run.cancel": "停止指定运行", "run.pause": "暂停指定运行", "run.resume": "继续指定运行",
	"run.rerun": "", "run.triage": "", "run.diagnose": "", "run.quality": "", "run.impact": "", "run.preflight": "", "run.manage": "",
	"capture.start": "在设备上启用抓包代理", "capture.stop": "", "capture.flows": "",
	"capture.flow": "", "capture.ca": "", "capture.clear": "清空所选抓包记录",
	"mock.list": "", "mock.fromFlow": "从请求创建 Mock", "mock.save": "",
	"mock.scene": "修改 Mock 场景", "mock.select": "切换生效的 Mock", "mock.delete": "删除 Mock",
	"env.get": "", "env.hosts": "", "env.vars.get": "", "env.set": "修改当前工作区的网络环境",
	"plugin.list": "", "plugin.invoke": "调用扩展提供的操作", "plugin.enable": "切换当前工作区的插件启用状态",
	"plugin.remove": "从当前工作区移除插件", "catalog.list": "", "catalog.get": "", "catalog.check": "",
	"catalog.sources": "", "catalog.referenceChanges": "", "catalog.publishStatus": "", "catalog.plan": "", "catalog.apply": "应用扩展变更计划",
	"model.get": "", "model.set": "调整当前工作区的模型绑定",
	"engine.status": "", "engine.storageStatus": "", "engine.storageSet": "修改本机存储保留策略",
	"engine.storageCleanup": "按时间与容量限制删除运行记录和相关证据", "engine.updateStatus": "",
	"workspace.list": "", "workspace.preview": "", "workspace.create": "创建托管工作区并配置应用",
	"workspace.update": "修改当前工作区与应用",
	"lab.install":      "安装 Lab 示例并准备多平台应用",
	"context.sources":  "", "context.search": "", "context.read": "",
	"task.plan": "", "task.start": "", "task.get": "", "task.list": "",
	"agent.history": "",
}

// decideOnlyTools change live device or WebView state, mutate device trust,
// or start execution on devices. Generate may inspect and plan, but only
// decide may drive these operations.
var decideOnlyTools = map[string]bool{
	"web.observe": true, "web.click": true, "web.fill": true, "web.scroll": true,
	"device.act": true, "device.prepare": true,
	"app.install": true, "app.launch": true, "app.stop": true, "app.uninstall": true,
	"capture.start": true, "capture.stop": true, "capture.ca": true, "capture.clear": true,
	"case.qualify": true, "run.start": true, "run.cancel": true, "run.pause": true, "run.resume": true, "run.rerun": true,
	"task.start": true,
}

// The agent may update a single binding from the settings it read.
func modelBinding(params map[string]any) (role, id string, ok bool) {
	revision, valid := contracts.JSONInteger(params["expectedRevision"])
	if len(params) != 2 || !valid || revision < 0 {
		return "", "", false
	}
	for field, capability := range map[string]string{
		"bindGenerate": model.GenerateCapability,
		"bindDecide":   model.DecideCapability,
		"bindVision":   model.VisionCapability,
	} {
		if value, found := params[field].(string); found {
			id = strings.TrimSpace(value)
			return capability, id, capability != model.GenerateCapability || id != ""
		}
	}
	return "", "", false
}

func ValidateToolParams(method string, params map[string]any) error {
	switch method {
	case "device.act":
		if params["sensitive"] == true {
			return errors.New("AGENT_PROTECTED_INPUT")
		}
	case "model.set":
		if _, _, ok := modelBinding(params); !ok {
			return errors.New("AGENT_MODEL_BINDING_REQUIRED")
		}
	case "workspace.create":
		if _, ok := params["root"]; ok {
			return errors.New("AGENT_MANAGED_WORKSPACE_REQUIRED")
		}
		for key := range params {
			switch key {
			case "name", "appId", "apps", "applications":
			default:
				return errors.New("AGENT_WORKSPACE_FORM_REQUIRED")
			}
		}
	case "catalog.plan", "catalog.apply":
		plan, _ := params["plan"].(map[string]any)
		preview, _ := plan["publishPreview"].(map[string]any)
		if params["publishLocalPath"] != nil || preview["localPath"] != nil {
			return errors.New("AGENT_LOCAL_PATH_NOT_ALLOWED")
		}
	case "env.set":
		for key := range params {
			switch key {
			case "environment", "pluginId", "color":
			default:
				return errors.New("AGENT_ENVIRONMENT_FORM_REQUIRED")
			}
		}
	case "workspace.update":
		for key := range params {
			switch key {
			case "name", "workspaceId", "appId", "apps", "applicationChange", "expectedPrimary":
			default:
				return errors.New("AGENT_WORKSPACE_FORM_REQUIRED")
			}
		}
	case "lab.install":
		for key := range params {
			switch key {
			case "platforms", "version", "workspaceId":
			default:
				return errors.New("AGENT_LAB_INSTALL_FORM_REQUIRED")
			}
		}
	}
	return nil
}

// modelCapability names the explicit role used for the next model turn.
// A live-only session is a device decision from its first step; a normal
// session plans without a live view and hands off once a live screen or
// WebView binding exists. A read-only library session always plans.
func (s Session) modelCapability() string {
	if s.Library {
		return model.GenerateCapability
	}
	if s.LiveOnly || s.Screen != nil || s.Web != nil {
		return model.DecideCapability
	}
	return model.GenerateCapability
}

// A live exploration owns its initial launch. Once the target is in the
// foreground, a second launch can discard the state the draft must replay.
func (s Session) targetAlreadyLaunched() bool {
	if !s.LiveOnly || s.Screen == nil || s.Screen.AppID == "" || s.Screen.AppID != s.Target.App {
		return false
	}
	for i := len(s.Calls) - 1; i >= 0; i-- {
		call := s.Calls[i]
		if call.Turn != s.Turn || call.Status != "done" {
			continue
		}
		if call.Method == "app.stop" || call.Method == "app.launch" {
			return call.Method == "app.launch"
		}
	}
	return false
}

// allowedTool is the single capability-aware allowlist used by both prompts
// and tool dispatch. Unknown capabilities fail closed.
func (s Session) allowedTool(capability, method string) bool {
	if capability != model.GenerateCapability && capability != model.DecideCapability {
		return false
	}
	if s.Library {
		if capability != model.GenerateCapability {
			return false
		}
		switch method {
		case "run.list", "case.list", "case.history", "agent.history", "run.get", "run.triage", "run.diagnose", "run.preflight", "case.read",
			"workspace.list", "device.list", "engine.status", "engine.storageStatus", "model.get":
			return true
		}
		return false
	}
	if _, ok := toolWhitelist[method]; !ok {
		return false
	}
	if strings.HasPrefix(method, "web.") && !s.webToolsAllowed() {
		return false
	}
	if s.LiveOnly {
		if capability != model.DecideCapability {
			return false
		}
		switch method {
		case "app.launch":
			return !s.targetAlreadyLaunched()
		case "device.observe", "device.act", "app.stop", "web.observe", "web.click", "web.fill", "web.scroll":
			return true
		}
		return false
	}
	if capability == model.GenerateCapability {
		return !decideOnlyTools[method]
	}
	return true
}

// The operator sees the impact of the actual pending action. The contract
// marks run.manage as destructive for the group, but pinning only changes
// retention metadata.
func approvalRisk(method string, params map[string]any) string {
	switch method {
	case "device.rename":
		return "low"
	case "run.manage":
		if params["action"] != "delete" {
			return "medium"
		}
	case "app.install", "device.prepare", "capture.ca", "engine.storageSet":
		return "high"
	}
	if contracts.Methods[method].Destructive {
		return "high"
	}
	return "medium"
}

func RiskApproval(method string, params json.RawMessage) (kind, reason string) {
	if description := toolWhitelist[method]; description != "" {
		return "change", description
	}
	values := decode(params)
	switch method {
	case "device.groups":
		if stringValue(values["action"]) != "list" {
			return "change", "修改设备分组"
		}
	case "run.manage":
		switch stringValue(values["action"]) {
		case "delete":
			return "change", "删除所选运行及其步骤、截图、日志和抓包记录"
		case "pin":
			return "change", "固定所选运行，防止自动清理"
		case "unpin":
			return "change", "取消固定所选运行，恢复自动清理策略"
		case "list":
			return "", ""
		default:
			return "change", "修改运行记录"
		}
	case "env.hosts":
		if hosts, exists := values["hosts"]; exists && hosts != nil {
			return "change", "修改当前工作区的抓包范围"
		}
	case "app.install":
		return ApprovalInstallApp, "安装或覆盖设备上的 App 需要确认"
	case "capture.ca":
		return ApprovalInstallCA, "读取或安装抓包 CA 涉及设备信任状态，需要确认"
	case "device.prepare":
		return ApprovalOccupancyConflict, "准备设备会安装/启动执行器并占用设备，需要确认"
	case "case.save":
		return ApprovalOverwriteCase, "新建或覆盖用例文件需要人工核对"
	case "mock.save":
		return ApprovalNewMock, "新增或修改 Mock 规则需要确认"
	case "task.start":
		var x struct {
			Confirm       bool `json:"confirm"`
			Confirmations []struct {
				PointID  string `json:"pointId"`
				Expected string `json:"expected"`
			} `json:"confirmations"`
		}
		_ = json.Unmarshal(params, &x)
		if len(x.Confirmations) > 0 {
			lines := []string{"请核对新用例的预期结果，确认后才会执行。"}
			for _, confirmation := range x.Confirmations {
				lines = append(lines, confirmation.PointID+" · "+confirmation.Expected)
			}
			return ApprovalNewCase, strings.Join(lines, "\n")
		}
		if x.Confirm {
			return ApprovalNewCase, "确认执行会创建新用例或新 Mock，需要人工批准"
		}
	}
	return "", ""
}

func methodParams(method string) map[string]any {
	properties, _ := contracts.MethodSchema(method)["properties"].(map[string]any)
	params, _ := properties["params"].(map[string]any)
	return params
}

// Bind the target of this operation, never an unrelated top-level deviceId.
// Optional device fields have distinct semantics. In particular capture.ca
// without a device only reads the CA and run.rerun binds after remapping.
func (s Session) bindToolTarget(method string, params map[string]any, plugin PluginReview) {
	deviceID, app := s.Target.DeviceID, stringValue(s.Target.App)
	if s.Screen != nil {
		switch method {
		case "device.act", "device.observe", "app.launch", "app.stop":
			deviceID = firstNonEmpty(deviceID, s.Screen.DeviceID)
			app = firstNonEmpty(app, s.Screen.AppID)
		}
		if _, supplied := params["observationId"]; !supplied && method == "device.act" {
			params["observationId"] = s.Screen.ObservationID
		}
	}
	required := stringSlice(methodParams(method)["required"])
	if deviceID != "" {
		bindDevice := slices.Contains(required, "deviceId") || plugin.UsesDevice ||
			method == "capture.flows" || method == "capture.clear" || method == "agent.history"
		if bindDevice && stringValue(params["deviceId"]) == "" {
			params["deviceId"] = deviceID
		}
		if _, supplied := params["deviceIds"]; !supplied && slices.Contains(required, "deviceIds") {
			params["deviceIds"] = []any{deviceID}
		}
	}
	if stringValue(params["appId"]) != "" {
		return
	}
	switch method {
	case "app.launch", "app.stop", "app.uninstall", "plugin.invoke":
		if app != "" && (method != "plugin.invoke" || plugin.UsesDevice) {
			params["appId"] = app
		}
	case "case.list", "case.qualify", "catalog.list", "run.start", "run.preflight":
		if s.Target.AppID != "" {
			params["appId"] = s.Target.AppID
		}
	}
}

func ValidateTarget(method string, target Target, params json.RawMessage) error {
	if target.WorkspaceID == "" {
		return errors.New("AGENT_TARGET_WORKSPACE_REQUIRED")
	}
	values := decode(params)
	if workspaceID := stringValue(values["workspaceId"]); workspaceID != "" && workspaceID != target.WorkspaceID {
		return errors.New("AGENT_WORKSPACE_SWITCH_DENIED")
	}
	if target.DeviceID != "" {
		if deviceID := stringValue(values["deviceId"]); deviceID != "" && deviceID != target.DeviceID {
			return errors.New("AGENT_DEVICE_SWITCH_DENIED")
		}
		for _, id := range stringSlice(values["deviceIds"]) {
			if id != "" && id != target.DeviceID {
				return errors.New("AGENT_DEVICE_SWITCH_DENIED")
			}
		}
		if method == "run.rerun" {
			deviceMap, _ := values["deviceMap"].(map[string]any)
			for _, raw := range deviceMap {
				if id := stringValue(raw); id != "" && id != target.DeviceID {
					return errors.New("AGENT_DEVICE_SWITCH_DENIED")
				}
			}
			if cells, ok := values["cells"].([]any); ok {
				for _, raw := range cells {
					cell, _ := raw.(map[string]any)
					id := stringValue(cell["deviceId"])
					if id == "" || id == target.DeviceID {
						continue
					}
					if stringValue(deviceMap[id]) != target.DeviceID {
						return errors.New("AGENT_DEVICE_SWITCH_DENIED")
					}
				}
			}
		}
	}
	if app := stringValue(target.App); app != "" {
		switch method {
		case "app.install", "app.launch", "app.stop", "app.uninstall", "plugin.invoke":
			if appID := stringValue(values["appId"]); appID != "" && appID != app {
				return errors.New("AGENT_APP_SWITCH_DENIED")
			}
		}
	}
	if target.AppID != "" {
		switch method {
		case "case.list", "case.qualify", "case.record.start", "catalog.list", "run.start", "run.preflight":
			if appID := stringValue(values["appId"]); appID != "" && appID != target.AppID {
				return errors.New("AGENT_APP_SWITCH_DENIED")
			}
		}
	}
	return nil
}

func MethodSummary(method string) string {
	parts := strings.Split(method, ".")
	if len(parts) != 2 {
		return method
	}
	return parts[0] + " " + parts[1]
}
