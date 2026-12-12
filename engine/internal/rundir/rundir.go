// Package rundir stores one run as plain files under <workspace>/runs/<runId>.
//
// A run is finished when its files are written. There is no seal, hash or
// chunked reader: readers open run.json and result.json directly.
package rundir

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusPassed    = "passed"
	StatusFailed    = "failed"
	StatusSkipped   = "skipped"
	StatusCancelled = "cancelled"

	PhasePreparing = "preparing"
	PhaseRunning   = "running"
	PhaseFinishing = "finishing"
)

// Plan is the immutable part of run.json.
type Plan struct {
	Kind        string            `json:"kind"`
	Order       string            `json:"order,omitempty"`
	Seed        *int64            `json:"seed,omitempty"`
	Repeat      int               `json:"repeat,omitempty"`
	RerunOf     string            `json:"rerunOf,omitempty"`
	Cases       []Case            `json:"cases"`
	Devices     []string          `json:"devices"`
	Cells       []CellRef         `json:"cells,omitempty"`
	App         App               `json:"app,omitempty"`
	Environment map[string]any    `json:"environment,omitempty"`
	Scene       map[string]any    `json:"scene,omitempty"`
	Commits     map[string]Commit `json:"commits,omitempty"`
}

type Case struct {
	CaseID string `json:"caseId"`
	Path   string `json:"path"`
	Title  string `json:"title,omitempty"`
	TestID string `json:"testId,omitempty"`
}

type CellRef struct {
	CaseID   string `json:"caseId"`
	DeviceID string `json:"deviceId"`
}

type App struct {
	Platform string `json:"platform,omitempty"`
	Source   string `json:"source,omitempty"`
	Build    string `json:"build,omitempty"`
	Commit   string `json:"commit,omitempty"`
	Path     string `json:"path,omitempty"`
}

type Commit struct {
	SHA      string `json:"sha"`
	Fallback bool   `json:"fallback"`
}

// Record is the on-disk run.json.
type Record struct {
	Plan
	RunID                string            `json:"runId"`
	Status               string            `json:"status"`
	Phase                string            `json:"phase,omitempty"`
	CreatedAt            string            `json:"createdAt"`
	StartedAt            string            `json:"startedAt,omitempty"`
	FinishedAt           string            `json:"finishedAt,omitempty"`
	CaptureCleanupErrors map[string]string `json:"captureCleanupErrors,omitempty"`
}

// Result is the on-disk result.json.
type Result struct {
	RunID                string            `json:"runId"`
	Status               string            `json:"status"`
	Phase                string            `json:"phase,omitempty"`
	StartedAt            string            `json:"startedAt,omitempty"`
	FinishedAt           string            `json:"finishedAt,omitempty"`
	CaptureCleanupErrors map[string]string `json:"captureCleanupErrors,omitempty"`
	Cells                []CellResult      `json:"cells"`
}

// CellResult is one row of the case × device matrix. A repeated run of the
// same cell appends another row and keeps the earlier one.
type CellResult struct {
	CaseID     string `json:"caseId"`
	CasePath   string `json:"casePath,omitempty"`
	TestID     string `json:"testId,omitempty"`
	Title      string `json:"title,omitempty"`
	DeviceID   string `json:"deviceId"`
	Attempt    int    `json:"attempt,omitempty"`
	Status     string `json:"status"`
	DurationMs int64  `json:"durationMs"`
	FailedStep int    `json:"failedStep"`
	Reason     string `json:"reason,omitempty"`
	StartedAt  string `json:"startedAt,omitempty"`
	FinishedAt string `json:"finishedAt,omitempty"`
	// FileRun adds these to its snapshot. The archive only stores the verdict.
	StepsBytes *int64 `json:"stepsBytes,omitempty"`
	FlowsBytes *int64 `json:"flowsBytes,omitempty"`
}

// Summary is returned by List.
type Summary struct {
	RunID                string            `json:"runId"`
	Kind                 string            `json:"kind"`
	Status               string            `json:"status"`
	Phase                string            `json:"phase,omitempty"`
	RerunOf              string            `json:"rerunOf,omitempty"`
	CreatedAt            string            `json:"createdAt"`
	StartedAt            string            `json:"startedAt,omitempty"`
	FinishedAt           string            `json:"finishedAt,omitempty"`
	CaptureCleanupErrors map[string]string `json:"captureCleanupErrors,omitempty"`
	Devices              []string          `json:"devices"`
	Cases                []string          `json:"cases"`
	CaseTitles           []string          `json:"caseTitles,omitempty"`
	RerunResolution      *RerunResolution  `json:"rerunResolution,omitempty"`
}

// Step is one line of steps.jsonl.
type Step struct {
	Index          int        `json:"index"`
	Attempt        int        `json:"attempt,omitempty"`
	Action         string     `json:"action"`
	Target         string     `json:"target"`
	StartedAt      string     `json:"startedAt"`
	DurationMs     int64      `json:"durationMs"`
	Status         string     `json:"status"`
	Error          string     `json:"error,omitempty"`
	Screenshot     string     `json:"screenshot,omitempty"`
	Tree           string     `json:"tree,omitempty"`
	EvidenceError  string     `json:"evidenceError,omitempty"`
	AttachmentType string     `json:"attachmentType,omitempty"`
	Assertion      *Assertion `json:"assertion,omitempty"`
}

type Assertion struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"`
	RejectedStep int    `json:"rejectedStep,omitempty"`
	Expected     string `json:"expected"`
	Actual       string `json:"actual"`
	ModelJudged  bool   `json:"modelJudged"`
}

type Run struct {
	mu         sync.Mutex
	root       string
	id         string
	dir        string
	record     Record
	cells      []CellResult
	byCell     map[string]*Cell
	phaseCells map[string]int
}

// Create writes runs/<newRunId>/run.json with status queued.
func Create(workspaceRoot string, plan Plan) (*Run, error) {
	if plan.Kind == "" {
		plan.Kind = "run"
	}
	if err := validatePlan(plan); err != nil {
		return nil, err
	}
	id, err := newRunID()
	if err != nil {
		return nil, err
	}
	if plan.Order == "random" && plan.Seed == nil {
		seed := deriveOrderSeed(id)
		plan.Seed = &seed
	}
	dir := filepath.Join(workspaceRoot, "runs", id)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, err
	}
	now := nowString()
	run := &Run{
		root: workspaceRoot, id: id, dir: dir,
		record: Record{Plan: plan, RunID: id, Status: StatusQueued, CreatedAt: now},
		byCell: map[string]*Cell{},
	}
	if err := run.writeRecord(); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	if err := run.writeResult(); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	return run, nil
}

// Open reads an existing run directory.
func Open(workspaceRoot, runID string) (*Run, error) {
	if err := validRunID(runID); err != nil {
		return nil, err
	}
	dir := filepath.Join(workspaceRoot, "runs", runID)
	raw, err := os.ReadFile(filepath.Join(dir, "run.json"))
	if err != nil {
		return nil, err
	}
	var record Record
	if err := json.Unmarshal(raw, &record); err != nil {
		return nil, err
	}
	run := &Run{root: workspaceRoot, id: runID, dir: dir, record: record, byCell: map[string]*Cell{}}
	if resultRaw, err := os.ReadFile(filepath.Join(dir, "result.json")); err == nil {
		var result Result
		if json.Unmarshal(resultRaw, &result) != nil {
			return nil, errors.New("RUN_RESULT_INVALID")
		}
		run.cells = result.Cells
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return run, nil
}

// List returns runs newest first, read from runs/ only.
func List(workspaceRoot string) ([]Summary, error) {
	dir := filepath.Join(workspaceRoot, "runs")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return []Summary{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []Summary{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name(), "run.json"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var record Record
		if err := json.Unmarshal(raw, &record); err != nil {
			return nil, err
		}
		cases := make([]string, 0, len(record.Cases))
		titles := make([]string, 0, len(record.Cases))
		for _, item := range record.Cases {
			cases = append(cases, item.Path)
			titles = append(titles, item.Title)
		}
		out = append(out, Summary{
			RunID: record.RunID, Kind: record.Kind, Status: record.Status, Phase: record.Phase,
			RerunOf: record.RerunOf, CreatedAt: record.CreatedAt,
			StartedAt: record.StartedAt, FinishedAt: record.FinishedAt,
			CaptureCleanupErrors: record.CaptureCleanupErrors,
			Devices:              append([]string{}, record.Devices...), Cases: cases, CaseTitles: titles,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		left, right := out[i].CreatedAt, out[j].CreatedAt
		if left == right {
			return out[i].RunID > out[j].RunID
		}
		return left > right
	})
	return out, nil
}

func (r *Run) ID() string   { return r.id }
func (r *Run) Dir() string  { return r.dir }
func (r *Run) Root() string { return r.root }
func (r *Run) Plan() Plan   { return r.record.Plan }

// Record returns the current run.json view.
func (r *Run) Record() Record {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.record
}

// Results returns the current result rows.
func (r *Run) Results() []CellResult {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]CellResult{}, r.cells...)
}

// Snapshot includes attempts that this Engine is still executing. Only
// completed attempts are written to the result archive.
func (r *Run) Snapshot() (Record, []CellResult) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rows := append([]CellResult{}, r.cells...)
	if r.record.Status != StatusRunning {
		return r.record, rows
	}
	var active []CellResult
	now := time.Now()
	for _, cell := range r.byCell {
		if cell.started.IsZero() || !cell.executing {
			continue
		}
		row := cell.result(StatusRunning, cell.started)
		row.DurationMs = now.Sub(cell.started).Milliseconds()
		active = append(active, row)
	}
	sort.Slice(active, func(i, j int) bool {
		if active[i].DeviceID == active[j].DeviceID {
			return active[i].CaseID < active[j].CaseID
		}
		return active[i].DeviceID < active[j].DeviceID
	})
	return r.record, append(rows, active...)
}

// RecordCaptureCleanupError adds a device-specific cleanup failure to the
// run's durable record. The error map is replaced under the run mutex so a
// Record or Snapshot returned to a reader never observes a concurrent write.
func (r *Run) RecordCaptureCleanupError(deviceID, code string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cleanupErrors := maps.Clone(r.record.CaptureCleanupErrors)
	if cleanupErrors == nil {
		cleanupErrors = map[string]string{}
	}
	cleanupErrors[deviceID] = code
	r.record.CaptureCleanupErrors = cleanupErrors
	if err := r.writeResult(); err != nil {
		return err
	}
	return r.writeRecord()
}

// Begin marks the run running.
func (r *Run) Begin() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.record.Status != StatusQueued {
		return nil
	}
	return r.setPhaseLocked(PhaseRunning)
}

func (r *Run) QueueCells(count int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.phaseCells = map[string]int{StatusQueued: count}
}

func (r *Run) MoveBatch(from, to string, count int, publish func(Record)) (done bool, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.phaseCells[from] -= count
	if to != "" {
		r.phaseCells[to] += count
	}
	for _, phase := range [...]string{PhaseRunning, PhasePreparing, PhaseFinishing, StatusQueued} {
		if r.phaseCells[phase] == 0 {
			continue
		}
		if phase == StatusQueued {
			phase = ""
		}
		if r.record.Phase == phase {
			return false, nil
		}
		if err := r.setPhaseLocked(phase); err != nil {
			return false, err
		}
		publish(r.record)
		return false, nil
	}
	return true, nil
}

func (r *Run) setPhaseLocked(phase string) error {
	r.record.Phase = phase
	r.record.Status = StatusRunning
	if phase == "" {
		r.record.Status = StatusQueued
	} else if r.record.StartedAt == "" {
		r.record.StartedAt = nowString()
	}
	if err := r.writeResult(); err != nil {
		return err
	}
	return r.writeRecord()
}

// Cell returns the run directory cell for one case on one device.
func (r *Run) Cell(caseID, deviceID string) *Cell {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := caseID + "\x00" + deviceID
	if cell := r.byCell[key]; cell != nil {
		return cell
	}
	casePath, testID, title := "", "", ""
	for _, item := range r.record.Cases {
		if item.CaseID == caseID {
			casePath, testID, title = item.Path, item.TestID, item.Title
			break
		}
	}
	cell := &Cell{run: r, caseID: caseID, casePath: casePath, testID: testID, title: title, deviceID: deviceID}
	path, err := filepath.Rel(r.dir, filepath.Join(r.dir, filepath.FromSlash(caseID), deviceID))
	if err != nil || strings.HasPrefix(path, "..") || filepath.IsAbs(path) {
		cell.err = errors.New("RUN_CELL_PATH_INVALID")
	} else {
		cell.dir = filepath.Join(r.dir, filepath.FromSlash(caseID), deviceID)
		cell.err = os.MkdirAll(cell.dir, 0755)
	}
	r.byCell[key] = cell
	return cell
}

// Finish writes result.json and closes run.json.
func (r *Run) Finish(status string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if status == "" {
		status = deriveStatus(r.cells)
	}
	if !Terminal(status) {
		return errors.New("RUN_STATUS_INVALID")
	}
	if r.record.StartedAt == "" {
		r.record.StartedAt = nowString()
	}
	r.record.Status = status
	r.record.Phase = ""
	r.record.FinishedAt = nowString()
	if err := r.writeResult(); err != nil {
		return err
	}
	return r.writeRecord()
}

func (r *Run) writeRecord() error {
	raw, err := json.MarshalIndent(r.record, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(r.dir, "run.json"), append(raw, '\n'))
}

func (r *Run) writeResult() error {
	result := Result{
		RunID: r.id, Status: r.record.Status, Phase: r.record.Phase, StartedAt: r.record.StartedAt, FinishedAt: r.record.FinishedAt,
		CaptureCleanupErrors: r.record.CaptureCleanupErrors,
		Cells:                append([]CellResult{}, r.cells...),
	}
	raw, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(r.dir, "result.json"), append(raw, '\n'))
}

type Cell struct {
	run       *Run
	caseID    string
	casePath  string
	testID    string
	title     string
	deviceID  string
	dir       string
	err       error
	started   time.Time
	executing bool
	attempt   int
}

func (c *Cell) CaseID() string   { return c.caseID }
func (c *Cell) DeviceID() string { return c.deviceID }
func (c *Cell) Dir() string      { return c.dir }

// Begin starts one attempt for this cell. A requeued cell calls it again.
func (c *Cell) Begin() {
	c.run.mu.Lock()
	defer c.run.mu.Unlock()
	c.started = time.Now()
	c.attempt++
}

// BeginExecution starts one attempt whose worker operations belong to this
// run's live matrix. Queue-time terminal rows use Begin because they never
// enter execution and must not appear as a running cell before their finish.
func (c *Cell) BeginExecution() {
	c.run.mu.Lock()
	defer c.run.mu.Unlock()
	c.started = time.Now()
	c.attempt++
	c.executing = true
}

// Step appends one line to steps.jsonl.
func (c *Cell) Step(step Step) error {
	if c.err != nil {
		return c.err
	}
	c.run.mu.Lock()
	defer c.run.mu.Unlock()
	if c.started.IsZero() {
		c.started = time.Now()
		c.attempt++
	}
	step.Attempt = c.attempt
	raw, err := json.Marshal(step)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(filepath.Join(c.dir, "steps.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return err
	}
	defer file.Close()
	if _, err = file.Write(append(raw, '\n')); err != nil {
		return err
	}
	return nil
}

// File writes a screenshot, tree or log for this cell and returns a path
// relative to the run directory.
func (c *Cell) File(name string, data []byte) (string, error) {
	if c.err != nil {
		return "", c.err
	}
	clean := filepath.Clean(filepath.FromSlash(name))
	if clean == "." || filepath.IsAbs(clean) || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || clean == ".." {
		return "", errors.New("RUN_FILE_PATH_INVALID")
	}
	target := filepath.Join(c.dir, clean)
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		return "", err
	}
	if err := os.WriteFile(target, data, 0644); err != nil {
		return "", err
	}
	relative, err := filepath.Rel(c.run.dir, target)
	if err != nil {
		return "", err
	}
	return filepath.ToSlash(relative), nil
}

func (c *Cell) result(status string, started time.Time) CellResult {
	return CellResult{
		CaseID: c.caseID, CasePath: c.casePath, TestID: c.testID, Title: c.title,
		DeviceID: c.deviceID, Attempt: c.attempt, Status: status,
		StartedAt: started.UTC().Format(time.RFC3339Nano),
	}
}

// Finish appends one result row for this attempt.
func (c *Cell) Finish(status, reason string, failedStep int) error {
	if c.err != nil {
		return c.err
	}
	if !Terminal(status) {
		return errors.New("CELL_STATUS_INVALID")
	}
	c.run.mu.Lock()
	defer c.run.mu.Unlock()
	started := c.started
	if started.IsZero() {
		started = time.Now()
		c.attempt++
	}
	finished := time.Now()
	row := c.result(status, started)
	row.DurationMs = finished.Sub(started).Milliseconds()
	row.FailedStep = failedStep
	row.Reason = reason
	row.FinishedAt = finished.UTC().Format(time.RFC3339Nano)
	c.run.cells = append(c.run.cells, row)
	c.started = time.Time{}
	c.executing = false
	return c.run.writeResult()
}

func validatePlan(plan Plan) error {
	cases := map[string]bool{}
	for _, item := range plan.Cases {
		if item.CaseID == "" || item.Path == "" {
			return errors.New("RUN_CASE_INVALID")
		}
		clean := filepath.Clean(filepath.FromSlash(item.CaseID))
		if clean == "." || filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return errors.New("RUN_CASE_ID_INVALID")
		}
		cases[item.CaseID] = true
	}
	devices := map[string]bool{}
	for _, device := range plan.Devices {
		if device == "" || strings.ContainsAny(device, `/\`) || device == "." || device == ".." {
			return errors.New("RUN_DEVICE_ID_INVALID")
		}
		devices[device] = true
	}
	for _, cell := range plan.Cells {
		if !cases[cell.CaseID] || !devices[cell.DeviceID] {
			return errors.New("RUN_CELL_INVALID")
		}
	}
	return nil
}

func validRunID(id string) error {
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, `/\`) {
		return errors.New("RUN_ID_INVALID")
	}
	return nil
}

// Terminal reports whether a run or cell status is final.
func Terminal(status string) bool {
	switch status {
	case StatusPassed, StatusFailed, StatusSkipped, StatusCancelled:
		return true
	}
	return false
}

func deriveStatus(cells []CellResult) string {
	latest := map[string]string{}
	for _, cell := range cells {
		latest[cell.CaseID+"\x00"+cell.DeviceID] = cell.Status
	}
	status := StatusPassed
	skipped := 0
	for _, value := range latest {
		switch value {
		case StatusFailed:
			return StatusFailed
		case StatusCancelled:
			status = StatusCancelled
		case StatusSkipped:
			skipped++
		}
	}
	if len(latest) > 0 && skipped == len(latest) {
		return StatusSkipped
	}
	return status
}

func newRunID() (string, error) {
	var suffix [3]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return "", err
	}
	return time.Now().UTC().Format("20060102-150405") + "-" + hex.EncodeToString(suffix[:]), nil
}

func deriveOrderSeed(runID string) int64 {
	sum := sha256.Sum256([]byte("vilox-run-order\x00" + runID))
	return int64(binary.BigEndian.Uint64(sum[:8]) & (1<<53 - 1))
}

func nowString() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func writeFileAtomic(path string, data []byte) error {
	temp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer os.Remove(name)
	if _, err = temp.Write(data); err != nil {
		temp.Close()
		return err
	}
	if err = temp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}
