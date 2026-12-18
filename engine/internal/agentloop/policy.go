package agentloop

import (
	"encoding/json"
	"errors"
	"strings"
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
	"case.baseline": "更新用例基准",
	"run.start":     "", "run.get": "", "run.list": "", "run.cancel": "停止指定运行",
	"run.rerun": "", "run.triage": "", "run.manage": "",
	"capture.start": "在设备上启用抓包代理", "capture.stop": "", "capture.flows": "",
	"capture.flow": "", "capture.ca": "", "capture.clear": "清空所选抓包记录",
	"mock.list": "", "mock.fromFlow": "从请求创建 Mock", "mock.save": "",
	"mock.scene": "修改 Mock 场景", "mock.select": "切换生效的 Mock", "mock.delete": "删除 Mock",
	"env.get": "", "env.hosts": "", "env.vars.get": "", "env.set": "修改当前工作区的网络环境",
	"plugin.list": "", "plugin.invoke": "调用扩展提供的操作", "plugin.enable": "切换当前工作区的插件启用状态",
	"plugin.remove": "从当前工作区移除插件", "catalog.list": "", "catalog.get": "", "catalog.check": "",
	"catalog.sources": "", "catalog.plan": "", "catalog.apply": "应用扩展变更计划",
	"model.get": "", "model.set": "调整当前工作区的模型绑定",
	"engine.status": "", "engine.storageStatus": "", "engine.storageSet": "修改本机存储保留策略",
	"engine.storageCleanup": "清理已达到保留期限的运行记录", "engine.updateStatus": "",
	"workspace.list": "", "workspace.preview": "", "workspace.create": "创建托管工作区并配置应用",
	"workspace.update": "修改当前工作区与应用",
	"lab.install":      "安装 Lab 示例并准备多平台应用",
	"context.sources":  "", "context.search": "", "context.read": "",
	"task.plan": "", "task.start": "", "task.get": "", "task.list": "",
	"agent.history": "",
}

func ValidateToolParams(method string, params map[string]any) error {
	switch method {
	case "device.act":
		if params["sensitive"] == true {
			return errors.New("AGENT_PROTECTED_INPUT")
		}
	case "model.set":
		if len(params) == 1 {
			for _, key := range []string{"bindGenerate", "bindDecide", "bindVision"} {
				if value, ok := params[key].(string); ok && (key != "bindGenerate" || strings.TrimSpace(value) != "") {
					return nil
				}
			}
		}
		return errors.New("AGENT_MODEL_BINDING_REQUIRED")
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
		if _, ok := params["publishLocalPath"]; ok {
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
			case "name", "workspaceId", "appId", "apps", "applications":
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

func (s Session) allowedTool(method string) bool {
	if s.Library {
		switch method {
		case "run.list", "case.list", "case.history", "agent.history", "run.get", "run.triage", "case.read",
			"workspace.list", "device.list", "engine.status", "engine.storageStatus", "model.get":
			return true
		}
		return false
	}
	if !s.LiveOnly {
		_, ok := toolWhitelist[method]
		if strings.HasPrefix(method, "web.") {
			return ok && s.webToolsAllowed()
		}
		return ok
	}
	switch method {
	case "device.observe", "device.act", "app.launch", "app.stop", "web.observe", "web.click", "web.fill", "web.scroll":
		if strings.HasPrefix(method, "web.") && !s.webToolsAllowed() {
			return false
		}
		return true
	}
	return false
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
		if stringValue(values["action"]) != "list" {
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

func ValidateTarget(method string, target Target, params json.RawMessage) error {
	if method == "lab.install" {
		return nil
	}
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
		case "case.list", "case.record.start", "catalog.list", "run.start":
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
