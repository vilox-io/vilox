package rundir

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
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

type retainedRun struct {
	workspace WorkspaceRef
	id        string
	finished  time.Time
	bytes     int64
}

func parseRetentionTime(value string) (time.Time, bool) {
	if value == "" {
		return time.Time{}, false
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, false
	}
	return parsed, true
}

func validRetentionTime(value time.Time, now time.Time) bool {
	return !value.IsZero() && !value.After(now)
}

func validateRetentionSettings(settings RetentionSettings) error {
	if settings.RetentionDays < 1 || settings.RetentionDays > 3650 {
		return errors.New("STORAGE_RETENTION_DAYS_INVALID")
	}
	if settings.MaxBytes < 1<<20 {
		return errors.New("STORAGE_MAX_BYTES_INVALID")
	}
	return nil
}

func directorySize(root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			total += info.Size()
		}
		return nil
	})
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	return total, err
}

func readTerminalRun(workspace WorkspaceRef, runsRoot, id string, now time.Time, size int64) (retainedRun, bool, error) {
	if validRunID(id) != nil {
		return retainedRun{}, false, nil
	}
	dir := filepath.Join(runsRoot, id)
	raw, err := os.ReadFile(filepath.Join(dir, "run.json"))
	if errors.Is(err, os.ErrNotExist) {
		return retainedRun{}, false, nil
	}
	if err != nil {
		return retainedRun{}, false, err
	}
	var record Record
	if err = json.Unmarshal(raw, &record); err != nil {
		return retainedRun{}, false, err
	}
	if !Terminal(record.Status) {
		return retainedRun{}, false, nil
	}
	if info, statErr := os.Lstat(dir); statErr == nil && !info.IsDir() {
		return retainedRun{}, false, nil
	}
	finished, parsed := parseRetentionTime(record.FinishedAt)
	if !parsed || !validRetentionTime(finished, now) {
		return retainedRun{workspace: workspace, id: id, finished: time.Time{}, bytes: size}, true, nil
	}
	return retainedRun{workspace: workspace, id: id, finished: finished, bytes: size}, true, nil
}

func scanWorkspaceRuns(workspace WorkspaceRef, now time.Time) (RetentionWorkspaceUsage, []retainedRun, error) {
	usage := RetentionWorkspaceUsage{WorkspaceID: workspace.WorkspaceID, Name: workspace.Name, Root: workspace.Root}
	runsRoot := filepath.Join(workspace.Root, "runs")
	entries, err := os.ReadDir(runsRoot)
	if errors.Is(err, os.ErrNotExist) {
		return usage, nil, nil
	}
	if err != nil {
		return usage, nil, err
	}
	runs := []retainedRun{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		usage.Runs++
		dir := filepath.Join(runsRoot, entry.Name())
		size, err := directorySize(dir)
		if err != nil {
			return usage, nil, err
		}
		usage.Bytes += size
		run, terminal, err := readTerminalRun(workspace, runsRoot, entry.Name(), now, size)
		if err != nil {
			return usage, nil, err
		}
		if terminal {
			runs = append(runs, run)
		}
	}
	return usage, runs, nil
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
		info, err := os.Stat(filepath.Join(workspace.Root, "runs"))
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

// EvaluateRetention scans every workspace runs/ tree and, when apply is set, deletes
// terminal runs whose age or the shared capacity limit makes them eligible.
// Deletion is strictly confined to direct children of each workspace runs/.
func EvaluateRetention(workspaces []WorkspaceRef, settings RetentionSettings, now time.Time, apply bool) (RetentionReport, error) {
	if err := validateRetentionSettings(settings); err != nil {
		return RetentionReport{}, err
	}
	roots, err := storageRoots(workspaces)
	if err != nil {
		return RetentionReport{}, err
	}
	report := RetentionReport{EvaluatedAt: now.UTC().Format(time.RFC3339Nano)}
	candidates := []retainedRun{}
	for _, workspace := range roots {
		usage, runs, err := scanWorkspaceRuns(workspace, now)
		if err != nil {
			return report, err
		}
		report.Usage = append(report.Usage, usage)
		report.TotalBytes += usage.Bytes
		report.RunCount += usage.Runs
		candidates = append(candidates, runs...)
	}
	cutoff := now.Add(-time.Duration(settings.RetentionDays) * 24 * time.Hour)
	selected := map[string]retainedRun{}
	for _, run := range candidates {
		if !run.finished.IsZero() && run.finished.Before(cutoff) {
			selected[run.workspace.WorkspaceID+"\x00"+run.id] = run
		}
	}
	if report.TotalBytes > settings.MaxBytes {
		ordered := append([]retainedRun{}, candidates...)
		sort.Slice(ordered, func(i, j int) bool {
			if ordered[i].finished.Equal(ordered[j].finished) {
				return ordered[i].workspace.WorkspaceID+"\x00"+ordered[i].id < ordered[j].workspace.WorkspaceID+"\x00"+ordered[j].id
			}
			return ordered[i].finished.Before(ordered[j].finished)
		})
		retainedBytes := report.TotalBytes
		for _, run := range candidates {
			if _, exists := selected[run.workspace.WorkspaceID+"\x00"+run.id]; exists {
				retainedBytes -= run.bytes
			}
		}
		noTimestamp := []retainedRun{}
		for _, run := range ordered {
			if retainedBytes <= settings.MaxBytes {
				break
			}
			key := run.workspace.WorkspaceID + "\x00" + run.id
			if _, exists := selected[key]; exists {
				continue
			}
			if run.finished.IsZero() {
				noTimestamp = append(noTimestamp, run)
				continue
			}
			selected[key] = run
			retainedBytes -= run.bytes
		}
		if retainedBytes > settings.MaxBytes {
			for _, run := range noTimestamp {
				if retainedBytes <= settings.MaxBytes {
					break
				}
				key := run.workspace.WorkspaceID + "\x00" + run.id
				if _, exists := selected[key]; exists {
					continue
				}
				selected[key] = run
				retainedBytes -= run.bytes
			}
		}
	}
	if apply {
		removedRuns := int64(0)
		freedBytes := int64(0)
		keys := make([]string, 0, len(selected))
		for key := range selected {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			run := selected[key]
			runsRoot := filepath.Join(run.workspace.Root, "runs")
			if validRunID(run.id) != nil {
				return report, errors.New("STORAGE_DELETE_PATH_INVALID")
			}
			runDir := filepath.Join(runsRoot, run.id)
			if filepath.Dir(runDir) != runsRoot {
				return report, errors.New("STORAGE_DELETE_PATH_INVALID")
			}
			if err := os.RemoveAll(runDir); err != nil {
				return report, err
			}
			removedRuns++
			freedBytes += run.bytes
		}
		report.RemovedRuns = removedRuns
		report.FreedBytes = freedBytes
		if removedRuns != 0 {
			report.Usage = nil
			report.TotalBytes = 0
			report.RunCount = 0
			for _, workspace := range roots {
				usage, _, err := scanWorkspaceRuns(workspace, now)
				if err != nil {
					return report, err
				}
				report.Usage = append(report.Usage, usage)
				report.TotalBytes += usage.Bytes
				report.RunCount += usage.Runs
			}
		}
	}
	return report, nil
}
