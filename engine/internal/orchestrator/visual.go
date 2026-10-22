package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

func (o *Orchestrator) checkVisual(ctx context.Context, w contracts.Workspace, a contracts.Attempt, p map[string]any) (contracts.CheckResult, error) {
	id := getString(p, "obligationId")
	var def workersup.Definition
	if _, e := o.Store.Get(ctx, "definition", a.DefinitionHash, &def); e != nil {
		return contracts.CheckResult{}, e
	}
	baselines, _ := def.Config["frozenBaselines"].(map[string]any)
	value, ok := baselines[getString(p, "baseline")]
	if !ok {
		return contracts.CheckResult{}, errors.New("FROZEN_BASELINE_REQUIRED")
	}
	raw, _ := json.Marshal(value)
	var baseline struct {
		EvidenceID  string `json:"evidenceId"`
		WorkspaceID string `json:"workspaceId"`
		Hash        string `json:"hash"`
	}
	if json.Unmarshal(raw, &baseline) != nil || baseline.WorkspaceID != w.WorkspaceID {
		return contracts.CheckResult{}, errors.New("FROZEN_BASELINE_REQUIRED")
	}
	// The expected frame comes from this definition's frozen baseline, never
	// from the new observation. Preserve its role and identity in the assertion.
	assertionParams := map[string]any{"obligationId": id, "baseline": p["baseline"], "evidenceId": baseline.EvidenceID, "hash": baseline.Hash}
	observation, e := o.Authority.Observe(ctx, w.WorkspaceID, a.HoldID)
	if e != nil || observation.Mask != "masked" || !observation.AfterSettled {
		return o.recordCheck(ctx, w, a, id, "visual", "odiff", "unverified", []string{}, "masked settled observation unavailable", executedCheckRequest{"check.visual", assertionParams})
	}
	expected, _, releaseExpected, e := o.Evidence.ReadOwned(ctx, baseline.EvidenceID, w.WorkspaceID, "comparator", false)
	if e != nil {
		return contracts.CheckResult{}, e
	}
	defer releaseExpected()
	if workersup.Hash(expected) != baseline.Hash {
		return contracts.CheckResult{}, errors.New("BASELINE_HASH_MISMATCH")
	}
	actual, _, releaseActual, e := o.Evidence.ReadOwned(ctx, observation.ScreenshotRef, w.WorkspaceID, "comparator", false)
	if e != nil {
		return contracts.CheckResult{}, e
	}
	defer releaseActual()
	dir := filepath.Join(o.Store.Root, "comparisons", store.ID("visual"))
	if e = os.MkdirAll(dir, 0700); e != nil {
		return contracts.CheckResult{}, e
	}
	defer os.RemoveAll(dir)
	aPath, bPath := filepath.Join(dir, "baseline.png"), filepath.Join(dir, "actual.png")
	if e = os.WriteFile(aPath, expected, 0600); e != nil {
		return contracts.CheckResult{}, e
	}
	if e = os.WriteFile(bPath, actual, 0600); e != nil {
		return contracts.CheckResult{}, e
	}
	output, e := providers.Run(ctx, providers.Command{Tool: o.Workers.Node, Args: []string{filepath.Join(filepath.Dir(o.Workers.Bootstrap), "visual.js"), aPath, bPath}})
	status := "unverified"
	if e == nil {
		var result struct {
			Equal bool `json:"equal"`
			Valid bool `json:"valid"`
		}
		if json.Unmarshal(output, &result) == nil && result.Valid {
			status = "fail"
			if result.Equal {
				status = "pass"
			}
		}
	}
	return o.recordCheck(ctx, w, a, id, "visual", "odiff", status, []string{baseline.EvidenceID, observation.ScreenshotRef}, "", executedCheckRequest{"check.visual", assertionParams})
}
