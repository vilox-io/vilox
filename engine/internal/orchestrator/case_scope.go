package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
)

func (o *Orchestrator) caseWorkspace(ctx context.Context, workspace, id string) error {
	var draft struct{ WorkspaceID string }
	if _, err := o.Store.Get(ctx, "case_draft", id, &draft); err == nil {
		if draft.WorkspaceID != workspace {
			return errors.New("FORBIDDEN")
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	versions, err := o.Store.List(ctx, "case_version", "")
	if err != nil {
		return err
	}
	for _, raw := range versions {
		var version contracts.CaseVersion
		if err = json.Unmarshal(raw, &version); err != nil {
			return err
		}
		if version.CaseID == id && version.WorkspaceID != workspace {
			return errors.New("FORBIDDEN")
		}
	}
	return nil
}
