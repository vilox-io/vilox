package orchestrator

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"encoding/base64"
	"encoding/json"
	"errors"
)

// Policy is reloaded, including Keychain access, at each sensitive boundary.
// The read-only document guard makes a policy change during that work conflict
// with persistence instead of committing bytes under an older policy.
func (o *Orchestrator) privacyBoundary(ctx context.Context, workspace string) (*privacy.Context, store.Doc, error) {
	var current contracts.Workspace
	revision, err := o.Store.Get(ctx, "workspace", workspace, &current)
	if err != nil || current.WorkspaceID != workspace || o.Evidence == nil {
		return nil, store.Doc{}, errors.New("WORKSPACE_PRIVACY_CONTEXT_UNAVAILABLE")
	}
	pc, err := o.Evidence.PrivacyContext(ctx, workspace)
	return pc, store.Doc{Kind: "workspace", ID: workspace, Workspace: workspace, Expected: &revision, ReadOnly: true}, err
}

func (o *Orchestrator) checkPrivacyRevision(ctx context.Context, guard store.Doc) error {
	var current contracts.Workspace
	revision, err := o.Store.Get(ctx, "workspace", guard.ID, &current)
	if err != nil {
		return err
	}
	if guard.Expected == nil || revision != *guard.Expected || current.WorkspaceID != guard.Workspace {
		return errors.New("WORKSPACE_PRIVACY_POLICY_CHANGED")
	}
	return nil
}

func (o *Orchestrator) protectedValue(ctx context.Context, workspace string, value any) (any, error) {
	pc, guard, err := o.privacyBoundary(ctx, workspace)
	if err != nil {
		return nil, err
	}
	view := pc.RedactValue(value)
	if err = o.checkPrivacyRevision(ctx, guard); err != nil {
		return nil, err
	}
	return view, nil
}

func privacyAudit(workspace, event, subject string, data any) store.Doc {
	return store.Doc{Kind: "audit", ID: store.ID("audit"), Workspace: workspace, Value: map[string]any{"event": event, "subject": subject, "at": store.Now(), "data": data}}
}

// A report view is derived from the verified sealed bytes. Redacting only the
// outer map would leave the original plaintext recoverable from its base64.
// No sealed report, attempt or verdict is rewritten to create this view.
func protectedReport(pc *privacy.Context, workspace, runID string, report map[string]any) (map[string]any, error) {
	encoded, _ := report["sealedPayloadBase64"].(string)
	expected, _ := report["manifestHash"].(string)
	payload, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || expected == "" || privacy.Hash(payload) != expected {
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
	view := pc.RedactReport(value)
	redacted, err := json.Marshal(view)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(redacted, payload) {
		if source, _ := value["sourceManifestHash"].(string); source != "" {
			view["sourceManifestHash"] = source
		} else {
			view["sourceManifestHash"] = expected
		}
		redacted, err = json.Marshal(view)
		if err != nil {
			return nil, err
		}
	}
	view["manifestHash"] = privacy.Hash(redacted)
	view["sealedPayloadBase64"] = base64.StdEncoding.EncodeToString(redacted)
	return view, nil
}
