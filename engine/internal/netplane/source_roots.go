package netplane

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func captureRootSourceID(captureID, generation string) string {
	return captureID + ":" + generation
}

func captureRootSourceDoc(s Session, b contracts.Binding, captureID, generation string, kind store.NetworkSourceKind) store.Doc {
	row := store.NetworkBindingSource{
		WorkspaceID: s.WorkspaceID, BindingID: b.BindingID, SessionID: s.SessionID, DeviceID: s.DeviceID,
		RulesGeneration: b.Revision, OwnerScope: b.OwnerScope, OwnerID: b.OwnerID, AttemptID: b.AttemptID,
		SourceID: captureRootSourceID(captureID, generation), SourceBindingID: b.BindingID,
		SourceRulesGeneration: b.Revision, SourceGeneration: generation, GrantHash: captureHash(sourceGrant(s, b)),
		SourceKind: kind, CaptureID: captureID, State: "active",
	}
	return store.Doc{Kind: "network_binding_source", ID: store.NetworkBindingSourceID(row.WorkspaceID, row.BindingID, row.SourceID), Workspace: s.WorkspaceID, Value: row, CreateOnly: true}
}

func (n *Netplane) retireCaptureRootDocs(ctx context.Context, workspace, captureID, generation string) ([]store.Doc, error) {
	rows, err := n.DB.NetworkSourceBindings(ctx, workspace, captureRootSourceID(captureID, generation))
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, errors.New("NETWORK_SOURCE_ROOT_MISSING")
	}
	docs := []store.Doc{}
	for _, row := range rows {
		if row.State != "active" {
			continue
		}
		if row.CaptureID != captureID || row.SourceGeneration != generation || row.TunnelID != "" || row.NativeConnectionID != "" {
			return nil, errors.New("NETWORK_SOURCE_ROOT_OWNER_CHANGED")
		}
		id := store.NetworkBindingSourceID(workspace, row.BindingID, row.SourceID)
		var original store.NetworkBindingSource
		revision, err := n.DB.GetInWorkspace(ctx, "network_binding_source", id, workspace, &original)
		if err != nil || original != row {
			return nil, errors.Join(err, errors.New("NETWORK_SOURCE_ROOT_CHANGED"))
		}
		row.State, row.RetiredAt = "retired", store.Now()
		docs = append(docs, store.Doc{Kind: "network_binding_source", ID: id, Workspace: workspace, Value: row, Expected: &revision})
	}
	return docs, nil
}
