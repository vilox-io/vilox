package orchestrator

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func (o *Orchestrator) writeBrief(ctx context.Context, workspace, runID, attemptID string) (string, error) {
	var envelope map[string]any
	if _, err := o.Store.Get(ctx, "report", runID, &envelope); err != nil {
		return "", err
	}
	if envelope["workspaceId"] != workspace {
		return "", errors.New("FORBIDDEN")
	}
	w, guard, err := o.workspaceBoundary(ctx, workspace)
	if err != nil {
		return "", err
	}
	if _, err = verifiedReport(workspace, runID, envelope); err != nil {
		return "", err
	}
	// Summarize only the bytes whose hash was verified. The report view may
	// contain later reconciliation; neither it nor current device state can
	// replace the original sealed facts in a Dev handoff.
	payload, err := base64.StdEncoding.DecodeString(envelope["sealedPayloadBase64"].(string))
	if err != nil {
		return "", err
	}
	var report contracts.RunReport
	if err = contracts.DecodeJSON(payload, &report); err != nil {
		return "", err
	}
	var selected *contracts.Attempt
	if attemptID != "" {
		for index := range report.Attempts {
			attempt := &report.Attempts[index]
			if attempt.AttemptID == attemptID && attempt.RunID == runID && contains(report.Run.AttemptIDs, attemptID) {
				selected = attempt
				break
			}
		}
		if selected == nil {
			return "", errors.New("BRIEF_ATTEMPT_NOT_IN_RUN")
		}
	}
	stem := store.ID("brief")
	sealedName := stem + ".sealed.json"
	text, err := renderBrief(report, selected, envelope["manifestHash"].(string), sealedName, o.Store.Root)
	if err != nil {
		return "", err
	}
	if err = o.checkWorkspaceRevision(ctx, guard); err != nil {
		return "", err
	}
	root, err := filepath.EvalSymlinks(w.Root)
	if err != nil {
		return "", err
	}
	dir := root
	for _, name := range []string{".vilox", "briefs"} {
		dir = filepath.Join(dir, name)
		info, statErr := os.Lstat(dir)
		if errors.Is(statErr, os.ErrNotExist) {
			// Check each existing ancestor before creating its child. MkdirAll
			// would follow a .vilox symlink and mutate its external target first.
			if err = os.Mkdir(dir, 0700); err != nil {
				return "", err
			}
			continue
		}
		if statErr != nil {
			return "", statErr
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("BRIEF_PATH_ESCAPES_WORKSPACE")
		}
		if !info.IsDir() {
			return "", errors.New("BRIEF_PATH_NOT_DIRECTORY")
		}
	}
	if err = o.checkWorkspaceRevision(ctx, guard); err != nil {
		return "", err
	}
	sealedPath := filepath.Join(dir, sealedName)
	if err = os.WriteFile(sealedPath, payload, 0600); err != nil {
		return "", err
	}
	path := filepath.Join(dir, stem+".md")
	if err = os.WriteFile(path, []byte(text), 0600); err != nil {
		return "", errors.Join(err, os.Remove(sealedPath))
	}
	return path, nil
}

func renderBrief(report contracts.RunReport, selected *contracts.Attempt, hash, sealedName, stateRoot string) (string, error) {
	var text strings.Builder
	run := report.Run
	fmt.Fprintln(&text, "# Vilox Dev/Test 交接摘要\n\n以下摘要来自原始封存事实，供 Dev 定位和复现；未分析源码或提出修复结论。")
	fmt.Fprintf(&text, "\n- Workspace：%s\n- Run：%s\n- Definition：%s\n- 封存时间：%s\n- 原完整封存 payload SHA-256（manifestHash）：%s\n- 完整原文：[原封存 JSON](%s)\n", briefText(report.WorkspaceID), briefText(run.RunID), briefText(run.DefinitionHash), briefText(report.SealedAt), hash, sealedName)
	if run.SourceRunID != "" {
		fmt.Fprintf(&text, "\n- 显式来源 Run（sourceRunId，仅关系记录）：%s。\n", briefText(run.SourceRunID))
	}
	fmt.Fprintln(&text, "\nSHA-256 对应同目录 JSON 文件的原始字节，摘要筛选不会生成新的封存哈希。")
	if selected != nil {
		fmt.Fprintf(&text, "\n本摘要仅选中 Attempt %s / Test %s / Device %s；完整 JSON 仍包含原运行全部结果。\n", briefText(selected.AttemptID), briefText(selected.TestID), briefText(selected.DeviceID))
	} else {
		fmt.Fprintf(&text, "\n运行类型：%s；阶段：%s；封存结论：%s；原因：%s。\n", briefText(run.Kind), briefText(run.Lifecycle), briefText(run.Verdict.Headline), briefText(strings.Join(run.Verdict.Reasons, ", ")))
	}
	fmt.Fprintln(&text, "\n## 用例与覆盖")
	if report.ExecutionPlan.Hash != "" {
		fmt.Fprintf(&text, "\n原执行计划 hash：%s。\n", briefText(report.ExecutionPlan.Hash))
	}
	cells := 0
	for _, cell := range report.Matrix {
		if selected != nil && (cell.CellID != selected.CellID) {
			continue
		}
		cells++
		fmt.Fprintf(&text, "\n- %s（%s），设备 %s：applicable=%t，status=%s，最终矩阵结论=%s，原因=%s。\n", briefText(cell.Title), briefText(cell.TestID), briefText(cell.DeviceID), cell.Applicable, briefText(cell.Status), briefText(cell.Verdict.Headline), briefText(strings.Join(cell.Verdict.Reasons, ", ")))
		if cell.PreparationFailure.Code != "" {
			fmt.Fprintf(&text, "  原准备错误：stage=%s，code=%s，causes=%s。\n", briefText(cell.PreparationFailure.Stage), briefText(cell.PreparationFailure.Code), briefText(strings.Join(cell.PreparationFailure.Causes, ", ")))
		}
	}
	if cells == 0 {
		fmt.Fprintln(&text, "\n原报告未封存对应矩阵行；不能据此推断业务覆盖。")
	}
	for _, failure := range run.DeviceFailures {
		if selected == nil || failure.DeviceID == selected.DeviceID {
			fmt.Fprintf(&text, "\n设备阶段错误：device=%s，stage=%s，code=%s，causes=%s。\n", briefText(failure.DeviceID), briefText(failure.Stage), briefText(failure.Code), briefText(strings.Join(failure.Causes, ", ")))
		}
	}
	fmt.Fprintln(&text, "\n## 尝试、期望与实际")
	for _, attempt := range report.Attempts {
		if selected != nil && attempt.AttemptID != selected.AttemptID {
			continue
		}
		fmt.Fprintf(&text, "\n### %s\n\nTest=%s；Device=%s；stage=%s；verdict=%s；原因=%s；evidenceComplete=%t。\n", briefText(attempt.AttemptID), briefText(attempt.TestID), briefText(attempt.DeviceID), briefText(attempt.Lifecycle), briefText(attempt.Verdict.Headline), briefText(strings.Join(attempt.Verdict.Reasons, ", ")), attempt.EvidenceComplete)
		for _, failure := range attempt.AuthorFailures {
			fmt.Fprintf(&text, "\n- 原执行错误：stage=%s，index=%d，code=%s，causeCode=%s，message=%s。\n", briefText(failure.Stage), failure.Index, briefText(failure.Code), briefText(failure.CauseCode), briefText(failure.Message))
		}
		if len(attempt.Checks) == 0 {
			fmt.Fprintln(&text, "\n原尝试无封存检查；不推断业务成功。")
		}
		for _, check := range attempt.Checks {
			fmt.Fprintf(&text, "\n- 检查 %s：source=%s，required=%t，method=%s，sourceStrength=%s；实际 status=%s，message=%s，notRunReason=%s，afterUnknownInput=%t。\n", briefText(check.ObligationID), briefText(check.Source), check.Required, briefText(check.Method), briefText(check.SourceStrength), briefText(check.Status), briefText(check.Message), briefText(check.NotRunReason), check.AfterUnknownInput)
			fmt.Fprintf(&text, "  证据：%s。\n", briefText(strings.Join(check.EvidenceRefs, ", ")))
			if check.Assertion == nil || check.Assertion.State != "available" {
				fmt.Fprintln(&text, "  原期望不可用；不从实际画面或结果反推期望。")
			} else if err := briefJSON(&text, "原执行断言（期望/匹配条件）", check.Assertion); err != nil {
				return "", err
			}
		}
		fmt.Fprintf(&text, "\n尝试证据：%s。\n", briefText(strings.Join(attempt.EvidenceRefs, ", ")))
	}
	inputs := briefInputs(report, selected)
	unknown := false
	fmt.Fprintln(&text, "\n## 原生输入结算")
	if len(inputs) == 0 {
		fmt.Fprintln(&text, "\n该范围无封存原生输入记录。")
	}
	for _, input := range inputs {
		fmt.Fprintf(&text, "\n- %s：attempt=%s，device=%s，operation=%s，settlement=%s，partial=%t，errorCode=%s，session=%s，sequence=%s。\n", briefText(input.InputID), briefText(input.AttemptID), briefText(input.DeviceID), briefText(input.Operation), briefText(input.Settlement), input.Partial, briefText(input.ErrorCode), briefText(input.SessionID), briefText(input.Sequence))
		fmt.Fprintf(&text, "  payloadHash=%s；原错误阶段=%s；原始 causes=%s。\n", briefText(input.PayloadHash), briefText(input.Diagnostic.Stage), briefText(strings.Join(input.Diagnostic.Causes, ", ")))
		if input.Operation == "install" || input.Operation == "launch" || input.Operation == "reset" {
			if err := briefJSON(&text, "原包/启动/重置参数", input.Payload); err != nil {
				return "", err
			}
		}
		if input.Settlement == "running" || input.Settlement == "interrupted" {
			unknown = true
			fmt.Fprintln(&text, "  **效果未知：不得重放该输入或直接重跑用例；先核对原 inputId 的实际效果与归属，取得结算及恢复证据。**")
		}
	}
	fmt.Fprintln(&text, "\n## 必要资源与复现资产")
	blocked := false
	resources := append([]contracts.ResourceClosure{}, run.Cleanup...)
	for _, attempt := range report.Attempts {
		if selected == nil || attempt.AttemptID == selected.AttemptID {
			resources = append(resources, attempt.Cleanup...)
		}
	}
	seen := map[string]bool{}
	for _, resource := range resources {
		if selected != nil && (resource.DeviceID != "" && resource.DeviceID != selected.DeviceID || resource.OwnerScope == "attempt" && resource.OwnerID != selected.AttemptID) || seen[resource.ResourceID] {
			continue
		}
		seen[resource.ResourceID] = true
		if (!resource.Critical && !resource.RequiredForVerdict) || resource.Status == "closed" || resource.Status == "superseded" && resource.ProofRef != "" {
			continue
		}
		blocked = true
		fmt.Fprintf(&text, "\n- 未关闭必要资源：%s，kind=%s，owner=%s/%s，status=%s，reason=%s，proof=%s。\n", briefText(resource.ResourceID), briefText(resource.Kind), briefText(resource.OwnerScope), briefText(resource.OwnerID), briefText(resource.Status), briefText(resource.Reason), briefText(resource.ProofRef))
	}
	if !blocked {
		fmt.Fprintln(&text, "\n该范围封存事实未列出尚未关闭的必要资源。")
	}
	fmt.Fprintln(&text, "\n设备快照记录 Engine 冻结已有事实的阶段和时间；不是当前设备状态或该时刻的新 OS 查询。selection 仅代表原选择期，attempt_start 才对应指定尝试起点。")
	selections, starts := map[string]bool{}, map[string]bool{}
	for _, snapshot := range report.DeviceSnapshots {
		device := snapshot.Device
		if selected != nil && (device.DeviceID != selected.DeviceID || snapshot.Phase == "attempt_start" && snapshot.AttemptID != selected.AttemptID) {
			continue
		}
		if snapshot.Phase == "selection" {
			selections[device.DeviceID] = true
		}
		if snapshot.Phase == "attempt_start" {
			starts[snapshot.AttemptID] = true
		}
		fmt.Fprintf(&text, "\n- 设备事实：%s，phase=%s，capturedAt=%s，attempt=%s，session=%s，epoch=%s，platform=%s，kind=%s，model=%s，OS=%s，identityRef=%s，boot=%s，generation=%s。\n", briefText(device.DeviceID), briefText(snapshot.Phase), briefText(snapshot.CapturedAt), briefText(snapshot.AttemptID), briefText(device.SessionID), briefText(device.Epoch), briefText(device.Platform), briefText(device.Kind), briefText(device.Model), briefText(device.OSVersion), briefText(device.PlatformIdentityRef), briefText(device.BootIdentity), briefText(device.ConnectionGeneration))
	}
	for _, id := range run.DeviceIDs {
		if (selected == nil || id == selected.DeviceID) && !selections[id] {
			fmt.Fprintf(&text, "\n- 设备 %s：原 selection 快照缺失，不能由当前设备状态补充。\n", briefText(id))
		}
	}
	for _, attempt := range report.Attempts {
		if (selected == nil || attempt.AttemptID == selected.AttemptID) && !starts[attempt.AttemptID] {
			fmt.Fprintf(&text, "\n- Attempt %s / Device %s：attempt_start 快照缺失；未取得可封存的尝试起点设备事实（lifecycle=%s），不能推定当时会话或 epoch。\n", briefText(attempt.AttemptID), briefText(attempt.DeviceID), briefText(attempt.Lifecycle))
		}
	}
	fmt.Fprintln(&text, "\n## 尝试开始时已有的 App 安装历史\n\n以下记录只说明该次尝试原生操作前已有的 Engine 安装回执；不证明当时设备整包字节或 App 版本已读回，也不能证明后续 reinstall 或外部安装后的包。")
	appStarts := map[string]bool{}
	for _, snapshot := range report.AppReceipts {
		if selected != nil && snapshot.AttemptID != selected.AttemptID {
			continue
		}
		appStarts[snapshot.AttemptID] = true
		fmt.Fprintf(&text, "\n- Attempt %s / Device %s / App %s：phase=%s，capturedAt=%s，status=%s，devicePackageBytes=%s；原因：%s。\n", briefText(snapshot.AttemptID), briefText(snapshot.DeviceID), briefText(snapshot.TargetAppID), briefText(snapshot.Phase), briefText(snapshot.CapturedAt), briefText(snapshot.Status), briefText(snapshot.DevicePackageBytes), briefText(snapshot.Reason))
		if snapshot.Status == "recorded" {
			if snapshot.SourceKind == "management" {
				fmt.Fprintf(&text, "  原安装管理 operation=%s，receipt=%s，outcome=%s，source=%s；提交安装包 SHA-256=%s，bytes=%s；平台身份=%s。\n", briefText(snapshot.Operation.OperationID), briefText(snapshot.Receipt.ReceiptID), briefText(snapshot.Receipt.Outcome), briefText(snapshot.Source.SourceID), briefText(snapshot.Source.ArtifactHash), briefText(snapshot.Source.ArtifactSize), briefText(snapshot.Source.PlatformIdentityRef))
			} else if snapshot.SourceKind == "native" {
				fmt.Fprintf(&text, "  原生安装 input=%s，settlement=%s，originKind=%s，terminalBasis=%s；提交安装包 SHA-256=%s，bytes=%s；平台身份=%s。\n", briefText(snapshot.NativeInput.InputID), briefText(snapshot.NativeInput.Settlement), briefText(snapshot.NativeSource.OriginKind), briefText(snapshot.NativeSource.Receipt.TerminalBasis), briefText(snapshot.NativeSource.ArtifactHash), briefText(snapshot.NativeSource.ArtifactSize), briefText(snapshot.NativeSource.PlatformIdentityRef))
				if snapshot.NativeSource.OriginKind == "lifecycle_source" {
					fmt.Fprintf(&text, "  原 LifecycleSource=%s，以上原回执由其关闭检查（inspection）保留。\n", briefText(snapshot.NativeSource.SourceID))
				} else if snapshot.NativeSource.OriginKind == "frozen_definition" {
					fmt.Fprintf(&text, "  原安装 run=%s，固定 definition=%s，冻结包平台=%s，runtimeKinds=%s，extension=%s。此来源关联原输入回执与冻结 definition，没有 LifecycleSource inspection；不证明已读回设备整包字节。\n", briefText(snapshot.NativeSource.RunID), briefText(snapshot.NativeSource.DefinitionHash), briefText(snapshot.NativeSource.FrozenArtifact.Platform), briefText(strings.Join(snapshot.NativeSource.FrozenArtifact.RuntimeKinds, ",")), briefText(snapshot.NativeSource.FrozenArtifact.Extension))
				}
			}
		}
		if err := briefJSON(&text, "原安装历史快照（完整来源与原回执）", snapshot); err != nil {
			return "", err
		}
	}
	for _, attempt := range report.Attempts {
		if (selected == nil || attempt.AttemptID == selected.AttemptID) && !appStarts[attempt.AttemptID] {
			fmt.Fprintf(&text, "\n- Attempt %s：开始时安装历史未记录，不能从当前包或其他尝试补充。\n", briefText(attempt.AttemptID))
		}
	}
	if err := briefDefinition(&text, report, selected); err != nil {
		return "", err
	}
	for _, snapshot := range report.NetworkRuleSnapshots {
		if selected == nil || snapshot.AttemptID == selected.AttemptID {
			fmt.Fprintf(&text, "\n- 原 Mock：attempt=%s，binding=%s，baseRevision=%s，rulesHash=%s，applications=%s。\n", briefText(snapshot.AttemptID), briefText(snapshot.BindingID), briefText(snapshot.BaseRevision), briefText(snapshot.RulesHash), briefText(strings.Join(snapshot.Applications, ", ")))
		}
	}
	for _, binding := range report.NetworkBindingSnapshots {
		if selected == nil || binding.AttemptID == selected.AttemptID {
			fmt.Fprintf(&text, "\n- 原网络绑定快照：%s，attempt=%s，sha256=%s；原始 bodyBase64 保留在完整 JSON。\n", briefText(binding.BindingID), briefText(binding.AttemptID), binding.Sha256)
		}
	}
	fmt.Fprintln(&text, "\n包的版本、二进制哈希和安装收据如未在原封存事实中提供，仍属缺项；设备型号或 App ID 不能代替包来源。")
	fmt.Fprintln(&text, "\n## 可核查命令与复现边界")
	cli := "vilox --state " + briefShell(stateRoot) + " --workspace " + briefShell(report.WorkspaceID)
	fmt.Fprintf(&text, "\n```sh\n%s test status --run-id %s\n%s trace show --run-id %s\nshasum -a 256 %s\n```\n", cli, briefShell(run.RunID), cli, briefShell(run.RunID), briefShell(sealedName))
	fmt.Fprintln(&text, "\n哈希校验命令在摘要所在目录执行。复现前核对原包、登录/业务数据、环境及 Mock，确认当前设备和资源可用；命令不会重建缺失的前置条件。")
	switch {
	case unknown || blocked:
		fmt.Fprintln(&text, "\n存在未知输入或未关闭必要资源，暂不提供执行重跑命令。")
	case run.Kind == "exploration":
		fmt.Fprintln(&text, "\n此为探索定义；不能使用 Worker definition 重跑入口。原 explorationDefinition 与生成草稿引用在完整 JSON，需先审阅并冻结可执行用例。")
	case len(run.NetworkSessions) > 0:
		fmt.Fprintln(&text, "\n原运行显式借用了网络 Session。当前 CLI test 不接受 networkSessions；需通过 Studio/MCP 按原 definition 重新准备并选择有效 Session 后启动，不能复用旧授权或以无网络命令冒充同场景复现。")
	default:
		devices := run.DeviceIDs
		if selected != nil {
			devices = []string{selected.DeviceID}
		}
		command := cli + " test --definition " + briefShell(run.DefinitionHash) + " --source-run " + briefShell(run.RunID)
		for _, device := range devices {
			command += " --device " + briefShell(device)
		}
		fmt.Fprintf(&text, "\n在同一 Runtime 仍保有该冻结 definition，且前置条件已恢复时，可启动新的回归运行：\n\n```sh\n%s\n```\n", command)
		fmt.Fprintln(&text, "\n执行集合由原冻结 definition.Config.run.testIds（若声明）决定。此命令执行该定义在所列设备上的全部选中用例，不是单 attempt/单 case 过滤，也不重新产生原 qualification 证明。")
	}
	return text.String(), nil
}

func briefDefinition(text *strings.Builder, report contracts.RunReport, selected *contracts.Attempt) error {
	if report.Definition == nil {
		context := map[string]any{}
		for _, field := range []string{"goal", "inputs", "until", "web", "execution"} {
			if value, exists := report.ExplorationDefinition[field]; exists {
				context[field] = value
			}
		}
		fmt.Fprintln(text, "\n完整 explorationDefinition 的设备目标、App 与环境引用保留在原封存 JSON。")
		return briefJSON(text, "原探索目标与前置输入", context)
	}
	var definition struct {
		Manifest          []map[string]any `json:"manifest"`
		WorkspaceSnapshot map[string]any   `json:"workspaceSnapshot"`
		SelectedProject   any              `json:"selectedProject"`
		PlanningContext   any              `json:"planningContext"`
	}
	raw, err := json.Marshal(report.Definition)
	if err != nil {
		return err
	}
	if err = contracts.DecodeJSON(raw, &definition); err != nil {
		return err
	}
	if selected != nil {
		for _, device := range report.Devices {
			if device.DeviceID != selected.DeviceID {
				continue
			}
			for _, field := range []string{"apps", "allowedApps"} {
				if apps, ok := definition.WorkspaceSnapshot[field].(map[string]any); ok {
					matching := map[string]any{}
					if value, exists := apps[device.Platform]; exists {
						matching[device.Platform] = value
					}
					definition.WorkspaceSnapshot[field] = matching
				}
			}
		}
	}
	planned := map[string]bool{}
	for _, cell := range report.ExecutionPlan.Cells {
		if id, ok := cell["testId"].(string); ok {
			planned[id] = true
		}
	}
	for _, test := range definition.Manifest {
		id, _ := test["testId"].(string)
		if selected != nil && id == selected.TestID || selected == nil && (len(planned) == 0 || planned[id]) {
			if err = briefJSON(text, "原 case/变体、文件、数据及网络选项", test); err != nil {
				return err
			}
		}
	}
	for _, section := range []struct {
		title string
		value any
	}{
		{"原 App ID、网络环境与后端范围", definition.WorkspaceSnapshot},
		{"原项目选择", definition.SelectedProject},
		{"原需求/Dev 交接来源", definition.PlanningContext},
	} {
		if err = briefJSON(text, section.title, section.value); err != nil {
			return err
		}
	}
	return nil
}

func briefInputs(report contracts.RunReport, selected *contracts.Attempt) []contracts.NativeInput {
	inputs := append([]contracts.NativeInput{}, report.NativeInputs...)
	for _, attempt := range report.Attempts {
		inputs = append(inputs, attempt.Inputs...)
	}
	seen := map[string]bool{}
	result := []contracts.NativeInput{}
	for _, input := range inputs {
		if selected != nil && input.AttemptID != selected.AttemptID && !(input.AttemptID == "" && input.DeviceID == selected.DeviceID) || seen[input.InputID] {
			continue
		}
		seen[input.InputID] = true
		result = append(result, input)
	}
	return result
}

func briefJSON(text *strings.Builder, title string, value any) error {
	if value == nil {
		return nil
	}
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	fmt.Fprintf(text, "\n%s：\n\n```json\n%s\n```\n", title, raw)
	return nil
}

func briefText(value string) string {
	return strings.NewReplacer("\\", "\\\\", "`", "\\`", "*", "\\*", "_", "\\_", "[", "\\[", "]", "\\]", "<", "&lt;", ">", "&gt;", "\r", "\\r", "\n", "\\n").Replace(value)
}

func briefShell(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'" }
