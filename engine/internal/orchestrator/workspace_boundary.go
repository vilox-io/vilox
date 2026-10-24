package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/store"
	"encoding/base64"
	"encoding/json"
	"errors"
)

func (o *Orchestrator) workspaceBoundary(ctx context.Context, workspace string) (contracts.Workspace, store.Doc, error) {
	var w contracts.Workspace
	revision, err := o.Store.Get(ctx, "workspace", workspace, &w)
	if err != nil {
		return w, store.Doc{}, err
	}
	if w.WorkspaceID != workspace {
		return w, store.Doc{}, errors.New("WORKSPACE_SCOPE_MISMATCH")
	}
	return w, store.Doc{Kind: "workspace", ID: workspace, Workspace: workspace, Expected: &revision, ReadOnly: true}, nil
}
func (o *Orchestrator) checkWorkspaceRevision(ctx context.Context, guard store.Doc) error {
	var w contracts.Workspace
	revision, err := o.Store.Get(ctx, "workspace", guard.ID, &w)
	if err != nil {
		return err
	}
	if guard.Expected == nil || revision != *guard.Expected || w.WorkspaceID != guard.Workspace {
		return errors.New("WORKSPACE_REVISION_CHANGED")
	}
	return nil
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

func jsonObject(value any) (map[string]any, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var result map[string]any
	err = contracts.DecodeJSON(raw, &result)
	return result, err
}
