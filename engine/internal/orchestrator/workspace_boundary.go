package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"encoding/base64"
	"errors"
)

func (o *Orchestrator) workspaceRecord(ctx context.Context, workspace string) (contracts.Workspace, error) {
	var w contracts.Workspace
	_, err := o.Store.Get(ctx, "workspace", workspace, &w)
	if err != nil {
		return w, err
	}
	if w.WorkspaceID != workspace {
		return w, errors.New("WORKSPACE_SCOPE_MISMATCH")
	}
	return w, nil
}
func verifiedReport(workspace, runID string, report map[string]any) (map[string]any, error) {
	encoded, _ := report["sealedPayloadBase64"].(string)
	expected, _ := report["manifestHash"].(string)
	payload, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || expected == "" || digest.Hash(payload) != expected {
		return nil, errors.New("SEALED_REPORT_HASH_MISMATCH")
	}
	var value map[string]any
	if contracts.DecodeJSON(payload, &value) != nil || value["workspaceId"] != workspace {
		return nil, errors.New("SEALED_REPORT_IDENTITY_MISMATCH")
	}
	run, _ := value["run"].(map[string]any)
	sealed, _ := run["sealedAt"].(string)
	if run["runId"] != runID || sealed == "" {
		return nil, errors.New("SEALED_REPORT_IDENTITY_MISMATCH")
	}
	return report, nil
}
