package evidence

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"sort"
	"time"
)

// RawExportPlan is a short-lived, single-use exception for explicitly named
// objects. Possession of its ID does not replace the API's human/raw authority.
type RawExportPlan struct {
	PlanID            string                   `json:"planId"`
	WorkspaceID       string                   `json:"workspaceId"`
	RunID             string                   `json:"runId"`
	Actor             string                   `json:"actor"`
	Objects           []contracts.EvidenceItem `json:"objects"`
	PolicyFingerprint string                   `json:"policyFingerprint"`
	ExpiresAt         string                   `json:"expiresAt"`
	State             string                   `json:"state"`
}

func (s *Store) PlanRawExport(ctx context.Context, workspace, runID, actor string, ids []string, report any) (RawExportPlan, error) {
	var plan RawExportPlan
	if len(ids) == 0 || len(ids) > 64 || actor == "" {
		return plan, errors.New("RAW_EXPORT_OBJECTS_REQUIRED")
	}
	pc, revision, err := s.preparePrivacy(ctx, workspace)
	if err != nil {
		return plan, err
	}
	body, err := s.exportReport(report, pc)
	if err != nil {
		return plan, err
	}
	var view any
	if err = json.Unmarshal(body, &view); err != nil {
		return plan, err
	}
	refs := map[string]bool{}
	findRefs(view, refs)
	plan = RawExportPlan{PlanID: store.ID("raw_export"), WorkspaceID: workspace, RunID: runID, Actor: actor, Objects: []contracts.EvidenceItem{}, PolicyFingerprint: pc.Fingerprint(), ExpiresAt: time.Now().Add(5 * time.Minute).UTC().Format(time.RFC3339Nano), State: "planned"}
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] || !refs[id] {
			return RawExportPlan{}, errors.New("RAW_EXPORT_OBJECT_NOT_IN_REPORT")
		}
		seen[id] = true
		var item contracts.EvidenceItem
		if _, err = s.DB.Get(ctx, "evidence", id, &item); err != nil {
			return RawExportPlan{}, err
		}
		if item.WorkspaceID != workspace || !item.Sensitive || !item.Encrypted || item.Availability != "available" {
			return RawExportPlan{}, errors.New("RAW_EXPORT_OBJECT_UNAVAILABLE")
		}
		plan.Objects = append(plan.Objects, item)
	}
	sort.Slice(plan.Objects, func(i, j int) bool { return plan.Objects[i].EvidenceID < plan.Objects[j].EvidenceID })
	current, currentRevision, err := s.preparePrivacy(ctx, workspace)
	if err != nil {
		return RawExportPlan{}, err
	}
	if currentRevision != revision || current.Fingerprint() != plan.PolicyFingerprint {
		return RawExportPlan{}, errors.New("EXPORT_PRIVACY_POLICY_CHANGED")
	}
	err = s.DB.Batch(ctx, []store.Doc{{Kind: "workspace", ID: workspace, Workspace: workspace, Expected: &revision, ReadOnly: true}, {Kind: "raw_export_plan", ID: plan.PlanID, Workspace: workspace, Value: plan, CreateOnly: true}}, "report.raw_export_planned", runID, map[string]any{"planId": plan.PlanID, "actor": actor, "evidenceIds": rawExportIDs(plan)})
	return plan, err
}

func rawExportIDs(plan RawExportPlan) []string {
	ids := make([]string, 0, len(plan.Objects))
	for _, item := range plan.Objects {
		ids = append(ids, item.EvidenceID)
	}
	return ids
}

func (s *Store) claimRawExport(ctx context.Context, workspace, runID, actor, id, fingerprint string, refs map[string]bool) (RawExportPlan, error) {
	var plan RawExportPlan
	revision, err := s.DB.Get(ctx, "raw_export_plan", id, &plan)
	if err != nil {
		return plan, errors.New("RAW_EXPORT_CONFIRMATION_REQUIRED")
	}
	expires, parseErr := time.Parse(time.RFC3339Nano, plan.ExpiresAt)
	if plan.WorkspaceID != workspace || plan.RunID != runID || plan.Actor != actor || plan.State != "planned" || parseErr != nil || !time.Now().Before(expires) || plan.PolicyFingerprint != fingerprint || len(plan.Objects) == 0 {
		return plan, errors.New("RAW_EXPORT_CONFIRMATION_INVALID")
	}
	docs := []store.Doc{}
	for _, expected := range plan.Objects {
		var item contracts.EvidenceItem
		itemRevision, err := s.DB.Get(ctx, "evidence", expected.EvidenceID, &item)
		if err != nil || !refs[item.EvidenceID] || item.WorkspaceID != workspace || item.Hash != expected.Hash || item.Size != expected.Size || item.Kind != expected.Kind || !item.Sensitive || !item.Encrypted || item.Availability != "available" {
			return plan, errors.New("RAW_EXPORT_OBJECT_CHANGED")
		}
		docs = append(docs, store.Doc{Kind: "evidence", ID: item.EvidenceID, Workspace: workspace, Expected: &itemRevision, ReadOnly: true})
	}
	pc, wsRevision, err := s.preparePrivacy(ctx, workspace)
	if err != nil {
		return plan, err
	}
	if pc.Fingerprint() != fingerprint {
		return plan, errors.New("EXPORT_PRIVACY_POLICY_CHANGED")
	}
	plan.State = "consumed"
	docs = append(docs, store.Doc{Kind: "workspace", ID: workspace, Workspace: workspace, Expected: &wsRevision, ReadOnly: true}, store.Doc{Kind: "raw_export_plan", ID: id, Workspace: workspace, Expected: &revision, Value: plan})
	err = s.DB.Batch(ctx, docs, "report.raw_export_confirmed", runID, map[string]any{"planId": id, "actor": actor, "evidenceIds": rawExportIDs(plan)})
	return plan, err
}
