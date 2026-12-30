package orchestrator

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/vilox-io/vilox-device/errs"
	"github.com/vilox-io/vilox-device/providers"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/authority"
	"github.com/vilox-io/vilox/engine/internal/casepkg"
	"github.com/vilox-io/vilox/engine/internal/envvars"
	"github.com/vilox-io/vilox/engine/internal/hoststorage"
	"github.com/vilox-io/vilox/engine/internal/netplane"
	"github.com/vilox-io/vilox/engine/internal/occupy"
	"github.com/vilox-io/vilox/engine/internal/redact"
	"github.com/vilox-io/vilox/engine/internal/resources"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

// RunRequest is the shared wire input. Parent archives, resolved revisions
// and effective environment are owned by the Engine and never caller fields.
type RunRequest contracts.RunInput

type deviceAdmissionData struct {
	DeviceID   string `json:"deviceId"`
	Platform   string `json:"platform,omitempty"`
	Reason     string `json:"reason"`
	OccupiedBy string `json:"occupiedBy,omitempty"`
}

type deviceAdmissionError struct {
	code  string
	data  deviceAdmissionData
	cause error
}

func (e *deviceAdmissionError) Error() string {
	detail := fmt.Sprintf("device %s is %s", e.data.DeviceID, e.data.Reason)
	if e.data.OccupiedBy != "" {
		detail = fmt.Sprintf("device %s is busy (held by %s)", e.data.DeviceID, e.data.OccupiedBy)
	}
	return e.code + ": " + detail
}

func (e *deviceAdmissionError) OutcomeData() any { return e.data }
func (e *deviceAdmissionError) Unwrap() error    { return e.cause }

// runDeviceAdmission holds the device write claims of a strict run.start until
// the run is registered and enqueued. The preparation fences are released once
// every selected device has been verified under its write claim.
type runDeviceAdmission struct {
	locks    []*sync.Mutex
	releases []func()
}

func (a *runDeviceAdmission) releaseLocks() {
	for i := len(a.locks) - 1; i >= 0; i-- {
		a.locks[i].Unlock()
	}
	a.locks = nil
}

func (a *runDeviceAdmission) release() {
	for i := len(a.releases) - 1; i >= 0; i-- {
		a.releases[i]()
	}
	a.releases = nil
	a.releaseLocks()
}

// admitIdleDevices is called with o.runMu held. It locks the preparation
// fences in sorted order, takes each device's write claim, and resolves the
// live device again under those locks so a preparation, run, or disconnect
// cannot slip between the readiness check and the claim.
func (o *Orchestrator) admitIdleDevices(ctx context.Context, ids []string, known []contracts.Device) ([]contracts.Device, *runDeviceAdmission, error) {
	platforms := make(map[string]string, len(known))
	for _, device := range known {
		platforms[device.DeviceID] = device.Platform
	}
	ordered := append([]string(nil), ids...)
	sort.Strings(ordered)
	admission := &runDeviceAdmission{}
	for _, id := range ordered {
		lock := o.Authority.PrepareLock(id)
		lock.Lock()
		admission.locks = append(admission.locks, lock)
	}
	admitted := make(map[string]contracts.Device, len(ordered))
	for _, id := range ordered {
		release, err := o.Authority.AcquireDevice(id, "run.start")
		if err != nil {
			admission.release()
			if errors.Is(err, occupy.ErrBusy) {
				return nil, nil, &deviceAdmissionError{
					code: "DEVICE_BUSY",
					data: deviceAdmissionData{
						DeviceID:   id,
						Platform:   platforms[id],
						Reason:     "busy",
						OccupiedBy: o.Authority.OccupiedBy(id),
					},
					cause: err,
				}
			}
			return nil, nil, err
		}
		admission.releases = append(admission.releases, release)
		device, err := o.Authority.LiveDevice(ctx, id)
		if err != nil {
			admission.release()
			if errors.Is(err, authority.ErrDeviceNotFound) {
				return nil, nil, &deviceAdmissionError{
					code: "DEVICE_NOT_FOUND",
					data: deviceAdmissionData{
						DeviceID: id,
						Platform: platforms[id],
						Reason:   "offline",
					},
					cause: err,
				}
			}
			return nil, nil, err
		}
		if err := o.requireDeviceKind(ctx, device); err != nil {
			admission.release()
			return nil, nil, err
		}
		if o.Providers[device.Platform] == nil {
			admission.release()
			return nil, nil, errors.New("PROVIDER_UNAVAILABLE")
		}
		if device.SessionID == "" {
			admission.release()
			return nil, nil, &deviceAdmissionError{
				code: "DEVICE_NOT_PREPARED",
				data: deviceAdmissionData{
					DeviceID: device.DeviceID,
					Platform: device.Platform,
					Reason:   "unready",
				},
			}
		}
		admitted[id] = device
	}
	admission.releaseLocks()
	devices := make([]contracts.Device, 0, len(ids))
	for _, id := range ids {
		devices = append(devices, admitted[id])
	}
	return devices, admission, nil
}

// publishRunUpdated notifies event subscribers that a run's on-disk record
// changed. The run's files stay the source of truth; the event only tells
// readers to drop their cache. It uses its own context so a terminal event
// is not lost when the run's context is cancelled.
func (o *Orchestrator) publishRunUpdated(workspace, runID, status string, cell ...rundir.CellRef) {
	record := rundir.Record{RunID: runID, Status: status}
	if value, ok := o.fileRuns.Load(runID); ok {
		record = value.(*fileRun).run.Record()
	}
	o.publishRunRecord(workspace, record, cell...)
}

func (o *Orchestrator) publishRunRecord(workspace string, record rundir.Record, cell ...rundir.CellRef) {
	if o.Store == nil {
		return
	}
	data := map[string]any{"runId": record.RunID, "status": record.Status}
	if record.Phase != "" {
		data["phase"] = record.Phase
	}
	if len(cell) != 0 {
		data["cell"] = cell[0]
	}
	if err := o.Store.Append(context.Background(), workspace, "run.updated", record.RunID, data); err != nil {
		slog.Warn("run event append failed", "workspace", workspace, "runId", record.RunID, "error", err)
	}
}

// SetProviders wires the platform executors used by device queues.
func (o *Orchestrator) SetProviders(values []providers.Provider) {
	o.Providers = map[string]providers.Provider{}
	for _, value := range values {
		o.Providers[value.Platform()] = value
	}
}

func (request *RunRequest) normalize() error {
	if request.Cells != nil && len(request.Cells) == 0 {
		return errors.New("RUN_SELECTION_EMPTY")
	}
	if len(request.Cases) == 0 || len(request.DeviceIDs) == 0 {
		return errors.New("RUN_CASES_AND_DEVICES_REQUIRED")
	}
	if request.Kind == "" {
		request.Kind = "run"
	}
	if request.Kind != "run" && request.Kind != "qualify" {
		return errors.New("RUN_KIND_INVALID")
	}
	if request.Repeat == 0 {
		request.Repeat = 1
		if request.Kind == "qualify" {
			request.Repeat = 2
		}
	}
	if request.Repeat < 1 || (request.Kind == "qualify" && request.Repeat != 2) {
		return errors.New("RUN_REPEAT_INVALID")
	}
	if request.ReferenceDeviceID != "" && (!slices.Contains(request.DeviceIDs, request.ReferenceDeviceID) || request.Kind != "run") {
		return errors.New("RUN_REFERENCE_DEVICE_INVALID")
	}
	if request.Order == "" {
		request.Order = "sequential"
	}
	if request.Order != "sequential" && request.Order != "random" {
		return errors.New("RUN_ORDER_INVALID")
	}
	if request.Order != "random" && request.Seed != nil {
		return errors.New("RUN_SEED_REQUIRES_RANDOM_ORDER")
	}
	seenDevices := map[string]bool{}
	for _, id := range request.DeviceIDs {
		if seenDevices[id] {
			return errors.New("RUN_DEVICE_DUPLICATE")
		}
		seenDevices[id] = true
	}
	return nil
}

func (request RunRequest) selectedCases(collectRoot, workspaceName string, definition workersup.Definition, selections []runCaseSelection, archivedApps map[string]string) ([]rundir.Case, error) {
	// Qualification labels apply to an entire file. A targeted rerun may
	// reproduce selected cells, but cannot establish a new file qualification.
	if request.Kind == "qualify" && archivedApps == nil {
		for _, selection := range selections {
			if selection.Test != "" {
				return nil, errors.New("QUALIFICATION_FULL_FILE_REQUIRED")
			}
		}
	}
	cases, err := runCasesForManifest(collectRoot, definition.Manifest, selections)
	if err != nil {
		return nil, err
	}
	frozen := definitionWorkspaceSnapshot(definition)
	project, err := definitionProject(definition)
	if err != nil {
		return nil, err
	}
	for index := range cases {
		item := &cases[index]
		if original := archivedApps[item.CaseID]; original != "" {
			if item.AppID != "" && item.AppID != original {
				return nil, errors.New("CASE_APPLICATION_CONFLICT")
			}
			item.AppID = original
		}
		if request.AppID != "" {
			if item.AppID != "" && item.AppID != request.AppID {
				return nil, errors.New("CASE_APPLICATION_CONFLICT")
			}
			item.AppID = request.AppID
		}
		if item.AppID == "" {
			item.AppID, err = frozen.projectDefault(project)
			if err != nil {
				return nil, err
			}
		}
		if item.AppName == "" {
			item.AppName = applicationName(frozen.Applications, item.AppID, workspaceName)
		}
	}
	return cases, nil
}

// StartFiles creates runs/<runId>/run.json and starts one queue per device.
func (o *Orchestrator) StartFiles(ctx context.Context, workspace string, request RunRequest) (string, error) {
	return o.startFiles(ctx, workspace, request, nil, false)
}

func (o *Orchestrator) startFiles(ctx context.Context, workspace string, request RunRequest, parent *rundir.Run, reproduce bool) (id string, err error) {
	defer func() {
		if cause := hoststorage.Failure(err); cause != nil {
			err = cause
		}
	}()
	if err := request.normalize(); err != nil {
		return "", err
	}
	kind, repeat, order := request.Kind, int(request.Repeat), request.Order
	admission, w, err := o.beginWorkspaceAdmission(ctx, workspace)
	if err != nil {
		return "", err
	}
	defer admission.release()
	if err := o.checkRunSpace(w.Root); err != nil {
		return "", err
	}
	collectRoot := w.Root
	var archivedSnapshot, replayStage, rerunOf string
	var archivedApps map[string]string
	var source rundir.Record
	var imported bool
	if parent != nil {
		if parent.Root() != w.Root {
			return "", errors.New("RUN_WORKSPACE_CHANGED")
		}
		source = parent.Record()
		rerunOf = source.RunID
		archivedApps = source.CaseAppIDs()
	}
	if reproduce {
		imported, err = parent.ImportedOrigin()
		if err != nil {
			return "", err
		}
		if imported {
			request.App.Path = ""
		}
		if !rundir.InputsSnapshotExists(parent.Dir()) {
			return "", errors.New("RUN_REPRODUCE_INPUTS_UNAVAILABLE: RUN_INPUTS_NOT_ARCHIVED")
		}
		// Resolve the selection against only verified, listed files. The
		// source run may still be executing or serving another reproduction.
		replayStage, err = os.MkdirTemp(w.Root, ".reproduce-")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(replayStage)
		if err := prepareReplayInputs(ctx, parent.Dir(), replayStage); err != nil {
			return "", fmt.Errorf("RUN_REPRODUCE_INPUTS_UNAVAILABLE: %w", err)
		}
		collectRoot = rundir.InputsWorkspaceRoot(replayStage)
		archivedSnapshot = rundir.InputsSnapshotPath(parent.Dir())
	}
	selections, entries, err := resolveRunCases(collectRoot, request.Cases)
	if err != nil {
		return "", err
	}
	var definition workersup.Definition
	if archivedSnapshot != "" {
		values, envErr := (&envvars.Service{Store: o.Store}).Resolve(ctx, workspace)
		if envErr != nil {
			return "", envErr
		}
		definition, err = o.Workers.AdoptSnapshot(archivedSnapshot, values)
	} else {
		definition, err = o.collectTypeScript(ctx, w, entries, nil, nil, request.Project)
	}
	if err != nil {
		return "", err
	}
	definitionOwned := true
	defer func() {
		if definitionOwned {
			o.Workers.ReleaseDefinition(definition)
		}
	}()
	if reproduce {
		if err := scopeReplay(&definition, w); err != nil {
			return "", err
		}
		// Archive the exact adopted definition, including any newly bound hosts.
		if err := rundir.WriteInputsSnapshot(replayStage, definition.SnapshotPath); err != nil {
			return "", err
		}
	}
	cases, err := request.selectedCases(collectRoot, w.Name, definition, selections, archivedApps)
	if err != nil {
		return "", err
	}
	if err := validateRunCells(request, cases, parent != nil); err != nil {
		return "", err
	}
	devices := []contracts.Device{}
	app := request.App
	for _, id := range request.DeviceIDs {
		device, err := o.Authority.LiveDevice(ctx, id)
		if err != nil {
			if request.RequireDevicesIdle && errors.Is(err, authority.ErrDeviceNotFound) {
				return "", &deviceAdmissionError{
					code:  "DEVICE_NOT_FOUND",
					data:  deviceAdmissionData{DeviceID: id, Reason: "offline"},
					cause: err,
				}
			}
			return "", err
		}
		if err = o.requireDeviceKind(ctx, device); err != nil {
			return "", err
		}
		if o.Providers[device.Platform] == nil {
			return "", errors.New("PROVIDER_UNAVAILABLE")
		}
		devices = append(devices, device)
		if app.Platform == "" {
			app.Platform = device.Platform
		}
	}
	matrix, err := o.planMatrix(w, request, definition, cases, devices, reproduce)
	if err != nil {
		return "", err
	}
	if err := matrix.confirm(request.Confirmation); err != nil {
		return "", err
	}
	if imported && reproduce {
		if err := validateReplayArtifacts(w.Root, matrix); err != nil {
			return "", err
		}
	}
	var commits map[string]rundir.Commit
	if !reproduce {
		commits = map[string]rundir.Commit{}
		if o.Protocol != nil && (app.Build != "" || app.Commit != "") {
			resolution, resolveErr := o.Protocol.ResolveBuildSources(ctx, buildInput(workspace, app))
			if resolveErr != nil {
				return "", resolveErr
			}
			ctx = resources.WithBuildResolution(ctx, &resolution)
			for id, sha := range resolution.Commits {
				if sha != "" && !resolution.Fallback[id] {
					commits[id] = rundir.Commit{SHA: sha}
				}
			}
		}
	}
	var bindings contracts.RunBindings
	var sceneInput map[string]any
	if reproduce {
		commits = source.Commits
		sceneInput = source.Scene
		bindings, err = o.replayBindings(ctx, workspace, parent)
	} else {
		if request.Scene != "" {
			sceneInput = map[string]any{"name": request.Scene}
		}
		bindings, err = o.resolveRunBindings(ctx, w, entries, app, matrix)
	}
	if err != nil {
		return "", err
	}
	if !reproduce {
		for _, binding := range bindings.Resources {
			if binding.VersionPolicy == resources.VersionFollowBuild {
				commits[binding.EntryRef.EntryID] = rundir.Commit{SHA: binding.ResolvedRevision}
			}
		}
	}
	if err = rundir.ValidateBindings(bindings); err != nil {
		return "", err
	}
	environment := map[string]any{}
	if reproduce {
		for key, value := range source.Environment {
			if key != "processEnv" {
				environment[key] = value
			}
		}
	}
	if len(definition.Env) > 0 {
		keys := make([]string, 0, len(definition.Env))
		for key := range definition.Env {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		environment["processEnv"] = map[string]any{"keys": keys, "hash": definition.EnvHash}
	}
	if len(environment) == 0 {
		environment = nil
	}
	failureReplay := resolveFailureReplay(request.FailureReplay, &w.FailureReplay)
	plan := rundir.Plan{
		Snapshot: o.runSnapshot(devices),
		Kind:     kind, Order: order, Repeat: repeat, RerunOf: rerunOf,
		Cases: cases, Devices: append([]string{}, request.DeviceIDs...),
		FailureReplay: failureReplay,
		Cells:         append([]rundir.CellRef{}, request.Cells...),
		App:           app,
		Environment:   environment, Scene: sceneInput, Commits: commits,
	}
	if request.Seed != nil {
		plan.Seed = request.Seed
	}
	o.runMu.Lock()
	if o.closing {
		o.runMu.Unlock()
		return "", ErrStopping
	}
	// Collection can outlive a concurrent workspace removal.
	if _, err := o.Workspace(ctx, workspace); err != nil {
		o.runMu.Unlock()
		return "", err
	}
	var deviceAdmission *runDeviceAdmission
	if request.RequireDevicesIdle {
		admitted, claims, admitErr := o.admitIdleDevices(ctx, request.DeviceIDs, devices)
		if admitErr != nil {
			o.runMu.Unlock()
			return "", admitErr
		}
		for i, live := range admitted {
			if live.Platform != devices[i].Platform || live.Kind != devices[i].Kind {
				claims.release()
				o.runMu.Unlock()
				return "", errors.New("DEVICE_TARGET_CHANGED")
			}
		}
		devices = admitted
		deviceAdmission = claims
		plan.Snapshot = o.runSnapshot(devices)
	}
	run, err := rundir.Create(w.Root, plan)
	if err != nil {
		if deviceAdmission != nil {
			deviceAdmission.release()
		}
		o.runMu.Unlock()
		return "", err
	}
	state := o.registerFileRun(workspace, run, definition)
	state.referenceDeviceID = request.ReferenceDeviceID
	admission.releaseLocked()
	o.runMu.Unlock()
	if deviceAdmission != nil {
		defer deviceAdmission.release()
	}
	if err = rundir.WriteBindings(run, bindings); err == nil {
		if reproduce {
			err = os.Rename(filepath.Join(replayStage, rundir.InputsDir), filepath.Join(run.Dir(), rundir.InputsDir))
		} else {
			err = archiveRunInputs(ctx, w.Root, run, entries, definition)
		}
	}
	var scene []netplane.Rule
	if err == nil {
		scene, err = netplane.CompileScene(rundir.InputsWorkspaceRoot(run.Dir()))
	}
	if err != nil {
		_ = state.finish(rundir.StatusFailed)
		return "", err
	}
	seed := int64(0)
	if run.Plan().Seed != nil {
		seed = *run.Plan().Seed
	}

	// Compile selected inputs once before any device queue starts. Devices
	// can dequeue far apart, even after the original CA files change.
	matrix.planCapture(ctx, scene)
	batches := matrix.batches
	count := len(matrix.confirmation.Cells)
	for _, device := range devices {
		for _, item := range batches[device.DeviceID] {
			item.state = state
			if item.applicable {
				item.capabilityProblem = checkCapabilities(bindings.Providers, item.test, device.Platform, nil)
			}
		}
	}
	if order == "random" {
		for deviceID, batch := range batches {
			shuffleQueuedCells(batch, seed, deviceID)
		}
	}
	if count == 0 {
		_ = state.finish(rundir.StatusSkipped)
		return "", errors.New("RUN_SELECTION_EMPTY")
	}
	run.QueueCells(count)
	o.publishRunRecord(workspace, run.Record())
	o.runMu.Lock()
	if o.closing {
		o.runMu.Unlock()
		state.cancel(ErrStopping)
		_ = state.finish(rundir.StatusCancelled)
		return "", ErrStopping
	}
	if state.ctx.Err() != nil {
		o.runMu.Unlock()
		o.finishUnstartedCells(run, rundir.ReasonNotDispatched)
		return run.ID(), state.finish(rundir.StatusCancelled)
	}
	if state.pause.Load() {
		state.parked = batches
		_ = state.moveBatch(rundir.StatusQueued, rundir.PhasePaused, count)
	} else {
		o.enqueueCells(batches)
	}
	if deviceAdmission != nil {
		deviceAdmission.release()
	}
	o.runMu.Unlock()
	definitionOwned = false
	return run.ID(), nil
}

func shuffleQueuedCells(cells []*queuedCell, seed int64, deviceID string) {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%020d\x00%s", seed, deviceID)))
	random := rand.New(rand.NewPCG(binary.BigEndian.Uint64(sum[:8]), binary.BigEndian.Uint64(sum[8:16])))
	random.Shuffle(len(cells), func(i, j int) {
		cells[i], cells[j] = cells[j], cells[i]
	})
}

// A run can only execute on a device whose runtime kind the platform
// inventory proved. Workers require physical or simulator, and discovering the
// kind is Engine's responsibility, not theirs.
func (o *Orchestrator) requireDeviceKind(ctx context.Context, device contracts.Device) error {
	if device.Kind != "unknown" {
		return nil
	}
	detail := "no discovery failure reported"
	if list, err := o.Authority.Devices(ctx); err == nil {
		reasons := []string{}
		for _, failure := range list.Failures {
			if failure.Platform != device.Platform {
				continue
			}
			code := failure.Code
			if code == "" {
				code = failure.Message
			}
			if code == "" {
				code = "UNKNOWN"
			}
			reason := failure.Source + "/" + code
			if failure.Message != "" && failure.Message != code {
				reason += " (" + failure.Message + ")"
			}
			reasons = append(reasons, reason)
		}
		if len(reasons) > 0 {
			detail = strings.Join(reasons, "; ")
		}
	}
	return fmt.Errorf("DEVICE_KIND_UNKNOWN: %s %s: %s", device.Platform, device.DebugTarget, detail)
}

// DeviceAppCommit returns the build commit selected for one device. It is
// in-memory and exists only while the run owns the device.
func (o *Orchestrator) DeviceAppCommit(deviceID string) string {
	value, ok := o.appCommits.Load(deviceID)
	if !ok {
		return ""
	}
	return value.(string)
}

func runTestApplies(test workersup.ManifestTest, device contracts.Device) bool {
	platforms := test.Options.Platforms
	runtimes := test.Options.RuntimeKinds
	return (len(platforms) == 0 || slices.Contains(platforms, device.Platform)) &&
		(len(runtimes) == 0 || slices.Contains(runtimes, device.Kind))
}

func lastCellResult(run *rundir.Run, caseID, deviceID string) rundir.CellResult {
	result := rundir.CellResult{}
	for _, cell := range run.Results() {
		if cell.CaseID == caseID && cell.DeviceID == deviceID {
			result = cell
		}
	}
	return result
}

func (o *Orchestrator) finishUnstartedCells(run *rundir.Run, reason string) {
	record, rows := run.Snapshot()
	var decisions []rundir.QueueDecision
	for _, cell := range rundir.Matrix(record, rows) {
		if cell.Status == rundir.StatusQueued {
			decisions = append(decisions, rundir.QueueDecision{
				CellRef: rundir.CellRef{CaseID: cell.CaseID, DeviceID: cell.DeviceID},
				Status:  rundir.StatusCancelled, Reason: reason,
			})
		}
	}
	if err := run.FinishQueued(decisions); err != nil {
		slog.Error("cancel unstarted run", "runId", run.ID(), "error", err)
	}
}

type cellSet map[rundir.CellRef]bool

func selectedCellSet(cells []rundir.CellRef) cellSet {
	selected := make(cellSet, len(cells))
	for _, cell := range cells {
		selected[cell] = true
	}
	return selected
}

func (selected cellSet) includes(caseID, deviceID string) bool {
	return len(selected) == 0 || selected[rundir.CellRef{CaseID: caseID, DeviceID: deviceID}]
}

func validateRunCells(request RunRequest, cases []rundir.Case, rerun bool) error {
	if len(request.Cells) == 0 {
		return nil
	}
	if request.Kind == "qualify" && !rerun {
		return errors.New("QUALIFICATION_FULL_FILE_REQUIRED")
	}
	caseIDs := make(map[string]bool, len(cases))
	for _, item := range cases {
		caseIDs[item.CaseID] = false
	}
	deviceIDs := make(map[string]bool, len(request.DeviceIDs))
	for _, id := range request.DeviceIDs {
		deviceIDs[id] = false
	}
	seen := make(map[rundir.CellRef]bool, len(request.Cells))
	for _, cell := range request.Cells {
		if _, ok := caseIDs[cell.CaseID]; !ok {
			return errors.New("RUN_CELL_NOT_FOUND: " + cell.CaseID)
		}
		if _, ok := deviceIDs[cell.DeviceID]; !ok {
			return errors.New("RUN_CELL_NOT_FOUND: " + cell.DeviceID)
		}
		if seen[cell] {
			return errors.New("RUN_CELL_DUPLICATE")
		}
		seen[cell] = true
		caseIDs[cell.CaseID] = true
		deviceIDs[cell.DeviceID] = true
	}
	for caseID, covered := range caseIDs {
		if !covered {
			return errors.New("RUN_CELLS_INCOMPLETE: " + caseID)
		}
	}
	for deviceID, covered := range deviceIDs {
		if !covered {
			return errors.New("RUN_CELLS_INCOMPLETE: " + deviceID)
		}
	}
	return nil
}

type runCaseSelection struct {
	Path string
	Test string
}

func resolveRunCases(root string, paths []string) ([]runCaseSelection, []string, error) {
	selections := []runCaseSelection{}
	entries := []string{}
	seen := map[string]bool{}
	for _, original := range paths {
		name, testName := original, ""
		if index := strings.Index(original, "#"); index >= 0 {
			name, testName = original[:index], original[index+1:]
			if name == "" || testName == "" {
				return nil, nil, errors.New("RUN_CASE_SELECTOR_INVALID")
			}
		}
		relative, err := workspacePath(root, name)
		if err != nil {
			return nil, nil, err
		}
		selections = append(selections, runCaseSelection{Path: relative, Test: testName})
		if !seen[relative] {
			seen[relative] = true
			info, err := os.Stat(filepath.Join(root, filepath.FromSlash(relative)))
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					return nil, nil, fmt.Errorf("CASE_NOT_FOUND: %s (workspace root %s)", name, root)
				}
				return nil, nil, err
			}
			if info.IsDir() {
				return nil, nil, errors.New("RUN_CASE_PATH_IS_DIRECTORY")
			}
			entries = append(entries, relative)
		}
	}
	return selections, entries, nil
}

func workspacePath(root, name string) (string, error) {
	if !filepath.IsAbs(name) {
		clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(name)))
		if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
			return "", errors.New("WORKSPACE_PATH_ESCAPES_ROOT")
		}
		return clean, nil
	}
	absolute, err := filepath.Abs(name)
	if err != nil {
		return "", err
	}
	base, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	relative, err := filepath.Rel(base, absolute)
	if err != nil {
		return "", err
	}
	relative = filepath.ToSlash(relative)
	if relative == "." || relative == ".." || strings.HasPrefix(relative, "../") || filepath.IsAbs(relative) {
		return "", errors.New("WORKSPACE_PATH_ESCAPES_ROOT")
	}
	return relative, nil
}

func indexManifest(root string, manifest []workersup.ManifestTest) map[string][]workersup.ManifestTest {
	files := make(map[string][]workersup.ManifestTest)
	for _, test := range manifest {
		name := test.File
		if filepath.IsAbs(name) {
			if relative, err := filepath.Rel(root, name); err == nil {
				name = relative
			}
		}
		name = path.Clean(filepath.ToSlash(name))
		files[name] = append(files[name], test)
	}
	return files
}

func runCasesForManifest(root string, manifest []workersup.ManifestTest, selections []runCaseSelection) ([]rundir.Case, error) {
	cases := []rundir.Case{}
	seen := map[string]bool{}
	byFile := indexManifest(root, manifest)
	packages := map[string]casepkg.Manifest{}
	type lookup struct {
		byID    map[string]workersup.ManifestTest
		byTitle map[string][]workersup.ManifestTest
	}
	indexes := map[string]lookup{}
	for _, selection := range selections {
		pkg, found := packages[selection.Path]
		if !found {
			var err error
			pkg, _, err = caseManifestForEntry(root, selection.Path)
			if err != nil {
				return nil, err
			}
			packages[selection.Path] = pkg
		}
		base := rundir.Case{Path: selection.Path, AppID: pkg.App.ID, AppName: pkg.App.Name}
		if base.AppName == "" {
			base.AppName = base.AppID
		}
		tests := byFile[selection.Path]
		if selection.Test != "" {
			index, ok := indexes[selection.Path]
			if !ok {
				index = lookup{byID: map[string]workersup.ManifestTest{}, byTitle: map[string][]workersup.ManifestTest{}}
				for _, test := range tests {
					index.byID[test.TestID] = test
					index.byTitle[test.Title] = append(index.byTitle[test.Title], test)
				}
				indexes[selection.Path] = index
			}
			matched := index.byTitle[selection.Test]
			if test, ok := index.byID[selection.Test]; ok {
				matched = []workersup.ManifestTest{test}
			}
			if len(matched) == 0 {
				return nil, errors.New("RUN_CASE_TEST_NOT_FOUND")
			}
			if len(matched) > 1 {
				return nil, errors.New("RUN_CASE_TEST_AMBIGUOUS")
			}
			tests = matched
		}
		if len(tests) == 0 {
			// Preserve the explicit "not collected" cell for a file that
			// registers no tests, rather than inventing a test identity.
			if !seen[selection.Path] {
				seen[selection.Path] = true
				base.CaseID = selection.Path
				cases = append(cases, base)
			}
			continue
		}
		for _, test := range tests {
			caseID := selection.Path + "#" + test.TestID
			if test.TestID == "" {
				caseID = selection.Path
			}
			if seen[caseID] {
				continue
			}
			seen[caseID] = true
			item := base
			if id := test.Options.AppID; id != "" {
				if item.AppID != "" && item.AppID != id {
					return nil, errors.New("CASE_APPLICATION_CONFLICT")
				}
				item.AppID = id
			}
			item.CaseID, item.Title, item.TestID = caseID, test.Title, test.TestID
			cases = append(cases, item)
		}
	}
	return cases, nil
}

// FileRun returns completed and active attempts, including runs in a shared workspace.
func (o *Orchestrator) FileRun(ctx context.Context, workspace, runID string, includeComparisons bool) (map[string]any, error) {
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return nil, err
	}
	var run *rundir.Run
	if value, ok := o.fileRuns.Load(runID); ok {
		active := value.(*fileRun)
		if active.workspace == w.WorkspaceID && active.run.Root() == w.Root {
			run = active.run
		}
	}
	fromDisk := run == nil
	if fromDisk {
		run, err = rundir.OpenObserved(w.Root, runID)
		if err != nil {
			return nil, err
		}
	}
	record, cells := run.Snapshot()
	root, err := os.OpenRoot(run.Dir())
	if err != nil {
		return nil, err
	}
	defer root.Close()
	history := newTraceHistory(run)
	for i := range cells {
		cell := &cells[i]
		cell.App = history.frozenCellApp(run, *cell)
		dir := rundir.AttemptPath(cell.CaseID, cell.DeviceID, cell.Attempt)
		cell.StepsBytes = traceSize(root, filepath.Join(dir, "steps.jsonl"))
		cell.FlowsBytes = traceSize(root, filepath.Join(dir, "flows.jsonl"))
	}
	attachments, err := scanRunAttachments(run, cells)
	if err != nil {
		return nil, err
	}
	result := map[string]any{
		"runId": runID, "status": record.Status, "startedAt": record.StartedAt,
		"finishedAt": record.FinishedAt, "cells": cells, "attachments": attachments,
	}
	if record.Phase != "" {
		result["phase"] = record.Phase
	}
	if record.EvidenceIncomplete {
		result["evidenceIncomplete"] = true
	}
	if len(record.CleanupErrors) != 0 {
		result["cleanupErrors"] = record.CleanupErrors
	}
	matrix := rundir.Matrix(record, cells)
	now := time.Now()
	deviceStats := rundir.DeviceStats(record.Devices, matrix, cells, now)
	timings := run.TimingSnapshot(deviceStats)
	details := map[string]any{
		"run": record, "result": result, "matrix": matrix, "asOf": record.FinishedAt,
		"timings": timings, "deviceStats": deviceStats,
	}
	bindings, bindingsErr := rundir.ReadBindings(w.Root, runID)
	if bindingsErr == nil {
		details["bindings"] = bindings
		sortRunBindings(bindings)
		history.bindings[runID] = &bindings
	} else {
		history.bindings[runID] = nil
		code := errs.CodeOf(bindingsErr)
		switch code {
		case "RUN_BINDINGS_NOT_FOUND", "RUN_BINDINGS_INVALID":
			details["bindingsError"] = code
		default:
			details["bindingsError"] = "RUN_BINDINGS_READ_FAILED"
		}
	}
	if includeComparisons && rundir.Terminal(record.Status) {
		comparisons, err := history.comparisons(ctx, run, matrix, cells)
		if err != nil {
			return nil, err
		}
		deviceComparisonSegments(deviceStats, comparisons, record.Repeat)
		details["comparisons"] = comparisons
	}
	if fromDisk && !rundir.Terminal(record.Status) {
		details["externalExecution"] = true
	}
	if summary := rundir.TimingSummary(record, deviceStats, now); summary != nil {
		details["timingSummary"] = summary
	}
	resolution, remaining, err := rundir.RerunStatus(w.Root, record, matrix)
	if err != nil {
		return nil, err
	}
	if resolution != nil {
		details["rerunResolution"] = resolution
	}
	if len(remaining) > 0 {
		details["remainingCells"] = remaining
	}
	return details, nil
}

// Trace files are created on their first append. Omit an unknown size so
// clients can read the file and surface a permission or filesystem error.
func traceSize(root *os.Root, name string) *int64 {
	info, err := root.Stat(name)
	if errors.Is(err, os.ErrNotExist) {
		return new(int64)
	}
	if err != nil {
		return nil
	}
	size := info.Size()
	return &size
}

// RunAttachment describes one artifact a test attached inside its cell.
type RunAttachment struct {
	Name        string `json:"name"`
	ContentType string `json:"contentType"`
	Size        int64  `json:"size"`
	Step        int    `json:"step"`
}

// scanRunAttachments lists each cell's attachments directory. The step an
// attachment belongs to is recovered from steps.jsonl, where the
// artifact.attach step records the attachment name as its target.
func scanRunAttachments(run *rundir.Run, rows []rundir.CellResult) (map[string][]RunAttachment, error) {
	out := map[string][]RunAttachment{}
	for _, cell := range rows {
		key := filepath.ToSlash(rundir.AttemptPath(cell.CaseID, cell.DeviceID, cell.Attempt))
		cellDir := filepath.Join(run.Dir(), filepath.FromSlash(key))
		dir := filepath.Join(cellDir, "attachments")
		entries, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		steps, err := rundir.ReadAttemptSteps(run, cell)
		if err != nil {
			return nil, err
		}
		stepByName := map[string]rundir.Step{}
		for _, step := range steps {
			if step.Action == "artifact.attach" && step.Target != "" {
				stepByName[step.Target] = step
			}
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				return nil, err
			}
			if !info.Mode().IsRegular() {
				continue
			}
			step := stepByName[entry.Name()]
			contentType, err := attachmentContentType(filepath.Join(dir, entry.Name()), step.AttachmentType)
			if err != nil {
				return nil, err
			}
			out[key] = append(out[key], RunAttachment{
				Name:        entry.Name(),
				ContentType: contentType,
				Size:        info.Size(),
				Step:        step.Index,
			})
		}
		sort.Slice(out[key], func(i, j int) bool { return out[key][i].Step < out[key][j].Step })
	}
	return out, nil
}

func attachmentContentType(path, recorded string) (string, error) {
	// The operation contract accepts only text/plain and application/json as
	// inline bodies. Those are safe to keep from the step record; executable
	// markup is never a valid recorded attachment type. Raster previews and
	// pre-recorded runs need the first bytes instead because the original
	// attachment API wrote PNG screenshots without requiring an extension.
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	var header [512]byte
	n, err := io.ReadFull(file, header[:])
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return "", err
	}
	detected, _, _ := strings.Cut(http.DetectContentType(header[:n]), ";")
	switch detected {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return detected, nil
	default:
		if recorded == "text/plain" || recorded == "application/json" {
			return recorded, nil
		}
		if strings.HasPrefix(detected, "text/") {
			if strings.EqualFold(filepath.Ext(path), ".json") {
				return "application/json", nil
			}
			return "text/plain", nil
		}
		return "application/octet-stream", nil
	}
}

func (o *Orchestrator) FileRuns(ctx context.Context, workspace string) ([]rundir.Summary, error) {
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return nil, err
	}
	runs, err := rundir.List(w.Root)
	if err != nil {
		return nil, err
	}
	rundir.ApplyRerunResolutions(w.Root, runs)
	return runs, nil
}

func (o *Orchestrator) CancelFileRun(ctx context.Context, workspace, runID string) error {
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return err
	}
	o.runMu.Lock()
	if value, exists := o.fileRuns.Load(runID); exists {
		state := value.(*fileRun)
		if state.workspace != w.WorkspaceID || state.run.Root() != w.Root {
			o.runMu.Unlock()
			return os.ErrNotExist
		}
		state.cancel(context.Canceled)
		o.runMu.Unlock()
		o.cancelQueuedCells(state)
		return nil
	}
	run, err := rundir.Open(w.Root, runID)
	if err != nil || rundir.Terminal(run.Record().Status) {
		o.runMu.Unlock()
		return err
	}
	o.runMu.Unlock()
	// A different Engine may own this workspace. Only the registered owner can cancel.
	return errors.New("RUN_NOT_OWNED")
}

// Impact and group verification select the same current workspace inputs.
// Keep selectors, never a stale local binary path, resolved plugin versions
// or resource revisions. Those are all resolved when starting the new run.
func currentRunInput(record rundir.Record, registration *registrationIndex) RunRequest {
	input := RunRequest{Project: registration.project}
	input.Scene, _ = record.Scene["name"].(string)
	if record.App.Build != "" || record.App.Commit != "" || record.App.Source != "" {
		input.App = record.App
		input.App.Path = ""
	}
	return input
}

func (o *Orchestrator) RerunFileRun(
	ctx context.Context, workspace, runID string, cells []RunCellRef,
	mode string, deviceMap map[string]string, remainingOnly bool, fixedDeviceID, fixedAppID string,
) (string, error) {
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return "", err
	}
	if remainingOnly {
		if len(cells) > 0 || len(deviceMap) > 0 || (mode != "" && mode != "reproduce") {
			return "", errors.New("RUN_REMAINING_CONFLICT: use the original inputs and devices without cells or deviceMap")
		}
	}
	// Keep the parent available through creation of every child. A concurrent
	// continuation must also see the first child's published run.json.
	unlock := rundir.LockRunManagement(w.Root)
	defer unlock()
	if mode == "" {
		mode = "reproduce"
	}
	if mode != "current" && mode != "reproduce" {
		return "", errors.New("RUN_MODE_INVALID")
	}
	run, err := rundir.Open(w.Root, runID)
	if err != nil {
		return "", err
	}
	record := run.Record()
	if !rundir.Terminal(record.Status) {
		return "", errors.New("RUN_NOT_FINISHED")
	}
	plan := record.Plan
	if remainingOnly {
		_, cells, err = rundir.RerunStatus(w.Root, record, rundir.Matrix(record, run.Results()))
		if err != nil {
			return "", err
		}
		if len(cells) == 0 {
			return "", errors.New("RUN_REMAINING_EMPTY: no undispatched cells remain")
		}
	}
	paths, devices, selected, err := rerunSelection(run, cells)
	if err != nil {
		return "", err
	}
	if len(selected) == 0 {
		return "", errors.New("RUN_RERUN_EMPTY")
	}
	if err := o.remapRunDevices(ctx, plan, devices, selected, deviceMap); err != nil {
		return "", err
	}
	// Implicit selections and partial maps can leave original devices in the run.
	if fixedDeviceID != "" {
		for _, deviceID := range devices {
			if deviceID != fixedDeviceID {
				return "", errors.New("AGENT_DEVICE_SWITCH_DENIED")
			}
		}
	}
	if fixedAppID != "" {
		apps := plan.CaseAppIDs()
		for _, cell := range selected {
			if apps[cell.CaseID] != fixedAppID {
				return "", errors.New("AGENT_APP_SWITCH_DENIED")
			}
		}
	}
	var input RunRequest
	if mode == "reproduce" {
		input.App = plan.App
	} else {
		imported, err := run.ImportedOrigin()
		if err != nil {
			return "", err
		}
		if !imported {
			before, err := archivedRegistration(run)
			if err != nil {
				return "", err
			}
			input = currentRunInput(record, before)
		}
	}
	input.FailureReplay = plan.FailureReplay
	if input.FailureReplay == nil {
		// An archived run without recording must not inherit a later opt-in.
		input.FailureReplay = &contracts.FailureReplayConfig{}
	}
	input.Cases, input.DeviceIDs, input.Cells = paths, devices, selected
	input.Kind, input.Repeat, input.Order, input.Seed = plan.Kind, int64(plan.Repeat), plan.Order, plan.Seed
	return o.startFiles(ctx, workspace, input, run, mode == "reproduce")
}

type RunCellRef = rundir.CellRef

func rerunSelection(run *rundir.Run, cells []RunCellRef) ([]string, []string, []rundir.CellRef, error) {
	plan := run.Plan()
	if len(cells) == 0 {
		for _, row := range rundir.Matrix(run.Record(), run.Results()) {
			if rundir.NeedsRerun(row.Status) {
				cells = append(cells, RunCellRef{CaseID: row.CaseID, DeviceID: row.DeviceID})
			}
		}
	}
	hasCell := plan.CellMatcher()
	selected := make([]rundir.CellRef, 0, len(cells))
	cases, devices := map[string]bool{}, map[string]bool{}
	for _, cell := range cells {
		if cell.DeviceID == "" {
			return nil, nil, nil, errors.New("RUN_CELLS_INVALID")
		}
		if !hasCell(cell.CaseID, cell.DeviceID) {
			return nil, nil, nil, errors.New("RUN_CELL_NOT_FOUND")
		}
		cases[cell.CaseID] = true
		devices[cell.DeviceID] = true
		selected = append(selected, cell)
	}
	// Preserve the original axes even when results finished out of order.
	var paths, ids []string
	for _, item := range plan.Cases {
		if cases[item.CaseID] {
			paths = append(paths, runCaseSelector(item))
		}
	}
	for _, id := range plan.Devices {
		if devices[id] {
			ids = append(ids, id)
		}
	}
	return paths, ids, selected, nil
}

func runCaseSelector(item rundir.Case) string {
	if item.TestID != "" {
		return item.Path + "#" + item.TestID
	}
	return item.Path
}

func collectRunInputs(root string, entries []string, definition workersup.Definition) (casepkg.Collection, error) {
	return casepkg.Collect(casepkg.CollectRequest{
		Root:         root,
		Entries:      entries,
		InputRefs:    definition.InputRefs,
		ReplayInputs: definition.ReplayInputs,
		ID:           "run-inputs",
		App: casepkg.App{
			ID:        "run-inputs",
			Platforms: []string{"android", "ios", "harmony"},
		},
	})
}

// Re-registration loads the whole bundle even for a selected cell. Preserve
// its full manifest without re-collecting or re-compiling the selected entries.
func prepareReplayInputs(ctx context.Context, source, stage string) error {
	manifest, err := rundir.ReadFrozenInputs(ctx, source, func(item rundir.InputsFile, data []byte) error {
		return rundir.WriteInputsFile(stage, item.Path, data)
	})
	if err != nil {
		return err
	}
	return stageInputFiles(stage, manifest.Files)
}

// Both current runs and reproductions execute a private copy of their archive.
func stageInputFiles(dir string, files []rundir.InputsFile) error {
	if err := rundir.WriteInputsManifest(dir, files); err != nil {
		return err
	}
	return rundir.StageInputsWorkspace(dir)
}

func archiveRunInputs(ctx context.Context, root string, run *rundir.Run, entries []string, definition workersup.Definition) error {
	collection, err := collectRunInputs(root, entries, definition)
	if err != nil {
		return err
	}
	sceneName, _ := run.Plan().Scene["name"].(string)
	sceneFiles, err := netplane.RunSceneInputs(ctx, root, sceneName)
	if err != nil {
		return err
	}
	files := make([]rundir.InputsFile, 0, len(collection.Files)+len(sceneFiles))
	write := func(name, source, kind string, data []byte) error {
		if err := rundir.WriteInputsFile(run.Dir(), name, data); err != nil {
			return err
		}
		files = append(files, rundir.InputsFile{
			Path: name, Source: source, Kind: kind,
			Size: int64(len(data)), SHA256: rundir.HashBytes(data),
		})
		return nil
	}
	for _, item := range collection.Files {
		name, err := workspacePath(root, item.Source)
		if err != nil {
			return err
		}
		if _, selected := sceneFiles[name]; selected || name == "mocks/scenes.json" {
			continue
		}
		data, err := os.ReadFile(item.Source)
		if err != nil {
			return err
		}
		if err := write(name, item.Source, item.Kind, data); err != nil {
			return err
		}
	}
	for name, data := range sceneFiles {
		if err := write(name, filepath.Join(root, name), casepkg.KindMock, data); err != nil {
			return err
		}
	}
	if definition.SnapshotPath == "" {
		return errors.New("RUN_INPUTS_SNAPSHOT_MISSING")
	}
	if err := rundir.WriteInputsSnapshot(run.Dir(), definition.SnapshotPath); err != nil {
		return err
	}
	return stageInputFiles(run.Dir(), files)
}

// A caller can select an exact attempt. The matrix default identifies a
// failed attempt even when a later repetition passed.
func selectAttempt(run *rundir.Run, cellID string, attempt int) (rundir.CellResult, error) {
	caseID, deviceID := splitCellID(cellID)
	if caseID == "" || deviceID == "" {
		return rundir.CellResult{}, errors.New("RUN_CELL_ID_REQUIRED")
	}
	if attempt != 0 {
		return run.Attempt(caseID, deviceID, attempt)
	}
	for _, cell := range rundir.AggregateCells(run.Results()) {
		if cell.CaseID == caseID && cell.DeviceID == deviceID {
			return cell, nil
		}
	}
	return rundir.CellResult{}, errors.New("RUN_ATTEMPT_NOT_FOUND")
}

func (o *Orchestrator) TriageFileRun(ctx context.Context, workspace, runID, cellID string, attempt int, compareRunID string) (map[string]any, error) {
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return nil, err
	}
	run, err := rundir.Open(w.Root, runID)
	if err != nil {
		return nil, err
	}
	cell, err := selectAttempt(run, cellID, attempt)
	if err != nil {
		return nil, err
	}
	return triageAttempt(run, cell, compareRunID)
}
func splitCellID(cellID string) (string, string) {
	cellID = strings.TrimSuffix(filepath.ToSlash(cellID), "/")
	index := strings.LastIndex(cellID, "/")
	if index <= 0 || index == len(cellID)-1 {
		return "", ""
	}
	return cellID[:index], cellID[index+1:]
}

// Select the same permitted pairs and every matching attempt for both
// consumers, including planned cells that were never dispatched.
func (o *Orchestrator) exportRun(ctx context.Context, workspace, runID string, cells []RunCellRef) (*rundir.Run, rundir.Record, []rundir.CellResult, error) {
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return nil, rundir.Record{}, nil, err
	}
	run, err := rundir.Open(w.Root, runID)
	if err != nil {
		return nil, rundir.Record{}, nil, err
	}
	record := run.Record()
	if !rundir.Terminal(record.Status) {
		return nil, rundir.Record{}, nil, errors.New("RUN_NOT_FINISHED")
	}
	results := run.Results()
	if len(cells) > 0 {
		record.Cases, record.Devices, record.Cells, err = exportSelection(record.Plan, cells)
		if err != nil {
			return nil, rundir.Record{}, nil, err
		}
		included := record.CellMatcher()
		results = slices.DeleteFunc(results, func(row rundir.CellResult) bool { return !included(row.CaseID, row.DeviceID) })
		record.CleanupErrors = filterCleanupErrors(record.CleanupErrors, record.Devices)
		record.Status = record.Verdict(rundir.Matrix(record, results))
		record.EvidenceIncomplete = record.ArchiveError != ""
	}
	record.EvidenceIncomplete = record.EvidenceIncomplete || slices.ContainsFunc(results, func(row rundir.CellResult) bool {
		return row.EvidenceIncomplete
	})
	return run, record, results, nil
}

func (o *Orchestrator) ReportFileRun(ctx context.Context, workspace, runID string, cells []RunCellRef) (contracts.RunReport, error) {
	run, record, results, err := o.exportRun(ctx, workspace, runID, cells)
	if errors.Is(err, fs.ErrNotExist) {
		return contracts.RunReport{}, errors.New("RUN_NOT_FOUND")
	}
	var fileError *os.PathError
	if errors.As(err, &fileError) {
		return contracts.RunReport{}, errors.New("RUN_REPORT_UNAVAILABLE")
	}
	if err != nil {
		return contracts.RunReport{}, err
	}
	return rundir.Report(ctx, run, record, results)
}

// ExportFileRun writes a separate reproduction bundle for each export.
func (o *Orchestrator) ExportFileRun(ctx context.Context, workspace, runID string, cells []RunCellRef) (string, error) {
	run, record, results, err := o.exportRun(ctx, workspace, runID, cells)
	if err != nil {
		return "", err
	}
	files := map[string][]byte{}
	bindingsRaw, err := os.ReadFile(filepath.Join(run.Dir(), rundir.BindingsFile))
	if errors.Is(err, os.ErrNotExist) {
		return "", errors.New("RUN_BINDINGS_NOT_FOUND")
	}
	if err != nil {
		return "", err
	}
	bindings, err := rundir.DecodeBindings(bindingsRaw)
	if err != nil {
		return "", err
	}
	files[rundir.BindingsFile] = bindingsRaw
	inline := map[string]resources.PortableInline{}
	for _, binding := range bindings.Resources {
		if !strings.HasPrefix(binding.ResolvedRevision, "sha256:") {
			continue
		}
		if o.Protocol == nil || o.Protocol.Resources == nil {
			return "", errors.New("RESOURCE_MANAGER_UNAVAILABLE")
		}
		value, err := o.Protocol.Resources.ExportInline(binding)
		if err != nil {
			return "", err
		}
		inline[binding.Input] = value
	}
	// Export portable diagnostics without embedding host paths, request
	// bodies or credentials from the original failure messages.
	record.App.Path = ""
	record.Cases = slices.Clone(record.Cases)
	record.CleanupErrors = slices.Clone(record.CleanupErrors)
	for i := range record.Cases {
		record.Cases[i].Title = redact.RedactText(record.Cases[i].Title)
	}
	for i := range record.CleanupErrors {
		record.CleanupErrors[i].Code = rundir.ReportCode(record.CleanupErrors[i].Code)
	}
	for i := range results {
		results[i].Title = redact.RedactText(results[i].Title)
		results[i].Reason = rundir.ReportCode(results[i].Reason)
	}
	bundle := runBundle{Record: record, Inline: inline}
	raw, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return "", err
	}
	files["bundle.json"] = append(raw, '\n')
	manifest, err := rundir.ReadFrozenInputs(ctx, run.Dir(), func(item rundir.InputsFile, data []byte) error {
		files[item.Path] = data
		return nil
	})
	if err != nil {
		return "", err
	}
	// The frozen snapshot travels with the export so the reproduction can be
	// inspected and re-executed on another machine without recollecting the
	// author's current workspace. inputs/manifest.json records what was
	// frozen; inputs/files/** is the same content already written under its
	// workspace-relative names above, so it is not duplicated in the zip.
	snapshotRaw, err := os.ReadFile(rundir.InputsSnapshotPath(run.Dir()))
	if errors.Is(err, os.ErrNotExist) {
		return "", errors.New("RUN_INPUTS_SNAPSHOT_MISSING")
	}
	if err != nil {
		return "", err
	}
	files[path.Join(rundir.InputsDir, "snapshot.json")] = snapshotRaw
	for i := range manifest.Files {
		manifest.Files[i].Source = manifest.Files[i].Path
	}
	manifestRaw, err := json.Marshal(manifest)
	if err != nil {
		return "", err
	}
	files[path.Join(rundir.InputsDir, "manifest.json")] = manifestRaw
	result := rundir.Result{
		RunID: run.ID(), Status: record.Status, StartedAt: record.StartedAt, FinishedAt: record.FinishedAt,
		CleanupErrors: record.CleanupErrors, EvidenceIncomplete: record.EvidenceIncomplete,
		Cells: results,
	}
	resultRaw, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return "", err
	}
	files["result/result.json"] = append(resultRaw, '\n')
	// Batch phases belong to the whole run. A subset only carries the
	// durations of the exported attempts and their steps.
	if len(cells) == 0 {
		stats := rundir.DeviceStats(record.Devices, rundir.Matrix(record, results), results, time.Now())
		phases := run.TimingSnapshot(stats)
		timingRaw, err := json.MarshalIndent(map[string]any{
			"timingSummary": rundir.TimingSummary(record, stats, time.Now()), "deviceStats": stats, "timings": phases,
		}, "", "  ")
		if err != nil {
			return "", err
		}
		files["result/timings.json"] = append(timingRaw, '\n')
	}
	scope := "all"
	if len(cells) > 0 {
		scope = fmt.Sprintf("%d-cells", len(record.Cells))
		if len(record.Cells) == 1 {
			cell := record.Cells[0]
			caseName := strings.ReplaceAll(path.Base(cell.CaseID), ".vilox.ts#", "-")
			scope = fmt.Sprintf("cell-%.32s-%.16s", caseName, strings.TrimPrefix(cell.DeviceID, "device_"))
		}
	}
	name := fmt.Sprintf("%s-%s-%016x.vilox.zip", runID, scope, rand.Uint64())
	name = strings.Map(func(char rune) rune {
		if char < ' ' || strings.ContainsRune(`<>:"/\|?*`, char) {
			return '-'
		}
		return char
	}, name)
	target := filepath.Join(run.Root(), ".vilox", "exports", name)
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		return "", err
	}
	if err := writeZip(target, files, run.Dir(), results); err != nil {
		return "", err
	}
	return target, nil
}

func filterCleanupErrors(values []contracts.RunCleanupError, devices []string) []contracts.RunCleanupError {
	var filtered []contracts.RunCleanupError
	for _, issue := range values {
		if slices.Contains(devices, issue.DeviceID) {
			filtered = append(filtered, issue)
		}
	}
	return filtered
}

func exportSelection(plan rundir.Plan, cells []RunCellRef) ([]rundir.Case, []string, []rundir.CellRef, error) {
	if len(cells) == 0 {
		return plan.Cases, plan.Devices, plan.Cells, nil
	}
	wantedCases, wantedDevices := map[string]bool{}, map[string]bool{}
	wantedCells := make(map[rundir.CellRef]bool, len(cells))
	hasCell := plan.CellMatcher()
	for _, cell := range cells {
		if !hasCell(cell.CaseID, cell.DeviceID) {
			return nil, nil, nil, errors.New("RUN_CELL_NOT_FOUND")
		}
		wantedCases[cell.CaseID] = true
		wantedDevices[cell.DeviceID] = true
		wantedCells[rundir.CellRef(cell)] = true
	}
	cases := []rundir.Case{}
	for _, item := range plan.Cases {
		if wantedCases[item.CaseID] {
			cases = append(cases, item)
		}
	}
	devices := []string{}
	for _, device := range plan.Devices {
		if wantedDevices[device] {
			devices = append(devices, device)
		}
	}
	selected := make([]rundir.CellRef, 0, len(wantedCells))
	selectCell := func(cell rundir.CellRef) {
		if wantedCells[cell] {
			selected = append(selected, cell)
			delete(wantedCells, cell)
		}
	}
	if len(plan.Cells) > 0 {
		for _, cell := range plan.Cells {
			selectCell(cell)
		}
	} else {
		// A planned cell can have zero or several attempts.
		for _, cell := range cells {
			selectCell(rundir.CellRef(cell))
		}
	}
	if len(wantedCells) > 0 || len(cases) == 0 || len(devices) == 0 {
		return nil, nil, nil, errors.New("RUN_CELL_NOT_FOUND")
	}
	return cases, devices, selected, nil
}

// Stream each attempt into the archive without collecting images in memory.
// Full network bodies stay on the machine that captured them.
func writeAttemptEvidence(writer *zip.Writer, runDir string, cell rundir.CellResult) error {
	prefix := rundir.AttemptPath(cell.CaseID, cell.DeviceID, cell.Attempt)
	dir := filepath.Join(runDir, prefix)
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) && (cell.Status == rundir.StatusBlocked || cell.Status == rundir.StatusCancelled || cell.Status == rundir.StatusSkipped || cell.Status == rundir.StatusInterrupted) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	return fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if name != "." && name != "attachments" {
				return fs.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		if (name == "device.log" || name == "device.log.gz" || name == "flows.jsonl") && cell.Status == rundir.StatusPassed && !cell.EvidenceIncomplete {
			return nil
		}
		file, err := root.Open(name)
		if err != nil {
			return err
		}
		defer file.Close()
		dst, err := writer.Create(path.Join("result", filepath.ToSlash(prefix), name))
		if err != nil {
			return err
		}
		_, err = io.Copy(dst, file)
		return err
	})
}

func writeZip(target string, files map[string][]byte, runDir string, results []rundir.CellResult) error {
	directory := filepath.Dir(target)
	temp, err := os.CreateTemp(directory, ".vilox-export-*.tmp")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer os.Remove(name)
	writer := zip.NewWriter(temp)
	keys := make([]string, 0, len(files))
	for key := range files {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		entry, err := writer.Create(key)
		if err != nil {
			writer.Close()
			temp.Close()
			return err
		}
		if _, err = entry.Write(files[key]); err != nil {
			writer.Close()
			temp.Close()
			return err
		}
	}
	for _, cell := range results {
		if err := writeAttemptEvidence(writer, runDir, cell); err != nil {
			temp.Close()
			return err
		}
	}
	if err = writer.Close(); err != nil {
		temp.Close()
		return err
	}
	if err = temp.Close(); err != nil {
		return err
	}
	return os.Link(name, target)
}

func resolveFailureReplay(override, workspaceDefault *contracts.FailureReplayConfig) *contracts.FailureReplayConfig {
	selected := workspaceDefault
	if override != nil {
		selected = override
	}
	if selected == nil || !selected.Enabled {
		return nil
	}
	window := authority.NormalizeFailureReplayWindowSeconds(int(selected.WindowSeconds))
	return &contracts.FailureReplayConfig{
		Enabled:       true,
		WindowSeconds: int64(window),
	}
}
