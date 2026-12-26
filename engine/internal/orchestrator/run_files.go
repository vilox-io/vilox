package orchestrator

import (
	"archive/zip"
	"bytes"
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
	"github.com/vilox-io/vilox/engine/internal/resources"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

type RunRequest struct {
	AppID              string
	Cases              []string
	Devices            []string
	RequireDevicesIdle bool
	Cells              []rundir.CellRef
	App                RunApp
	Commits            map[string]rundir.Commit
	Kind               string
	Repeat             int
	Order              string
	Seed               *int64
	Project            string
	Scene              map[string]any
	RerunOf            string
	Environment        map[string]any
	Mode               string
}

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

type RunApp struct {
	Platform string `json:"platform,omitempty"`
	Source   string `json:"source,omitempty"`
	Build    string `json:"build,omitempty"`
	Commit   string `json:"commit,omitempty"`
	Path     string `json:"path,omitempty"`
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
	if len(request.Cases) == 0 || len(request.Devices) == 0 {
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
	for _, id := range request.Devices {
		if seenDevices[id] {
			return errors.New("RUN_DEVICE_DUPLICATE")
		}
		seenDevices[id] = true
	}
	return nil
}

func (request RunRequest) selectedCases(collectRoot, workspaceName string, definition workersup.Definition, selections []runCaseSelection, archivedApps map[string]string) ([]rundir.Case, error) {
	cases, err := runCasesForManifest(collectRoot, definition.Manifest, selections)
	if err != nil {
		return nil, err
	}
	frozen := definitionWorkspaceSnapshot(definition)
	for index := range cases {
		item := &cases[index]
		if item.AppID == "" {
			item.AppID = archivedApps[item.CaseID]
		}
		if request.AppID != "" {
			if item.AppID != "" && item.AppID != request.AppID {
				return nil, errors.New("CASE_APPLICATION_CONFLICT")
			}
			item.AppID = request.AppID
		}
		if item.AppID == "" {
			item.AppID = frozen.AppID
		}
		if item.AppName == "" {
			item.AppName = applicationName(frozen.Applications, item.AppID, workspaceName)
		}
	}
	return cases, nil
}

// StartFiles creates runs/<runId>/run.json and starts one queue per device.
func (o *Orchestrator) StartFiles(ctx context.Context, workspace string, request RunRequest) (id string, err error) {
	defer func() {
		if cause := hoststorage.Failure(err); cause != nil {
			err = cause
		}
	}()
	if err := request.normalize(); err != nil {
		return "", err
	}
	kind, repeat, order := request.Kind, request.Repeat, request.Order
	admission, w, err := o.beginWorkspaceAdmission(ctx, workspace)
	if err != nil {
		return "", err
	}
	defer admission.release()
	if err := o.checkRunSpace(w.Root); err != nil {
		return "", err
	}
	mode := request.Mode
	if mode == "" {
		mode = "reproduce"
	}
	if request.RerunOf == "" && mode != "reproduce" {
		return "", errors.New("RUN_MODE_REQUIRES_RERUN")
	}
	if mode != "reproduce" && mode != "current" {
		return "", errors.New("RUN_MODE_INVALID")
	}
	reproduce := request.RerunOf != "" && mode == "reproduce"
	collectRoot := w.Root
	var archivedSnapshot string
	var archivedApps map[string]string
	var imported bool
	if reproduce {
		// A reproduce run executes the frozen input of the run it reproduces,
		// never the live workspace: the archived snapshot is the exact bundle
		// the original run executed, and the archived files are what asset,
		// data, mock and replay lookups resolve. Rebuilding either one from
		// current workspace state would pair today's code with yesterday's
		// bindings, which is the defect this mechanism exists to remove.
		replayRun, err := rundir.Open(w.Root, request.RerunOf)
		if err != nil {
			return "", err
		}
		if !rundir.InputsSnapshotExists(replayRun.Dir()) {
			return "", errors.New("RUN_REPRODUCE_INPUTS_UNAVAILABLE: RUN_INPUTS_NOT_ARCHIVED")
		}
		archivedApps = make(map[string]string)
		for _, item := range replayRun.Plan().Cases {
			archivedApps[item.CaseID] = item.AppID
		}
		collectRoot = rundir.InputsWorkspaceRoot(replayRun.Dir())
		archivedSnapshot = rundir.InputsSnapshotPath(replayRun.Dir())
		imported = replayRun.Record().SourceRunID != ""
	}
	selections, entries, err := resolveRunCases(collectRoot, request.Cases)
	if err != nil {
		return "", err
	}
	// Qualification labels apply to an entire file. A targeted rerun may
	// reproduce selected cells, but cannot establish a new file qualification.
	if kind == "qualify" && request.RerunOf == "" {
		for _, selection := range selections {
			if selection.Test != "" {
				return "", errors.New("QUALIFICATION_FULL_FILE_REQUIRED")
			}
		}
	}
	var definition workersup.Definition
	if archivedSnapshot != "" {
		values, envErr := (&envvars.Service{Store: o.Store}).Resolve(ctx, workspace)
		if envErr != nil {
			return "", envErr
		}
		definition, err = o.Workers.AdoptSnapshot(archivedSnapshot, values)
	} else {
		definition, err = o.Collect(ctx, workspace, entries, nil, request.Project)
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
	cases, err := request.selectedCases(collectRoot, w.Name, definition, selections, archivedApps)
	if err != nil {
		return "", err
	}
	devices := []contracts.Device{}
	app := rundir.App{
		Platform: request.App.Platform, Source: request.App.Source,
		Build: request.App.Build, Commit: request.App.Commit, Path: request.App.Path,
	}
	for _, id := range request.Devices {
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
	if imported {
		if err := validateReplayArtifacts(w.Root, definition, devices); err != nil {
			return "", err
		}
	}
	commits := request.Commits
	if !reproduce {
		commits = map[string]rundir.Commit{}
		if o.Protocol != nil && (app.Build != "" || app.Commit != "") {
			resolution, resolveErr := o.Protocol.ResolveBuildSources(ctx, resources.BuildInput{Platform: app.Platform, Source: app.Source, Build: app.Build, Commit: app.Commit, Workspace: workspace})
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
	if reproduce {
		replay, err := o.ResolveReplayBindings(ctx, workspace, request.RerunOf)
		if err != nil {
			return "", err
		}
		if len(replay.Missing) != 0 {
			return "", errors.New("RUN_REPLAY_BINDINGS_MISSING: " + missingBindingText(replay.Missing))
		}
		bindings = replay.Bindings
	} else {
		bindings, err = o.resolveRunBindings(ctx, workspace, entries, RunApp{
			Platform: app.Platform, Source: app.Source, Build: app.Build,
			Commit: app.Commit, Path: app.Path,
		})
		if err != nil {
			return "", err
		}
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
	for key, value := range request.Environment {
		if key != "processEnv" {
			environment[key] = value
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
	plan := rundir.Plan{
		Snapshot: o.runSnapshot(devices, definition),
		Kind:     kind, Order: order, Repeat: repeat, RerunOf: request.RerunOf,
		Cases: cases, Devices: append([]string{}, request.Devices...),
		Cells:       append([]rundir.CellRef{}, request.Cells...),
		App:         app,
		Environment: environment, Scene: request.Scene, Commits: commits,
	}
	if request.Seed != nil {
		plan.Seed = request.Seed
	}
	o.runMu.Lock()
	// Collection can outlive a concurrent workspace removal.
	if _, err := o.Workspace(ctx, workspace); err != nil {
		o.runMu.Unlock()
		return "", err
	}
	var deviceAdmission *runDeviceAdmission
	if request.RequireDevicesIdle {
		admitted, claims, admitErr := o.admitIdleDevices(ctx, request.Devices, devices)
		if admitErr != nil {
			o.runMu.Unlock()
			return "", admitErr
		}
		devices = admitted
		deviceAdmission = claims
		plan.Snapshot = o.runSnapshot(devices, definition)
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
	admission.releaseLocked()
	o.runMu.Unlock()
	if deviceAdmission != nil {
		defer deviceAdmission.release()
	}
	if err = rundir.WriteBindings(run, bindings); err == nil {
		err = archiveRunInputs(ctx, collectRoot, run, entries, definition)
	}
	if err == nil {
		state.sceneRules, err = netplane.CompileScene(rundir.InputsWorkspaceRoot(run.Dir()))
	}
	if err != nil {
		_ = state.finish(rundir.StatusFailed)
		return "", err
	}
	seed := int64(0)
	if run.Plan().Seed != nil {
		seed = *run.Plan().Seed
	}
	tests := map[string]workersup.ManifestTest{}
	for _, test := range definition.Manifest {
		tests[test.TestID] = test
	}
	batches := map[string][]*queuedCell{}
	count := 0
	for _, device := range devices {
		provider := o.Providers[device.Platform]
		for _, item := range cases {
			if !cellSelected(run, item.CaseID, device.DeviceID) {
				continue
			}
			test, collected := tests[item.TestID]
			batches[device.DeviceID] = append(batches[device.DeviceID], &queuedCell{
				state: state, caseItem: item, test: test, definition: definition,
				provider: provider, deviceID: device.DeviceID,
				collected: collected, applicable: collected && runTestApplies(test, device),
			})
			count++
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
		o.finishUnstartedCells(run, "CANCELLED")
		return run.ID(), state.finish(rundir.StatusCancelled)
	}
	o.enqueueCells(batches)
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
	finished := map[string]bool{}
	for _, cell := range run.Results() {
		finished[cell.CaseID+"\x00"+cell.DeviceID] = true
	}
	for _, item := range run.Plan().Cases {
		for _, device := range run.Plan().Devices {
			if !cellSelected(run, item.CaseID, device) {
				continue
			}
			if finished[item.CaseID+"\x00"+device] {
				continue
			}
			cell := run.Cell(item.CaseID, device)
			_ = cell.Finish(rundir.StatusCancelled, reason, 0)
		}
	}
}

func cellSelected(run *rundir.Run, caseID, deviceID string) bool {
	cells := run.Plan().Cells
	if len(cells) == 0 {
		return true
	}
	for _, cell := range cells {
		if cell.CaseID == caseID && cell.DeviceID == deviceID {
			return true
		}
	}
	return false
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

func manifestTestsForFile(root string, manifest []workersup.ManifestTest, file string) []workersup.ManifestTest {
	clean := path.Clean(filepath.ToSlash(file))
	tests := []workersup.ManifestTest{}
	for _, test := range manifest {
		candidate := test.File
		if filepath.IsAbs(candidate) {
			if relative, err := filepath.Rel(root, candidate); err == nil {
				candidate = relative
			}
		}
		if path.Clean(filepath.ToSlash(candidate)) == clean {
			tests = append(tests, test)
		}
	}
	return tests
}

func runCasesForManifest(root string, manifest []workersup.ManifestTest, selections []runCaseSelection) ([]rundir.Case, error) {
	cases := []rundir.Case{}
	seen := map[string]bool{}
	for _, selection := range selections {
		pkg, _, err := caseManifestForEntry(root, selection.Path)
		if err != nil {
			return nil, err
		}
		base := rundir.Case{Path: selection.Path, AppID: pkg.App.ID, AppName: pkg.App.Name}
		if base.AppName == "" {
			base.AppName = base.AppID
		}
		tests := manifestTestsForFile(root, manifest, selection.Path)
		if selection.Test != "" {
			matched := []workersup.ManifestTest{}
			for _, test := range tests {
				if test.TestID == selection.Test {
					matched = []workersup.ManifestTest{test}
					break
				}
			}
			if len(matched) == 0 {
				for _, test := range tests {
					if test.Title == selection.Test {
						matched = append(matched, test)
					}
				}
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
func (o *Orchestrator) FileRun(ctx context.Context, workspace, runID string) (map[string]any, error) {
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
	for i := range cells {
		cell := &cells[i]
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
	} else {
		code := errs.CodeOf(bindingsErr)
		switch code {
		case "RUN_BINDINGS_NOT_FOUND", "RUN_BINDINGS_INVALID":
			details["bindingsError"] = code
		default:
			details["bindingsError"] = "RUN_BINDINGS_READ_FAILED"
		}
	}
	if fromDisk && !rundir.Terminal(record.Status) {
		details["externalExecution"] = true
	}
	if summary := rundir.TimingSummary(record, deviceStats, now); summary != nil {
		details["timingSummary"] = summary
	}
	if record.RerunOf == "" && rundir.NeedsRerun(record.Status) {
		summaries, err := rundir.List(w.Root)
		if err != nil {
			return nil, err
		}
		for i := range summaries {
			if summaries[i].RunID == runID {
				rundir.ApplyRerunResolutions(w.Root, summaries, runID)
				if resolution := summaries[i].RerunResolution; resolution != nil {
					details["rerunResolution"] = resolution
				}
				break
			}
		}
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
		steps, err := readSteps(filepath.Join(cellDir, "steps.jsonl"))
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
	rundir.ApplyRerunResolutions(w.Root, runs, "")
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

func (o *Orchestrator) RerunFileRun(ctx context.Context, workspace, runID string, cells []RunCellRef, mode string, deviceMap map[string]string) (string, error) {
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return "", err
	}
	if mode == "" {
		mode = "reproduce"
	}
	run, err := rundir.Open(w.Root, runID)
	if err != nil {
		return "", err
	}
	plan := run.Plan()
	paths, devices, selected, err := rerunSelection(run, cells)
	if err != nil {
		return "", err
	}
	if len(paths) == 0 || len(devices) == 0 {
		return "", errors.New("RUN_RERUN_EMPTY")
	}
	if len(deviceMap) > 0 {
		if err := o.remapRunDevices(ctx, plan, devices, selected, deviceMap); err != nil {
			return "", err
		}
	}
	if mode == "current" {
		return o.StartFiles(ctx, workspace, RunRequest{
			Cases: paths, Devices: devices, Cells: selected, Kind: plan.Kind, Repeat: plan.Repeat,
			Order: plan.Order, Seed: plan.Seed,
			RerunOf: runID, Mode: mode,
		})
	}
	if err = rundir.StageInputsWorkspace(run.Dir()); err != nil {
		return "", errors.New("RUN_REPRODUCE_INPUTS_UNAVAILABLE: " + err.Error())
	}
	return o.StartFiles(ctx, workspace, RunRequest{
		Cases: paths, Devices: devices, Cells: selected, Kind: plan.Kind, Repeat: plan.Repeat,
		Order: plan.Order, Seed: plan.Seed,
		App: RunApp{
			Platform: plan.App.Platform, Source: plan.App.Source,
			Build: plan.App.Build, Commit: plan.App.Commit, Path: plan.App.Path,
		},
		Commits: plan.Commits, Scene: plan.Scene, Environment: plan.Environment, RerunOf: runID,
	})
}

type RunCellRef struct {
	CaseID   string `json:"caseId"`
	DeviceID string `json:"deviceId"`
}

func rerunSelection(run *rundir.Run, cells []RunCellRef) ([]string, []string, []rundir.CellRef, error) {
	plan := run.Plan()
	byCase := map[string]rundir.Case{}
	for _, item := range plan.Cases {
		byCase[item.CaseID] = item
	}
	caseSeen, deviceSeen := map[string]bool{}, map[string]bool{}
	paths, devices := []string{}, []string{}
	selected := []rundir.CellRef{}
	if len(cells) > 0 {
		for _, cell := range cells {
			if cell.DeviceID == "" {
				return nil, nil, nil, errors.New("RUN_CELLS_INVALID")
			}
			item, ok := byCase[cell.CaseID]
			if !ok {
				return nil, nil, nil, errors.New("RUN_CELL_NOT_FOUND")
			}
			selector := runCaseSelector(item)
			if !caseSeen[selector] {
				caseSeen[selector] = true
				paths = append(paths, selector)
			}
			if !deviceSeen[cell.DeviceID] {
				deviceSeen[cell.DeviceID] = true
				devices = append(devices, cell.DeviceID)
			}
			selected = append(selected, rundir.CellRef{CaseID: item.CaseID, DeviceID: cell.DeviceID})
		}
		return paths, devices, selected, nil
	}
	last := map[string]string{}
	for _, result := range rundir.AggregateCells(run.Results()) {
		last[result.CaseID+"\x00"+result.DeviceID] = result.Status
	}
	for _, item := range plan.Cases {
		for _, device := range plan.Devices {
			if !rundir.NeedsRerun(last[item.CaseID+"\x00"+device]) {
				continue
			}
			selector := runCaseSelector(item)
			if !caseSeen[selector] {
				caseSeen[selector] = true
				paths = append(paths, selector)
			}
			if !deviceSeen[device] {
				deviceSeen[device] = true
				devices = append(devices, device)
			}
			selected = append(selected, rundir.CellRef{CaseID: item.CaseID, DeviceID: device})
		}
	}
	return paths, devices, selected, nil
}

func runCaseSelector(item rundir.Case) string {
	if item.TestID != "" {
		return item.Path + "#" + item.TestID
	}
	return item.Path
}

// archiveRunInputs freezes the execution input of one run into its inputs/
// subtree: the collected worker snapshot (the exact bundled bytecode being
// executed) plus one original copy of every file casepkg resolves for the
// run's entries, keyed by workspace-relative path. After this point the run
// record answers "what did we execute" on its own; nothing later reads the
// live workspace to reconstruct the input.
func archiveRunInputs(ctx context.Context, root string, run *rundir.Run, entries []string, definition workersup.Definition) error {
	if definition.SnapshotPath == "" {
		return errors.New("RUN_INPUTS_SNAPSHOT_MISSING")
	}
	if err := rundir.WriteInputsSnapshot(run.Dir(), definition.SnapshotPath); err != nil {
		return err
	}
	collection, err := casepkg.Collect(casepkg.CollectRequest{
		Root:      root,
		Entries:   entries,
		InputRefs: definition.InputRefs,
		ID:        "run-inputs",
		App: casepkg.App{
			ID:        "run-inputs",
			Platforms: []string{"android", "ios", "harmony"},
		},
	})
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
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	if err := rundir.WriteInputsManifest(run.Dir(), files); err != nil {
		return err
	}
	// The run executes against the staged copy so that workspace edits after
	// the run starts cannot change what mid-run cells observe; reproduce
	// restages from the same immutable inputs and therefore sees identical
	// bytes.
	return rundir.StageInputsWorkspace(run.Dir())
}

// A caller can select an exact attempt. The matrix default identifies a
// failed attempt even when a later repetition passed.
func selectAttempt(run *rundir.Run, cellID string, attempt int) (rundir.CellResult, error) {
	caseID, deviceID := splitCellID(cellID)
	if caseID == "" || deviceID == "" {
		return rundir.CellResult{}, errors.New("RUN_CELL_ID_REQUIRED")
	}
	rows := run.Results()
	if attempt == 0 {
		rows = rundir.AggregateCells(rows)
	}
	for _, cell := range rows {
		if cell.CaseID == caseID && cell.DeviceID == deviceID && (attempt == 0 || attempt == cell.Attempt) {
			return cell, nil
		}
	}
	return rundir.CellResult{}, errors.New("RUN_ATTEMPT_NOT_FOUND")
}

func (o *Orchestrator) TriageFileRun(ctx context.Context, workspace, runID, cellID string, attempt int) (map[string]any, error) {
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
	cellDir := filepath.Join(run.Dir(), rundir.AttemptPath(cell.CaseID, cell.DeviceID, cell.Attempt))
	steps, err := readSteps(filepath.Join(cellDir, "steps.jsonl"))
	if err != nil {
		return nil, err
	}
	failedStep := -1
	summary := cell.Reason
	if cell.Status == rundir.StatusUnverified {
		failedStep = 0
		if summary == "" {
			summary = "ASSERTION_UNVERIFIED"
		}
	}
	if summary == "" {
		summary = "no failed step"
	}
	screenshot, tree := "", ""
	for _, step := range steps {
		if step.Attempt != cell.Attempt {
			continue
		}
		if cell.FailedStep > 0 {
			if step.Index != cell.FailedStep {
				continue
			}
			failedStep = step.Index
		} else if cell.Status == rundir.StatusUnverified {
			if step.Status != rundir.StatusUnverified {
				continue
			}
			failedStep = 0
		} else {
			break
		}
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
		screenshot, tree = step.Screenshot, step.Tree
		break
	}
	relative := func(name string) string {
		file := filepath.Join(cellDir, name)
		if info, err := os.Stat(file); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return ""
		}
		value, _ := filepath.Rel(run.Dir(), file)
		return filepath.ToSlash(value)
	}
	runFile := func(name string) string {
		clean := filepath.Clean(filepath.FromSlash(name))
		if clean == "." || filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return ""
		}
		file := filepath.Join(run.Dir(), clean)
		if info, err := os.Stat(file); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return ""
		}
		value, err := filepath.Rel(run.Dir(), file)
		if err != nil {
			return ""
		}
		return filepath.ToSlash(value)
	}
	screenshot, tree = runFile(screenshot), runFile(tree)
	if failedStep > 0 {
		if screenshot == "" {
			screenshot = relative(fmt.Sprintf("step-%03d.jpg", failedStep))
		}
		if tree == "" {
			tree = relative(fmt.Sprintf("tree-%03d.json", failedStep))
		}
	}
	deviceLog := relative("device.log")
	if deviceLog == "" {
		deviceLog = relative("device.log.gz")
	}
	return map[string]any{
		"summary": summary, "failedStep": failedStep, "attempt": cell.Attempt,
		"evidence": map[string]any{
			"cell": cellID, "screenshot": screenshot,
			"tree":      tree,
			"deviceLog": deviceLog, "deviceLogStatus": relative("device-log-status.json"), "flows": relative("flows.jsonl"),
		},
	}, nil
}

func splitCellID(cellID string) (string, string) {
	cellID = strings.TrimSuffix(filepath.ToSlash(cellID), "/")
	index := strings.LastIndex(cellID, "/")
	if index <= 0 || index == len(cellID)-1 {
		return "", ""
	}
	return cellID[:index], cellID[index+1:]
}

func readSteps(file string) ([]rundir.Step, error) {
	raw, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return []rundir.Step{}, nil
	}
	if err != nil {
		return nil, err
	}
	steps := []rundir.Step{}
	for _, line := range bytes.Split(raw, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var step rundir.Step
		if err := json.Unmarshal(line, &step); err != nil {
			return nil, err
		}
		steps = append(steps, step)
	}
	return steps, nil
}

// ExportFileRun writes a separate reproduction bundle for each export.
func (o *Orchestrator) ExportFileRun(ctx context.Context, workspace, runID string, cells []RunCellRef) (string, error) {
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return "", err
	}
	run, err := rundir.Open(w.Root, runID)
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
	plan := run.Plan()
	results, err := filteredResults(run, cells)
	if err != nil {
		return "", err
	}
	selectedCases, selectedDevices, selectedCells, err := exportSelection(plan, cells)
	if err != nil {
		return "", err
	}
	record := run.Record()
	record.Cases, record.Devices, record.Cells = selectedCases, selectedDevices, selectedCells
	record.App.Path = ""
	bundle := runBundle{Record: record, Inline: inline}
	raw, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return "", err
	}
	files["bundle.json"] = append(raw, '\n')
	sources, err := frozenRunInputs(run)
	if err != nil {
		return "", err
	}
	for name, data := range sources {
		files[name] = data
	}
	// The frozen snapshot travels with the export so the reproduction can be
	// inspected and re-executed on another machine without recollecting the
	// author's current workspace. inputs/manifest.json records what was
	// frozen; inputs/files/** is the same content already written under its
	// workspace-relative names above, so it is not duplicated in the zip.
	if rundir.InputsSnapshotExists(run.Dir()) {
		snapshotRaw, err := os.ReadFile(rundir.InputsSnapshotPath(run.Dir()))
		if err != nil {
			return "", err
		}
		files[path.Join(rundir.InputsDir, "snapshot.json")] = snapshotRaw
		manifest, err := rundir.ReadInputsManifest(run.Dir())
		if err != nil {
			return "", err
		}
		for i := range manifest.Files {
			manifest.Files[i].Source = manifest.Files[i].Path
		}
		manifestRaw, err := json.Marshal(manifest)
		if err != nil {
			return "", err
		}
		files[path.Join(rundir.InputsDir, "manifest.json")] = manifestRaw
	}
	result := rundir.Result{
		RunID: run.ID(), Status: record.Status, StartedAt: record.StartedAt, FinishedAt: record.FinishedAt,
		CleanupErrors: filterCleanupErrors(record.CleanupErrors, selectedDevices),
		Cells:         results,
	}
	for _, row := range results {
		if row.EvidenceIncomplete {
			result.EvidenceIncomplete = true
			break
		}
	}
	resultRaw, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return "", err
	}
	files["result/result.json"] = append(resultRaw, '\n')
	// Batch phases belong to the whole run. A subset only carries the
	// durations of the exported attempts and their steps.
	if len(cells) == 0 && rundir.Terminal(record.Status) {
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
		scope = fmt.Sprintf("%d-cells", len(selectedCells))
		if len(selectedCells) == 1 {
			cell := selectedCells[0]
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
	target := filepath.Join(w.Root, ".vilox", "exports", name)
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

func filteredResults(run *rundir.Run, cells []RunCellRef) ([]rundir.CellResult, error) {
	results := run.Results()
	if len(cells) > 0 {
		byCase := map[string]bool{}
		for _, item := range run.Plan().Cases {
			byCase[item.CaseID] = true
		}
		devices := map[string]bool{}
		for _, device := range run.Plan().Devices {
			devices[device] = true
		}
		wanted := map[string]bool{}
		for _, cell := range cells {
			if cell.DeviceID == "" || !byCase[cell.CaseID] || !devices[cell.DeviceID] {
				return nil, errors.New("RUN_CELL_NOT_FOUND")
			}
			wanted[cell.CaseID+"\x00"+cell.DeviceID] = true
		}
		filtered := []rundir.CellResult{}
		for _, result := range results {
			if wanted[result.CaseID+"\x00"+result.DeviceID] {
				filtered = append(filtered, result)
			}
		}
		results = filtered
	}
	return results, nil
}

func exportSelection(plan rundir.Plan, cells []RunCellRef) ([]rundir.Case, []string, []rundir.CellRef, error) {
	if len(cells) == 0 {
		return plan.Cases, plan.Devices, plan.Cells, nil
	}
	wantedCases, wantedDevices := map[string]bool{}, map[string]bool{}
	wantedCells := make(map[rundir.CellRef]bool, len(cells))
	for _, cell := range cells {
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

// frozenRunInputs reads the input files the run archived at creation, keyed
// by workspace-relative path. Runs created before input archiving have no
// manifest and fail explicitly: reading the live workspace here would export
// today's code under yesterday's runId, which is the defect this mechanism
// exists to remove.
func frozenRunInputs(run *rundir.Run) (map[string][]byte, error) {
	manifest, err := rundir.ReadInputsManifest(run.Dir())
	if err != nil {
		return nil, err
	}
	if len(manifest.Files) == 0 {
		return nil, errors.New("RUN_INPUTS_NOT_ARCHIVED")
	}
	files := map[string][]byte{}
	for _, item := range manifest.Files {
		data, err := os.ReadFile(rundir.InputsFilePath(run.Dir(), item.Path))
		if err != nil {
			return nil, err
		}
		files[item.Path] = data
	}
	return files, nil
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
