package runanalysis

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/vilox-io/vilox-device/errs"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/flowmatch"
	"github.com/vilox-io/vilox/engine/internal/rundir"
)

// Only short numeric, boolean and standard count verdicts belong in the
// portable facts. Full authored strings stay in the original assertion trace.
var traceToken = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,63}$`)
var countVerdict = regexp.MustCompile(`^(?:(?:at least |exactly )?[0-9]{1,9} matching request\(s\)(?: in recording)?|true|false|null|-?[0-9]{1,9}(?:\.[0-9]{1,9})?)$`)

func verdictValue(value string) string {
	if countVerdict.MatchString(value) {
		return value
	}
	return ""
}

func FailureFacts(record rundir.Record, cell rundir.CellResult, steps []rundir.Step, at int, evidence contracts.FailureTriageEvidence) contracts.FailureFacts {
	f := contracts.FailureFacts{Category: "execution", Code: errs.CodeOf(errors.New(cell.Reason)), Gaps: []string{}, NextCheck: "核对执行日志和用例来源"}
	if cell.EvidenceIncomplete {
		f.Gaps = append(f.Gaps, "ATTEMPT_EVIDENCE_INCOMPLETE")
		for i := range steps {
			if gap := steps[i].EvidenceGap(nil); gap != nil {
				f.EvidenceGaps = append(f.EvidenceGaps, *gap)
			}
		}
	}
	if cell.Status == rundir.StatusPassed || cell.Status == rundir.StatusSkipped {
		if !cell.EvidenceIncomplete {
			f.Category = "none"
			f.NextCheck = ""
			return f
		}
		f.Category, f.Code = "evidence", "ATTEMPT_EVIDENCE_INCOMPLETE"
		f.NextCheck = "核对缺证步骤的取证记录和设备日志"
		if at < 0 {
			return f
		}
	}
	if at < 0 {
		f.Gaps = append(f.Gaps, "FAILED_STEP_UNAVAILABLE")
		if f.Code == "MAC_PROXY_TAKEN_OVER" {
			return macProxyFacts(f)
		}
		if strings.HasPrefix(f.Code, "RUN_DISK_") || record.ArchiveError != "" {
			f.Category = "storage"
			f.NextCheck = "检查归档卷的剩余空间和配额"
		} else if strings.HasPrefix(f.Code, "DEVICE_") {
			f.Category = "device"
			f.NextCheck = "检查设备在线状态、准备结果和占用情况"
		}
		return f
	}
	step := steps[at]
	f.Step = int64(step.Index)
	if traceToken.MatchString(step.Action) {
		f.Action = step.Action
	}
	if f.Code == "" {
		f.Code = errs.CodeOf(errors.New(step.Error))
	}
	if step.NativeEffect == "applied" || step.NativeEffect == "not_applied" || step.NativeEffect == "unknown" {
		f.NativeEffect = step.NativeEffect
	}
	if at > 0 && f.Category != "evidence" {
		f.PrecedingInput = precedingInput(steps[at-1], step)
		if f.PrecedingInput != nil && f.PrecedingInput.Effect == "" {
			f.Gaps = append(f.Gaps, "INPUT_EFFECT_UNAVAILABLE")
		}
	}
	// A protected screen is refused by policy; its missing pixels are not an
	// evidence gap.
	protected := f.Code == "AGENT_PROTECTED_SCREEN"
	if evidence.Screenshot == "" && !protected {
		f.Gaps = append(f.Gaps, "SCREENSHOT_UNAVAILABLE")
	}
	if evidence.Tree == "" && !protected {
		f.Gaps = append(f.Gaps, "TREE_UNAVAILABLE")
	}
	if evidence.DeviceLog == "" && evidence.DeviceLogStatus == "" {
		f.Gaps = append(f.Gaps, "DEVICE_LOG_UNAVAILABLE")
	}
	if f.Category == "evidence" {
		return f
	}
	if a := step.Assertion; a != nil {
		if traceToken.MatchString(a.Kind) {
			f.AssertionKind = a.Kind
		}
		f.Expected, f.Actual = verdictValue(a.Expected), verdictValue(a.Actual)
		if f.Expected == "" || f.Actual == "" {
			f.Gaps = append(f.Gaps, "VALUES_OMITTED")
		}
	}
	switch {
	case cell.Status == rundir.StatusUnverified:
		f.Category = "unverified"
		f.NextCheck = "检查断言依赖的证据是否完整"
	case strings.HasPrefix(step.Action, "net.") || f.AssertionKind == "network":
		f.Category = "network"
		f.NextCheck = "核对请求匹配条件、观察窗口与候选请求"
	case step.Assertion != nil:
		f.Category = "assertion"
		f.NextCheck = "核对断言的预期、实际值及其计算过程"
	case strings.HasPrefix(step.Action, "native.") || strings.HasPrefix(f.Code, "DEVICE_") || strings.HasPrefix(f.Code, "NATIVE_"):
		f.Category = "device"
		f.NextCheck = "核对执行器返回的操作效果与相邻界面快照"
		if strings.HasPrefix(f.Code, "NATIVE_OBSERVATION_") {
			f.NextCheck = "从设备日志核对界面读取时的执行器状态"
		}
	}
	if f.Category == "unverified" || f.Code == "CASE_REFERENCE_IMAGE_INVALID" {
		switch {
		case f.Code == "CASE_REFERENCE_CREATED":
			f.NextCheck = "已建图。使用当前输入复验，原始归档没有这张新图"
		case f.Code == "CASE_REFERENCE_MISSING":
			f.NextCheck = "检查用例包的参考图与平台范围，缺图时由作者建图并发布"
		case f.Code == "CASE_REFERENCE_IMAGE_INVALID":
			f.NextCheck = "请检查用例包内参考图是否为有效 PNG"
		case f.Code == "MODEL_EVIDENCE_EMPTY":
			f.NextCheck = "该步没有任何观测证据，核对观察或抓图为何未归档"
		case f.Code == "MODEL_GATEWAY_UNAVAILABLE" || strings.HasPrefix(f.Code, "MODEL_"):
			f.NextCheck = "检查视觉模型配置、凭据和网关连通性后重跑"
		}
	}
	if f.Code == "WORKER_TIMED_OUT" {
		f.Category = "execution"
		f.NextCheck = "核对用例总时限、操作等待和各步骤取证耗时"
	} else if f.Code == "TARGET_COVERED" || f.Code == "TARGET_NOT_STABLE" {
		f.Category = "device"
		f.NextCheck = "对照输入帧与首次触摸前的窗口边界和触摸路径，核对遮挡或窗口移动"
	} else if f.Code == "OBSERVATION_WAIT_UNVERIFIED" || f.Code == "NATIVE_PREFLIGHT_APP_CONTEXT_UNAVAILABLE" {
		f.Category = "device"
		f.NextCheck = "核对观察时的前台应用、窗口和界面树是否可读"
	} else if f.Code == "AMBIGUOUS" || strings.HasSuffix(f.Code, "_AMBIGUOUS") {
		f.NextCheck = "核对选择器匹配到的多个候选并加入区分条件"
	} else if f.PrecedingInput != nil && (step.Action == "check.ui" || step.Action == "wait") {
		f.NextCheck = "对照前一步输入与当前界面，核实目标是否收到事件及是否存在遮挡"
	}
	if step.Network != nil && contracts.Validate("NetworkTrace", step.Network) == nil {
		f.Network = *step.Network
		if !f.Network.Complete {
			f.Gaps = append(f.Gaps, "CAPTURE_INCOMPLETE")
		}
	} else if step.Action == "net.request" || step.Action == "net.observe" {
		f.Gaps = append(f.Gaps, "NETWORK_DECISIONS_UNAVAILABLE")
	}
	if step.Action == "check.value" {
		f.Observations = observationWindow(steps, at)
		if f.Observations.Relation == "preceding" {
			f.Gaps = append(f.Gaps, "OBSERVATION_LINK_UNPROVEN")
		}
		if f.Observations.Count > 0 {
			f.Gaps = append(f.Gaps, "AUTHOR_FILTER_UNKNOWN")
			f.NextCheck = "核对用例的筛选逻辑与观察步骤中的候选请求"
			if f.Observations.AggregationGap == "missing" || f.Observations.AggregationGap == "invalid" {
				f.Gaps = append(f.Gaps, "NETWORK_DECISIONS_UNAVAILABLE")
			}
		}
	}
	if f.Code == "MAC_PROXY_TAKEN_OVER" {
		return macProxyFacts(f)
	}
	return f
}

// Proxy ownership can change before the first operation or during a
// request. Preserve any evidence already recorded for the failing step.
func macProxyFacts(f contracts.FailureFacts) contracts.FailureFacts {
	f.Category = "network"
	f.NextCheck = "抓包期间 Mac 系统代理被更改。用 scutil --proxy 核对当前代理，确认原抓包已结束后复验受影响的格"
	return f
}

// Step indices describe start order. A concurrent operation may have
// finished after the assertion started and cannot be cited as prior input.
func precedingInput(prev, failed rundir.Step) *contracts.TraceInput {
	unknown := prev.Status == rundir.StatusFailed && prev.NativeEffect == "unknown" &&
		failed.Assertion != nil && failed.Assertion.AfterUnknownInput
	if (prev.Status != rundir.StatusPassed && !unknown) || prev.Index < 1 || prev.Index+1 != failed.Index || prev.Attempt != failed.Attempt {
		return nil
	}
	action := prev.Action
	switch prev.Action {
	case "native.action":
		if !traceToken.MatchString(prev.NativeAction) {
			return nil
		}
		action = prev.NativeAction
	case "native.scroll", "tap", "swipe", "key", "type", "longPress", "doubleTap", "drag", "pinch", "gesture",
		"web.click", "web.fill", "web.scroll":
	default:
		return nil
	}
	end, err := time.Parse(time.RFC3339Nano, prev.FinishedAt)
	start, startErr := time.Parse(time.RFC3339Nano, failed.StartedAt)
	if err != nil || startErr != nil || end.After(start) {
		return nil
	}
	input := &contracts.TraceInput{Step: int64(prev.Index), Action: action}
	switch prev.NativeEffect {
	case "applied", "not_applied", "unknown":
		input.Effect = prev.NativeEffect
	}
	if t := prev.NativeTarget; t != nil && len(t.Bounds) == 4 && t.MatchCount > 0 {
		input.Bounds = t.Bounds
		input.MatchCount = t.MatchCount
		if len(t.Point) == 2 {
			input.Point = t.Point
		}
	}
	return input
}

func observationWindow(steps []rundir.Step, at int) contracts.ObservationWindow {
	var refs []int64
	if a := steps[at].Assertion; a != nil {
		refs = a.ObservationSteps
	}
	var group []rundir.Step
	relation := "preceding"
	if len(refs) > 0 {
		if len(refs) > 256 {
			return contracts.ObservationWindow{}
		}
		relation = "declared"
		for _, s := range steps[:at] {
			if s.Action == "net.observe" && s.Status == rundir.StatusPassed && slices.Contains(refs, int64(s.Index)) {
				group = append(group, s)
			}
		}
		if len(group) != len(refs) {
			return contracts.ObservationWindow{}
		}
	} else {
		start := at
		for start > 0 && steps[start-1].Action == "net.observe" && steps[start-1].Index+1 == steps[start].Index {
			start--
		}
		group = steps[start:at]
	}
	if len(group) == 0 {
		return contracts.ObservationWindow{}
	}
	first, last := group[0], group[len(group)-1]
	window := contracts.ObservationWindow{FirstStep: int64(first.Index), LastStep: int64(last.Index), Count: int64(len(group)), Relation: relation, Steps: refs}
	start, e1 := time.Parse(time.RFC3339Nano, first.StartedAt)
	end, e2 := time.Parse(time.RFC3339Nano, last.FinishedAt)
	if e1 == nil && e2 == nil && !end.Before(start) {
		window.DurationMs = end.Sub(start).Milliseconds()
	}
	// A repeated cursor can expose the same flow more than once. Preserve
	// a cited sample when a total would conflate overlapping observations.
	var merged contracts.NetworkTrace
	var samples []contracts.NetworkTraceCandidate
	for i, s := range group {
		n := s.Network
		if n == nil {
			window.AggregationGap = "missing"
			continue
		}
		if n.ThroughSeq < n.AfterSeq || contracts.Validate("NetworkTrace", n) != nil {
			window.AggregationGap = "invalid"
			continue
		}
		if len(n.Candidates) > 0 || window.DetailNetwork == nil || len(window.DetailNetwork.Candidates) == 0 {
			window.DetailStep = int64(s.Index)
			window.DetailNetwork = n
		}
		if window.AggregationGap != "" {
			continue
		}
		if i == 0 {
			merged = contracts.NetworkTrace{AfterSeq: n.AfterSeq, ThroughSeq: n.AfterSeq, Conditions: n.Conditions, Complete: true, Candidates: []contracts.NetworkTraceCandidate{}}
		}
		switch {
		case n.AfterSeq < merged.ThroughSeq:
			window.AggregationGap = "overlap"
			continue
		case n.AfterSeq != merged.ThroughSeq:
			window.AggregationGap = "nonContiguous"
			continue
		case !slices.Equal(n.Conditions, merged.Conditions):
			window.AggregationGap = "differentConditions"
			continue
		}
		merged.Examined += n.Examined
		merged.Matched += n.Matched
		merged.Uncertain += n.Uncertain
		merged.Complete = merged.Complete && n.Complete
		merged.ThroughSeq = n.ThroughSeq
		for _, candidate := range n.Candidates {
			samples = flowmatch.Retain(samples, candidate)
		}
	}
	if window.AggregationGap != "" {
		return window
	}
	window.DetailStep, window.DetailNetwork = 0, nil
	merged.Candidates = append(merged.Candidates, samples...)
	window.Network = merged
	return window
}

// DiffSteps reports the first step whose observable shape diverged. Only enum
// values — action names, statuses and assertion kinds — are disclosed in
// before/after; expected and actual values may carry author data, so their
// difference is reported without the text.
func DiffSteps(runID string, row rundir.CellResult, steps, previous []rundir.Step) contracts.TraceDifference {
	out := contracts.TraceDifference{
		Status:  "different",
		RunID:   runID,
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
