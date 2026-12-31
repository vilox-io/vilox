package orchestrator

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/digest"
	"github.com/vilox-io/vilox/engine/internal/runanalysis"
	"github.com/vilox-io/vilox/engine/internal/rundir"
)

type entryKey struct{ runID, path string }

// Reuse the frozen import graph for every test and platform of an entry.
// Unattributed inputs and scene files remain shared. Platform references
// follow the same selection as impact, using the archive's own inventory.
func (h *traceHistory) cellFiles(run *rundir.Run, cell rundir.CellResult) map[string]string {
	reg := h.registration(run)
	files := h.frozenInputs(run)
	if reg == nil || files[cell.CasePath] == "" {
		return nil
	}
	key := entryKey{run.ID(), cell.CasePath}
	scoped, ok := h.entries[key]
	if !ok {
		archive := rundir.InputsFilePath(run.Dir(), "")
		if real, err := filepath.EvalSymlinks(archive); err != nil || real != archive {
			return nil
		}
		reg.images = make(map[string]bool)
		for name := range files {
			if strings.HasSuffix(name, ".png") {
				reg.images[name] = true
			}
		}
		byEntry := map[string]inputDependencies{}
		owned := map[string]bool{}
		for _, item := range run.Plan().Cases {
			if _, done := byEntry[item.Path]; done {
				continue
			}
			deps := archivedDependencies(archive, item.Path, reg.replays)
			byEntry[item.Path] = deps
			for name := range deps.files {
				owned[name] = true
			}
		}
		for path, deps := range byEntry {
			selected := map[string]string{}
			for name, hash := range files {
				if deps.files == nil || deps.files[name] || !owned[name] || reg.assets[name] || strings.HasPrefix(name, "mocks/") {
					selected[name] = hash
				}
			}
			h.entries[entryKey{run.ID(), path}] = selected
		}
		scoped = h.entries[key]
	}
	if len(reg.images) == 0 {
		return scoped
	}
	device, _ := snapshotDevice(run.Plan(), cell.DeviceID)
	names := make([]string, 0, len(scoped))
	for name := range scoped {
		names = append(names, name)
	}
	selected := reg.forTest(contracts.InputComparison{ChangedPaths: names}, rundir.Case{CaseID: cell.CaseID, Path: cell.CasePath}, device.Platform)
	out := make(map[string]string, len(selected.ChangedPaths))
	for _, name := range selected.ChangedPaths {
		out[name] = scoped[name]
	}
	return out
}

func (h *traceHistory) executedProviders(run *rundir.Run, cell rundir.CellResult, steps []rundir.Step) ([]runanalysis.ProviderInput, string) {
	reg := h.registration(run)
	device, ok := snapshotDevice(run.Plan(), cell.DeviceID)
	if reg == nil || !ok || device.Platform == "" {
		return nil, "未记录测试或平台信息"
	}
	test, ok := reg.tests[cell.CaseID]
	if !ok {
		return nil, "未记录测试身份"
	}
	bindings := h.archivedBindings(run)
	if bindings == nil {
		return nil, "无法核实归档绑定"
	}
	needs := runanalysis.Requirements(test.Capabilities, device.Platform)
	return runanalysis.Executed(needs, bindings.Providers, steps)
}

func attemptsByCell(rows []rundir.CellResult) map[rundir.CellRef][]rundir.CellResult {
	grouped := make(map[rundir.CellRef][]rundir.CellResult)
	for _, row := range rows {
		ref := rundir.CellRef{CaseID: row.CaseID, DeviceID: row.DeviceID}
		grouped[ref] = append(grouped[ref], row)
	}
	return grouped
}

func (h *traceHistory) comparisons(ctx context.Context, run *rundir.Run, matrix, results []rundir.CellResult) ([]contracts.RunCellComparison, error) {
	byCell := attemptsByCell(results)
	comparisons := make([]contracts.RunCellComparison, 0, len(matrix))
	for _, cell := range matrix {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		ref := rundir.CellRef{CaseID: cell.CaseID, DeviceID: cell.DeviceID}
		verdict := contracts.RunCellComparison{CaseID: cell.CaseID, DeviceID: cell.DeviceID}
		verdict.Reason = h.compareAttempts(run, cell, byCell[ref], &verdict)
		comparisons = append(comparisons, verdict)
	}
	return comparisons, nil
}

// Project only facts shared across comparable executions. The client uses
// this opaque key across run.get responses; no credentials or private options
// travel in the projection.
func (h *traceHistory) compareAttempts(run *rundir.Run, cell rundir.CellResult, attempts []rundir.CellResult, out *contracts.RunCellComparison) string {
	record := run.Record()
	if !rundir.Terminal(record.Status) || record.SourceRunID != "" {
		return "运行未结束或来源无法核实"
	}
	if record.ArchiveError != "" || cell.EvidenceIncomplete {
		return "证据不完整"
	}
	if record.App.Build == "" && record.App.Commit == "" {
		return "未记录构建或提交"
	}
	device, ok := snapshotDevice(record.Plan, cell.DeviceID)
	app := h.frozenCellApp(run, cell)
	runtime, recorded := runtimeFor(record.Plan)
	if !ok || device.Platform == "" || device.Kind == "" || device.Kind == "unknown" || app == nil || app.AppID == "" || app.PackageID == "" || !recorded {
		return "缺少设备、应用或运行时信息"
	}
	options, known := h.registration(run).options(cell.CaseID, app.AppID, contracts.Device{Platform: device.Platform, Kind: device.Kind})
	files := h.cellFiles(run, cell)
	if !known || files[cell.CasePath] == "" {
		return "归档输入缺失"
	}
	if len(attempts) != max(1, record.Repeat) {
		return "尝试记录不完整"
	}
	var providers []runanalysis.ProviderInput
	seen := make(map[int]bool)
	for i, row := range attempts {
		if row.Attempt < 1 || row.Attempt > len(attempts) || seen[row.Attempt] || row.EvidenceIncomplete || row.App == nil || *row.App != *app {
			return "尝试记录不完整或应用不一致"
		}
		seen[row.Attempt] = true
		steps, err := rundir.ReadAttemptSteps(run, row)
		if err != nil || !continuousTrace(steps) {
			return "步骤或证据不完整"
		}
		used, gap := h.executedProviders(run, row, steps)
		if gap != "" {
			return gap
		}
		if i > 0 && !slices.Equal(providers, used) {
			return "同一格的尝试使用了不同能力"
		}
		providers = used
	}
	out.Providers = runanalysis.ProviderLabels(providers)
	bindings := h.archivedBindings(run)
	catalog := contracts.RunBindings{Plugins: slices.Clone(bindings.Plugins), Cases: slices.Clone(bindings.Cases), Resources: slices.Clone(bindings.Resources)}
	for i := range catalog.Plugins {
		catalog.Plugins[i].DisplayName = ""
	}
	for i := range catalog.Cases {
		catalog.Cases[i].DisplayName = ""
	}
	for i := range catalog.Resources {
		catalog.Resources[i].EntryRef.DisplayName = ""
	}
	identity := []any{device, app, record.App.Source, record.App.Build, record.App.Commit, record.Commits, record.Environment, record.Scene, runtime, options, files, catalog, providers}
	raw, err := json.Marshal(identity)
	if err != nil {
		return "归档输入无法读取"
	}
	out.Segment = digest.Hash(raw)
	out.Stable = cell.Status == rundir.StatusPassed && !record.EvidenceIncomplete && !slices.ContainsFunc(record.CleanupErrors, func(e contracts.RunCleanupError) bool { return e.DeviceID == "" || e.DeviceID == cell.DeviceID })
	return ""
}

// A wall-clock delta is meaningful only when the entire device batch used
// the same timing basis and the same workload. Keep cell comparisons
// visible even if a different cell prevents comparing the batch as a whole.
func deviceComparisonSegments(stats []contracts.DeviceRunStats, comparisons []contracts.RunCellComparison, repeat int) {
	byDevice := make(map[string][]string)
	gaps := make(map[string]string)
	for _, c := range comparisons {
		if c.Reason != "" {
			gaps[c.DeviceID] = c.Reason
		}
		if !c.Stable && gaps[c.DeviceID] == "" {
			gaps[c.DeviceID] = "含未稳定通过的用例"
		}
		byDevice[c.DeviceID] = append(byDevice[c.DeviceID], c.CaseID+"\x00"+c.Segment)
	}
	for i := range stats {
		d := &stats[i]
		cells := byDevice[d.DeviceID]
		switch {
		case gaps[d.DeviceID] != "":
			d.ComparisonReason = gaps[d.DeviceID]
		case len(cells) == 0 || d.BatchDurationMs == 0 && d.DurationMs == 0:
			d.ComparisonReason = "缺少计时数据"
		default:
			slices.Sort(cells)
			raw, _ := json.Marshal([]any{max(repeat, 1), d.BatchDurationMs != 0, cells})
			d.ComparisonSegment = digest.Hash(raw)
		}
	}
}
