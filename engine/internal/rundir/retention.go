package rundir

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
)

// RetentionSettings is the persisted Engine-local policy. Age and capacity are
// independent limits: either one can make a finished run eligible.
type RetentionSettings struct {
	RetentionDays int64  `json:"retentionDays"`
	MaxBytes      int64  `json:"maxBytes"`
	UpdatedAt     string `json:"updatedAt,omitempty"`
}

// RetentionWorkspaceUsage is the current runs/ footprint of one workspace.
type RetentionWorkspaceUsage struct {
	WorkspaceID string `json:"workspaceId"`
	Name        string `json:"name"`
	Root        string `json:"root"`
	Bytes       int64  `json:"bytes"`
	Runs        int64  `json:"runs"`
}

// RetentionReport is the result of one scan or cleanup evaluation.
type RetentionReport struct {
	Usage       []RetentionWorkspaceUsage `json:"usage"`
	TotalBytes  int64                     `json:"totalBytes"`
	RunCount    int64                     `json:"runCount"`
	RemovedRuns int64                     `json:"removedRuns"`
	FreedBytes  int64                     `json:"freedBytes"`
	EvaluatedAt string                    `json:"evaluatedAt"`
}

// WorkspaceRef is the workspace identity needed to find its runs directory.
type WorkspaceRef struct {
	WorkspaceID string
	Name        string
	Root        string
}

type retentionGroup struct {
	workspace WorkspaceRef
	ids       []string
	finished  time.Time
	bytes     int64
}

type runPinState struct {
	Runs map[string]bool `json:"runs"`
}

var runManageLocks sync.Map

// LockRunManagement serializes retention with pin changes, final reviews
// and the interval between reading a parent and publishing its rerun.
func LockRunManagement(workspaceRoot string) func() {
	key := workspaceRoot
	if resolved, err := filepath.EvalSymlinks(workspaceRoot); err == nil {
		key = resolved
	}
	value, _ := runManageLocks.LoadOrStore(key, &sync.Mutex{})
	lock := value.(*sync.Mutex)
	lock.Lock()
	return lock.Unlock
}

// openRunsRoot resolves the workspace runs directory once. A symlinked runs
// root is outside Vilox's archive ownership model: following it would let a
// workspace registration turn management operations into operations on an
// unrelated directory tree.
func openRunsRoot(workspaceRoot string) (*os.Root, error) {
	runsRoot := filepath.Join(workspaceRoot, "runs")
	info, err := os.Lstat(runsRoot)
	if errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("RUNS_ROOT_INVALID")
	}
	return os.OpenRoot(runsRoot)
}

func readRunPins(root *os.Root) (map[string]bool, error) {
	raw, err := root.ReadFile("pins.json")
	if errors.Is(err, os.ErrNotExist) {
		return map[string]bool{}, nil
	}
	if err != nil {
		return nil, err
	}
	var state runPinState
	if err = json.Unmarshal(raw, &state); err != nil {
		return nil, errors.New("RUN_PINS_INVALID")
	}
	pins := map[string]bool{}
	for id, pinned := range state.Runs {
		if pinned && validRunID(id) == nil {
			pins[id] = true
		}
	}
	return pins, nil
}

func writeRunPins(root *os.Root, pins map[string]bool) error {
	ids := make([]string, 0, len(pins))
	for id, pinned := range pins {
		if pinned && validRunID(id) == nil {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		err := root.Remove("pins.json")
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	sort.Strings(ids)
	state := runPinState{Runs: map[string]bool{}}
	for _, id := range ids {
		state.Runs[id] = true
	}
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	temp, err := root.Create("pins.json.tmp")
	if err != nil {
		return err
	}
	_, writeErr := temp.Write(append(raw, '\n'))
	closeErr := temp.Close()
	if writeErr != nil {
		_ = root.Remove("pins.json.tmp")
		return writeErr
	}
	if closeErr != nil {
		_ = root.Remove("pins.json.tmp")
		return closeErr
	}
	return root.Rename("pins.json.tmp", "pins.json")
}

// PinRuns persists pins only for existing run directories.
func PinRuns(workspaceRoot string, ids []string, pinned bool) ([]string, error) {
	if len(ids) == 0 {
		return nil, errors.New("RUN_IDS_REQUIRED")
	}
	unlock := LockRunManagement(workspaceRoot)
	defer unlock()
	unique := map[string]bool{}
	for _, id := range ids {
		if validRunID(id) != nil {
			return nil, errors.New("RUN_ID_INVALID")
		}
		unique[id] = true
	}
	root, err := openRunsRoot(workspaceRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	for id := range unique {
		info, err := root.Lstat(id)
		if errors.Is(err, os.ErrNotExist) {
			return nil, os.ErrNotExist
		}
		if err != nil {
			return nil, err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("RUN_ID_INVALID")
		}
	}
	pins, err := readRunPins(root)
	if err != nil {
		return nil, err
	}
	for id := range unique {
		if pinned {
			pins[id] = true
		} else {
			delete(pins, id)
		}
	}
	if err = writeRunPins(root, pins); err != nil {
		return nil, err
	}
	updated := make([]string, 0, len(unique))
	for id := range unique {
		updated = append(updated, id)
	}
	sort.Strings(updated)
	return updated, nil
}

func inRunSection(relative, section string) bool {
	return relative == section || strings.HasPrefix(relative, section+"/") ||
		strings.Contains(relative, "/"+section+"/")
}

// scanRunUsageIn walks one run directory below an open runs root and assigns
// every regular file to one byte category. The names mirror the evidence
// Vilox itself writes: screenshots are step images and their visual
// references, trees are tree-*.json projections, flows include both the
// summary stream and decoded detail files, logs are *.log, and files below
// attachments/ are author attachments. Older archives place cell files
// directly below <case>/<device>; newer attempts place the same names below
// attempts/NNN, so classification is based on file and section names rather
// than one exact depth.
func scanRunUsageIn(ctx context.Context, runs *os.Root, runID string) (contracts.RunStorageUsage, error) {
	usage := contracts.RunStorageUsage{RunID: runID}
	err := fs.WalkDir(runs.FS(), runID, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		size := info.Size()
		usage.Bytes += size
		relative := strings.TrimPrefix(filepath.ToSlash(path), runID+"/")
		name := filepath.Base(relative)
		switch {
		case inRunSection(relative, "attachments"):
			usage.Attachments += size
		case strings.HasPrefix(name, "step-") && (strings.HasSuffix(name, ".jpg") || strings.HasSuffix(name, ".png")),
			strings.HasPrefix(name, "reference-") && strings.HasSuffix(name, ".png"),
			name == "replay.mp4" || name == "replay.json":
			usage.Screenshots += size
		case strings.HasPrefix(name, "tree-") && strings.HasSuffix(name, ".json"):
			usage.Trees += size
		case name == "flows.jsonl" || inRunSection(relative, "flows"):
			usage.Flows += size
		case strings.HasSuffix(name, ".log") || name == "device.log.gz":
			usage.Logs += size
		default:
			usage.Other += size
		}
		return nil
	})
	if errors.Is(err, os.ErrNotExist) {
		return usage, nil
	}
	return usage, err
}

// ReferenceUsage only measures a run with the same devices, cases and repeat
// count. A one-cell run on another device can have a very different footprint.
func ReferenceUsage(ctx context.Context, workspaceRoot string, cells []CellRef, repeat int64) (contracts.RunStorageUsage, error) {
	var empty contracts.RunStorageUsage
	if len(cells) == 0 || repeat < 1 {
		return empty, nil
	}
	want := make(map[CellRef]bool, len(cells))
	for _, cell := range cells {
		want[cell] = true
	}
	runs, err := openRunsRoot(workspaceRoot)
	if errors.Is(err, os.ErrNotExist) {
		return empty, nil
	}
	if err != nil {
		return empty, err
	}
	defer runs.Close()
	dirs, err := fs.ReadDir(runs.FS(), ".")
	if err != nil {
		return empty, err
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if !dirs[i].IsDir() {
			continue
		}
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		id := dirs[i].Name()
		if validRunID(id) != nil {
			continue
		}
		record, err := readManagedRunRecord(runs, id)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return empty, err
		}
		if record.Status != StatusPassed || record.EvidenceIncomplete || record.SourceRunID != "" {
			continue
		}
		if len(record.CleanupErrors) != 0 || record.ArchiveError != "" {
			continue
		}
		if int64(max(1, record.Repeat)) != repeat {
			continue
		}
		if !recordCellSet(record, want) {
			continue
		}
		raw, err := runs.ReadFile(filepath.Join(id, "result.json"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return empty, err
		}
		var result Result
		if json.Unmarshal(raw, &result) != nil || result.RunID != id || result.Status != StatusPassed || result.FinishedAt == "" || result.EvidenceIncomplete || len(result.CleanupErrors) > 0 {
			continue
		}
		if !completeReference(result.Cells, want, repeat) {
			continue
		}
		return scanRunUsageIn(ctx, runs, id)
	}
	return empty, nil
}

// A passed run can include skipped slots. Count only complete, successful
// attempts, so missing evidence cannot be mistaken for a smaller footprint.
func completeReference(rows []CellResult, want map[CellRef]bool, repeat int64) bool {
	if int64(len(rows)) != int64(len(want))*repeat {
		return false
	}
	counts := make(map[CellRef]int, len(want))
	for _, row := range rows {
		ref := CellRef{CaseID: row.CaseID, DeviceID: row.DeviceID}
		if !want[ref] || row.Status != StatusPassed || row.EvidenceIncomplete || row.Attempt != counts[ref]+1 || int64(row.Attempt) > repeat {
			return false
		}
		counts[ref]++
	}
	return true
}

func recordCellSet(record Record, want map[CellRef]bool) bool {
	if len(record.Cells) > 0 {
		if len(record.Cells) != len(want) {
			return false
		}
		for _, ref := range record.Cells {
			if !want[ref] {
				return false
			}
		}
	} else {
		if len(record.Cases)*len(record.Devices) != len(want) {
			return false
		}
		for _, item := range record.Cases {
			for _, device := range record.Devices {
				if !want[CellRef{CaseID: item.CaseID, DeviceID: device}] {
					return false
				}
			}
		}
	}
	return true
}

// RunManagementSnapshot reads pins and usage under one management lock, so a
// concurrent pin, delete or retention pass cannot appear between the two
// halves of the answer.
func RunManagementSnapshot(ctx context.Context, workspaceRoot string) (map[string]bool, []contracts.RunStorageUsage, error) {
	unlock := LockRunManagement(workspaceRoot)
	defer unlock()
	root, err := openRunsRoot(workspaceRoot)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]bool{}, []contracts.RunStorageUsage{}, nil
	}
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	pins, err := readRunPins(root)
	if err != nil {
		return nil, nil, err
	}
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, nil, err
	}
	usage := []contracts.RunStorageUsage{}
	for _, entry := range entries {
		if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 || validRunID(entry.Name()) != nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		row, err := scanRunUsageIn(ctx, root, entry.Name())
		if err != nil {
			return nil, nil, err
		}
		usage = append(usage, row)
	}
	sort.Slice(usage, func(i, j int) bool { return usage[i].RunID < usage[j].RunID })
	return pins, usage, nil
}

func runDirectoryActive(root *os.Root, id string) (bool, error) {
	file, err := root.Open(id)
	if err != nil {
		return false, err
	}
	defer file.Close()
	err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == nil {
		_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
		return false, nil
	}
	if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
		return true, nil
	}
	return false, err
}

func readManagedRunRecord(root *os.Root, id string) (Record, error) {
	raw, err := root.ReadFile(filepath.Join(id, "run.json"))
	if err != nil {
		return Record{}, err
	}
	var record Record
	if err := json.Unmarshal(raw, &record); err != nil {
		return Record{}, err
	}
	if record.RunID != id {
		return Record{}, errors.New("RUN_ID_MISMATCH")
	}
	if err := validatePlan(record.Plan); err != nil {
		return Record{}, err
	}
	return record, nil
}

func validateRunDeletionTarget(root *os.Root, id string, pins map[string]bool) error {
	if pins[id] {
		return errors.New("RUN_PINNED: " + id)
	}
	info, err := root.Lstat(id)
	if errors.Is(err, os.ErrNotExist) {
		return os.ErrNotExist
	}
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("RUN_DELETE_PATH_INVALID: " + id)
	}
	record, err := readManagedRunRecord(root, id)
	if err != nil {
		return err
	}
	if !Terminal(record.Status) {
		return errors.New("RUN_ACTIVE: " + id)
	}
	active, err := runDirectoryActive(root, id)
	if err != nil {
		return err
	}
	if active {
		return errors.New("RUN_ACTIVE: " + id)
	}
	return nil
}

func removeRunDirectory(root *os.Root, id string) error {
	// Retention can only select a terminal archive with its run.json. Keep
	// that record until all payloads are gone so a failed unlink is retryable.
	archive, err := root.OpenRoot(id)
	if err != nil {
		return err
	}
	defer archive.Close()
	entries, err := fs.ReadDir(archive.FS(), ".")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() == "run.json" {
			continue
		}
		if err := archive.RemoveAll(entry.Name()); err != nil {
			return err
		}
	}
	if err := archive.Remove("run.json"); err != nil {
		return err
	}
	return root.Remove(id)
}

// archiveFamilies reads only run headers. Holding the workspace management
// lock makes creation of a rerun and selection of its family mutually exclusive.
func archiveFamilies(ctx context.Context, workspaceRoot string, root *os.Root, entries []fs.DirEntry) ([][]Summary, error) {
	summaries := make([]Summary, 0, len(entries))
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !entry.IsDir() || validRunID(entry.Name()) != nil {
			continue
		}
		record, err := readManagedRunRecord(root, entry.Name())
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if record.RerunOf != "" && validRunID(record.RerunOf) != nil {
			return nil, errors.New("RUN_RERUN_LINEAGE_INVALID")
		}
		summaries = append(summaries, Summary{
			RunID: record.RunID, RerunOf: record.RerunOf,
			Status: record.Status, FinishedAt: record.FinishedAt,
		})
	}
	return newRerunHistory(workspaceRoot, summaries).families(summaries)
}

// Validate the full selection before removing any files. If a parent cannot
// be removed, its successful continuations must remain visible to that parent.
func manageDeletion(ctx context.Context, workspaceRoot string, ids []string, apply bool, report *RetentionReport) ([]string, error) {
	unlock := LockRunManagement(workspaceRoot)
	defer unlock()
	root, err := openRunsRoot(workspaceRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	pins, err := readRunPins(root)
	if err != nil {
		return nil, err
	}
	selected := make(map[string]bool, len(ids))
	for _, id := range ids {
		if selected[id] {
			continue
		}
		if err := validRunID(id); err != nil {
			return nil, err
		}
		if err := validateRunDeletionTarget(root, id, pins); err != nil {
			return nil, err
		}
		selected[id] = true
	}
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, err
	}
	families, err := archiveFamilies(ctx, workspaceRoot, root, entries)
	if err != nil {
		return nil, err
	}
	var missing, ordered []string
	for _, family := range families {
		if !slices.ContainsFunc(family, func(row Summary) bool { return selected[row.RunID] }) {
			continue
		}
		for _, run := range family {
			if !selected[run.RunID] {
				missing = append(missing, run.RunID)
			}
			ordered = append(ordered, run.RunID)
		}
	}
	if len(missing) > 0 {
		return nil, errors.New("RUN_RELATED_ARCHIVES_REQUIRED: " + strings.Join(missing, ", "))
	}
	if len(ordered) != len(selected) {
		return nil, os.ErrNotExist
	}
	if !apply {
		return nil, nil
	}
	removed := make([]string, 0, len(ordered))
	for _, id := range ordered {
		if err := ctx.Err(); err != nil {
			return removed, err
		}
		var size int64
		if report != nil {
			usage, err := scanRunUsageIn(ctx, root, id)
			if err != nil {
				return removed, err
			}
			size = usage.Bytes
		}
		if err := removeRunDirectory(root, id); err != nil {
			return removed, err
		}
		if report != nil {
			report.RemovedRuns++
			report.FreedBytes += size
		}
		removed = append(removed, id)
	}
	sort.Strings(removed)
	return removed, nil
}

// DeleteRuns never expands the user's selection implicitly.
func DeleteRuns(workspaceRoot string, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, errors.New("RUN_IDS_REQUIRED")
	}
	return manageDeletion(context.Background(), workspaceRoot, ids, true, nil)
}

func (settings RetentionSettings) Validate() error {
	if settings.RetentionDays < 1 || settings.RetentionDays > 3650 {
		return errors.New("STORAGE_RETENTION_DAYS_INVALID")
	}
	if settings.MaxBytes < 1<<20 {
		return errors.New("STORAGE_MAX_BYTES_INVALID")
	}
	return nil
}

// Count all directories, including active runs and non-archive data. Recompute
// sizes after cleanup because independent reviews can extend a terminal run.
func scanWorkspaceRuns(ctx context.Context, workspace WorkspaceRef, now time.Time, plan bool) (RetentionWorkspaceUsage, []retentionGroup, error) {
	usage := RetentionWorkspaceUsage{WorkspaceID: workspace.WorkspaceID, Name: workspace.Name, Root: workspace.Root}
	unlock := LockRunManagement(workspace.Root)
	defer unlock()
	root, err := openRunsRoot(workspace.Root)
	if errors.Is(err, os.ErrNotExist) {
		return usage, nil, nil
	}
	if err != nil {
		return usage, nil, err
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return usage, nil, err
	}
	sizes := make(map[string]int64, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		runUsage, err := scanRunUsageIn(ctx, root, entry.Name())
		if err != nil {
			return usage, nil, err
		}
		usage.Runs++
		usage.Bytes += runUsage.Bytes
		sizes[entry.Name()] = runUsage.Bytes
	}
	if !plan {
		return usage, nil, nil
	}
	pins, err := readRunPins(root)
	if err != nil {
		return usage, nil, err
	}
	families, err := archiveFamilies(ctx, workspace.Root, root, entries)
	if err != nil {
		return usage, nil, err
	}
	var groups []retentionGroup
families:
	for _, family := range families {
		group := retentionGroup{workspace: workspace}
		dated := true
		for _, row := range family {
			if pins[row.RunID] || !Terminal(row.Status) {
				continue families
			}
			active, err := runDirectoryActive(root, row.RunID)
			if err != nil {
				return usage, nil, err
			}
			if active {
				continue families
			}
			finished := parseRerunTime(row.FinishedAt)
			if finished.IsZero() || finished.After(now) {
				dated = false
			}
			if finished.After(group.finished) {
				group.finished = finished
			}
			group.ids = append(group.ids, row.RunID)
			group.bytes += sizes[row.RunID]
		}
		if !dated {
			group.finished = time.Time{}
		}
		groups = append(groups, group)
	}
	return usage, groups, nil
}

// Multiple workspace registrations can share the same runs directory.
// Charge that directory once, both before and after cleanup.
func storageRoots(workspaces []WorkspaceRef) ([]WorkspaceRef, error) {
	var roots []WorkspaceRef
	var seen []fs.FileInfo
	for _, workspace := range workspaces {
		if strings.TrimSpace(workspace.Root) == "" {
			continue
		}
		info, err := os.Lstat(filepath.Join(workspace.Root, "runs"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if info != nil {
			if slices.ContainsFunc(seen, func(other fs.FileInfo) bool { return os.SameFile(info, other) }) {
				continue
			}
			seen = append(seen, info)
		}
		roots = append(roots, workspace)
	}
	return roots, nil
}

// retentionTargets applies both limits once to complete families. As before,
// undated records count against capacity but cannot expire by age.
func retentionTargets(groups []retentionGroup, total int64, cutoff time.Time, limit int64) map[string][]string {
	sort.Slice(groups, func(i, j int) bool {
		a, b := groups[i], groups[j]
		if a.finished.IsZero() != b.finished.IsZero() {
			return b.finished.IsZero()
		}
		if !a.finished.Equal(b.finished) {
			return a.finished.Before(b.finished)
		}
		if a.workspace.WorkspaceID != b.workspace.WorkspaceID {
			return a.workspace.WorkspaceID < b.workspace.WorkspaceID
		}
		return a.ids[0] < b.ids[0]
	})
	targets := make(map[string][]string)
	for _, group := range groups {
		expired := !group.finished.IsZero() && group.finished.Before(cutoff)
		if !expired && total <= limit {
			break
		}
		root := group.workspace.Root
		targets[root] = append(targets[root], group.ids...)
		total -= group.bytes
	}
	return targets
}

// EvaluateRetention accounts for shared workspace roots only once. Validate
// every workspace before starting, then recheck the selected families under
// the same management lock used to remove them.
func EvaluateRetention(ctx context.Context, workspaces []WorkspaceRef, settings RetentionSettings, now time.Time, apply bool) (RetentionReport, error) {
	if err := settings.Validate(); err != nil {
		return RetentionReport{}, err
	}
	roots, err := storageRoots(workspaces)
	if err != nil {
		return RetentionReport{}, err
	}
	report := RetentionReport{EvaluatedAt: now.UTC().Format(time.RFC3339Nano)}
	var candidates []retentionGroup
	for _, workspace := range roots {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		usage, groups, err := scanWorkspaceRuns(ctx, workspace, now, true)
		if err != nil {
			return report, err
		}
		report.Usage = append(report.Usage, usage)
		report.TotalBytes += usage.Bytes
		report.RunCount += usage.Runs
		candidates = append(candidates, groups...)
	}
	cutoff := now.Add(-time.Duration(settings.RetentionDays) * 24 * time.Hour)
	targets := retentionTargets(candidates, report.TotalBytes, cutoff, settings.MaxBytes)
	if !apply || len(targets) == 0 {
		return report, nil
	}
	for _, workspace := range roots {
		ids := targets[workspace.Root]
		if len(ids) > 0 {
			if _, err := manageDeletion(ctx, workspace.Root, ids, false, nil); err != nil {
				return report, err
			}
		}
	}
	for i, workspace := range roots {
		ids := targets[workspace.Root]
		if len(ids) == 0 {
			continue
		}
		_, err := manageDeletion(ctx, workspace.Root, ids, true, &report)
		if err != nil {
			return report, err
		}
		usage, _, err := scanWorkspaceRuns(ctx, workspace, now, false)
		if err != nil {
			return report, err
		}
		report.TotalBytes += usage.Bytes - report.Usage[i].Bytes
		report.RunCount += usage.Runs - report.Usage[i].Runs
		report.Usage[i] = usage
	}
	return report, nil
}
