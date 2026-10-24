package authority

import (
	"context"
	"errors"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

type terminalPreparationProvider struct {
	*stagedPreparation
}

func (p *terminalPreparationProvider) ExecutePreparation(ctx context.Context, r contracts.PreparationRecord, index int) (providers.PreparationResult, error) {
	if index != 1 {
		return p.stagedPreparation.ExecutePreparation(ctx, r, index)
	}
	p.executed = append(p.executed, index)
	failure := &providers.AppTerminalError{Code: "HARMONY_INSTALL_FAILED", Proof: "hdc-install-failed:9568263"}
	return providers.PreparationResult{Resources: providers.FinishedResources(r, index, failure.Proof, false)}, failure
}

func TestPreparationPersistsExplicitPlatformFailureWithoutContinuing(t *testing.T) {
	a, p := stagedSetup(t)
	a.providers["android"] = &terminalPreparationProvider{p}
	ctx := context.Background()
	_, err := a.Prepare(ctx, "fake-device", providers.Preparation{WorkspaceID: "w"})
	var terminal *providers.AppTerminalError
	if !errors.As(err, &terminal) {
		t.Fatal("terminal result lost", err)
	}
	records, err := a.Preparations(ctx, "w", "fake-device")
	if err != nil || len(records) != 1 {
		t.Fatal(records, err)
	}
	r := records[0]
	if r.State != "needs_attention" || r.Steps[0].State != "completed" || r.Steps[1].State != "failed" || r.Steps[1].ErrorCode != terminal.Code || r.Steps[2].State != "planned" || len(p.executed) != 2 || r.Resources[1].Status != "closed" || r.Resources[1].ProofRef != terminal.Proof {
		t.Fatal("failure was uncertain, replayed, or lost its proof", r, p.executed)
	}
	d, err := a.Device(ctx, r.DeviceID)
	if err != nil || !d.Fenced || !sameControlConnection(d, r.BaseDevice) || r.CandidateDevice.DeviceID != "" || d.ActiveInputID != "" {
		t.Fatal("failed preparation became usable", d, err)
	}
	if _, err = a.Prepare(ctx, d.DeviceID, providers.Preparation{WorkspaceID: "w"}); err == nil || len(p.executed) != 2 {
		t.Fatal("failed installation replayed", err, p.executed)
	}
	closed, err := a.ClosePreparationResources(ctx, "w", r.PreparationID)
	if err != nil || closed.State != "resources_closed" || len(p.closed) != 1 || p.closed[0] != "resource_material" || closed.Steps[1].State != "failed" {
		t.Fatal("closure replayed installation or erased failure", closed, p.closed, err)
	}
}
