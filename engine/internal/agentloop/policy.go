package agentloop

import (
	"encoding/json"
	"errors"
	"strings"
)

var toolWhitelist = map[string]bool{
	"device.list":     true,
	"device.observe":  true,
	"device.act":      true,
	"device.prepare":  true,
	"device.logs":     true,
	"app.install":     true,
	"app.launch":      true,
	"app.stop":        true,
	"case.list":       true,
	"case.read":       true,
	"case.check":      true,
	"case.save":       true,
	"case.qualify":    true,
	"run.start":       true,
	"run.get":         true,
	"run.list":        true,
	"run.cancel":      true,
	"run.triage":      true,
	"capture.start":   true,
	"capture.stop":    true,
	"capture.flows":   true,
	"capture.flow":    true,
	"capture.ca":      true,
	"mock.list":       true,
	"mock.fromFlow":   true,
	"mock.save":       true,
	"mock.scene":      true,
	"mock.select":     true,
	"env.get":         true,
	"env.vars.get":    true,
	"plugin.list":     true,
	"plugin.invoke":   true,
	"model.get":       true,
	"context.sources": true,
	"context.search":  true,
	"context.read":    true,
	"task.plan":       true,
	"task.start":      true,
	"task.get":        true,
	"task.list":       true,
}

func (s Session) allowedTool(method string) bool {
	if !s.LiveOnly {
		return toolWhitelist[method]
	}
	switch method {
	case "device.observe", "device.act", "app.launch", "app.stop":
		return true
	}
	return false
}

func RiskApproval(method string, params json.RawMessage) (kind, reason string) {
	switch method {
	case "device.observe":
		if question := stringValue(decode(params)["visualQuestion"]); question != "" {
			return "screen_review", "将当前设备截图发送给工作区视觉模型，以回答「" + question + "」"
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
	if target.WorkspaceID == "" {
		return errors.New("AGENT_TARGET_WORKSPACE_REQUIRED")
	}
	var x struct {
		WorkspaceID string   `json:"workspaceId"`
		DeviceID    string   `json:"deviceId"`
		DeviceIDs   []string `json:"deviceIds"`
	}
	_ = json.Unmarshal(params, &x)
	if x.WorkspaceID != "" && x.WorkspaceID != target.WorkspaceID {
		return errors.New("AGENT_WORKSPACE_SWITCH_DENIED")
	}
	if target.DeviceID == "" {
		return nil
	}
	if x.DeviceID != "" && x.DeviceID != target.DeviceID {
		return errors.New("AGENT_DEVICE_SWITCH_DENIED")
	}
	for _, id := range x.DeviceIDs {
		if id != "" && id != target.DeviceID {
			return errors.New("AGENT_DEVICE_SWITCH_DENIED")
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
