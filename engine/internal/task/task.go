package task

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/vilox-io/vilox-device/errs"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/redact"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	"github.com/vilox-io/vilox/engine/internal/store"
)

const (
	StatusPlanned = "planned"
	StatusRunning = "running"
	StatusDone    = "done"
)

type Input struct {
	Text       string `json:"text,omitempty"`
	CasePath   string `json:"casePath,omitempty"`
	CaseSource string `json:"caseSource,omitempty"`
	Issue      string `json:"issue,omitempty"`
	MR         string `json:"mr,omitempty"`
	SessionID  string `json:"sessionId,omitempty"`
}

// Older Studio plans stored the editor snapshot inside text. Split it on
// the outbound copy so existing tasks keep their original document and refs.
func (input Input) forModel() Input {
	if legacy, ok := strings.CutPrefix(input.Text, "当前用例："); ok && input.CasePath == "" && input.CaseSource == "" {
		path, body, found := strings.Cut(legacy, "\n\n")
		const delimiter = "\n\n修改要求："
		if index := strings.LastIndex(body, delimiter); found && index >= 0 {
			input.CasePath, input.CaseSource, input.Text = path, body[:index], body[index+len(delimiter):]
		}
	}
	input.Text = redact.RedactText(input.Text)
	input.Issue = redact.RedactText(input.Issue)
	input.MR = redact.RedactText(input.MR)
	input.CasePath = redact.RedactText(input.CasePath)
	input.CaseSource = redact.RedactText(input.CaseSource)
	return input
}

func (input Input) queries(messages []string) []string {
	var queries []string
	seen := map[string]bool{}
	for _, value := range append([]string{input.Text, input.Issue, input.MR}, messages...) {
		query := strings.TrimSpace(redact.RedactText(value))
		if query != "" && !seen[query] {
			queries = append(queries, query)
			seen[query] = true
		}
	}
	return queries
}

type App struct {
	Platform string `json:"platform,omitempty"`
	Source   string `json:"source,omitempty"`
	Build    string `json:"build,omitempty"`
	Commit   string `json:"commit,omitempty"`
}

type Basis struct {
	Type    string `json:"type"`
	Ref     string `json:"ref"`
	Excerpt string `json:"excerpt,omitempty"`
	Commit  string `json:"commit,omitempty"`
}

type Point struct {
	ID       string      `json:"id"`
	Text     string      `json:"text"`
	Basis    *Basis      `json:"basis"`
	Expected string      `json:"expected,omitempty"`
	Checks   []PlanCheck `json:"checks,omitempty"`
	Cases    []string    `json:"cases"`
	New      bool        `json:"new"`
	Mocks    []string    `json:"mocks"`
}

type PlanCheck struct {
	CheckID       string `json:"checkId"`
	ObservationID string `json:"observationId"`
	NodeRef       int    `json:"nodeRef,omitempty"`
	NodeID        string `json:"nodeId,omitempty"`
	NodeText      string `json:"nodeText,omitempty"`
	Condition     string `json:"condition"`
	Expected      any    `json:"expected,omitempty"`
	Status        string `json:"status,omitempty"`
}

// rawPlanCheck decodes model output. nodeRef arrives as a JSON number and is
// validated during normalization so non-integer values get a precise error
// instead of failing the whole plan decode.
type rawPlanCheck struct {
	CheckID       string      `json:"checkId"`
	ObservationID string      `json:"observationId"`
	NodeRef       json.Number `json:"nodeRef"`
	Condition     string      `json:"condition"`
	Expected      any         `json:"expected"`
	Status        string      `json:"status,omitempty"`
}

type pointConfirmation struct {
	PointID        string        `json:"pointId"`
	Expected       *string       `json:"expected"`
	AcceptedChecks []string      `json:"acceptedChecks"`
	RejectedChecks []string      `json:"rejectedChecks"`
	CheckReviews   []checkReview `json:"checkReviews"`
}

type checkReview struct {
	CheckID  string `json:"checkId"`
	Expected any    `json:"expected"`
}

type PlannedMock struct {
	Name  string         `json:"name"`
	Point string         `json:"-"`
	Rule  map[string]any `json:"rule"`
}

type Task struct {
	ID                  string        `json:"id"`
	Title               string        `json:"title"`
	Input               Input         `json:"input"`
	App                 App           `json:"app"`
	Points              []Point       `json:"points"`
	Devices             []string      `json:"devices"`
	Runs                []string      `json:"runs"`
	Status              string        `json:"status"`
	Warnings            []string      `json:"warnings,omitempty"`
	PlannedMocks        []PlannedMock `json:"plannedMocks,omitempty"`
	SessionUserMessages []string      `json:"sessionUserMessages,omitempty"`
}

// Service is the smart-test task layer. It reaches the rest of the Engine
// through the same method names the CLI and MCP use.
type Service struct {
	Root  func(ctx context.Context, workspace string) (string, error)
	Call  func(ctx context.Context, workspace, method string, params map[string]any) (any, error)
	Model func(ctx context.Context, workspace, system, prompt string) ([]byte, error)
}

type SearchHit struct {
	Source  string `json:"source"`
	Ref     string `json:"ref"`
	Title   string `json:"title"`
	Commit  string `json:"commit,omitempty"`
	Snippet string `json:"snippet"`
}

type searchFailure struct {
	Source string `json:"source"`
	Error  string `json:"error"`
}

type searchReport struct {
	Hits     []SearchHit
	Failures []searchFailure
	Skipped  int
}

type DeviceSummary struct {
	DeviceID string `json:"deviceId"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Kind     string `json:"kind"`
	State    string `json:"state"`
}

type CaseSummary struct {
	Path      string   `json:"path"`
	Title     string   `json:"title"`
	Platforms []string `json:"platforms"`
}

type planModel struct {
	Title   string   `json:"title"`
	App     App      `json:"app"`
	Devices []string `json:"devices"`
	Points  []struct {
		Text     string         `json:"text"`
		Basis    *Basis         `json:"basis"`
		Expected string         `json:"expected"`
		Checks   []rawPlanCheck `json:"checks"`
		Cases    []string       `json:"cases"`
		New      bool           `json:"new"`
		Mocks    []string       `json:"mocks"`
	} `json:"points"`
	Mocks []struct {
		Name string         `json:"name"`
		Rule map[string]any `json:"rule"`
	} `json:"mocks"`
}

type authoredCase struct {
	Source string `json:"source"`
}

var errTaskCaseCheckFailed = errors.New("TASK_CASE_CHECK_FAILED")

// startClaims records task.start invocations in flight, keyed per workspace
// task. A Service instance is built per request, so the registry lives at
// package level. Keys exist only while a start is running: every claim is
// released when the invocation ends, so arbitrary or invalid ids never
// accumulate.
var startClaims sync.Map

// claimTaskStart takes exclusive ownership of one task's start for the
// duration of the invocation. A concurrent start of the same task fails
// immediately instead of waiting and replaying against mutated state.
func claimTaskStart(root, id string) (release func(), claimed bool) {
	key := filepath.Clean(root) + "\x00" + id
	if _, loaded := startClaims.LoadOrStore(key, struct{}{}); loaded {
		return nil, false
	}
	return func() { startClaims.Delete(key) }, true
}

func (s *Service) Plan(ctx context.Context, workspace string, params map[string]any) (Task, error) {
	sessionID := strings.TrimSpace(stringParam(params, "sessionId"))
	input := Input{
		Text: stringParam(params, "text"), Issue: stringParam(params, "issue"), MR: stringParam(params, "mr"),
		CasePath: stringParam(params, "casePath"), CaseSource: stringParam(params, "caseSource"),
		SessionID: sessionID,
	}.forModel()
	if sessionID == "" && strings.TrimSpace(input.Text) == "" && strings.TrimSpace(input.Issue) == "" && strings.TrimSpace(input.MR) == "" {
		return Task{}, errors.New("TASK_INPUT_REQUIRED")
	}
	root, err := s.Root(ctx, workspace)
	if err != nil {
		return Task{}, err
	}
	var exploration *sessionEvidence
	if sessionID != "" {
		exploration, err = s.readSessionEvidence(ctx, workspace, sessionID)
		if err != nil {
			return Task{}, err
		}
	}
	app := map[string]any{}
	if raw, ok := params["app"]; ok {
		switch value := raw.(type) {
		case map[string]any:
			app = value
		case string:
			app["platform"] = value
		}
	}
	queries := input.queries(exploration.userTexts())
	evidence, err := s.searchAll(ctx, workspace, queries, []string{"knowledge"})
	if err != nil {
		return Task{}, err
	}
	code, err := s.searchAll(ctx, workspace, queries, []string{"code"})
	if err != nil {
		return Task{}, err
	}
	cases, err := s.cases(ctx, workspace)
	if err != nil {
		return Task{}, err
	}
	devices, err := s.devices(ctx, workspace)
	if err != nil {
		return Task{}, err
	}
	mocks, err := s.mockNames(ctx, workspace)
	if err != nil {
		return Task{}, err
	}
	systemPrompt := planSystemPrompt
	if exploration != nil {
		systemPrompt = explorationPlanSystemPrompt
	}
	output, err := s.Model(ctx, workspace, systemPrompt, planPrompt(input, app, evidence.Hits, code.Hits, cases, devices, mocks, exploration))
	if err != nil {
		return Task{}, err
	}
	var planned planModel
	if err := decodeModelJSON(output, &planned); err != nil {
		return Task{}, errors.New("TASK_PLAN_MODEL_OUTPUT_INVALID")
	}
	searchWarnings := append(searchReportWarnings("knowledge", evidence), searchReportWarnings("code", code)...)
	return s.normalizePlan(root, planned, input, app, evidence.Hits, cases, devices, mocks, searchWarnings, exploration)
}

func (s *Service) normalizePlan(root string, planned planModel, input Input, app map[string]any, evidence []SearchHit, cases []CaseSummary, devices []DeviceSummary, mocks map[string]bool, searchWarnings []string, exploration *sessionEvidence) (Task, error) {
	if strings.TrimSpace(planned.Title) == "" {
		return Task{}, errors.New("TASK_PLAN_TITLE_REQUIRED")
	}
	id := store.ID("task")
	task := Task{
		ID:       id,
		Title:    strings.TrimSpace(planned.Title),
		Input:    input,
		App:      planned.App,
		Points:   []Point{},
		Devices:  []string{},
		Runs:     []string{},
		Status:   StatusPlanned,
		Warnings: append([]string{}, searchWarnings...),
	}
	if exploration != nil {
		task.SessionUserMessages = exploration.userTexts()
	}
	if task.App.Platform == "" {
		task.App.Platform = strings.ToLower(stringValue(app["platform"]))
	}
	if task.App.Source == "" {
		task.App.Source = stringValue(app["source"])
	}
	if task.App.Build == "" {
		task.App.Build = stringValue(app["build"])
	}
	if task.App.Commit == "" {
		task.App.Commit = stringValue(app["commit"])
	}
	if planned.App.Platform != "" {
		task.App.Platform = planned.App.Platform
	}
	switch strings.ToLower(task.App.Platform) {
	case "android", "ios", "harmony":
		task.App.Platform = strings.ToLower(task.App.Platform)
	default:
		task.App.Platform = ""
	}
	if task.App.Platform == "" && len(devices) > 0 {
		platform := devices[0].Platform
		same := true
		for _, device := range devices[1:] {
			if device.Platform != platform {
				same = false
				break
			}
		}
		if same {
			switch strings.ToLower(platform) {
			case "android", "ios", "harmony":
				task.App.Platform = strings.ToLower(platform)
			}
		}
	}
	existingCases := map[string]bool{}
	for _, item := range cases {
		existingCases[normalizePath(item.Path)] = true
	}
	// Only knowledge evidence hits may back a point's assertion. Code hits are
	// context for entry points, selectors and scope, never a business expectation.
	evidenceRefs := map[string]bool{}
	for _, hit := range evidence {
		if hit.Ref != "" {
			evidenceRefs[hit.Ref] = true
		}
	}
	plannedMocks := map[string]PlannedMock{}
	for _, mock := range planned.Mocks {
		name := mockReference(mock.Name, mock.Rule)
		if name == "" || mock.Rule == nil {
			task.Warnings = append(task.Warnings, "模型给出的新 Mock 缺少名称或规则，已忽略")
			continue
		}
		plannedMocks[name] = PlannedMock{Name: name, Rule: mock.Rule}
	}
	seenPoints := map[string]bool{}
	for index, source := range planned.Points {
		text := strings.TrimSpace(source.Text)
		if text == "" {
			continue
		}
		if seenPoints[text] {
			continue
		}
		seenPoints[text] = true
		pointID := fmt.Sprintf("p%d", index+1)
		basis := validateBasis(source.Basis, input, evidenceRefs, explorationUserTexts(exploration))
		expected := strings.TrimSpace(source.Expected)
		point := Point{
			ID:       pointID,
			Text:     text,
			Basis:    basis,
			Expected: expected,
			Cases:    []string{},
			Mocks:    []string{},
		}
		if point.Basis == nil {
			task.Warnings = append(task.Warnings, missingBasisWarning(point))
		}
		seenCase := map[string]bool{}
		for _, declared := range source.Cases {
			path := normalizePath(declared)
			if path == "" || seenCase[path] {
				continue
			}
			seenCase[path] = true
			point.Cases = append(point.Cases, path)
		}
		if len(point.Cases) == 0 {
			point.Cases = append(point.Cases, generatedCasePath(id, point.ID))
		}
		reused := 0
		for _, path := range point.Cases {
			if existingCases[path] {
				reused++
			}
		}
		if reused > 0 && reused < len(point.Cases) {
			return Task{}, fmt.Errorf("TASK_PLAN_MIXED_CASES: %s 同时包含新建和复用用例，请拆成两个测试点", point.ID)
		}
		point.New = reused == 0
		if point.New && !source.New {
			task.Warnings = append(task.Warnings, fmt.Sprintf("%s 声明的用例不存在，按新用例处理", point.ID))
		}
		if !point.New && source.New {
			task.Warnings = append(task.Warnings, fmt.Sprintf("%s 复用了已有用例，new 已改为 false", point.ID))
		}
		// A requirement or knowledge basis on a brand-new point is only
		// executable when the point's expected outcome is stated verbatim by
		// the retrieved hit. The model never supplies the evidence text: the
		// Engine locates the expectation inside the real snippet it retrieved
		// and persists only a short filtered excerpt. A hit that does not
		// state the expectation verbatim never backs a new assertion; the
		// point falls back to the author confirmation path. Points reusing
		// existing executable cases keep their reference untouched.
		if point.New && point.Basis != nil && (point.Basis.Type == "requirement" || point.Basis.Type == "knowledge") {
			excerpt, commit, verbatim := bindEvidenceExcerpt(point.Basis.Ref, point.Expected, evidence)
			if verbatim {
				point.Basis.Excerpt = excerpt
				point.Basis.Commit = commit
			} else {
				task.Warnings = append(task.Warnings, fmt.Sprintf("%s 的预期未逐字出现在依据 %s 中，已改为待作者确认", point.ID, point.Basis.Ref))
				point.Basis = nil
			}
		}
		if len(source.Checks) > 0 {
			if !point.New {
				return Task{}, fmt.Errorf("TASK_PLAN_CHECK_NEW_REQUIRED: %s", pointID)
			}
			if point.Basis == nil {
				return Task{}, fmt.Errorf("TASK_PLAN_CHECK_BASIS_REQUIRED: %s", pointID)
			}
			checks := make([]PlanCheck, 0, len(source.Checks))
			for checkIndex, rawCheck := range source.Checks {
				check, err := normalizePlanCheck(rawCheck, exploration, pointID, checkIndex)
				if err != nil {
					return Task{}, err
				}
				checks = append(checks, check)
			}
			point.Checks = checks
		}
		seenMock := map[string]bool{}
		for _, name := range source.Mocks {
			name = strings.TrimSpace(name)
			if name == "" || seenMock[name] {
				continue
			}
			seenMock[name] = true
			point.Mocks = append(point.Mocks, name)
			if mocks[name] {
				continue
			}
			if mock, ok := plannedMocks[name]; ok {
				mock.Point = point.ID
				plannedMocks[name] = mock
				continue
			}
			task.Warnings = append(task.Warnings, fmt.Sprintf("%s 引用的 Mock 未定义：%s", point.ID, name))
		}
		task.Points = append(task.Points, point)
	}
	if len(task.Points) == 0 {
		return Task{}, errors.New("TASK_PLAN_POINTS_REQUIRED")
	}
	names := make([]string, 0, len(plannedMocks))
	for name := range plannedMocks {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		mock := plannedMocks[name]
		if mock.Point == "" {
			task.Warnings = append(task.Warnings, fmt.Sprintf("新 Mock 未被任何 point 使用：%s", name))
		}
		task.PlannedMocks = append(task.PlannedMocks, mock)
	}
	task.Devices = s.selectDevices(planned.Devices, task.App.Platform, devices)
	if len(task.Devices) == 0 {
		task.Warnings = append(task.Warnings, "没有可用设备，运行前需要连接设备")
	}
	if err := s.write(root, id, &task); err != nil {
		return Task{}, err
	}
	return task, nil
}

func validateBasis(source *Basis, input Input, evidenceRefs map[string]bool, sessionUserMessages []string) *Basis {
	if source == nil {
		return nil
	}
	basis := &Basis{
		Type: strings.TrimSpace(source.Type),
		Ref:  strings.TrimSpace(source.Ref),
	}
	if basis.Ref == "" || basis.Ref == "input.text" {
		return nil
	}
	switch basis.Type {
	case "requirement", "knowledge":
		if evidenceRefs != nil && !evidenceRefs[basis.Ref] {
			return nil
		}
		return basis
	case "user":
		if strings.Contains(input.Text, basis.Ref) {
			return basis
		}
		for _, message := range sessionUserMessages {
			if strings.Contains(message, basis.Ref) {
				return basis
			}
		}
		return nil
	default:
		return nil
	}
}

// validatePersistedBasis re-checks a basis already persisted in the task
// document. Older plans stored only a reference. It still identifies an
// existing case's basis, but cannot supply a new assertion for generation.
func validatePersistedBasis(point Point, input Input, sessionUserMessages []string) *Basis {
	source := point.Basis
	if source == nil {
		return nil
	}
	if source.Type == "requirement" || source.Type == "knowledge" {
		if strings.TrimSpace(source.Ref) == "" || (point.New && strings.TrimSpace(source.Excerpt) == "") {
			return nil
		}
		return source
	}
	return validateBasis(source, input, nil, sessionUserMessages)
}

const maxBasisExcerptBytes = 480

// bindEvidenceExcerpt locates the point's expected outcome verbatim inside
// the retrieved hit's real snippet and keeps the complete matching passage,
// centered inside the byte budget so the expectation survives wherever it
// sits in the snippet. The full snippet or page is never persisted. The
// hit's commit version is bound along with the excerpt when the search
// backend supplied one. An expectation that cannot fit inside the budget,
// or a hit whose snippet does not state it verbatim, cannot back a new
// assertion and falls back to author confirmation.
func bindEvidenceExcerpt(ref, expected string, hits []SearchHit) (string, string, bool) {
	expected = strings.TrimSpace(expected)
	if expected == "" {
		return "", "", false
	}
	if len(expected) > maxBasisExcerptBytes {
		return "", "", false
	}
	var hit *SearchHit
	for index := range hits {
		if hits[index].Ref == ref {
			hit = &hits[index]
			break
		}
	}
	if hit == nil || !strings.Contains(hit.Snippet, expected) {
		return "", "", false
	}
	excerpt := verbatimPassage(redact.RedactText(hit.Snippet), expected, maxBasisExcerptBytes)
	if excerpt == "" {
		return "", "", false
	}
	return excerpt, hit.Commit, true
}

// verbatimPassage returns the complete verbatim match inside snippet,
// bounded to maxBytes without splitting multi-byte characters. The match is
// centered so trailing expectations survive in long preambles. An empty
// result means no verbatim match exists.
func verbatimPassage(snippet, expected string, maxBytes int) string {
	position := strings.Index(snippet, expected)
	if position < 0 {
		return ""
	}
	start, stop := position, position+len(expected)
	if room := maxBytes - len(expected); room > 0 {
		room /= 2
		start, stop = start-room, stop+room
		if start < 0 {
			stop, start = stop-start, 0
		}
		if stop > len(snippet) {
			start -= stop - len(snippet)
			if start < 0 {
				start = 0
			}
			stop = len(snippet)
		}
	}
	for start < position && !utf8.RuneStart(snippet[start]) {
		start++
	}
	for stop < len(snippet) && !utf8.RuneStart(snippet[stop]) {
		stop--
	}
	return strings.TrimSpace(snippet[start:stop])
}

func explorationUserTexts(exploration *sessionEvidence) []string {
	if exploration == nil {
		return nil
	}
	return exploration.userTexts()
}

// parseCheckNodeRef accepts JSON numbers like 1 or 1.0 as long as they are
// integral, and reports non-integral or malformed values precisely.
func parseCheckNodeRef(raw json.Number) (int, error) {
	text := strings.TrimSpace(raw.String())
	if text == "" {
		return 0, errors.New("missing nodeRef")
	}
	if value, err := strconv.Atoi(text); err == nil {
		return value, nil
	}
	if value, err := strconv.ParseFloat(text, 64); err == nil && value == float64(int(value)) {
		return int(value), nil
	}
	return 0, fmt.Errorf("nodeRef %q is not an integer", text)
}

func normalizePlanCheck(source rawPlanCheck, exploration *sessionEvidence, pointID string, index int) (PlanCheck, error) {
	locator := fmt.Sprintf("%s.checks[%d]", pointID, index)
	observationID := strings.TrimSpace(source.ObservationID)
	if observationID == "" {
		return PlanCheck{}, fmt.Errorf("TASK_PLAN_CHECK_OBSERVATION_INVALID: %s", locator)
	}
	observation, ok := exploration.observation(observationID)
	if !ok {
		return PlanCheck{}, fmt.Errorf("TASK_PLAN_CHECK_OBSERVATION_INVALID: %s", locator)
	}
	condition := strings.TrimSpace(source.Condition)
	if condition == "" {
		condition = "text"
	}
	switch condition {
	case "text", "checked", "inputValue", "visual":
	default:
		return PlanCheck{}, fmt.Errorf("TASK_PLAN_CHECK_CONDITION_UNSUPPORTED: %s", locator)
	}
	if condition == "visual" {
		// A visual candidate binds the observation itself, never a
		// node, and the pixels must exist: without a durable screenshot there
		// is nothing to review the author's visual expectation against. It
		// stays a model review at run time and never becomes a deterministic
		// pass by construction.
		text := strings.TrimSpace(source.NodeRef.String())
		if text != "" && text != "0" {
			return PlanCheck{}, fmt.Errorf("TASK_PLAN_CHECK_TARGET_INVALID: %s", locator)
		}
		if observation.Method != "device.observe" || !observation.HasScreenshot {
			return PlanCheck{}, fmt.Errorf("TASK_PLAN_CHECK_CONDITION_UNSUPPORTED: %s", locator)
		}
		expected, ok := source.Expected.(string)
		if !ok || strings.TrimSpace(expected) == "" {
			return PlanCheck{}, fmt.Errorf("TASK_PLAN_CHECK_EXPECTED_INVALID: %s", locator)
		}
		return PlanCheck{CheckID: planCheckID(pointID, index), ObservationID: observationID, Condition: "visual", Expected: expected, Status: "suggested"}, nil
	}
	nodeRef, err := parseCheckNodeRef(source.NodeRef)
	if err != nil {
		return PlanCheck{}, fmt.Errorf("TASK_PLAN_CHECK_TARGET_INVALID: %s: %s", locator, err)
	}
	if nodeRef <= 0 {
		return PlanCheck{}, fmt.Errorf("TASK_PLAN_CHECK_TARGET_INVALID: %s", locator)
	}
	node, ok := observation.node(nodeRef)
	if !ok {
		return PlanCheck{}, fmt.Errorf("TASK_PLAN_CHECK_TARGET_INVALID: %s", locator)
	}
	nodeID, nodeText := node.ID, node.Text
	switch condition {
	case "text":
		if node.Editable || strings.TrimSpace(node.Text) == "" {
			return PlanCheck{}, fmt.Errorf("TASK_PLAN_CHECK_CONDITION_UNSUPPORTED: %s", locator)
		}
		expected, ok := source.Expected.(string)
		if !ok {
			return PlanCheck{}, fmt.Errorf("TASK_PLAN_CHECK_EXPECTED_INVALID: %s", locator)
		}
		return PlanCheck{CheckID: planCheckID(pointID, index), ObservationID: observationID, NodeRef: nodeRef, NodeID: nodeID, NodeText: nodeText, Condition: "text", Expected: expected, Status: "suggested"}, nil
	case "checked":
		if observation.Method != "device.observe" || node.Checked == nil {
			return PlanCheck{}, fmt.Errorf("TASK_PLAN_CHECK_CONDITION_UNSUPPORTED: %s", locator)
		}
		expected, ok := source.Expected.(bool)
		if !ok {
			return PlanCheck{}, fmt.Errorf("TASK_PLAN_CHECK_EXPECTED_INVALID: %s", locator)
		}
		return PlanCheck{CheckID: planCheckID(pointID, index), ObservationID: observationID, NodeRef: nodeRef, NodeID: nodeID, NodeText: nodeText, Condition: "checked", Expected: expected, Status: "suggested"}, nil
	case "inputValue":
		// Only native editable nodes reach this point. The session capture
		// keeps editable nodes only when their input identity is determined
		// public at write time; protected and unknown editors are filtered
		// out before they ever enter the observation evidence, so an
		// editable node here is exactly that public identity. The observed
		// value is never projected, and the model cannot know it: any
		// non-empty expectation at plan time would be invented from outside
		// the author's input, so the candidate must start valueless. The
		// author enters the expectation through checkReviews at confirmation.
		if observation.Method != "device.observe" || !node.Editable {
			return PlanCheck{}, fmt.Errorf("TASK_PLAN_CHECK_CONDITION_UNSUPPORTED: %s", locator)
		}
		switch expected := source.Expected.(type) {
		case nil:
		case string:
			if strings.TrimSpace(expected) != "" {
				return PlanCheck{}, fmt.Errorf("TASK_PLAN_CHECK_EXPECTED_INVALID: %s", locator)
			}
		default:
			return PlanCheck{}, fmt.Errorf("TASK_PLAN_CHECK_EXPECTED_INVALID: %s", locator)
		}
		return PlanCheck{CheckID: planCheckID(pointID, index), ObservationID: observationID, NodeRef: nodeRef, NodeID: nodeID, NodeText: nodeText, Condition: "inputValue", Status: "suggested"}, nil
	}
	return PlanCheck{}, fmt.Errorf("TASK_PLAN_CHECK_CONDITION_UNSUPPORTED: %s", locator)
}

func planCheckID(pointID string, index int) string {
	return fmt.Sprintf("%s.c%d", pointID, index+1)
}

func missingBasisWarning(point Point) string {
	return fmt.Sprintf("%s 缺少断言依据，不执行：%s", point.ID, point.Text)
}

func resolvePlanChecks(point *Point, confirmation pointConfirmation) error {
	if point == nil {
		return errors.New("TASK_CONFIRMATIONS_INVALID")
	}
	accepted := map[string]bool{}
	for _, checkID := range confirmation.AcceptedChecks {
		accepted[strings.TrimSpace(checkID)] = true
	}
	rejected := map[string]bool{}
	for _, checkID := range confirmation.RejectedChecks {
		rejected[strings.TrimSpace(checkID)] = true
	}
	reviews := map[string]any{}
	for _, review := range confirmation.CheckReviews {
		reviews[strings.TrimSpace(review.CheckID)] = review.Expected
	}
	for checkID := range accepted {
		if !planCheckExists(point.Checks, checkID) {
			return fmt.Errorf("TASK_CHECK_CONFIRMATION_INVALID: %s:%s", point.ID, checkID)
		}
	}
	for checkID := range rejected {
		if !planCheckExists(point.Checks, checkID) {
			return fmt.Errorf("TASK_CHECK_CONFIRMATION_INVALID: %s:%s", point.ID, checkID)
		}
	}
	for index, check := range point.Checks {
		checkID := strings.TrimSpace(check.CheckID)
		if checkID == "" {
			return fmt.Errorf("TASK_CHECK_CONFIRMATION_INVALID: %s.checks[%d]", point.ID, index)
		}
		isAccepted := accepted[checkID]
		isRejected := rejected[checkID]
		if check.Status == "accepted" || check.Status == "rejected" {
			if isAccepted && check.Status != "accepted" || isRejected && check.Status != "rejected" {
				return fmt.Errorf("TASK_CHECK_CONFIRMATION_CONFLICT: %s 已裁定，请重新读取计划", checkID)
			}
			if reviewed, exists := reviews[checkID]; exists && (validateReviewedCheckExpected(check.Condition, reviewed) != nil || reviewed != check.Expected) {
				return fmt.Errorf("TASK_CHECK_REVIEW_CONFLICT: %s 的预期已确认，请重新读取计划", checkID)
			}
			continue
		}
		if isAccepted == isRejected {
			return fmt.Errorf("TASK_CHECK_CONFIRMATION_REQUIRED: %s:%s", point.ID, checkID)
		}
		if isRejected {
			point.Checks[index].Status = "rejected"
			continue
		}
		check.Status = "accepted"
		if reviewed, exists := reviews[checkID]; exists {
			if err := validateReviewedCheckExpected(check.Condition, reviewed); err != nil {
				return fmt.Errorf("TASK_CHECK_REVIEW_INVALID: %s:%s", point.ID, checkID)
			}
			check.Expected = reviewed
		}
		// An inputValue expectation never exists at plan time: the observed
		// value is private and the model cannot know what it should be. The
		// only legitimate source is the author's explicit input through
		// checkReviews, so accepting without one is not a confirmation at all.
		if check.Condition == "inputValue" {
			reviewed, exists := reviews[checkID]
			if !exists || reviewed == nil {
				return fmt.Errorf("TASK_CHECK_REVIEW_REQUIRED: %s:%s", point.ID, checkID)
			}
		}
		if check.Condition == "visual" {
			expectation, ok := check.Expected.(string)
			if !ok || strings.TrimSpace(expectation) == "" {
				return fmt.Errorf("TASK_CHECK_REVIEW_INVALID: %s:%s", point.ID, checkID)
			}
		}
		point.Checks[index] = check
	}
	return nil
}

func planCheckExists(checks []PlanCheck, checkID string) bool {
	for _, check := range checks {
		if check.CheckID == checkID {
			return true
		}
	}
	return false
}

func validateReviewedCheckExpected(condition string, expected any) error {
	switch condition {
	case "checked":
		if _, ok := expected.(bool); !ok {
			return errors.New("checked expectation must be boolean")
		}
	case "text":
		if _, ok := expected.(string); !ok {
			return errors.New("text expectation must be string")
		}
	case "inputValue":
		if _, ok := expected.(string); !ok {
			return errors.New("inputValue expectation must be string")
		}
	case "visual":
		expectation, ok := expected.(string)
		if !ok || strings.TrimSpace(expectation) == "" {
			return errors.New("visual expectation must be a non-empty string")
		}
	default:
		return errors.New("unsupported condition")
	}
	return nil
}

func removeTaskWarning(task *Task, warning string) {
	filtered := task.Warnings[:0]
	for _, current := range task.Warnings {
		if current != warning {
			filtered = append(filtered, current)
		}
	}
	task.Warnings = filtered
}

// Literal expectations must survive generation verbatim. Check the final
// selection, including previously accepted checks, before persisting decisions.
func validateGenerationExpectations(point Point) error {
	if redact.SensitiveText(point.Expected) {
		return fmt.Errorf("TASK_EXPECTATION_SENSITIVE: %s 的逐字预期含敏感内容，请改用公开测试值或重新规划", point.ID)
	}
	for _, check := range point.Checks {
		expected, ok := check.Expected.(string)
		if check.Status == "accepted" && ok && redact.SensitiveText(expected) {
			return fmt.Errorf("TASK_EXPECTATION_SENSITIVE: %s 的逐字预期含敏感内容，请改用公开测试值、拒绝该检查或重新规划", check.CheckID)
		}
	}
	return nil
}

func (s *Service) Start(ctx context.Context, workspace string, params map[string]any) (result map[string]any, err error) {
	root, err := s.Root(ctx, workspace)
	if err != nil {
		return nil, err
	}
	id := stringParam(params, "taskId")
	// One start per workspace task at a time. A second invocation for the
	// same task fails fast rather than double-generating behind the first.
	release, claimed := claimTaskStart(root, id)
	if !claimed {
		return nil, fmt.Errorf("TASK_ALREADY_STARTED: %s: starting", id)
	}
	defer release()
	task, err := read(root, id)
	if err != nil {
		return nil, err
	}
	if task.Status != StatusPlanned {
		return nil, fmt.Errorf("TASK_ALREADY_STARTED: %s: %s", id, task.Status)
	}
	confirm := boolParam(params, "confirm")
	confirmations := map[string]pointConfirmation{}
	if raw, ok := params["confirmations"]; ok && raw != nil {
		var entries []pointConfirmation
		if err := convert(raw, &entries); err != nil {
			return nil, errors.New("TASK_CONFIRMATIONS_INVALID")
		}
		for _, entry := range entries {
			pointID := strings.TrimSpace(entry.PointID)
			if pointID == "" {
				return nil, errors.New("TASK_CONFIRMATIONS_INVALID")
			}
			if _, duplicate := confirmations[pointID]; duplicate {
				return nil, errors.New("TASK_CONFIRMATIONS_INVALID")
			}
			seenAccepted := map[string]bool{}
			for _, checkID := range entry.AcceptedChecks {
				checkID = strings.TrimSpace(checkID)
				if checkID == "" || seenAccepted[checkID] {
					return nil, errors.New("TASK_CONFIRMATIONS_INVALID")
				}
				seenAccepted[checkID] = true
			}
			seenRejected := map[string]bool{}
			for _, checkID := range entry.RejectedChecks {
				checkID = strings.TrimSpace(checkID)
				if checkID == "" || seenRejected[checkID] || seenAccepted[checkID] {
					return nil, errors.New("TASK_CONFIRMATIONS_INVALID")
				}
				seenRejected[checkID] = true
			}
			seenReview := map[string]bool{}
			for _, review := range entry.CheckReviews {
				checkID := strings.TrimSpace(review.CheckID)
				if checkID == "" || seenReview[checkID] || !seenAccepted[checkID] || review.Expected == nil {
					return nil, errors.New("TASK_CONFIRMATIONS_INVALID")
				}
				seenReview[checkID] = true
			}
			confirmations[pointID] = entry
		}
	}
	executable := []Point{}
	taskChanged := false
	for index := range task.Points {
		point := &task.Points[index]
		confirmation, hasConfirmation := confirmations[point.ID]
		consumeConfirmation := false
		if len(point.Checks) == 0 && hasConfirmation &&
			(len(confirmation.AcceptedChecks) > 0 || len(confirmation.RejectedChecks) > 0 || len(confirmation.CheckReviews) > 0) {
			return nil, fmt.Errorf("TASK_CHECK_CONFIRMATION_INVALID: %s", point.ID)
		}
		if point.Basis != nil && point.Basis.Type == "author" {
			consumeConfirmation = hasConfirmation
			if point.Expected == "" || point.Basis.Ref == "" {
				return nil, fmt.Errorf("TASK_EXPECTATION_REQUIRED: %s", point.ID)
			}
		} else {
			point.Basis = validatePersistedBasis(*point, task.Input, task.SessionUserMessages)
		}
		// Expected confirmation applies only to new points whose expected
		// outcome is not already backed by requirement or knowledge evidence.
		if point.New && (point.Basis == nil || point.Basis.Type == "user") {
			if confirmation.Expected == nil || strings.TrimSpace(*confirmation.Expected) == "" {
				return nil, fmt.Errorf("TASK_EXPECTATION_REQUIRED: %s 请核对并确认新用例的预期结果，只有引用而缺少原文摘录时也需要确认", point.ID)
			}
			consumeConfirmation = true
			removeTaskWarning(&task, missingBasisWarning(*point))
			point.Expected = strings.TrimSpace(*confirmation.Expected)
			point.Basis = &Basis{Type: "author", Ref: "task.start.params.confirmations"}
			taskChanged = true
		} else if confirmation.Expected != nil && strings.TrimSpace(*confirmation.Expected) != strings.TrimSpace(point.Expected) {
			return nil, fmt.Errorf("TASK_CONFIRMATIONS_INVALID: %s 与计划中的预期不一致，请重新读取计划", point.ID)
		}
		if len(point.Checks) > 0 {
			pendingReview := false
			for _, check := range point.Checks {
				if check.Status != "accepted" && check.Status != "rejected" {
					pendingReview = true
					break
				}
			}
			if pendingReview && !hasConfirmation {
				return nil, fmt.Errorf("TASK_CHECK_CONFIRMATION_REQUIRED: %s", point.ID)
			}
			if hasConfirmation {
				if err := resolvePlanChecks(point, confirmation); err != nil {
					return nil, err
				}
				consumeConfirmation = true
			}
			if pendingReview {
				taskChanged = true
			}
		}
		if consumeConfirmation {
			delete(confirmations, point.ID)
		}
		if point.Basis != nil {
			executable = append(executable, *point)
		}
	}
	if len(confirmations) != 0 {
		ids := make([]string, 0, len(confirmations))
		for pointID := range confirmations {
			ids = append(ids, pointID)
		}
		sort.Strings(ids)
		return nil, fmt.Errorf("TASK_CONFIRMATIONS_INVALID: %s", strings.Join(ids, ","))
	}
	if len(executable) == 0 {
		return nil, errors.New("TASK_NO_EXECUTABLE_POINTS")
	}
	newCases := map[string][]Point{}
	existing := map[string]bool{}
	for _, point := range executable {
		if point.New {
			if err := validateGenerationExpectations(point); err != nil {
				return nil, err
			}
		}
		for _, path := range point.Cases {
			_, statErr := os.Stat(filepath.Join(root, filepath.FromSlash(path)))
			switch {
			case point.New && statErr == nil:
				// A new case must always be authored by this task. An existing
				// file at the path belongs to someone else: adopting or
				// overwriting it would claim foreign content, so starting fails.
				return nil, fmt.Errorf("TASK_CASE_ALREADY_EXISTS: %s", path)
			case point.New:
				newCases[path] = append(newCases[path], point)
			case statErr != nil:
				return nil, fmt.Errorf("TASK_CASE_MISSING: %s", path)
			default:
				existing[path] = true
			}
		}
	}
	usedMocks := map[string]bool{}
	for _, point := range executable {
		for _, name := range point.Mocks {
			usedMocks[name] = true
		}
	}
	existingMocks, err := s.mockNames(ctx, workspace)
	if err != nil {
		return nil, err
	}
	mocks := []PlannedMock{}
	for _, mock := range task.PlannedMocks {
		if usedMocks[mock.Name] {
			if !existingMocks[mock.Name] {
				mocks = append(mocks, mock)
			}
			delete(usedMocks, mock.Name)
		}
	}
	for name := range usedMocks {
		if !existingMocks[name] {
			return nil, fmt.Errorf("TASK_MOCK_UNDEFINED: %s", name)
		}
	}
	if (len(newCases) > 0 || len(mocks) > 0) && !confirm {
		return nil, errors.New("TASK_CONFIRM_REQUIRED")
	}
	if len(task.Devices) == 0 {
		return nil, errors.New("TASK_DEVICES_REQUIRED")
	}
	if taskChanged {
		if err := s.write(root, id, &task); err != nil {
			return nil, err
		}
	}
	// Record only artifacts actually committed by this start.
	published := map[string]string{}
	savedMocks := []contracts.MockSaveResult{}
	started := []string{}
	failed := true
	defer func() {
		if !failed {
			return
		}
		issues := rollbackTaskStart(s, ctx, workspace, published, savedMocks, started)
		if len(issues) > 0 {
			err = fmt.Errorf("%w: cleanup incomplete: %s", err, strings.Join(issues, "; "))
		}
	}()
	newPaths := make([]string, 0, len(newCases))
	for path := range newCases {
		newPaths = append(newPaths, path)
	}
	sort.Strings(newPaths)
	generated := map[string]string{}
	if len(newPaths) > 0 {
		// Only user requirements may reach retrieval. All new files share
		// those queries, never model-written point text or attached code.
		generationTask := task
		generationTask.Input = task.Input.forModel()
		code, err := s.searchAll(ctx, workspace, generationTask.Input.queries(task.SessionUserMessages), []string{"code"})
		if err != nil {
			return nil, err
		}
		if appendTaskWarnings(&task, searchReportWarnings("code", code)) {
			if err := s.write(root, task.ID, &task); err != nil {
				return nil, err
			}
		}
		for _, path := range newPaths {
			prompt := casePrompt(generationTask, path, newCases[path], mocks, code.Hits)
			source, err := s.authorCase(ctx, workspace, task.ID, path, prompt, newCases[path])
			if err != nil {
				return nil, err
			}
			generated[path] = source
		}
	}
	// A reload failure can accompany a committed rule. Keep its receipt
	// before handling the error, so rollback includes the last write too.
	for _, mock := range mocks {
		saved, saveErr := s.Call(ctx, workspace, "mock.save", map[string]any{"rule": mock.Rule})
		var receipt contracts.MockSaveResult
		if convert(saved, &receipt) == nil && receipt.Rule.RuleID != "" && receipt.Hash != "" {
			savedMocks = append(savedMocks, receipt)
		} else if saveErr == nil {
			return nil, errors.New("MOCK_SAVE_RESULT_INVALID")
		}
		if saveErr != nil {
			return nil, saveErr
		}
	}
	for _, path := range newPaths {
		file, saveErr := s.createCase(ctx, workspace, path, generated[path])
		if file.Version != "" {
			published[path] = file.Version
		}
		if saveErr != nil {
			if errs.HasCode(saveErr, "CASE_ALREADY_EXISTS") {
				return nil, fmt.Errorf("TASK_CASE_ALREADY_EXISTS: %s", path)
			}
			return nil, saveErr
		}
	}
	allPaths := make([]string, 0, len(existing)+len(newPaths))
	for path := range existing {
		allPaths = append(allPaths, path)
	}
	allPaths = append(allPaths, newPaths...)
	sort.Strings(allPaths)
	if len(allPaths) > 0 {
		params := map[string]any{"cases": allPaths, "deviceIds": task.Devices, "kind": "run"}
		if task.App != (App{}) {
			params["app"] = task.App
		}
		result, err := s.Call(ctx, workspace, "run.start", params)
		if err != nil {
			return nil, err
		}
		runID, err := runIDOf(result)
		if err != nil {
			return nil, err
		}
		started = append(started, runID)
		task.Runs = append(task.Runs, runID)
		task.Status = StatusRunning
		if err := s.write(root, id, &task); err != nil {
			return nil, err
		}
	}
	failed = false
	return map[string]any{"runIds": started}, nil
}

// Compare each write receipt under the corresponding file lock. A later
// independent edit must survive even when the start has been cancelled.
func rollbackTaskStart(s *Service, ctx context.Context, workspace string, published map[string]string, mocks []contracts.MockSaveResult, runIDs []string) []string {
	cleanup := context.WithoutCancel(ctx)
	issues := []string{}
	for _, runID := range runIDs {
		if _, err := s.Call(cleanup, workspace, "run.cancel", map[string]any{"runId": runID}); err != nil {
			issues = append(issues, fmt.Sprintf("run %s: %s", runID, err))
		}
	}
	paths := make([]string, 0, len(published))
	for path := range published {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		if err := s.removeCreatedCase(cleanup, workspace, path, published[path]); err != nil {
			issues = append(issues, fmt.Sprintf("case %s: %s", path, err))
		}
	}
	for _, mock := range mocks {
		ruleID := mock.Rule.RuleID
		if _, err := s.Call(cleanup, workspace, "mock.delete", map[string]any{"ruleId": ruleID, "expectedHash": mock.Hash}); err != nil {
			issues = append(issues, fmt.Sprintf("mock %s: %s", ruleID, err))
		}
	}
	return issues
}

func (s *Service) createCase(ctx context.Context, workspace, path, source string) (contracts.CaseFile, error) {
	saved, err := s.Call(ctx, workspace, "case.save", map[string]any{"path": path, "source": source, "createOnly": true})
	var committed *errs.CaseCreatedError
	if err != nil && !errors.As(err, &committed) {
		return contracts.CaseFile{}, err
	}
	var file contracts.CaseFile
	if convert(saved, &file) != nil || file.Version == "" {
		return contracts.CaseFile{}, errors.Join(err, errors.New("CASE_SAVE_RESULT_INVALID"))
	}
	return file, err
}

func (s *Service) removeCreatedCase(ctx context.Context, workspace, path, version string) error {
	_, err := s.Call(context.WithoutCancel(ctx), workspace, "case.delete", map[string]any{"path": path, "expectedVersion": version})
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func caseStagingPath(taskID, path string) string {
	name := strings.ReplaceAll(strings.TrimSuffix(path, ".vilox.ts"), "/", "-")
	return ".vilox/task-staging/" + taskID + "/" + name + "-" + store.ID("staged") + ".vilox.ts"
}

// authorCase generates one new case. The draft is staged below .vilox and
// checked there before anything is published, so a malformed generation never
// lands in the project's case tree. The returned source is what Start later
// publishes with createOnly.
func (s *Service) authorCase(ctx context.Context, workspace, taskID, path, prompt string, points []Point) (string, error) {
	staging := caseStagingPath(taskID, path)
	output, err := s.Model(ctx, workspace, caseSystemPrompt, prompt)
	if err != nil {
		return "", err
	}
	var authored authoredCase
	if err := decodeModelJSON(output, &authored); err != nil || strings.TrimSpace(authored.Source) == "" {
		return "", errors.New("TASK_CASE_MODEL_OUTPUT_INVALID")
	}
	file, err := s.createCase(ctx, workspace, staging, authored.Source)
	if file.Version == "" {
		return "", err
	}
	if err == nil {
		err = validateAuthoredChecks(path, points, file.Steps)
	}
	if err == nil {
		diagnostics, checkErr := s.checkAuthoredCase(ctx, workspace, staging)
		err = checkErr
		if errors.Is(err, errTaskCaseCheckFailed) {
			err = fmt.Errorf("%w: %s: %s", errTaskCaseCheckFailed, path, diagnostics)
		}
	}
	if cleanupErr := s.removeCreatedCase(ctx, workspace, staging, file.Version); cleanupErr != nil {
		return "", errors.Join(err, fmt.Errorf("TASK_CASE_STAGING_CLEANUP_FAILED: %s: %w", staging, cleanupErr))
	}
	return authored.Source, err
}

// case.save returns the Worker's AST steps for the exact proposed source.
// Only direct assertions in the linear test body can discharge a check.
func validateAuthoredChecks(path string, points []Point, steps []contracts.CaseStep) error {
	accepted := map[string]PlanCheck{}
	pointIDs := map[string]bool{}
	for _, point := range points {
		pointIDs[point.ID] = true
		for _, check := range point.Checks {
			if check.Status == "accepted" {
				accepted[check.CheckID] = check
			}
		}
	}
	for _, step := range steps {
		id, _ := step.Params["obligationId"].(string)
		condition, _ := step.Params["condition"].(string)
		expected := step.Params["expected"]
		switch step.Operation {
		case "agent.check":
			condition, expected = "visual", step.Params["expectation"]
		case "assert":
			if pointIDs[id] {
				continue
			}
		default:
			continue
		}
		check, ok := accepted[id]
		if !ok || check.Condition != condition || (check.Condition == "visual") != (step.Operation == "agent.check") ||
			validateReviewedCheckExpected(condition, expected) != nil || check.Expected != expected {
			return fmt.Errorf("TASK_CASE_CHECK_MISMATCH: %s 第 %d 步的 %s 与确认的检查不符", path, step.Index+1, id)
		}
		delete(accepted, id)
	}
	if len(accepted) != 0 {
		ids := make([]string, 0, len(accepted))
		for id := range accepted {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		return fmt.Errorf("TASK_CASE_CHECK_MISSING: %s 缺少已确认的检查 %s", path, strings.Join(ids, ", "))
	}
	return nil
}

func (s *Service) checkAuthoredCase(ctx context.Context, workspace, path string) (string, error) {
	checked, err := s.Call(ctx, workspace, "case.check", map[string]any{"path": path})
	if err != nil || checkOK(checked) {
		return "", err
	}
	diagnostics := checkErrors(checked)
	return diagnostics, fmt.Errorf("%w: %s: %s", errTaskCaseCheckFailed, path, diagnostics)
}

func (s *Service) Get(ctx context.Context, workspace string, params map[string]any) (Task, error) {
	root, err := s.Root(ctx, workspace)
	if err != nil {
		return Task{}, err
	}
	task, err := read(root, stringParam(params, "taskId"))
	if err != nil {
		return Task{}, err
	}
	s.refresh(root, &task)
	return task, nil
}

func (s *Service) List(ctx context.Context, workspace string) ([]Task, error) {
	root, err := s.Root(ctx, workspace)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(root, "tasks"))
	if errors.Is(err, os.ErrNotExist) {
		return []Task{}, nil
	}
	if err != nil {
		return nil, err
	}
	type listed struct {
		task Task
		mod  int64
	}
	items := []listed{}
	for _, entry := range entries {
		if !entry.IsDir() || !validID(entry.Name()) {
			continue
		}
		task, err := read(root, entry.Name())
		if err != nil {
			continue
		}
		s.refresh(root, &task)
		info, _ := os.Stat(filepath.Join(root, "tasks", entry.Name(), "task.json"))
		var mod int64
		if info != nil {
			mod = info.ModTime().UnixNano()
		}
		items = append(items, listed{task: task, mod: mod})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].mod > items[j].mod })
	tasks := make([]Task, 0, len(items))
	for _, item := range items {
		tasks = append(tasks, item.task)
	}
	return tasks, nil
}

func (s *Service) refresh(root string, task *Task) {
	if task.Status != StatusRunning || len(task.Runs) == 0 {
		return
	}
	allDone := true
	for _, runID := range task.Runs {
		run, err := rundir.Open(root, runID)
		if err != nil {
			allDone = false
			continue
		}
		if !rundir.Terminal(run.Record().Status) {
			allDone = false
		}
	}
	if allDone {
		task.Status = StatusDone
		_ = s.write(root, task.ID, task)
	}
}

func (s *Service) search(ctx context.Context, workspace, query string, kinds []string) (searchReport, error) {
	if strings.TrimSpace(query) == "" {
		return searchReport{Hits: []SearchHit{}}, nil
	}
	value, err := s.Call(ctx, workspace, "context.search", map[string]any{"query": query, "kinds": kinds})
	if err != nil {
		return searchReport{}, err
	}
	var response struct {
		Results  *[]SearchHit     `json:"results"`
		Failures *[]searchFailure `json:"failures"`
		Skipped  *int             `json:"skipped"`
	}
	if err := convert(value, &response); err != nil || response.Results == nil || response.Failures == nil || response.Skipped == nil || *response.Skipped < 0 {
		return searchReport{}, errors.New("CONTEXT_SEARCH_RESULT_INVALID")
	}
	return searchReport{Hits: *response.Results, Failures: *response.Failures, Skipped: *response.Skipped}, nil
}

func (s *Service) searchAll(ctx context.Context, workspace string, queries, kinds []string) (searchReport, error) {
	result := searchReport{Hits: []SearchHit{}, Failures: []searchFailure{}}
	seenHits := map[string]bool{}
	seenFailures := map[string]bool{}
	for _, query := range queries {
		part, err := s.search(ctx, workspace, query, kinds)
		if err != nil {
			return searchReport{}, err
		}
		for _, hit := range part.Hits {
			key := hit.Source + "\x00" + hit.Ref
			if seenHits[key] {
				continue
			}
			seenHits[key] = true
			result.Hits = append(result.Hits, hit)
		}
		for _, failure := range part.Failures {
			key := failure.Source + "\x00" + failure.Error
			if seenFailures[key] {
				continue
			}
			seenFailures[key] = true
			result.Failures = append(result.Failures, failure)
		}
		result.Skipped += part.Skipped
	}
	if len(result.Hits) == 0 && len(result.Failures) > 0 {
		return searchReport{}, fmt.Errorf("CONTEXT_SEARCH_ALL_FAILED: %s: %s", searchLabel(kinds), formatSearchFailures(result.Failures))
	}
	return result, nil
}

func searchLabel(kinds []string) string {
	if len(kinds) == 0 {
		return "context"
	}
	return strings.Join(kinds, ",")
}

func formatSearchFailures(failures []searchFailure) string {
	parts := make([]string, 0, len(failures))
	for _, failure := range failures {
		parts = append(parts, fmt.Sprintf("%s: %s", failure.Source, failure.Error))
	}
	return strings.Join(parts, "; ")
}

func searchReportWarnings(kinds string, report searchReport) []string {
	warnings := []string{}
	for _, failure := range report.Failures {
		warnings = append(warnings, fmt.Sprintf("%s 检索部分失败，来源 %s：%s", kinds, failure.Source, failure.Error))
	}
	if report.Skipped > 0 {
		warnings = append(warnings, fmt.Sprintf("%s 检索跳过 %d 项", kinds, report.Skipped))
	}
	return warnings
}

func appendTaskWarnings(task *Task, warnings []string) bool {
	existing := make(map[string]bool, len(task.Warnings))
	for _, warning := range task.Warnings {
		existing[warning] = true
	}
	added := false
	for _, warning := range warnings {
		if existing[warning] {
			continue
		}
		existing[warning] = true
		task.Warnings = append(task.Warnings, warning)
		added = true
	}
	return added
}

func (s *Service) cases(ctx context.Context, workspace string) ([]CaseSummary, error) {
	value, err := s.Call(ctx, workspace, "case.list", map[string]any{})
	if err != nil {
		return nil, err
	}
	var cases []CaseSummary
	if err := convert(value, &cases); err != nil {
		return nil, errors.New("CASE_LIST_RESULT_INVALID")
	}
	return cases, nil
}

func (s *Service) devices(ctx context.Context, workspace string) ([]DeviceSummary, error) {
	value, err := s.Call(ctx, workspace, "device.list", map[string]any{})
	if err != nil {
		return nil, err
	}
	var result struct {
		Devices []DeviceSummary `json:"devices"`
	}
	if err := convert(value, &result); err != nil {
		return nil, errors.New("DEVICE_LIST_RESULT_INVALID")
	}
	return result.Devices, nil
}

func (s *Service) mockNames(ctx context.Context, workspace string) (map[string]bool, error) {
	value, err := s.Call(ctx, workspace, "mock.list", map[string]any{})
	if err != nil {
		return nil, err
	}
	var library struct {
		Rules []map[string]any `json:"rules"`
	}
	if err := convert(value, &library); err != nil {
		return nil, errors.New("MOCK_LIST_RESULT_INVALID")
	}
	names := map[string]bool{}
	for _, rule := range library.Rules {
		for _, key := range []string{"id", "ruleId", "name"} {
			if value, ok := rule[key].(string); ok && value != "" {
				names[value] = true
			}
		}
		if name, ok := rule["name"].(string); ok && name != "" {
			if match, ok := rule["match"].(map[string]any); ok {
				if host, ok := match["host"].(string); ok && host != "" {
					names[host+"/"+name] = true
				}
			}
		}
	}
	return names, nil
}

func (s *Service) selectDevices(declared []string, platform string, devices []DeviceSummary) []string {
	valid := map[string]DeviceSummary{}
	for _, device := range devices {
		valid[device.DeviceID] = device
	}
	result := []string{}
	seen := map[string]bool{}
	for _, id := range declared {
		if _, ok := valid[id]; ok && !seen[id] {
			result = append(result, id)
			seen[id] = true
		}
	}
	if len(result) > 0 {
		return result
	}
	for _, device := range devices {
		if platform != "" && !strings.EqualFold(device.Platform, platform) {
			continue
		}
		if device.State != "" && device.State != "idle" {
			continue
		}
		if !seen[device.DeviceID] {
			result = append(result, device.DeviceID)
			seen[device.DeviceID] = true
		}
	}
	if len(result) > 0 {
		return result
	}
	for _, device := range devices {
		if platform != "" && !strings.EqualFold(device.Platform, platform) {
			continue
		}
		if !seen[device.DeviceID] {
			result = append(result, device.DeviceID)
			seen[device.DeviceID] = true
		}
	}
	return result
}

func (s *Service) write(root, id string, task *Task) error {
	dir := filepath.Join(root, "tasks", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(task, "", "  ")
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, ".task-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, writeErr := temp.Write(append(raw, '\n'))
	if err := errors.Join(writeErr, temp.Close()); err != nil {
		return err
	}
	return os.Rename(temp.Name(), filepath.Join(dir, "task.json"))
}

func read(root, id string) (Task, error) {
	var task Task
	if !validID(id) {
		return task, errors.New("TASK_ID_INVALID")
	}
	raw, err := os.ReadFile(filepath.Join(root, "tasks", id, "task.json"))
	if err != nil {
		return task, err
	}
	if err := json.Unmarshal(raw, &task); err != nil {
		return task, errors.New("TASK_FILE_INVALID")
	}
	task.ID = id
	return task, nil
}

var idPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func validID(id string) bool { return idPattern.MatchString(id) }

func generatedCasePath(taskID, pointID string) string {
	return "cases/tasks/" + taskID + "/" + pointID + ".vilox.ts"
}

func mockReference(declared string, rule map[string]any) string {
	name := strings.TrimSpace(declared)
	if name == "" {
		return ""
	}
	if strings.Contains(name, "/") {
		return name
	}
	ruleName, _ := rule["name"].(string)
	if match, ok := rule["match"].(map[string]any); ok {
		host, _ := match["host"].(string)
		if host != "" && ruleName != "" {
			return host + "/" + ruleName
		}
	}
	return name
}

func normalizePath(path string) string {
	path = filepath.ToSlash(filepath.Clean(strings.TrimSpace(path)))
	path = strings.TrimPrefix(path, "./")
	if !strings.HasPrefix(path, "cases/") || !strings.HasSuffix(path, ".vilox.ts") || strings.Contains(path, "..") {
		return ""
	}
	return path
}

func runIDOf(value any) (string, error) {
	var result struct {
		RunID string `json:"runId"`
	}
	if err := convert(value, &result); err != nil || result.RunID == "" {
		return "", errors.New("RUN_ID_MISSING")
	}
	return result.RunID, nil
}

func checkOK(value any) bool {
	var result struct {
		OK bool `json:"ok"`
	}
	return convert(value, &result) == nil && result.OK
}

func checkErrors(value any) string {
	var result struct {
		Errors []struct {
			Line    int    `json:"line"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if convert(value, &result) != nil {
		return "CASE_CHECK_FAILED"
	}
	parts := []string{}
	for _, item := range result.Errors {
		parts = append(parts, fmt.Sprintf("%d: %s", item.Line, item.Message))
	}
	return strings.Join(parts, "; ")
}

func convert(value any, out any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func decodeModelJSON(data []byte, out any) error {
	text := strings.TrimSpace(string(data))
	text = strings.TrimPrefix(text, "```json")
	text = strings.TrimPrefix(text, "```")
	text = strings.TrimSuffix(text, "```")
	start, end := strings.IndexByte(text, '{'), strings.LastIndexByte(text, '}')
	if start < 0 || end < start {
		return errors.New("MODEL_JSON_MISSING")
	}
	return json.Unmarshal([]byte(text[start:end+1]), out)
}

func stringParam(params map[string]any, key string) string {
	value, _ := params[key].(string)
	return value
}

func boolParam(params map[string]any, key string) bool {
	value, _ := params[key].(bool)
	return value
}

func stringValue(value any) string {
	text, _ := value.(string)
	return text
}
