package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
)

var assistPlatforms = []string{"android", "ios", "harmony"}
var assistRuntimeKinds = []string{"simulator", "physical"}

type assistCase struct {
	CaseID         string
	Title          string
	DefinitionHash string
	Tests          []workersup.ManifestTest
}

type assistActionRule struct {
	action string
	terms  []string
}

var assistActionRules = []assistActionRule{
	{action: "rerun", terms: []string{"重跑", "再跑", "rerun"}},
	{action: "capture", terms: []string{"抓包", "抓一下", "capture"}},
	{action: "mock", terms: []string{"mock", "模拟接口", "返回空"}},
	{action: "triage", terms: []string{"为什么失败", "原因", "triage"}},
	{action: "explore", terms: []string{"探索", "explore"}},
	{action: "run", terms: []string{"跑", "运行", "执行", "测试", "测"}},
}

var assistPlatformTerms = map[string][]string{
	"android": {"安卓", "android"},
	"ios":     {"苹果", "ios", "iphone", "ipad"},
	"harmony": {"鸿蒙", "harmony", "harmonyos"},
}

var assistRuntimeTerms = map[string][]string{
	"simulator": {"模拟器", "simulator", "emulator"},
	"physical":  {"真机", "手机实机", "physical"},
}

var assistFillers = []string{
	"在", "上", "一下", "一次", "的", "用例", "所有", "相关", "都要", "都", "和", "跟", "与",
	"把", "接口", "成空", "这个", "那个", "看看", "随便", "请", "帮我", "给我", "我想", "想要", "要",
}

type assistPage struct {
	id     string
	label  string
	labels []string
}

var assistPages = []assistPage{
	{id: "home", label: "首页", labels: []string{"home"}},
	{id: "devices", label: "设备", labels: []string{"devices", "device"}},
	{id: "cases", label: "用例", labels: []string{"cases", "case"}},
	{id: "runs", label: "运行", labels: []string{"runs", "run"}},
	{id: "network", label: "抓包", labels: []string{"network", "capture"}},
	{id: "plugins", label: "插件", labels: []string{"plugins", "plugin"}},
	{id: "settings", label: "设置", labels: []string{"settings", "setting"}},
}

// Plan resolves one natural-language request into the current workspace's real
// cases and devices. The model may only name intent; all IDs come from Engine
// facts.
func (o *Orchestrator) Plan(ctx context.Context, workspace, text string, contextRunID string, gateway *model.Gateway) (contracts.AssistPlan, error) {
	intent, source := o.assistIntent(ctx, workspace, text, gateway)
	devices := []contracts.Device{}
	cases := []assistCase{}
	var err error
	switch intent.Action {
	case "run", "rerun", "capture", "explore", "search":
		devices, err = o.assistLiveDevices(ctx)
		if err != nil {
			return contracts.AssistPlan{}, err
		}
	}
	switch intent.Action {
	case "run", "rerun", "search":
		cases, err = o.assistCases(ctx, workspace)
		if err != nil {
			return contracts.AssistPlan{}, err
		}
	}
	plan := contracts.AssistPlan{
		Action:   intent.Action,
		Intent:   intent,
		Resolved: contracts.AssistResolved{Cases: []contracts.AssistResolvedCase{}, Devices: []contracts.AssistResolvedDevice{}},
		Source:   source,
	}
	switch intent.Action {
	case "run":
		plan.Resolved.Devices, plan.Resolved.Cases = resolveRunTargets(intent, devices, cases)
	case "rerun":
		run, found, err := o.assistRerunRun(ctx, workspace, contextRunID)
		if err != nil {
			return contracts.AssistPlan{}, err
		}
		if found {
			plan.RunID = run.RunID
			plan.Resolved.Cases, err = o.assistRunFailureCases(ctx, run, cases)
			if err != nil {
				return contracts.AssistPlan{}, err
			}
			plan.Resolved.Devices = assistOnlineRunDevices(run, devices)
		}
	case "capture":
		plan.Resolved.Devices = resolveCaptureDevices(intent, devices)
	case "mock":
	case "triage":
		run, found, err := o.assistTriageRun(ctx, workspace, contextRunID)
		if err != nil {
			return contracts.AssistPlan{}, err
		}
		if found {
			plan.RunID = run.RunID
		}
	case "explore":
		plan.Resolved.Devices = resolveExploreDevices(intent, devices)
	case "search":
		plan.Alternatives = searchAssistAlternatives(text, intent, devices, cases)
	default:
		return contracts.AssistPlan{}, errors.New("ASSIST_ACTION_INVALID")
	}
	plan.Summary = assistSummary(plan, text)
	if err := contracts.Validate("AssistPlan", plan); err != nil {
		return contracts.AssistPlan{}, err
	}
	return plan, nil
}

func (o *Orchestrator) assistIntent(ctx context.Context, workspace, text string, gateway *model.Gateway) (contracts.AssistIntent, string) {
	if gateway != nil {
		config, session, err := gateway.Start(ctx, workspace, model.AssistCapability)
		if err == nil {
			goal := "把用户的一句话解析为 Vilox 操作意图。只输出 AssistIntent，不输出任何用例、设备或运行 ID；Engine 会用当前工作区事实解析对象。无法从这句话确定的字段留空。\n用户指令：" + text
			value, generateErr := gateway.Generate(ctx, workspace, workspace, config, session, "AssistIntent", nil, goal)
			if generateErr == nil {
				raw, marshalErr := json.Marshal(value)
				var intent contracts.AssistIntent
				var decodeErr error
				if marshalErr == nil {
					decodeErr = contracts.DecodeJSON(raw, &intent)
				}
				if marshalErr == nil && decodeErr == nil {
					return intent, "model"
				}
				slog.WarnContext(ctx, "assist model output could not be decoded", "workspaceId", workspace, "error", errors.Join(marshalErr, decodeErr))
			} else {
				slog.WarnContext(ctx, "assist model plan failed", "workspaceId", workspace, "error", generateErr)
			}
		} else if err.Error() != "MODEL_CAPABILITY_NOT_CONFIGURED" {
			slog.WarnContext(ctx, "assist model capability unavailable", "workspaceId", workspace, "error", err)
		}
	}
	return parseIntentKeywords(text), "keywords"
}

func parseIntentKeywords(text string) contracts.AssistIntent {
	intent := contracts.AssistIntent{Action: "search"}
	for _, rule := range assistActionRules {
		if assistAnyTerm(text, rule.terms) {
			intent.Action = rule.action
			break
		}
	}
	for _, platform := range assistPlatforms {
		if assistAnyTerm(text, assistPlatformTerms[platform]) {
			intent.Platforms = append(intent.Platforms, platform)
		}
	}
	for _, kind := range assistRuntimeKinds {
		if assistAnyTerm(text, assistRuntimeTerms[kind]) {
			intent.RuntimeKinds = append(intent.RuntimeKinds, kind)
		}
	}

	query := text
	for _, rule := range assistActionRules {
		for _, term := range rule.terms {
			query = removeAssistTerm(query, term)
		}
	}
	for _, terms := range assistPlatformTerms {
		for _, term := range terms {
			query = removeAssistTerm(query, term)
		}
	}
	for _, terms := range assistRuntimeTerms {
		for _, term := range terms {
			query = removeAssistTerm(query, term)
		}
	}
	for _, term := range assistFillers {
		query = removeAssistTerm(query, term)
	}
	switch intent.Action {
	case "rerun":
		for _, term := range []string{"昨天", "上次", "前一次", "失败", "刚才"} {
			query = removeAssistTerm(query, term)
		}
	case "capture":
		for _, term := range []string{"的包", "包"} {
			query = removeAssistTerm(query, term)
		}
	case "triage":
		for _, term := range []string{"刚才", "失败", "为什么"} {
			query = removeAssistTerm(query, term)
		}
	case "explore":
		query = removeAssistTerm(query, "流程")
	}
	if query = normalizeAssistQuery(query); query != "" {
		intent.CaseQuery = query
	}
	return intent
}

func (o *Orchestrator) assistLiveDevices(ctx context.Context) ([]contracts.Device, error) {
	devices, err := o.Authority.List(ctx, false)
	if err != nil {
		return nil, err
	}
	result := []contracts.Device{}
	for _, device := range devices {
		if device.Presence.Status == "present" && assistResolvableDevice(device) {
			result = append(result, device)
		}
	}
	return result, nil
}

func (o *Orchestrator) assistCases(ctx context.Context, workspace string) ([]assistCase, error) {
	rows, err := o.Store.List(ctx, "case_version", workspace)
	if err != nil {
		return nil, err
	}
	latest := map[string]contracts.CaseVersion{}
	for _, raw := range rows {
		var version contracts.CaseVersion
		if err := contracts.DecodeJSON(raw, &version); err != nil {
			return nil, err
		}
		if version.WorkspaceID != workspace || version.Draft {
			continue
		}
		if current, exists := latest[version.CaseID]; !exists || version.Version > current.Version {
			latest[version.CaseID] = version
		}
	}
	result := []assistCase{}
	for _, version := range latest {
		var definition workersup.Definition
		if _, err := o.Store.Get(ctx, "definition", version.DefinitionHash, &definition); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			return nil, err
		}
		if definition.WorkspaceID != workspace {
			return nil, errors.New("FORBIDDEN")
		}
		if len(definition.Manifest) == 0 {
			continue
		}
		result = append(result, assistCase{CaseID: version.CaseID, Title: version.Title, DefinitionHash: version.DefinitionHash, Tests: definition.Manifest})
	}
	sort.SliceStable(result, func(i, j int) bool {
		if result[i].Title != result[j].Title {
			return result[i].Title < result[j].Title
		}
		return result[i].CaseID < result[j].CaseID
	})
	return result, nil
}

func resolveRunTargets(intent contracts.AssistIntent, devices []contracts.Device, cases []assistCase) ([]contracts.AssistResolvedDevice, []contracts.AssistResolvedCase) {
	resolvedDevices := filterAssistDevices(devices, intent.Platforms, intent.RuntimeKinds, intent.DeviceQuery, false)
	resolvedCases := filterAssistCases(cases, intent.CaseQuery, intent.Platforms, intent.RuntimeKinds)
	if intent.CaseQuery != "" && intent.DeviceQuery == "" && len(resolvedCases) == 0 {
		mentions := filterAssistDevices(devices, intent.Platforms, intent.RuntimeKinds, intent.CaseQuery, true)
		if len(mentions) > 0 {
			resolvedDevices = mentions
			resolvedCases = filterAssistCases(cases, "", intent.Platforms, intent.RuntimeKinds)
		}
	}
	return resolvedDevices, resolvedCases
}

func resolveCaptureDevices(intent contracts.AssistIntent, devices []contracts.Device) []contracts.AssistResolvedDevice {
	return filterAssistDevices(devices, intent.Platforms, intent.RuntimeKinds, intent.DeviceQuery, false)
}

func resolveExploreDevices(intent contracts.AssistIntent, devices []contracts.Device) []contracts.AssistResolvedDevice {
	resolved := filterAssistDevices(devices, intent.Platforms, intent.RuntimeKinds, intent.DeviceQuery, false)
	if intent.DeviceQuery == "" && intent.CaseQuery != "" {
		if mentions := filterAssistDevices(devices, intent.Platforms, intent.RuntimeKinds, intent.CaseQuery, true); len(mentions) > 0 {
			return mentions
		}
	}
	return resolved
}

func filterAssistCases(cases []assistCase, query string, platforms, runtimeKinds []string) []contracts.AssistResolvedCase {
	result := []contracts.AssistResolvedCase{}
	for _, candidate := range cases {
		if !assistCaseApplies(candidate, platforms, runtimeKinds) || !assistCaseMatches(candidate, query) {
			continue
		}
		result = append(result, contracts.AssistResolvedCase{
			CaseID:         candidate.CaseID,
			Title:          candidate.Title,
			DefinitionHash: candidate.DefinitionHash,
			Platforms:      assistCasePlatforms(candidate, platforms, runtimeKinds),
		})
	}
	return result
}

func filterAssistDevices(devices []contracts.Device, platforms, runtimeKinds []string, query string, mention bool) []contracts.AssistResolvedDevice {
	result := []contracts.AssistResolvedDevice{}
	for _, device := range devices {
		if !assistResolvableDevice(device) || !assistDeviceApplies(device, platforms, runtimeKinds) || !assistDeviceMatches(device, query, mention) {
			continue
		}
		result = append(result, contracts.AssistResolvedDevice{DeviceID: device.DeviceID, Label: assistDeviceLabel(device), Platform: device.Platform, Kind: device.Kind})
	}
	return result
}

func assistCaseApplies(candidate assistCase, platforms, runtimeKinds []string) bool {
	if len(platforms) == 0 && len(runtimeKinds) == 0 {
		return true
	}
	for _, test := range candidate.Tests {
		for _, platform := range assistPlatformSelection(platforms) {
			for _, kind := range assistRuntimeSelection(runtimeKinds) {
				if testApplies(test, contracts.Device{Platform: platform, Kind: kind}) {
					return true
				}
			}
		}
	}
	return false
}

func assistCasePlatforms(candidate assistCase, platforms, runtimeKinds []string) []string {
	result := []string{}
	for _, platform := range assistPlatformSelection(platforms) {
		for _, kind := range assistRuntimeSelection(runtimeKinds) {
			applies := false
			for _, test := range candidate.Tests {
				if testApplies(test, contracts.Device{Platform: platform, Kind: kind}) {
					applies = true
					break
				}
			}
			if applies && !contains(result, platform) {
				result = append(result, platform)
			}
		}
	}
	return result
}

func assistCaseMatches(candidate assistCase, query string) bool {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return true
	}
	values := []string{candidate.Title}
	for _, test := range candidate.Tests {
		values = append(values, test.Title, test.File, filepath.Dir(test.File))
		for key, value := range test.Row {
			values = append(values, key, value)
		}
	}
	for _, value := range values {
		if strings.Contains(strings.ToLower(value), query) {
			return true
		}
	}
	return false
}

func assistDeviceApplies(device contracts.Device, platforms, runtimeKinds []string) bool {
	return (len(platforms) == 0 || contains(platforms, device.Platform)) && (len(runtimeKinds) == 0 || contains(runtimeKinds, device.Kind))
}

func assistDeviceMatches(device contracts.Device, query string, mention bool) bool {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return true
	}
	fields := []string{device.Alias, device.Model, device.DeviceID}
	for _, field := range fields {
		if field != "" && strings.Contains(strings.ToLower(field), query) {
			return true
		}
	}
	if mention {
		tokens := strings.Fields(query)
		for _, field := range []string{device.Alias, device.Model} {
			field = strings.ToLower(field)
			if field == "" {
				continue
			}
			for _, token := range tokens {
				if len([]rune(token)) >= 3 && (strings.Contains(field, token) || strings.Contains(token, field)) {
					return true
				}
			}
		}
	}
	return false
}

func assistResolvableDevice(device contracts.Device) bool {
	return contains(assistPlatforms, device.Platform) && contains(assistRuntimeKinds, device.Kind)
}

func assistPlatformSelection(platforms []string) []string {
	if len(platforms) == 0 {
		return assistPlatforms
	}
	return platforms
}

func assistRuntimeSelection(runtimeKinds []string) []string {
	if len(runtimeKinds) == 0 {
		return assistRuntimeKinds
	}
	return runtimeKinds
}

func (o *Orchestrator) assistRerunRun(ctx context.Context, workspace, contextRunID string) (contracts.Run, bool, error) {
	if contextRunID != "" {
		run, err := o.Status(ctx, workspace, contextRunID)
		return run, err == nil, err
	}
	runs, err := o.assistRuns(ctx, workspace)
	if err != nil {
		return contracts.Run{}, false, err
	}
	for index := len(runs) - 1; index >= 0; index-- {
		if runs[index].Kind == "regression" && runs[index].SealedAt != "" {
			return runs[index], true, nil
		}
	}
	return contracts.Run{}, false, nil
}

func (o *Orchestrator) assistTriageRun(ctx context.Context, workspace, contextRunID string) (contracts.Run, bool, error) {
	if contextRunID != "" {
		run, err := o.Status(ctx, workspace, contextRunID)
		return run, err == nil, err
	}
	runs, err := o.assistRuns(ctx, workspace)
	if err != nil {
		return contracts.Run{}, false, err
	}
	for index := len(runs) - 1; index >= 0; index-- {
		if runs[index].SealedAt != "" && runs[index].Verdict.Headline == "fail" {
			return runs[index], true, nil
		}
	}
	return contracts.Run{}, false, nil
}

func (o *Orchestrator) assistRuns(ctx context.Context, workspace string) ([]contracts.Run, error) {
	rows, err := o.Store.List(ctx, "run", workspace)
	if err != nil {
		return nil, err
	}
	result := []contracts.Run{}
	for _, raw := range rows {
		if contracts.Validate("Run", raw) != nil {
			continue
		}
		var run contracts.Run
		if contracts.DecodeJSON(raw, &run) != nil || run.WorkspaceID != workspace {
			continue
		}
		result = append(result, run)
	}
	sort.SliceStable(result, func(i, j int) bool {
		if result[i].CreatedAt != result[j].CreatedAt {
			return result[i].CreatedAt < result[j].CreatedAt
		}
		return result[i].RunID < result[j].RunID
	})
	return result, nil
}

func (o *Orchestrator) assistRunFailureCases(ctx context.Context, run contracts.Run, cases []assistCase) ([]contracts.AssistResolvedCase, error) {
	if run.Kind == "exploration" {
		return []contracts.AssistResolvedCase{}, nil
	}
	plan, err := o.runPlan(ctx, run)
	if err != nil {
		return nil, err
	}
	attempts := []contracts.Attempt{}
	for _, id := range run.AttemptIDs {
		var attempt contracts.Attempt
		if _, err := o.Store.Get(ctx, "attempt", id, &attempt); err != nil {
			return nil, err
		}
		attempts = append(attempts, attempt)
	}
	result := []contracts.AssistResolvedCase{}
	index := map[string]int{}
	for _, cell := range caseResults(run, plan, attempts) {
		if !cell.Applicable || cell.Verdict.Headline != "fail" {
			continue
		}
		caseID, title := assistCaseIdentity(cases, run.DefinitionHash, cell.TestID)
		if caseID == "" {
			caseID, title = cell.TestID, cell.Title
		}
		key := cell.TestID
		if existing, ok := index[key]; ok {
			result[existing].Platforms = appendAssistUnique(result[existing].Platforms, cell.Platform)
			continue
		}
		index[key] = len(result)
		result = append(result, contracts.AssistResolvedCase{CaseID: caseID, Title: title, DefinitionHash: run.DefinitionHash, Platforms: []string{cell.Platform}})
	}
	return result, nil
}

func assistCaseIdentity(cases []assistCase, definitionHash, testID string) (string, string) {
	for _, candidate := range cases {
		if candidate.DefinitionHash != definitionHash {
			continue
		}
		for _, test := range candidate.Tests {
			if test.TestID == testID {
				return candidate.CaseID, candidate.Title
			}
		}
	}
	return "", ""
}

func assistOnlineRunDevices(run contracts.Run, live []contracts.Device) []contracts.AssistResolvedDevice {
	byID := map[string]contracts.Device{}
	for _, device := range live {
		byID[device.DeviceID] = device
	}
	result := []contracts.AssistResolvedDevice{}
	for _, id := range run.DeviceIDs {
		if device, ok := byID[id]; ok {
			result = append(result, contracts.AssistResolvedDevice{DeviceID: device.DeviceID, Label: assistDeviceLabel(device), Platform: device.Platform, Kind: device.Kind})
		}
	}
	return result
}

func searchAssistAlternatives(text string, intent contracts.AssistIntent, devices []contracts.Device, cases []assistCase) []contracts.AssistAlternative {
	caseQuery := strings.TrimSpace(intent.CaseQuery)
	if caseQuery == "" {
		caseQuery = strings.TrimSpace(text)
	}
	deviceQuery := strings.TrimSpace(intent.DeviceQuery)
	if deviceQuery == "" {
		deviceQuery = caseQuery
	}
	result := []contracts.AssistAlternative{}
	for _, candidate := range cases {
		if len(result) >= 5 || !assistCaseApplies(candidate, intent.Platforms, intent.RuntimeKinds) || !assistCaseMatches(candidate, caseQuery) {
			continue
		}
		result = append(result, contracts.AssistAlternative{Kind: "case", ID: candidate.CaseID, Label: candidate.Title})
	}
	devicesAdded := 0
	for _, device := range devices {
		if devicesAdded >= 5 || !assistDeviceApplies(device, intent.Platforms, intent.RuntimeKinds) || !assistDeviceMatches(device, deviceQuery, true) {
			continue
		}
		result = append(result, contracts.AssistAlternative{Kind: "device", ID: device.DeviceID, Label: assistDeviceLabel(device)})
		devicesAdded++
	}
	pagesAdded := 0
	for _, page := range assistPages {
		if pagesAdded >= 5 || !assistPageMatches(page, caseQuery) {
			continue
		}
		result = append(result, contracts.AssistAlternative{Kind: "page", ID: page.id, Label: page.label})
		pagesAdded++
	}
	return result
}

func assistPageMatches(page assistPage, query string) bool {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return false
	}
	if strings.Contains(strings.ToLower(page.label), query) || strings.Contains(page.id, query) {
		return true
	}
	for _, label := range page.labels {
		if strings.Contains(label, query) {
			return true
		}
	}
	return false
}

func assistSummary(plan contracts.AssistPlan, text string) string {
	intent := plan.Intent
	switch plan.Action {
	case "run":
		if len(plan.Resolved.Cases) == 0 {
			if intent.CaseQuery != "" {
				return fmt.Sprintf("没有匹配“%s”的用例", intent.CaseQuery)
			}
			if len(intent.Platforms) > 0 || len(intent.RuntimeKinds) > 0 {
				return "没有匹配所选平台和类型的用例"
			}
			return "没有可运行的用例"
		}
		if len(plan.Resolved.Devices) == 0 {
			return assistNoDevicesSummary(intent)
		}
		if len(plan.Resolved.Devices) == 1 {
			return assistJoin("在", assistRunDeviceLabel(plan.Resolved.Devices[0])) + fmt.Sprintf("上运行 %d 个用例", len(plan.Resolved.Cases))
		}
		return fmt.Sprintf("在 %d 台设备上运行 %d 个用例", len(plan.Resolved.Devices), len(plan.Resolved.Cases))
	case "rerun":
		if plan.RunID == "" {
			return "没有可重跑的运行"
		}
		if len(plan.Resolved.Cases) == 0 {
			return "上次运行没有失败的用例"
		}
		if len(plan.Resolved.Devices) == 0 {
			return fmt.Sprintf("重跑上次失败的 %d 个用例，但原设备已不在线", len(plan.Resolved.Cases))
		}
		return fmt.Sprintf("重跑上次失败的 %d 个用例", len(plan.Resolved.Cases))
	case "capture":
		if len(plan.Resolved.Devices) == 0 {
			return assistNoDevicesSummary(intent)
		}
		if len(plan.Resolved.Devices) == 1 {
			return fmt.Sprintf("开始抓 %s 的包", plan.Resolved.Devices[0].Label)
		}
		return fmt.Sprintf("开始抓 %d 台设备的包", len(plan.Resolved.Devices))
	case "mock":
		subject := strings.TrimSpace(intent.Mock.Host + intent.Mock.Path)
		if subject == "" {
			subject = intent.CaseQuery
		}
		if subject == "" {
			return "准备 Mock 规则"
		}
		return "准备 Mock " + subject
	case "triage":
		if plan.RunID == "" {
			return "没有可分析的失败运行"
		}
		return "查看上次运行失败的原因"
	case "explore":
		if len(plan.Resolved.Devices) == 0 {
			return assistNoDevicesSummary(intent)
		}
		goal := assistExploreGoal(intent, plan.Resolved.Devices)
		if len(plan.Resolved.Devices) == 1 {
			return assistJoin(fmt.Sprintf("在 %s 上探索", plan.Resolved.Devices[0].Label), goal)
		}
		return assistJoin(fmt.Sprintf("在 %d 台设备上探索", len(plan.Resolved.Devices)), goal)
	case "search":
		cases, devices, pages := 0, 0, 0
		for _, alternative := range plan.Alternatives {
			switch alternative.Kind {
			case "case":
				cases++
			case "device":
				devices++
			case "page":
				pages++
			}
		}
		if cases+devices+pages == 0 {
			return "没有找到相关内容"
		}
		return fmt.Sprintf("找到 %d 个相关用例、%d 台设备和 %d 个页面", cases, devices, pages)
	}
	return strings.TrimSpace(text)
}

func assistNoDevicesSummary(intent contracts.AssistIntent) string {
	if intent.DeviceQuery != "" {
		return fmt.Sprintf("没有找到设备“%s”", intent.DeviceQuery)
	}
	if len(intent.Platforms) == 1 && len(intent.RuntimeKinds) == 1 {
		return "没有在线的" + assistPlatformLabel(intent.Platforms[0]) + assistRuntimeLabel(intent.RuntimeKinds[0])
	}
	if len(intent.Platforms) == 1 {
		return "没有在线的" + assistPlatformLabel(intent.Platforms[0]) + "设备"
	}
	if len(intent.RuntimeKinds) == 1 {
		return "没有在线的" + assistRuntimeLabel(intent.RuntimeKinds[0])
	}
	if len(intent.Platforms) > 0 || len(intent.RuntimeKinds) > 0 {
		return "没有符合条件的在线设备"
	}
	return "没有在线设备"
}

func assistRunDeviceLabel(device contracts.AssistResolvedDevice) string {
	label := device.Label
	kind := assistRuntimeLabel(device.Kind)
	if !strings.Contains(strings.ToLower(label), strings.ToLower(kind)) {
		label += " " + kind
	}
	return label
}

func assistExploreGoal(intent contracts.AssistIntent, devices []contracts.AssistResolvedDevice) string {
	goal := strings.TrimSpace(intent.Goal)
	if goal == "" {
		goal = strings.TrimSpace(intent.CaseQuery)
	}
	for _, device := range devices {
		goal = assistRemoveDeviceMention(goal, device.Label)
	}
	goal = normalizeAssistQuery(goal)
	if goal == "" {
		return "流程"
	}
	return goal
}

func assistRemoveDeviceMention(goal, label string) string {
	if label == "" {
		return goal
	}
	goal = strings.ReplaceAll(goal, label, " ")
	for _, token := range strings.Fields(label) {
		if len([]rune(token)) >= 3 {
			goal = removeAssistTerm(goal, token)
		}
	}
	return goal
}

func assistJoin(prefix, value string) string {
	if value == "" {
		return prefix
	}
	first := []rune(value)[0]
	if first < unicode.MaxASCII && (unicode.IsLetter(first) || unicode.IsDigit(first)) {
		return prefix + " " + value
	}
	return prefix + value
}

func assistPlatformLabel(platform string) string {
	switch platform {
	case "android":
		return "安卓"
	case "ios":
		return "iOS"
	case "harmony":
		return "鸿蒙"
	}
	return platform
}

func assistRuntimeLabel(kind string) string {
	switch kind {
	case "simulator":
		return "模拟器"
	case "physical":
		return "真机"
	}
	return kind
}

func assistDeviceLabel(device contracts.Device) string {
	if device.Alias != "" {
		return device.Alias
	}
	if device.Model != "" {
		return device.Model
	}
	return device.DeviceID
}

func assistAnyTerm(text string, terms []string) bool {
	for _, term := range terms {
		if assistContainsTerm(text, term) {
			return true
		}
	}
	return false
}

func assistContainsTerm(text, term string) bool {
	if !isASCIIWord(term) {
		return strings.Contains(text, term)
	}
	lower := strings.ToLower(text)
	term = strings.ToLower(term)
	for offset := 0; offset <= len(lower)-len(term); {
		index := strings.Index(lower[offset:], term)
		if index < 0 {
			return false
		}
		start := offset + index
		end := start + len(term)
		if (start == 0 || !isASCIIWordByte(lower[start-1])) && (end == len(lower) || !isASCIIWordByte(lower[end])) {
			return true
		}
		offset = start + 1
	}
	return false
}

func removeAssistTerm(text, term string) string {
	if !isASCIIWord(term) {
		return strings.ReplaceAll(text, term, " ")
	}
	lower := strings.ToLower(text)
	term = strings.ToLower(term)
	for {
		index := -1
		for offset := 0; offset <= len(lower)-len(term); {
			found := strings.Index(lower[offset:], term)
			if found < 0 {
				break
			}
			start := offset + found
			end := start + len(term)
			if (start == 0 || !isASCIIWordByte(lower[start-1])) && (end == len(lower) || !isASCIIWordByte(lower[end])) {
				index = start
				break
			}
			offset = start + 1
		}
		if index < 0 {
			return text
		}
		text = text[:index] + " " + text[index+len(term):]
		lower = strings.ToLower(text)
	}
}

func isASCIIWord(value string) bool {
	if value == "" {
		return false
	}
	for _, char := range value {
		if char > unicode.MaxASCII || !(unicode.IsLetter(char) || unicode.IsDigit(char) || char == '_') {
			return false
		}
	}
	return true
}

func isASCIIWordByte(char byte) bool {
	return char >= 'a' && char <= 'z' || char >= '0' && char <= '9' || char == '_'
}

func normalizeAssistQuery(value string) string {
	var builder strings.Builder
	for _, char := range value {
		if unicode.IsPunct(char) || unicode.IsSymbol(char) {
			builder.WriteRune(' ')
		} else {
			builder.WriteRune(char)
		}
	}
	return strings.Join(strings.Fields(builder.String()), " ")
}

func appendAssistUnique(values []string, value string) []string {
	if value == "" || contains(values, value) {
		return values
	}
	return append(values, value)
}
