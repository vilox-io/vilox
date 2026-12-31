package orchestrator

import (
	"context"
	"slices"

	"github.com/vilox-io/vilox/engine/internal/runanalysis"
	"github.com/vilox-io/vilox/engine/internal/rundir"
)

// Ordinary UI cells do not require any vision trace reads. For conditional
// calls, check every attempt before attributing a model to this version.
func versionSamples(ctx context.Context, runs []*rundir.Run) ([]runanalysis.VersionSample, error) {
	samples := make([]runanalysis.VersionSample, 0, len(runs))
	for _, run := range runs {
		record, results := run.Snapshot()
		m := runanalysis.VersionSample{Record: record, Cells: rundir.Matrix(record, results), Providers: map[rundir.CellRef][]runanalysis.ProviderInput{}}
		history := newTraceHistory(run)
		reg := history.registration(run)
		byCell := attemptsByCell(results)
		for _, cell := range m.Cells {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if reg == nil || cell.EvidenceIncomplete {
				continue
			}
			ref := rundir.CellRef{CaseID: cell.CaseID, DeviceID: cell.DeviceID}
			test, ok := reg.tests[cell.CaseID]
			if !ok {
				continue
			}
			if len(test.Capabilities) == 0 {
				m.Providers[ref] = nil
				continue
			}
			var providers []runanalysis.ProviderInput
			rows := byCell[ref]
			verified := len(rows) > 0
			for i, row := range rows {
				trace, err := rundir.ReadAttemptSteps(run, row)
				if err != nil || !continuousTrace(trace) {
					verified = false
					break
				}
				actual, gap := history.executedProviders(run, row, trace)
				if gap != "" || i > 0 && !slices.Equal(providers, actual) {
					verified = false
					break
				}
				providers = actual
			}
			if verified {
				m.Providers[ref] = providers
			}
		}
		samples = append(samples, m)
	}
	return samples, nil
}
