package orchestrator

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/runanalysis"
	"github.com/vilox-io/vilox/engine/internal/rundir"
)

// Reuse the same archive view across all cells in one diagnosis request.
type traceHistory struct {
	candidates    func() (map[string][]traceCandidate, error)
	runs          map[string]*rundir.Run
	inputs        map[string]map[string]string
	entries       map[entryKey]map[string]string
	registrations map[string]*registrationIndex
	apps          map[string]map[string]string
	bindings      map[string]*contracts.RunBindings
}

type traceCandidate struct {
	id      string
	created time.Time
	matches func(string, string) bool
}

// Unrelated runs must not consume the lookback budget. Retain one pair
// matcher per relevant archive, including its sparse selection, and only
// open full results for the requested case and device.
func previousTraces(run *rundir.Run) (map[string][]traceCandidate, error) {
	current := run.Record()
	created, err := time.Parse(time.RFC3339Nano, current.CreatedAt)
	if err != nil {
		return nil, err
	}
	apps := current.CaseAppIDs()
	byCase := make(map[string][]traceCandidate)
	err = rundir.VisitRecords(run.Root(), func(record rundir.Record) {
		if !rundir.Terminal(record.Status) || record.SourceRunID != "" {
			return
		}
		at, err := time.Parse(time.RFC3339Nano, record.CreatedAt)
		if err != nil || !at.Before(created) {
			return
		}
		candidate := traceCandidate{id: record.RunID, created: at}
		for _, item := range record.Cases {
			if item.AppID == "" || apps[item.CaseID] != item.AppID {
				continue
			}
			if candidate.matches == nil {
				candidate.matches = record.CellMatcher()
			}
			byCase[item.CaseID] = append(byCase[item.CaseID], candidate)
		}
	})
	if err != nil {
		return nil, err
	}
	for _, records := range byCase {
		sort.Slice(records, func(i, j int) bool {
			a, b := records[i], records[j]
			if a.created.Equal(b.created) {
				return a.id > b.id
			}
			return a.created.After(b.created)
		})
	}
	return byCase, nil
}

func newTraceHistory(run *rundir.Run) *traceHistory {
	return &traceHistory{
		candidates:    sync.OnceValues(func() (map[string][]traceCandidate, error) { return previousTraces(run) }),
		runs:          make(map[string]*rundir.Run),
		inputs:        make(map[string]map[string]string),
		entries:       make(map[entryKey]map[string]string),
		registrations: make(map[string]*registrationIndex),
		apps:          make(map[string]map[string]string),
		bindings:      make(map[string]*contracts.RunBindings),
	}
}

func (h *traceHistory) appID(run *rundir.Run, caseID string) string {
	if h.apps[run.ID()] == nil {
		h.apps[run.ID()] = run.Plan().CaseAppIDs()
	}
	return h.apps[run.ID()][caseID]
}

func (h *traceHistory) registration(run *rundir.Run) *registrationIndex {
	if reg, found := h.registrations[run.ID()]; found {
		return reg
	}
	reg, err := archivedRegistration(run)
	if err != nil {
		reg = nil
	}
	h.registrations[run.ID()] = reg
	return reg
}

// Runtime and app identity alone cannot establish that two attempts
// executed the same code. Compare recorded inputs without reading live files.
func (h *traceHistory) frozenInputs(run *rundir.Run) map[string]string {
	if inputs, ok := h.inputs[run.ID()]; ok {
		return inputs
	}
	h.inputs[run.ID()] = nil
	manifest, err := rundir.ReadInputsManifest(run.Dir())
	if err != nil || len(manifest.Files) == 0 {
		return nil
	}
	inputs := make(map[string]string, len(manifest.Files))
	for _, file := range manifest.Files {
		if len(file.SHA256) != 64 || inputs[file.Path] != "" {
			return nil
		}
		inputs[file.Path] = file.SHA256
	}
	h.inputs[run.ID()] = inputs
	return inputs
}

// Cache both readable and missing bindings once per diagnosis. Use the
// producer's ordering so a different presentation order is immaterial.
func (h *traceHistory) archivedBindings(run *rundir.Run) *contracts.RunBindings {
	if cached, ok := h.bindings[run.ID()]; ok {
		return cached
	}
	value, err := rundir.ReadBindings(run.Root(), run.ID())
	if err != nil {
		h.bindings[run.ID()] = nil
		return nil
	}
	sortRunBindings(value)
	h.bindings[run.ID()] = &value
	return &value
}

// compareTrace finds the first verifiable step difference between the current
// cell and the most recent comparable passing attempt. A candidate run is only
// comparable when its recorded plan proves the same case executed against the
// same application build on the same device model under the same runtime and
// environment; anything the archive cannot prove excludes it rather than
// producing a confident-looking comparison of different work.
func (h *traceHistory) compareTrace(current *rundir.Run, cell rundir.CellResult, steps []rundir.Step, requested string) contracts.TraceDifference {
	unavailable := func(reason string) contracts.TraceDifference {
		return contracts.TraceDifference{Status: "unavailable", Reason: reason}
	}

	record := current.Record()
	if record.SourceRunID != "" {
		return unavailable("当前记录来自导入包，无法核实其原始运行环境")
	}
	if cell.EvidenceIncomplete || record.ArchiveError != "" || !continuousTrace(steps) {
		return unavailable("当前尝试的步骤或证据不完整")
	}
	if record.App.Commit == "" && record.App.Build == "" {
		return unavailable("当前运行未记录应用构建或提交，无法确认版本相同")
	}
	created, err := time.Parse(time.RFC3339Nano, record.CreatedAt)
	if err != nil {
		return unavailable("当前运行缺少有效的创建时间")
	}
	earlier := func(value string) bool {
		t, err := time.Parse(time.RFC3339Nano, value)
		return err == nil && t.Before(created)
	}
	inspect := func(id string) contracts.TraceDifference {
		candidate, known := h.runs[id]
		if !known {
			var err error
			candidate, err = rundir.Open(current.Root(), id)
			if err != nil {
				h.runs[id] = nil
				return unavailable("参照记录不存在或不可读")
			}
			h.runs[id] = candidate
		}
		if candidate == nil {
			return unavailable("参照记录不存在或不可读")
		}
		ref := candidate.Record()
		if !rundir.Terminal(ref.Status) || !earlier(ref.CreatedAt) {
			return unavailable("请选择此前已结束的运行")
		}
		row, reason := h.comparableCell(current, candidate, cell)
		if reason != "" {
			return unavailable(reason)
		}
		inputs := h.cellFiles(current, cell)
		if inputs[cell.CasePath] == "" || !maps.Equal(inputs, h.cellFiles(candidate, row)) {
			return unavailable("两次运行的归档输入清单不同或缺失，无法确认用例版本一致")
		}
		currentBindings := h.archivedBindings(current)
		referenceBindings := h.archivedBindings(candidate)
		switch {
		case currentBindings == nil || referenceBindings == nil:
			return unavailable("归档绑定记录缺失或无法读取，无法核实插件、资源与用例版本")
		case !slices.EqualFunc(currentBindings.Plugins, referenceBindings.Plugins, sameCatalogEntry):
			return unavailable("插件绑定或版本不同")
		case !slices.EqualFunc(currentBindings.Resources, referenceBindings.Resources, sameResourceBinding):
			return unavailable("资源绑定或解析后的修订不同")
		case !slices.EqualFunc(currentBindings.Cases, referenceBindings.Cases, sameCatalogEntry):
			return unavailable("用例包绑定或版本不同")
		}
		actual, gap := h.executedProviders(current, cell, steps)
		if gap != "" {
			return unavailable("当前尝试" + gap)
		}
		var previous []rundir.Step
		for _, attempt := range candidate.Results() {
			if attempt.CaseID != row.CaseID || attempt.DeviceID != row.DeviceID {
				continue
			}
			trace, err := readAttemptSteps(candidate, attempt)
			if err != nil || !continuousTrace(trace) {
				return unavailable("参照通过记录的步骤不完整")
			}
			expected, gap := h.executedProviders(candidate, attempt, trace)
			if gap != "" {
				return unavailable("参照尝试" + gap)
			}
			if changes := runanalysis.Differences(expected, actual); len(changes) > 0 {
				return unavailable(runanalysis.DescribeChanges(changes))
			}
			if attempt.Attempt == row.Attempt {
				previous = trace
			}
		}
		return diffSteps(candidate, row, steps, previous)
	}
	if requested != "" {
		return inspect(requested)
	}
	byCase, err := h.candidates()
	if err != nil {
		return unavailable("无法读取工作区运行记录")
	}
	examined := 0
	reason := ""
	for _, candidate := range byCase[cell.CaseID] {
		if !candidate.matches(cell.CaseID, cell.DeviceID) {
			continue
		}
		result := inspect(candidate.id)
		if result.Status != "unavailable" {
			return result
		}
		if reason == "" {
			reason = result.Reason
		}
		examined++
		if examined == 20 {
			break
		}
	}
	if examined == 0 {
		return unavailable("没有同一应用、用例和设备的更早完成记录")
	}
	return unavailable(fmt.Sprintf("同一格此前 %d 条记录均不可比，最近一条%s", examined, reason))
}

// comparableCell returns the candidate's passing row for this cell, or the
// concrete reason the archive cannot prove an identical execution context.
// Rows with mixed or non-passing outcomes, incomplete evidence or unverifiable
// provenance are refused: a comparison against them would explain nothing
// about the current failure.
func (h *traceHistory) comparableCell(current, candidate *rundir.Run, cell rundir.CellResult) (rundir.CellResult, string) {
	record := candidate.Record()
	if record.SourceRunID != "" {
		return rundir.CellResult{}, "记录是导入归档，来源不可核实"
	}
	if record.EvidenceIncomplete || record.ArchiveError != "" {
		return rundir.CellResult{}, "记录证据不完整"
	}
	for _, issue := range record.CleanupErrors {
		if issue.DeviceID == cell.DeviceID || issue.DeviceID == "" {
			return rundir.CellResult{}, "参照记录清理失败"
		}
	}
	plan, currentPlan := candidate.Plan(), current.Plan()

	id := h.appID(candidate, cell.CaseID)
	if id == "" || id != h.appID(current, cell.CaseID) {
		return rundir.CellResult{}, "目标应用不同或未记录"
	}

	device, found := snapshotDevice(plan, cell.DeviceID)
	currentDevice, currentFound := snapshotDevice(currentPlan, cell.DeviceID)
	if !found || !currentFound ||
		device.Platform != currentDevice.Platform || device.Kind != currentDevice.Kind ||
		device.Model != currentDevice.Model || device.OSVersion != currentDevice.OSVersion {
		return rundir.CellResult{}, "设备或应用绑定不同"
	}
	if !runtimeEqual(plan, currentPlan) {
		return rundir.CellResult{}, "运行时版本或协议 schema 不同"
	}
	if plan.App.Source != currentPlan.App.Source {
		return rundir.CellResult{}, "应用来源不同"
	}
	// Every artifact identity either side declared must match, and at least
	// one must exist on both: two empty declarations prove nothing.
	if plan.App.Build != currentPlan.App.Build || plan.App.Commit != currentPlan.App.Commit ||
		(plan.App.Build == "" && plan.App.Commit == "") {
		return rundir.CellResult{}, "缺少一致的可核实应用构建或提交信息"
	}
	if !maps.Equal(plan.Commits, currentPlan.Commits) {
		return rundir.CellResult{}, "解析的源码提交不同"
	}
	if !reflect.DeepEqual(plan.Environment, currentPlan.Environment) || !reflect.DeepEqual(plan.Scene, currentPlan.Scene) {
		return rundir.CellResult{}, "环境或场景配置不同"
	}

	var row rundir.CellResult
	app := h.frozenCellApp(current, cell)
	if app == nil || app.AppID != id || app.PackageID == "" {
		return rundir.CellResult{}, "当前尝试缺少可核实的应用绑定"
	}
	attempts := map[int]bool{}
	for _, item := range candidate.Results() {
		if item.CaseID != cell.CaseID || item.DeviceID != cell.DeviceID {
			continue
		}
		// Mixed attempts — a pass followed or preceded by any other verdict —
		// are unstable evidence, not a clean reference.
		if item.Status != rundir.StatusPassed || item.EvidenceIncomplete || item.Attempt < 1 || attempts[item.Attempt] {
			return rundir.CellResult{}, "该格没有全部通过的稳定尝试"
		}
		if previous := h.frozenCellApp(candidate, item); previous == nil || *previous != *app {
			return rundir.CellResult{}, "应用绑定不同或未记录"
		}
		attempts[item.Attempt] = true
		if item.Attempt >= row.Attempt {
			row = item
		}
	}
	if row.Attempt == 0 {
		return rundir.CellResult{}, "该格没有通过尝试"
	}
	target := contracts.Device{Platform: device.Platform, Kind: device.Kind}
	if !h.registration(current).sameOptions(h.registration(candidate), cell.CaseID, id, target) {
		return rundir.CellResult{}, "两次运行的项目、应用或测试选项不同，或归档缺少收集记录"
	}
	if row.Attempt != max(1, plan.Repeat) || len(attempts) != row.Attempt {
		return rundir.CellResult{}, "通过尝试记录不完整"
	}
	return row, ""
}

func snapshotDevice(plan rundir.Plan, deviceID string) (contracts.RunDeviceSnapshot, bool) {
	if plan.Snapshot == nil {
		return contracts.RunDeviceSnapshot{}, false
	}
	for _, device := range plan.Snapshot.Devices {
		if device.DeviceID == deviceID {
			return device, true
		}
	}
	return contracts.RunDeviceSnapshot{}, false
}

type runtimeIdentity struct{ Version, Schema, Build string }

func runtimeFor(plan rundir.Plan) (runtimeIdentity, bool) {
	if plan.Snapshot == nil {
		return runtimeIdentity{}, false
	}
	meta := plan.Snapshot.Runtime
	version, _ := meta["version"].(string)
	schema, _ := meta["schemaHash"].(string)
	build, _ := meta["buildId"].(string)
	return runtimeIdentity{version, schema, build}, version != "" && schema != "" && build != ""
}

func runtimeEqual(left, right rundir.Plan) bool {
	a, first := runtimeFor(left)
	b, second := runtimeFor(right)
	return first && second && a == b
}

func continuousTrace(steps []rundir.Step) bool {
	if len(steps) == 0 {
		return false
	}
	for i, s := range steps {
		if s.Index != i+1 {
			return false
		}
	}
	return true
}

// diffSteps reports the first step whose observable shape diverged. Only enum
// values — action names, statuses and assertion kinds — are disclosed in
// before/after; expected and actual values may carry author data, so their
// difference is reported without the text.
func diffSteps(candidate *rundir.Run, row rundir.CellResult, steps, previous []rundir.Step) contracts.TraceDifference {
	out := contracts.TraceDifference{
		Status:  "different",
		RunID:   candidate.ID(),
		Attempt: int64(row.Attempt),
	}
	count := min(len(steps), len(previous))
	for i := 0; i < count; i++ {
		now, then := steps[i], previous[i]
		out.Step, out.PreviousStep = int64(now.Index), int64(then.Index)
		switch {
		case now.Action != then.Action:
			out.Field, out.Before, out.After = "action", then.Action, now.Action
		case now.NativeAction != then.NativeAction:
			out.Field, out.Before, out.After = "nativeAction", then.NativeAction, now.NativeAction
		case now.Status != then.Status:
			out.Field, out.Before, out.After = "status", then.Status, now.Status
		case now.Network != nil && then.Network != nil && now.Network.Complete && then.Network.Complete && now.Network.Matched != then.Network.Matched:
			out.Field = "network.matched"
			out.Before, out.After = fmt.Sprint(then.Network.Matched), fmt.Sprint(now.Network.Matched)
			out.Reason = fmt.Sprintf("第 %d 步匹配请求数由 %d 变为 %d", out.Step, then.Network.Matched, now.Network.Matched)
			return out
		default:
			if field, different := assertionField(now.Assertion, then.Assertion); different {
				out.Field = field
				if field == "assertion.kind" {
					out.Before, out.After = assertionKind(then.Assertion), assertionKind(now.Assertion)
				}
			} else {
				continue
			}
		}
		if !traceToken.MatchString(out.Before) || !traceToken.MatchString(out.After) {
			out.Before, out.After = "", ""
		}
		out.Reason = differenceReason(out)
		return out
	}
	if len(steps) != len(previous) {
		out.Field = "step"
		if len(steps) > len(previous) {
			out.Step, out.PreviousStep = int64(steps[len(previous)].Index), 0
			out.Reason = fmt.Sprintf("当前轨迹比参照通过记录多出第 %d 步", steps[len(previous)].Index)
		} else {
			out.Step, out.PreviousStep = 0, int64(previous[len(steps)].Index)
			out.Reason = fmt.Sprintf("当前轨迹缺少参照通过记录中的第 %d 步", previous[len(steps)].Index)
		}
		return out
	}
	out.Status = "same"
	out.Step, out.PreviousStep = 0, 0
	out.Reason = "步骤操作、状态和断言值一致"
	return out
}

// assertionField names the first diverging assertion dimension. Obligation
// IDs are allocation-order artifacts and never count as a difference.
func assertionField(now, then *rundir.Assertion) (string, bool) {
	if (now == nil) != (then == nil) {
		return "assertion.kind", true
	}
	if now == nil {
		return "", false
	}
	switch {
	case now.Kind != then.Kind:
		return "assertion.kind", true
	case now.Expected != then.Expected:
		return "assertion.expected", true
	case now.Actual != then.Actual:
		return "assertion.actual", true
	}
	return "", false
}

func assertionKind(a *rundir.Assertion) string {
	if a == nil {
		return "none"
	}
	return a.Kind
}

func differenceReason(out contracts.TraceDifference) string {
	if out.Field == "assertion.expected" || out.Field == "assertion.actual" {
		return fmt.Sprintf("第 %d 步的%s值有变化（内容不披露）", out.Step, map[string]string{
			"assertion.expected": "断言期望", "assertion.actual": "断言实际",
		}[out.Field])
	}
	if out.Before == "" || out.After == "" {
		return fmt.Sprintf("第 %d 步的 %s 有变化", out.Step, out.Field)
	}
	return fmt.Sprintf("第 %d 步的 %s 由 %s 变为 %s", out.Step, out.Field, out.Before, out.After)
}
