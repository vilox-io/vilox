// Package rundir stores one run as plain files under <workspace>/runs/<runId>.
//
// A run is finished when its files are written. There is no seal, hash or
// chunked reader: readers open run.json and result.json directly.
package rundir

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/hoststorage"
)

const (
	StatusQueued      = "queued"
	StatusRunning     = "running"
	StatusPassed      = "passed"
	StatusFailed      = "failed"
	StatusUnverified  = "unverified"
	StatusSkipped     = "skipped"
	StatusCancelled   = "cancelled"
	StatusUnstable    = "unstable"
	StatusBlocked     = "blocked"
	StatusInterrupted = "interrupted"

	PhasePreparing = "preparing"
	PhaseRunning   = "running"
	PhaseFinishing = "finishing"
	PhasePausing   = "pausing"
	PhasePaused    = "paused"
)

// Plan is the immutable part of run.json.
type Plan struct {
	Snapshot      *contracts.RunSnapshot         `json:"snapshot,omitempty"`
	FailureReplay *contracts.FailureReplayConfig `json:"failureReplay,omitempty"`
	Kind          string                         `json:"kind"`
	Order         string                         `json:"order,omitempty"`
	Seed          *int64                         `json:"seed,omitempty"`
	Repeat        int                            `json:"repeat,omitempty"`
	RerunOf       string                         `json:"rerunOf,omitempty"`
	Cases         []Case                         `json:"cases"`
	Devices       []string                       `json:"devices"`
	Cells         []CellRef                      `json:"cells,omitempty"`
	App           App                            `json:"app,omitempty"`
	Environment   map[string]any                 `json:"environment,omitempty"`
	Scene         map[string]any                 `json:"scene,omitempty"`
	Commits       map[string]Commit              `json:"commits,omitempty"`
}

type Case struct {
	AppID   string `json:"appId,omitempty"`
	AppName string `json:"appName,omitempty"`
	CaseID  string `json:"caseId"`
	Path    string `json:"path"`
	Title   string `json:"title,omitempty"`
	TestID  string `json:"testId,omitempty"`
}

func (plan Plan) CaseAppIDs() map[string]string {
	ids := make(map[string]string, len(plan.Cases))
	for _, item := range plan.Cases {
		ids[item.CaseID] = item.AppID
	}
	return ids
}

type CellRef = contracts.RunCellRef

// CellMatcher indexes a sparse selection or its two axes once per archive.
// An implicit matrix does not need allocating its full Cartesian product.
func (plan Plan) CellMatcher() func(string, string) bool {
	if len(plan.Cells) > 0 {
		cells := make(map[CellRef]bool, len(plan.Cells))
		for _, cell := range plan.Cells {
			cells[cell] = true
		}
		return func(caseID, deviceID string) bool {
			return cells[CellRef{CaseID: caseID, DeviceID: deviceID}]
		}
	}
	cases := make(map[string]bool, len(plan.Cases))
	devices := make(map[string]bool, len(plan.Devices))
	for _, item := range plan.Cases {
		cases[item.CaseID] = true
	}
	for _, device := range plan.Devices {
		devices[device] = true
	}
	return func(caseID, deviceID string) bool {
		return cases[caseID] && devices[deviceID]
	}
}

type App = contracts.RunApp

type Commit struct {
	SHA      string `json:"sha"`
	Fallback bool   `json:"fallback"`
}

// Record is the on-disk run.json.
type Record struct {
	ArchiveError string `json:"archiveError,omitempty"`
	Plan
	SourceRunID        string                      `json:"sourceRunId,omitempty"`
	RunID              string                      `json:"runId"`
	Status             string                      `json:"status"`
	Phase              string                      `json:"phase,omitempty"`
	CreatedAt          string                      `json:"createdAt"`
	StartedAt          string                      `json:"startedAt,omitempty"`
	FinishedAt         string                      `json:"finishedAt,omitempty"`
	CleanupErrors      []contracts.RunCleanupError `json:"cleanupErrors,omitempty"`
	EvidenceIncomplete bool                        `json:"evidenceIncomplete,omitempty"`
}

// Result is the on-disk result.json.
type Result struct {
	RunID              string                      `json:"runId"`
	Status             string                      `json:"status"`
	Phase              string                      `json:"phase,omitempty"`
	StartedAt          string                      `json:"startedAt,omitempty"`
	FinishedAt         string                      `json:"finishedAt,omitempty"`
	CleanupErrors      []contracts.RunCleanupError `json:"cleanupErrors,omitempty"`
	EvidenceIncomplete bool                        `json:"evidenceIncomplete,omitempty"`
	Cells              []CellResult                `json:"cells"`
	Running            []CellResult                `json:"running,omitempty"`
}

// CellResult is one row of the case × device matrix. A repeated run of the
// same cell appends another row and keeps the earlier one.
type CellResult struct {
	App          *contracts.RunCellApp   `json:"app,omitempty"`
	AITiming     *contracts.ReviewTiming `json:"aiTiming,omitempty"`
	AutomationMs *int64                  `json:"automationMs,omitempty"`
	// Only aggregate matrix rows include attempt counts. Attempt selects the trace.
	Attempts           int    `json:"attempts,omitempty"`
	PassedAttempts     int    `json:"passedAttempts,omitempty"`
	EvidenceIncomplete bool   `json:"evidenceIncomplete,omitempty"`
	CaseID             string `json:"caseId"`
	CasePath           string `json:"casePath,omitempty"`
	TestID             string `json:"testId,omitempty"`
	Title              string `json:"title,omitempty"`
	DeviceID           string `json:"deviceId"`
	Attempt            int    `json:"attempt,omitempty"`
	Status             string `json:"status"`
	DurationMs         int64  `json:"durationMs"`
	FailedStep         int    `json:"failedStep"`
	Reason             string `json:"reason,omitempty"`
	StartedAt          string `json:"startedAt,omitempty"`
	FinishedAt         string `json:"finishedAt,omitempty"`
	// FileRun adds these to its snapshot. The archive only stores the verdict.
	StepsBytes *int64 `json:"stepsBytes,omitempty"`
	FlowsBytes *int64 `json:"flowsBytes,omitempty"`
}

// Summary is returned by List.
type Summary struct {
	ArchiveError       string                      `json:"archiveError,omitempty"`
	AppName            string                      `json:"appName,omitempty"`
	AppIDs             []string                    `json:"appIds,omitempty"`
	RunID              string                      `json:"runId"`
	Kind               string                      `json:"kind"`
	Status             string                      `json:"status"`
	Phase              string                      `json:"phase,omitempty"`
	RerunOf            string                      `json:"rerunOf,omitempty"`
	CreatedAt          string                      `json:"createdAt"`
	StartedAt          string                      `json:"startedAt,omitempty"`
	FinishedAt         string                      `json:"finishedAt,omitempty"`
	CleanupErrors      []contracts.RunCleanupError `json:"cleanupErrors,omitempty"`
	EvidenceIncomplete bool                        `json:"evidenceIncomplete,omitempty"`
	Devices            []string                    `json:"devices"`
	Cases              []string                    `json:"cases"`
	CaseTitles         []string                    `json:"caseTitles,omitempty"`
	RerunResolution    *RerunResolution            `json:"rerunResolution,omitempty"`
}

// StepEvidenceTiming measures work after the operation returned. Capturing
// the original frame, if any, is already part of the operation itself.
type StepEvidenceTiming struct {
	CaptureSeq string                `json:"captureSeq,omitempty"`
	Source     string                `json:"source"`
	DurationMs int64                 `json:"durationMs"`
	TransferID string                `json:"transferId,omitempty"`
	Transfers  []ObservationTransfer `json:"transfers,omitempty"`
}

// ObservationTransfer counts bytes on the wire. DeviceMs breaks down work
// within WaitMs. DecodeMs starts after the body has arrived.
type ObservationTransfer struct {
	TransferID    string           `json:"transferId,omitempty"`
	DeviceMs      map[string]int64 `json:"deviceMs,omitempty"`
	DecodeMs      *int64           `json:"decodeMs,omitempty"`
	Stage         string           `json:"stage"`
	WaitMs        int64            `json:"waitMs"`
	ReadMs        int64            `json:"readMs"`
	ReceivedBytes int64            `json:"receivedBytes"`
	ExpectedBytes int64            `json:"expectedBytes"`
}

// Step is one line of steps.jsonl.
type Step struct {
	NativeTarget      *contracts.NativeActTargetInfo  `json:"nativeTarget,omitempty"`
	Network           *contracts.NetworkTrace         `json:"network,omitempty"`
	NativeTiming      *contracts.NativeActTiming      `json:"nativeTiming,omitempty"`
	NativeEffect      string                          `json:"nativeEffect,omitempty"`
	InputCaptureSeq   string                          `json:"inputCaptureSeq,omitempty"`
	InputSent         *bool                           `json:"inputSent,omitempty"`
	InputPartial      bool                            `json:"inputPartial,omitempty"`
	NativeDiagnostics *contracts.NativeActDiagnostics `json:"nativeDiagnostics,omitempty"`
	Transfers         []ObservationTransfer           `json:"transfers,omitempty"`
	EvidenceTiming    *StepEvidenceTiming             `json:"evidenceTiming,omitempty"`

	Review         *Review    `json:"review,omitempty"`
	Index          int        `json:"index"`
	Attempt        int        `json:"attempt,omitempty"`
	Action         string     `json:"action"`
	NativeAction   string     `json:"nativeAction,omitempty"`
	Target         string     `json:"target"`
	StartedAt      string     `json:"startedAt"`
	FinishedAt     string     `json:"finishedAt"`
	DurationMs     int64      `json:"durationMs"`
	Status         string     `json:"status"`
	Error          string     `json:"error,omitempty"`
	Screenshot     string     `json:"screenshot,omitempty"`
	Tree           string     `json:"tree,omitempty"`
	EvidenceError  string     `json:"evidenceError,omitempty"`
	AttachmentType string     `json:"attachmentType,omitempty"`
	Assertion      *Assertion `json:"assertion,omitempty"`
	// Facts records executor-derived render profile facts for steps carrying
	// visual evidence, so captures and diagnostics never re-guess the device.
	Facts map[string]any `json:"facts,omitempty"`
}

type Assertion struct {
	AfterUnknownInput bool    `json:"afterUnknownInput,omitempty"`
	ObservationSteps  []int64 `json:"observationSteps,omitempty"`
	Matcher           string  `json:"matcher,omitempty"`
	Negated           bool    `json:"negated,omitempty"`
	ID                string  `json:"id"`
	Kind              string  `json:"kind"`
	RejectedStep      int     `json:"rejectedStep,omitempty"`
	Expected          string  `json:"expected"`
	Actual            string  `json:"actual"`
	ModelJudged       bool    `json:"modelJudged"`
}

type Run struct {
	cancelOnStorageFailure func(error)
	lock                   *os.File
	mu                     sync.Mutex
	root                   string
	id                     string
	dir                    string
	record                 Record
	cells                  []CellResult
	// Only readers of a shared directory use the writer's active attempts.
	observedRunning []CellResult
	timings         []timingFileRow
	byCell          map[string]*Cell
	phaseCells      map[string]int
	pauseRequested  bool
	batchByDevice   map[string]*deviceBatch
}

// deviceBatch is the live wall clock of one device's batch while that batch is
// active. It exists only in memory: the completed duration is archived as the
// batch timing phase and the entry is cleared. Archived runs opened from disk
// carry no active batch.
type deviceBatch struct {
	started time.Time
	phase   string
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
	if err := os.MkdirAll(filepath.Dir(dir), 0755); err != nil {
		return nil, err
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		return nil, err
	}
	lock, err := lockRunDir(dir)
	if err != nil {
		return nil, err
	}
	now := nowString()
	run := &Run{lock: lock,
		root: workspaceRoot, id: id, dir: dir,
		record: Record{Plan: plan, RunID: id, Status: StatusQueued, CreatedAt: now},
		byCell: map[string]*Cell{},
	}
	if err := run.writeRecord(); err != nil {
		lock.Close()
		_ = os.RemoveAll(dir)
		return nil, err
	}
	if err := run.writeResult(); err != nil {
		lock.Close()
		_ = os.RemoveAll(dir)
		return nil, err
	}
	return run, nil
}

// Restore writes an imported run inside a private staging directory. The caller
// publishes the entire directory after restoring its frozen inputs and evidence.
func Restore(dir string, record Record, result Result) (Record, error) {
	if err := validatePlan(record.Plan); err != nil {
		return Record{}, err
	}
	if validRunID(record.RunID) != nil || result.RunID != record.RunID || !Terminal(result.Status) ||
		len(record.Cases) == 0 || len(record.Devices) == 0 || len(result.Running) > 0 {
		return Record{}, errors.New("RUN_IMPORT_RESULT_INVALID")
	}
	hasCell := record.CellMatcher()
	for _, row := range result.Cells {
		if !Terminal(row.Status) || !hasCell(row.CaseID, row.DeviceID) {
			return Record{}, errors.New("RUN_CELL_INVALID")
		}
	}
	id, err := newRunID()
	if err != nil {
		return Record{}, err
	}
	record.SourceRunID, record.RunID = record.RunID, id
	record.RerunOf = ""
	record.Status, record.Phase = result.Status, ""
	record.CleanupErrors, record.EvidenceIncomplete = result.CleanupErrors, result.EvidenceIncomplete
	record.CreatedAt = nowString()
	run := &Run{id: id, dir: dir, record: record, cells: result.Cells}
	if err := run.writeRecord(); err != nil {
		return Record{}, err
	}
	if err := run.writeAttemptsLocked(); err != nil {
		return Record{}, err
	}
	return record, nil
}

// Contains checks only the run record. Resolving a link must not load
// every result, matrix and attachment in the application library.
func Contains(root, id string) (bool, error) {
	if err := validRunID(id); err != nil {
		return false, err
	}
	_, err := os.Stat(filepath.Join(root, "runs", id, "run.json"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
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
	if record.RunID != runID {
		return nil, errors.New("RUN_ID_MISMATCH")
	}
	if err := validatePlan(record.Plan); err != nil {
		return nil, err
	}
	run := &Run{root: workspaceRoot, id: runID, dir: dir, record: record, byCell: map[string]*Cell{}}
	if resultRaw, err := os.ReadFile(filepath.Join(dir, "result.json")); err == nil {
		var result Result
		if json.Unmarshal(resultRaw, &result) != nil {
			return nil, errors.New("RUN_RESULT_INVALID")
		}
		hasCell := record.CellMatcher()
		for _, row := range result.Cells {
			if !hasCell(row.CaseID, row.DeviceID) {
				return nil, errors.New("RUN_CELL_INVALID")
			}
		}
		run.cells = result.Cells
		for _, row := range result.Running {
			if row.Status != StatusRunning || !hasCell(row.CaseID, row.DeviceID) {
				return nil, errors.New("RUN_CELL_INVALID")
			}
		}
		run.observedRunning = result.Running
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	timings, err := ReadTimings(workspaceRoot, runID)
	if err != nil {
		return nil, err
	}
	sortTimings(timings)
	run.timings = timings
	return run, nil
}

// VisitRecords reads run metadata once without loading attempts or trace files.
// Each caller retains only the fields required by its own query.
func VisitRecords(workspaceRoot string, visit func(Record)) error {
	return visitRecords(workspaceRoot, false, visit)
}

func visitRecords(workspaceRoot string, reuseCases bool, visit func(Record)) error {
	dir := filepath.Join(workspaceRoot, "runs")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var raw bytes.Buffer
	var cases []Case
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		file, err := os.Open(filepath.Join(dir, entry.Name(), "run.json"))
		if err == nil {
			raw.Reset()
			_, err = raw.ReadFrom(file)
			file.Close()
		}
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		var record Record
		record.Cases = cases
		if err := json.Unmarshal(raw.Bytes(), &record); err != nil {
			return err
		}
		visit(record)
		// List copies the fields it keeps. Other visitors can retain the
		// entire record. Clear even omitted JSON fields between summaries.
		if reuseCases {
			clear(record.Cases)
			cases = record.Cases[:0:len(record.Cases)]
		}
	}
	return nil
}

// List returns runs newest first, read from runs/ only.
func List(workspaceRoot string) ([]Summary, error) {
	out := []Summary{}
	err := visitRecords(workspaceRoot, true, func(record Record) {
		cases := make([]string, 0, len(record.Cases))
		titles := make([]string, 0, len(record.Cases))
		var appIDs, names []string
		var legacyNames []string
		for _, item := range record.Cases {
			if item.AppID != "" && !slices.Contains(appIDs, item.AppID) {
				appIDs = append(appIDs, item.AppID)
				names = append(names, item.AppName)
			} else if item.AppID == "" && item.AppName != "" && !slices.Contains(legacyNames, item.AppName) {
				legacyNames = append(legacyNames, item.AppName)
			}
			cases = append(cases, item.Path)
			titles = append(titles, item.Title)
		}
		if len(appIDs) == 0 {
			names = legacyNames
		}
		out = append(out, Summary{
			AppIDs: appIDs, AppName: strings.Join(names, " · "),
			RunID: record.RunID, Kind: record.Kind, Status: record.Status, Phase: record.Phase,
			RerunOf: record.RerunOf, CreatedAt: record.CreatedAt,
			StartedAt: record.StartedAt, FinishedAt: record.FinishedAt,
			CleanupErrors: record.CleanupErrors, EvidenceIncomplete: record.EvidenceIncomplete, ArchiveError: record.ArchiveError,
			Devices: append([]string{}, record.Devices...), Cases: cases, CaseTitles: titles,
		})
	})
	if err != nil {
		return nil, err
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

// OnStorageFailure is set before the run is published to the device queues.
// It can be called under the run lock; the callback must only signal cancellation.
func (r *Run) OnStorageFailure(cancel func(error)) { r.cancelOnStorageFailure = cancel }

func (r *Run) ReportWriteError(err error) {
	if err != nil && r.cancelOnStorageFailure != nil {
		if cause := hoststorage.Failure(err); cause != nil {
			r.cancelOnStorageFailure(cause)
		}
	}
}

func (r *Run) MarkArchiveFailure(code string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.record.ArchiveError = code
	r.record.EvidenceIncomplete = true
}

func (r *Run) ID() string   { return r.id }
func (r *Run) Dir() string  { return r.dir }
func (r *Run) Root() string { return r.root }
func (r *Run) Plan() Plan   { return r.record.Plan }

// ImportedOrigin tracks frozen input ancestry, including local reruns of
// imported bundles. Only a complete local chain can supply build selectors.
func (r *Run) ImportedOrigin() (bool, error) {
	record := r.Record()
	if record.SourceRunID != "" || record.RerunOf == "" {
		return record.SourceRunID != "", nil
	}
	root, err := openRunsRoot(r.Root())
	if err != nil {
		return false, err
	}
	defer root.Close()
	seen := map[string]bool{record.RunID: true}
	for record.RerunOf != "" {
		id := record.RerunOf
		if validRunID(id) != nil || seen[id] {
			return false, errors.New("RUN_RERUN_LINEAGE_INVALID")
		}
		seen[id] = true
		record, err = readManagedRunRecord(root, id)
		if err != nil {
			return false, fmt.Errorf("RUN_RERUN_SOURCE_UNAVAILABLE: %s: %w", id, err)
		}
		if record.SourceRunID != "" {
			return true, nil
		}
	}
	return false, nil
}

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

// Attempt reads the original row, including only that attempt's evidence gaps.
// A matrix row may combine a failed trace with gaps from another repetition.
func (r *Run) Attempt(caseID, deviceID string, attempt int) (CellResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, row := range r.cells {
		if row.CaseID == caseID && row.DeviceID == deviceID && row.Attempt == attempt {
			return row, nil
		}
	}
	return CellResult{}, errors.New("RUN_ATTEMPT_NOT_FOUND")
}

// Snapshot includes live attempts without counting them as completed results.
func (r *Run) Snapshot() (Record, []CellResult) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rows := append([]CellResult{}, r.cells...)
	return r.record, append(rows, r.runningLocked()...)
}

func (r *Run) runningLocked() []CellResult {
	if r.record.Status != StatusRunning {
		return nil
	}
	now := time.Now()
	active := append([]CellResult(nil), r.observedRunning...)
	for i := range active {
		if started, err := time.Parse(time.RFC3339Nano, active[i].StartedAt); err == nil {
			active[i].setDuration(now.Sub(started))
		}
	}
	for _, cell := range r.byCell {
		if cell.started.IsZero() || !cell.executing {
			continue
		}
		row := cell.result(StatusRunning, cell.started)
		row.setDuration(now.Sub(cell.started))
		active = append(active, row)
	}
	sort.Slice(active, func(i, j int) bool {
		if active[i].DeviceID == active[j].DeviceID {
			return active[i].CaseID < active[j].CaseID
		}
		return active[i].DeviceID < active[j].DeviceID
	})
	return active
}

// Cleanup failures are independent of the business verdict. Keep every
// resource failure, even when several belong to the same device.
func (r *Run) RecordCleanupError(deviceID, resource, code string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.record.CleanupErrors = append(r.record.CleanupErrors, contracts.RunCleanupError{
		DeviceID: deviceID, Resource: resource, Code: code,
	})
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
	for _, phase := range [...]string{PhaseRunning, PhasePreparing, PhaseFinishing, StatusQueued, PhasePaused} {
		if r.phaseCells[phase] == 0 {
			continue
		}
		if phase == StatusQueued {
			phase = ""
		}
		if r.pauseRequested && phase != PhasePaused {
			phase = PhasePausing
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

// Pause between cells. A paused phase is visible only after every device
// batch has released its resources and parked the remaining cells.
func (r *Run) SetPaused(pause bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if Terminal(r.record.Status) || r.phaseCells == nil {
		return errors.New("RUN_NOT_ACTIVE")
	}
	if r.pauseRequested == pause {
		return nil
	}
	if !pause && r.record.Phase != PhasePaused {
		return errors.New("RUN_STILL_PAUSING")
	}
	before := r.record
	phase := PhasePausing
	if !pause {
		phase = ""
	}
	if err := r.setPhaseLocked(phase); err != nil {
		r.record = before
		return err
	}
	r.pauseRequested = pause
	if !pause {
		r.phaseCells[StatusQueued] += r.phaseCells[PhasePaused]
		r.phaseCells[PhasePaused] = 0
	}
	return nil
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
	return r.cellLocked(caseID, deviceID)
}

func (r *Run) cellLocked(caseID, deviceID string) *Cell {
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
		for _, row := range r.cells {
			if row.CaseID == caseID && row.DeviceID == deviceID && row.Attempt > cell.attempt {
				cell.attempt = row.Attempt
			}
		}
	}
	r.byCell[key] = cell
	return cell
}

// Finish writes result.json and closes run.json.
func (r *Run) Finish(status string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if status == "" {
		status = r.record.Verdict(AggregateCells(r.cells))
	}
	if !Terminal(status) {
		return errors.New("RUN_STATUS_INVALID")
	}
	if r.lock != nil {
		defer r.lock.Close()
		r.lock = nil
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

func (r *Run) writeRecord() (err error) {
	defer func() { r.ReportWriteError(err) }()
	raw, err := json.MarshalIndent(r.record, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(r.dir, "run.json"), append(raw, '\n'))
}

func (r *Run) writeResult() error {
	if err := r.writeTimingsLocked(); err != nil {
		r.ReportWriteError(err)
		return err
	}
	return r.writeAttemptsLocked()
}

func (r *Run) writeAttemptsLocked() (err error) {
	defer func() { r.ReportWriteError(err) }()
	result := Result{
		RunID: r.id, Status: r.record.Status, Phase: r.record.Phase, StartedAt: r.record.StartedAt, FinishedAt: r.record.FinishedAt,
		CleanupErrors: r.record.CleanupErrors, EvidenceIncomplete: r.record.EvidenceIncomplete,
		Cells: r.cells, Running: r.runningLocked(),
	}
	if result.Cells == nil {
		result.Cells = []CellResult{}
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(r.dir, "result.json"), append(raw, '\n'))
}

type Cell struct {
	// mu orders this cell's step appends before Finish publishes its result.
	// It is per-cell so other devices never wait on it.
	mu                 sync.Mutex
	reviewing          int64
	reviews            []reviewInterval
	run                *Run
	caseID             string
	casePath           string
	testID             string
	title              string
	deviceID           string
	app                *contracts.RunCellApp
	dir                string
	err                error
	started            time.Time
	executing          bool
	evidenceIncomplete bool
	attempt            int
}

func (c *Cell) CaseID() string   { return c.caseID }
func (c *Cell) DeviceID() string { return c.deviceID }
func (c *Cell) Dir() string      { return c.dir }
func (c *Cell) Run() *Run        { return c.run }

// AttemptPath is relative to the run directory. Its callers validate the cell
// against the plan before using external identifiers to open any files.
func AttemptPath(caseID, deviceID string, attempt int) string {
	return filepath.Join(filepath.FromSlash(caseID), deviceID, "attempts", fmt.Sprintf("%03d", attempt))
}

// The caller records a blocked attempt when its directory cannot be created.
func (c *Cell) BeginExecution(app *contracts.RunCellApp) error {
	c.run.mu.Lock()
	defer c.run.mu.Unlock()
	if c.err != nil {
		return c.err
	}
	dir := filepath.Join(c.run.dir, AttemptPath(c.caseID, c.deviceID, c.attempt+1))
	if err := os.MkdirAll(dir, 0700); err != nil {
		c.run.ReportWriteError(err)
		return fmt.Errorf("RUN_TRACE_CREATE_FAILED: %w", err)
	}
	c.dir = dir
	c.app = app
	c.started = time.Now()
	c.reviews = nil
	c.attempt++
	c.executing = true
	c.evidenceIncomplete = false
	return c.run.writeAttemptsLocked()
}

func (c *Cell) MarkEvidenceIncomplete() {
	c.run.mu.Lock()
	defer c.run.mu.Unlock()
	c.evidenceIncomplete = true
	c.run.record.EvidenceIncomplete = true
}

// The device stream drains after Cell.Finish. Update the exact attempts before
// the batch releases its slot and Run.Finish writes the final result.
func (r *Run) MarkDeviceLogFailures(incomplete map[string]bool) {
	if len(incomplete) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.cells {
		row := &r.cells[i]
		dir := AttemptPath(row.CaseID, row.DeviceID, row.Attempt)
		if incomplete[filepath.Join(r.dir, dir, "device.log")] {
			row.EvidenceIncomplete = true
			r.record.EvidenceIncomplete = true
		}
	}
}

// Step appends one line to steps.jsonl. The per-cell mutex keeps this append
// ahead of Finish. The run lock only guards the attempt boundary; encoding
// and the append run outside it so that a step on one device never waits
// behind another device's log write.
func (c *Cell) Step(step Step) (err error) {
	defer func() { c.run.ReportWriteError(err) }()
	if step.EvidenceError != "" {
		c.MarkEvidenceIncomplete()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.run.mu.Lock()
	executing, attempt, dir := c.executing, c.attempt, c.dir
	c.run.mu.Unlock()
	if !executing {
		return errors.New("RUN_ATTEMPT_NOT_RUNNING")
	}
	step.Attempt = attempt
	raw, err := json.Marshal(step)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(filepath.Join(dir, "steps.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(append(raw, '\n'))
	return errors.Join(writeErr, file.Close())
}

// File writes a screenshot, tree or log for this cell and returns a path
// relative to the run directory.
func (c *Cell) File(name string, data []byte) (path string, err error) {
	defer func() { c.run.ReportWriteError(err) }()
	if !c.executing {
		return "", errors.New("RUN_ATTEMPT_NOT_RUNNING")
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
	timing := reviewStats(c.reviews)
	timing.InFlight = c.reviewing
	return CellResult{
		App:      c.app,
		AITiming: timing,
		CaseID:   c.caseID, CasePath: c.casePath, TestID: c.testID, Title: c.title,
		DeviceID: c.deviceID, Attempt: c.attempt, Status: status, EvidenceIncomplete: c.evidenceIncomplete,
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
	c.mu.Lock()
	defer c.mu.Unlock()
	c.run.mu.Lock()
	defer c.run.mu.Unlock()
	c.finishLocked(status, reason, failedStep)
	return c.run.persistFinishedLocked(1)
}

// QueueDecision settles a slot that never entered the attempt loop.
type QueueDecision struct {
	CellRef
	Status string
	Reason string
}

// FinishQueued publishes all decisions made at one batch boundary in one
// atomic result update. An active attempt always publishes its own trace.
func (r *Run) FinishQueued(decisions []QueueDecision) error {
	if len(decisions) == 0 {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	cells := make([]*Cell, len(decisions))
	for i, d := range decisions {
		cell := r.cellLocked(d.CaseID, d.DeviceID)
		if cell.err != nil {
			return cell.err
		}
		if !Terminal(d.Status) || cell.attempt != 0 {
			return errors.New("RUN_QUEUE_DECISION_INVALID")
		}
		cells[i] = cell
	}
	for i, d := range decisions {
		cells[i].finishLocked(d.Status, d.Reason, 0)
	}
	return r.persistFinishedLocked(len(cells))
}

// A failed write leaves the verdict in memory for final run publication.
// Attribute the evidence gap to the affected attempts before releasing mu.
func (r *Run) persistFinishedLocked(count int) error {
	err := r.writeResult()
	if err != nil {
		// A result write can stop a repeat before its remaining attempts.
		// Keep the recorded verdicts, but never publish a successful run.
		r.record.ArchiveError = "RUN_RESULT_WRITE_FAILED"
		r.record.EvidenceIncomplete = true
		for i := len(r.cells) - count; i < len(r.cells); i++ {
			r.cells[i].EvidenceIncomplete = true
		}
	}
	return err
}

func (c *Cell) finishLocked(status, reason string, failedStep int) {
	started := c.started
	if started.IsZero() {
		// A queue decision records its own outcome without creating trace files.
		c.reviews = nil
		started = time.Now()
		c.attempt++
		c.evidenceIncomplete = false
	}
	finished := time.Now()
	row := c.result(status, started)
	row.setDuration(finished.Sub(started))
	row.FailedStep = failedStep
	row.Reason = reason
	row.FinishedAt = finished.UTC().Format(time.RFC3339Nano)
	c.run.cells = append(c.run.cells, row)
	c.app = nil
	c.started = time.Time{}
	c.executing = false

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
	case StatusPassed, StatusFailed, StatusUnverified, StatusSkipped, StatusCancelled, StatusUnstable, StatusBlocked, StatusInterrupted:
		return true
	}
	return false
}

// AggregateCells preserves the timing and paths of the selected attempt. A running attempt is
// live; after completion the most recent failure is the representative trace.
func AggregateCells(rows []CellResult) []CellResult {
	indexes := make(map[CellRef]int)
	cells := make([]CellResult, 0, len(rows))
	for _, row := range rows {
		key := CellRef{CaseID: row.CaseID, DeviceID: row.DeviceID}
		idx, exists := indexes[key]
		if !exists {
			idx = len(cells)
			indexes[key] = idx
			cells = append(cells, CellResult{})
		}
		prev := cells[idx]
		next := row
		if exists && statusRank(prev.Status) > statusRank(row.Status) {
			next = prev
		}
		next.Attempts = prev.Attempts + 1
		next.PassedAttempts = prev.PassedAttempts
		if row.Status == StatusPassed {
			next.PassedAttempts++
		}
		next.EvidenceIncomplete = prev.EvidenceIncomplete || row.EvidenceIncomplete
		cells[idx] = next
	}
	for i, cell := range cells {
		if cell.Status == StatusFailed && cell.PassedAttempts > 0 {
			cells[i].Status = StatusUnstable
		}
	}
	return cells
}

// Matrix returns one row per planned cell, even before the first device is ready.
func Matrix(record Record, rows []CellResult) []CellResult {
	indexed := make(map[CellRef]CellResult)
	for _, cell := range AggregateCells(rows) {
		indexed[CellRef{CaseID: cell.CaseID, DeviceID: cell.DeviceID}] = cell
	}
	// Preserve the original case and device ordering even when callers
	// supply sparse pairs in a different order.
	byCase := make(map[string][]string)
	if len(record.Cells) != 0 {
		order := make(map[string]int, len(record.Devices))
		for i, id := range record.Devices {
			order[id] = i
		}
		for _, ref := range record.Cells {
			if _, ok := order[ref.DeviceID]; ok {
				byCase[ref.CaseID] = append(byCase[ref.CaseID], ref.DeviceID)
			}
		}
		for id, devices := range byCase {
			sort.Slice(devices, func(i, j int) bool { return order[devices[i]] < order[devices[j]] })
			byCase[id] = slices.Compact(devices)
		}
	}
	cells := make([]CellResult, 0, len(indexed))
	for _, item := range record.Cases {
		devices := record.Devices
		if len(record.Cells) != 0 {
			devices = byCase[item.CaseID]
		}
		for _, device := range devices {
			cell, found := indexed[CellRef{CaseID: item.CaseID, DeviceID: device}]
			if !found {
				status := StatusQueued
				if Terminal(record.Status) {
					status = StatusInterrupted
				}
				cell = CellResult{CaseID: item.CaseID, CasePath: item.Path, Title: item.Title, TestID: item.TestID, DeviceID: device, Status: status}
			}
			cells = append(cells, cell)
		}
	}
	return cells
}

func statusRank(status string) int {
	switch status {
	case StatusRunning:
		return 9
	case StatusFailed:
		return 8
	case StatusUnstable:
		return 7
	case StatusUnverified:
		return 6
	case StatusInterrupted:
		return 5
	case StatusBlocked:
		return 4
	case StatusCancelled:
		return 3
	case StatusPassed:
		return 2
	case StatusSkipped:
		return 1
	}
	return 0
}

func NeedsRerun(status string) bool {
	switch status {
	case StatusFailed, StatusUnstable, StatusUnverified, StatusBlocked, StatusInterrupted:
		return true
	}
	return false
}

// Verdict applies archive failures to an aggregated run or exported subset.
func (r Record) Verdict(matrix []CellResult) string {
	status := MatrixStatus(matrix)
	if r.ArchiveError != "" && (status == StatusPassed || status == StatusSkipped) {
		return StatusBlocked
	}
	return status
}

// MatrixStatus returns the run verdict for already aggregated matrix rows.
func MatrixStatus(rows []CellResult) string {
	status := StatusSkipped
	for _, cell := range rows {
		if statusRank(cell.Status) > statusRank(status) {
			status = cell.Status
		}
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
