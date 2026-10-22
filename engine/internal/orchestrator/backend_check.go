package orchestrator

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"errors"
)

// The host performs and records the read. An arbitrary author value cannot claim backend provenance.
func (o *Orchestrator) checkBackend(ctx context.Context, w contracts.Workspace, a contracts.Attempt, params map[string]any) (contracts.CheckResult, error) {
	path := getString(params, "path")
	if path == "" {
		return contracts.CheckResult{}, errors.New("BACKEND_CHECK_PATH_REQUIRED")
	}
	exchange, err := o.exchangeBackend(ctx, w, a, map[string]any{"method": "GET", "path": path}, true)
	if err != nil {
		return o.recordCheck(ctx, w, a, getString(params, "obligationId"), "backend", "http-response", "unverified", nil, "backend observation unavailable", executedCheckRequest{"check.backend", params})
	}
	item, releaseEvidence, err := o.Evidence.PutPinned(ctx, w.WorkspaceID, "backend_response", evidenceJSON(map[string]any{"method": "GET", "path": path, "response": exchange.public}), false, "masked")
	if err != nil {
		return contracts.CheckResult{}, err
	}
	defer releaseEvidence()
	actual, err := json.Marshal(exchange.raw)
	if err != nil {
		return contracts.CheckResult{}, err
	}
	expected, err := json.Marshal(params["expected"])
	if err != nil {
		return contracts.CheckResult{}, err
	}
	status := "pass"
	if !bytes.Equal(actual, expected) {
		status = "fail"
	}
	return o.recordCheck(ctx, w, a, getString(params, "obligationId"), "backend", "http-response", status, []string{item.EvidenceID, exchange.rawRef}, "", executedCheckRequest{"check.backend", params})
}
