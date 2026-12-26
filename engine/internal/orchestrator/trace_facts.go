package orchestrator

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/vilox-io/vilox-device/errs"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/rundir"
)

// An archive may be imported. Resolve its references inside the selected
// attempt, including through symlinks, and order concurrent completions by step.
func openAttempt(run *rundir.Run, cell rundir.CellResult) (*os.Root, error) {
	if !fs.ValidPath(cell.CaseID) || cell.CaseID == "." || filepath.Base(cell.DeviceID) != cell.DeviceID || cell.DeviceID == ".." || cell.DeviceID == "." || cell.DeviceID == "" || cell.Attempt < 1 {
		return nil, errors.New("RUN_ATTEMPT_INVALID")
	}
	root, err := os.OpenRoot(run.Root())
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.OpenRoot(filepath.Join("runs", run.ID(), rundir.AttemptPath(cell.CaseID, cell.DeviceID, cell.Attempt)))
}

func readAttemptSteps(run *rundir.Run, cell rundir.CellResult) ([]rundir.Step, error) {
	root, err := openAttempt(run, cell)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	raw, err := root.ReadFile("steps.jsonl")
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	steps, err := decodeSteps(raw)
	if err != nil {
		return nil, err
	}
	steps = slices.DeleteFunc(steps, func(step rundir.Step) bool {
		return step.Attempt != cell.Attempt && !(step.Attempt == 0 && cell.Attempt == 1)
	})
	sort.SliceStable(steps, func(i, j int) bool { return steps[i].Index < steps[j].Index })
	return steps, nil
}

func triageAttempt(run *rundir.Run, cell rundir.CellResult, compareRunID string) (map[string]any, error) {
	steps, err := readAttemptSteps(run, cell)
	if err != nil {
		return nil, err
	}
	root, err := openAttempt(run, cell)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if root != nil {
		defer root.Close()
	}
	dir := rundir.AttemptPath(cell.CaseID, cell.DeviceID, cell.Attempt)
	relative := func(name string) string {
		if root == nil || !fs.ValidPath(name) {
			return ""
		}
		info, err := root.Stat(name)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return ""
		}
		return filepath.ToSlash(filepath.Join(dir, name))
	}
	evidence := contracts.FailureTriageEvidence{
		Cell: cell.CaseID + "/" + cell.DeviceID, DeviceLog: relative("device.log"),
		DeviceLogStatus: relative("device-log-status.json"), Flows: relative("flows.jsonl"),
	}
	if evidence.DeviceLog == "" {
		evidence.DeviceLog = relative("device.log.gz")
	}
	summary := cell.Reason
	failedStep := -1
	if cell.Status == rundir.StatusUnverified {
		failedStep = 0
		if summary == "" {
			summary = "ASSERTION_UNVERIFIED"
		}
	}
	if summary == "" {
		summary = "no failed step"
	}
	at := -1
	for i, step := range steps {
		if cell.FailedStep > 0 {
			if step.Index != cell.FailedStep {
				continue
			}
			failedStep = step.Index
		} else if cell.Status != rundir.StatusUnverified || step.Status != rundir.StatusUnverified {
			continue
		}
		at = i
		detail := strings.TrimSpace(step.Action + " " + step.Target)
		if step.Error != "" {
			if detail != "" {
				detail += ": "
			}
			detail += step.Error
		}
		if detail != "" {
			summary = detail
		}
		evidence.Screenshot = relative(strings.TrimPrefix(step.Screenshot, dir+"/"))
		evidence.Tree = relative(strings.TrimPrefix(step.Tree, dir+"/"))
		if failedStep > 0 {
			if evidence.Screenshot == "" {
				evidence.Screenshot = relative(fmt.Sprintf("step-%03d.jpg", failedStep))
			}
			if evidence.Tree == "" {
				evidence.Tree = relative(fmt.Sprintf("tree-%03d.json", failedStep))
			}
		}
		break
	}
	facts := failureFacts(run.Record(), cell, steps, at, evidence)
	if fs.ValidPath(cell.CasePath) {
		path := filepath.Join(rundir.InputsDir, "files", cell.CasePath)
		if dir, err := os.OpenRoot(run.Dir()); err == nil {
			if info, err := dir.Stat(path); err == nil && info.Mode().IsRegular() {
				facts.Source = filepath.ToSlash(path)
			}
			dir.Close()
		}
	}
	return map[string]any{
		"summary": summary, "failedStep": failedStep, "attempt": cell.Attempt, "evidence": evidence,
		"facts": facts, "comparison": compareTrace(run.Root(), run, cell, steps, compareRunID),
	}, nil
}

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

func failureFacts(record rundir.Record, cell rundir.CellResult, steps []rundir.Step, at int, evidence contracts.FailureTriageEvidence) contracts.FailureFacts {
	f := contracts.FailureFacts{Category: "execution", Code: errs.CodeOf(errors.New(cell.Reason)), Gaps: []string{}, NextCheck: "核对执行日志和用例来源"}
	if cell.Status == rundir.StatusPassed || cell.Status == rundir.StatusSkipped {
		f.Category = "none"
		f.NextCheck = ""
		return f
	}
	if cell.EvidenceIncomplete {
		f.Gaps = append(f.Gaps, "ATTEMPT_EVIDENCE_INCOMPLETE")
	}
	if at < 0 {
		f.Gaps = append(f.Gaps, "FAILED_STEP_UNAVAILABLE")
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
	if evidence.Screenshot == "" {
		f.Gaps = append(f.Gaps, "SCREENSHOT_UNAVAILABLE")
	}
	if evidence.Tree == "" {
		f.Gaps = append(f.Gaps, "TREE_UNAVAILABLE")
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
			if f.Observations.Network.Candidates == nil {
				f.Gaps = append(f.Gaps, "NETWORK_DECISIONS_UNAVAILABLE")
			}
		}
	}
	return f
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
	// Aggregate only contiguous cursor ranges with the same declared
	// dimensions. Otherwise retain the step references without adding counts.
	if first.Network == nil {
		return window
	}
	merged := contracts.NetworkTrace{AfterSeq: first.Network.AfterSeq, ThroughSeq: first.Network.AfterSeq, Conditions: first.Network.Conditions, Complete: true, Candidates: []contracts.NetworkTraceCandidate{}}
	var samples networkTracer
	for _, s := range group {
		n := s.Network
		if n == nil || n.AfterSeq != merged.ThroughSeq || !slices.Equal(n.Conditions, merged.Conditions) || n.ThroughSeq < n.AfterSeq || contracts.Validate("NetworkTrace", n) != nil {
			return window
		}
		merged.Examined += n.Examined
		merged.Matched += n.Matched
		merged.Uncertain += n.Uncertain
		merged.Complete = merged.Complete && n.Complete
		merged.ThroughSeq = n.ThroughSeq
		for _, candidate := range n.Candidates {
			samples.retain(candidate)
		}
	}
	merged.Candidates = append(merged.Candidates, samples.candidates...)
	window.Network = merged
	return window
}
