package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
)

// PrepareDraft freezes the same definition used by the one-stage entry points,
// without selecting devices, granting network access or starting a run.
func (o *Orchestrator) PrepareDraft(ctx context.Context, workspace, caseID string, revision int64, kind, project string) (workersup.Definition, error) {
	collected, err := o.collectDraftDefinitionKind(ctx, workspace, caseID, revision, kind, project)
	return collected.definition, err
}

func (o *Orchestrator) collectDraftDefinitionKind(ctx context.Context, workspace, caseID string, revision int64, kind, project string) (collectedDraftDefinition, error) {
	return o.resolveDraftDefinition(ctx, workspace, caseID, revision, kind, project, "")
}

func (o *Orchestrator) startDraftDefinition(ctx context.Context, workspace, caseID string, revision int64, kind string, devices []string, sessions map[string]string, project, definitionHash string) (contracts.Run, error) {
	collected, err := o.resolveDraftDefinition(ctx, workspace, caseID, revision, kind, project, definitionHash)
	if err != nil {
		return contracts.Run{}, err
	}
	targets, err := o.selectedCoverageTargets(ctx, devices, kind == "qualification")
	if err != nil {
		return contracts.Run{}, err
	}
	return o.startRun(ctx, workspace, collected.definition.DefinitionHash, devices, kind, StartOptions{CoverageTargets: targets, NetworkSessions: sessions}, &runAdmission{draft: &collected})
}

// Both entry forms bind the complete saved draft. Supplying a hash loads its
// original frozen definition rather than collecting against today's project.
func (o *Orchestrator) resolveDraftDefinition(ctx context.Context, workspace, caseID string, expectedRevision int64, kind, project, definitionHash string) (collectedDraftDefinition, error) {
	if kind != "draft" && kind != "qualification" {
		return collectedDraftDefinition{}, errors.New("DRAFT_PREPARATION_KIND_INVALID")
	}
	draft, snapshot, revision, err := o.readCollectionDraft(ctx, workspace, caseID, expectedRevision)
	if err != nil {
		return collectedDraftDefinition{}, err
	}
	config, err := draftCollectionConfig(draft)
	if err != nil {
		return collectedDraftDefinition{}, err
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return collectedDraftDefinition{}, err
	}
	// Hash every draft field, including any root hash field. SnapshotHash is
	// reserved for the worker graph format and intentionally omits that field.
	preparation := map[string]any{"workspaceId": workspace, "caseId": caseID, "revision": revision, "snapshotHash": workersup.Hash(raw), "kind": kind, "project": project}
	config["draftPreparation"] = preparation
	if kind == "qualification" {
		config["qualification"] = map[string]any{"caseId": caseID, "revision": revision, "mode": "zero-model", "modelPolicy": "forbidden"}
	}
	var definition workersup.Definition
	if definitionHash == "" {
		definition, err = o.CollectSource(ctx, workspace, draft.Source, config, project)
		definitionHash = definition.DefinitionHash
	} else {
		_, err = o.Store.GetInWorkspace(ctx, "definition", definitionHash, workspace, &definition)
	}
	if err != nil {
		return collectedDraftDefinition{}, err
	}
	if err = validatePreparedDraftDefinition(definition, workspace, definitionHash, draft.Source, preparation, kind, project); err != nil {
		return collectedDraftDefinition{}, err
	}
	return collectedDraftDefinition{definition: definition, snapshot: snapshot,
		guard: store.Doc{Kind: "case_draft", ID: caseID, Workspace: workspace, Expected: &revision, ReadOnly: true}}, nil
}

func validatePreparedDraftDefinition(definition workersup.Definition, workspace, hash, source string, preparation map[string]any, kind, project string) error {
	if definition.DefinitionHash != hash || definition.WorkspaceID != workspace || workersup.DefinitionIdentity(workspace, definition.SnapshotHash, definition.Config["frozenInstallArtifacts"]) != hash {
		return errors.New("DEFINITION_ENVELOPE_MISMATCH")
	}
	raw, err := os.ReadFile(definition.SnapshotPath)
	if err != nil {
		return err
	}
	if workersup.Hash(raw) != definition.SnapshotHash {
		return errors.New("DEFINITION_MISMATCH")
	}
	snapshot, err := workersup.VerifySnapshot(raw)
	if err != nil {
		return err
	}
	// Supervisor.freezeArtifacts adds this envelope field after the worker
	// snapshot is frozen. Every other returned field must remain that snapshot.
	config := maps.Clone(definition.Config)
	delete(config, "frozenInstallArtifacts")
	if !sameVerificationSnapshot(config, snapshot.Config) || !sameVerificationSnapshot(definition.Manifest, snapshot.Manifest) {
		return errors.New("DEFINITION_ENVELOPE_MISMATCH")
	}
	if !sameVerificationSnapshot(snapshot.Config["draftPreparation"], preparation) {
		return errors.New("DRAFT_PREPARATION_MISMATCH")
	}
	authoring, ok := snapshot.Config["authoring"].(map[string]any)
	if !ok || authoring["kind"] != "typescript" || authoring["sourceHash"] != workersup.Hash([]byte(source)) {
		return errors.New("DRAFT_PREPARATION_SOURCE_MISMATCH")
	}
	selected, err := definitionProject(definition)
	if err != nil {
		return err
	}
	if project == "" && selected != nil || project != "" && (selected == nil || selected.Name != project) {
		return errors.New("PROJECT_SELECTION_MISMATCH")
	}
	if kind == "qualification" {
		policy, ok := snapshot.Config["qualification"].(map[string]any)
		if !ok || policy["caseId"] != preparation["caseId"] || !sameVerificationSnapshot(policy["revision"], preparation["revision"]) {
			return errors.New("DRAFT_PREPARATION_MISMATCH")
		}
		return validateQualificationDefinition(definition)
	}
	return nil
}
