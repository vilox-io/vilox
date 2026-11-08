package api

import (
	"context"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/baselineasset"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/store"
)

func (s *Server) baselineAssetOperation(ctx context.Context, principal authz.Principal, request contracts.APIRequest) (any, error) {
	workspace, name := request.WorkspaceID, str(request.Params, "name")
	if request.Method == "baseline.export" {
		var raw json.RawMessage
		if _, err := s.Store.GetInWorkspace(ctx, "baseline", workspace+":"+name, workspace, &raw); err != nil {
			return nil, err
		}
		var value any
		if err := contracts.DecodeJSON(raw, &value); err != nil || contracts.Validate("BaselineRecord", value) != nil {
			return nil, errors.New("BASELINE_RECORD_INVALID")
		}
		var record contracts.BaselineRecord
		if err := contracts.DecodeJSON(raw, &record); err != nil || record.WorkspaceID != workspace || record.Name != name {
			return nil, errors.New("BASELINE_RECORD_INVALID")
		}
		data, item, release, err := s.Evidence.ReadOwned(ctx, record.EvidenceID, workspace)
		if err != nil {
			return nil, err
		}
		if item.Kind != "screenshot" || item.Hash != record.Hash {
			release()
			return nil, errors.New("BASELINE_RECORD_INVALID")
		}
		contextBytes, err := json.Marshal(request.Params["declaredContext"])
		if err != nil {
			release()
			return nil, err
		}
		var declared contracts.BaselineContext
		if err = contracts.DecodeJSON(contextBytes, &declared); err != nil {
			release()
			return nil, err
		}
		// Re-export uses this local approval and the caller's current explicit
		// declarations. Earlier imported provenance remains on the local record.
		approval := contracts.BaselineApproval{BaselineID: record.BaselineID, WorkspaceID: record.WorkspaceID, Name: record.Name, EvidenceID: record.EvidenceID, Hash: record.Hash, AcceptedBy: record.AcceptedBy, AcceptedAt: record.AcceptedAt}
		source, err := baselineasset.FromEvidence(approval, item, declared, data)
		if err != nil {
			release()
			return nil, err
		}
		return ownedResponse{value: source, release: release}, nil
	}

	sourceBytes := []byte(str(request.Params, "source"))
	source, data, err := baselineasset.Decode(sourceBytes)
	if err != nil {
		return nil, err
	}
	// Public admission requires a human policy.admin principal. The remote
	// acceptedBy is retained as provenance and never becomes this approver.
	template := contracts.BaselineRecord{
		BaselineID: store.ID("baseline"), WorkspaceID: workspace, Name: name,
		AcceptedBy: principal.ID, AcceptedAt: store.Now(),
		ImportSource: contracts.BaselineImportSource{
			Sha256: digest.Hash(sourceBytes), ImportedApproval: source.ImportedApproval,
			DeclaredContext: source.DeclaredContext,
		},
	}
	baselineKey := workspace + ":" + name
	// Keep the complete original capture metadata available without Hub, while
	// frozen definitions retain only a source reference rather than its base64.
	writes := []evidence.StageWrite{{Kind: "screenshot", Body: data}, {Kind: "baseline_source", Body: sourceBytes}}
	items, release, err := s.Evidence.PutStagePinned(ctx, workspace, writes, func(items []contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
		record := template
		record.EvidenceID, record.Hash = items[0].EvidenceID, items[0].Hash
		record.ImportSource.EvidenceID = items[1].EvidenceID
		return []store.Doc{{Kind: "baseline", ID: baselineKey, Workspace: workspace, Value: record}}, []store.EventData{{Workspace: workspace, Kind: "baseline.updated", Subject: baselineKey}}, nil
	})
	if err != nil {
		return nil, err
	}
	// The same commit has already installed the durable retention reference.
	// Every rejected/cancelled stage releases its own reservation internally.
	defer release()
	record := template
	record.EvidenceID, record.Hash = items[0].EvidenceID, items[0].Hash
	record.ImportSource.EvidenceID = items[1].EvidenceID
	return record, nil
}
