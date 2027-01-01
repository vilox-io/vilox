package orchestrator

import (
	"context"
	"errors"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/runanalysis"
	"github.com/vilox-io/vilox/engine/internal/rundir"
)

func (o *Orchestrator) DiagnoseFileRun(ctx context.Context, workspace, runID string) (contracts.RunDiagnosis, error) {
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return contracts.RunDiagnosis{}, err
	}
	run, err := rundir.Open(w.Root, runID)
	if err != nil {
		return contracts.RunDiagnosis{}, err
	}
	return diagnoseRun(ctx, w.Root, run)
}

func diagnoseRun(ctx context.Context, root string, run *rundir.Run) (contracts.RunDiagnosis, error) {
	record := run.Record()
	if !rundir.Terminal(record.Status) {
		return contracts.RunDiagnosis{}, errors.New("RUN_NOT_FINISHED")
	}
	inputs, err := inspectRunInputs(ctx, root, run)
	if err != nil {
		return contracts.RunDiagnosis{}, err
	}
	result := contracts.RunDiagnosis{
		RunID: run.ID(), Inputs: inputs,
		Devices: []contracts.RunDeviceSnapshot{}, AppBuild: record.App.Build, AppCommit: record.App.Commit,
	}
	if record.Snapshot != nil {
		result.Devices = append(result.Devices, record.Snapshot.Devices...)
	}
	history := newTraceHistory(run)
	var observations []runanalysis.DiagnosisInput
	for _, cell := range rundir.Matrix(record, run.Results()) {
		if !rundir.NeedsRerun(cell.Status) && !cell.EvidenceIncomplete {
			continue
		}
		if err := ctx.Err(); err != nil {
			return contracts.RunDiagnosis{}, err
		}
		cell.App = history.frozenCellApp(run, cell)
		detail := history.diagnoseCell(run, cell)
		cell.Attempt = int(detail.Attempt)
		device, _ := snapshotDevice(record.Plan, cell.DeviceID)
		observations = append(observations, runanalysis.DiagnosisInput{AppID: history.appID(run, cell.CaseID), Device: device, Cell: cell, FailureTriage: detail.FailureTriage, Failed: detail.failed})
	}
	result.Groups = runanalysis.Groups(observations)
	return result, nil
}

func (h *traceHistory) diagnoseCell(run *rundir.Run, cell rundir.CellResult) inspectedAttempt {
	detail, err := h.inspectAttempt(run, cell, "")
	if err == nil {
		return detail
	}
	facts := runanalysis.FailureFacts(run.Record(), cell, nil, -1, contracts.FailureTriageEvidence{})
	facts.Gaps = append(facts.Gaps, "ATTEMPT_UNREADABLE")
	return inspectedAttempt{FailureTriage: contracts.FailureTriage{
		Facts:      facts,
		Comparison: contracts.TraceDifference{Status: "unavailable", Reason: "无法读取该次尝试的证据"},
	}}
}
