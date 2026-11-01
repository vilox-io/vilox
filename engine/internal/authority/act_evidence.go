package authority

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/store"
)

type actEvidenceRecord struct {
	InputID      string   `json:"inputId"`
	HoldID       string   `json:"holdId"`
	DeviceID     string   `json:"deviceId"`
	SessionID    string   `json:"sessionId"`
	EvidenceRefs []string `json:"evidenceRefs"`
}

func (a *Authority) actEvidenceRefs(ctx context.Context, workspace, id string) ([]string, error) {
	var record actEvidenceRecord
	_, err := a.Store.GetInWorkspace(ctx, "input_act_evidence", id, workspace, &record)
	if errors.Is(err, store.ErrNotFound) {
		return []string{}, nil
	}
	return record.EvidenceRefs, err
}

// Captures are evidence of this action, never a complete host Observation or
// fresh input authority. Their bytes and real device provenance stay separate
// from the independently settled input effect.
func (a *Authority) retainActEvidence(ctx context.Context, workspace string, input contracts.NativeInput, device contracts.Device, result contracts.NativeActResult) ([]string, func(), error) {
	releases := []func(){}
	release := func() {
		for _, done := range releases {
			done()
		}
	}
	var existing actEvidenceRecord
	if _, err := a.Store.GetInWorkspace(ctx, "input_act_evidence", input.InputID, workspace, &existing); err == nil {
		if existing.SessionID != input.SessionID || existing.DeviceID != input.DeviceID || existing.HoldID != input.HoldID {
			return nil, release, errors.New("ACT_EVIDENCE_IDENTITY_CHANGED")
		}
		for _, ref := range existing.EvidenceRefs {
			var item contracts.EvidenceItem
			if _, err := a.Store.GetInWorkspace(ctx, "evidence", ref, workspace, &item); err != nil {
				return nil, release, err
			}
			if item.AfterInput != input.InputID || item.CaptureSeq != result.After.CaptureSeq || item.AppContext != result.After.AppContext {
				return nil, release, errors.New("ACT_EVIDENCE_IDENTITY_CHANGED")
			}
			if item.Availability != "available" {
				return nil, release, errors.New("ACT_EVIDENCE_UNAVAILABLE")
			}
		}
		return existing.EvidenceRefs, release, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, release, err
	}
	after := result.After
	if after.Screenshot == "" && after.TreeDiff == nil && after.CaptureSeq == "" {
		return []string{}, release, nil
	}
	var params struct {
		App     string `json:"app"`
		Capture string `json:"capture"`
	}
	raw, _ := json.Marshal(input.Payload)
	if json.Unmarshal(raw, &params) != nil || after.AppContext != params.App || after.CaptureSeq == "" {
		return nil, release, errors.New("ACT_CAPTURE_IDENTITY_INVALID")
	}
	if params.Capture == "afterScreenshot" && after.Screenshot == "" || params.Capture == "afterTreeDiff" && after.TreeDiff == nil {
		return nil, release, errors.New("ACT_CAPTURE_BYTES_MISSING")
	}
	refs := []string{}
	if after.Screenshot != "" {
		body, err := base64.StdEncoding.DecodeString(after.Screenshot)
		if err != nil {
			return nil, release, err
		}
		item, done, err := a.Evidence.PutCapturedPinned(ctx, workspace, "screenshot", &evidence.Capture{Screenshot: body, Platform: device.Platform, AppContext: after.AppContext, CaptureSeq: after.CaptureSeq})
		if err != nil {
			release()
			return nil, func() {}, err
		}
		releases = append(releases, done)
		refs = append(refs, item.EvidenceID)
	}
	if after.TreeDiff != nil {
		body, err := json.Marshal(map[string]any{"actionId": result.ActionID, "sessionId": result.SessionID, "captureSeq": after.CaptureSeq, "appContext": after.AppContext, "truncated": after.TreeDiffTruncated, "changes": after.TreeDiff})
		if err != nil {
			release()
			return nil, func() {}, err
		}
		item, done, err := a.Evidence.PutPinned(ctx, workspace, "act_tree_diff", body)
		if err != nil {
			release()
			return nil, func() {}, err
		}
		releases = append(releases, done)
		refs = append(refs, item.EvidenceID)
	}
	record := actEvidenceRecord{InputID: input.InputID, HoldID: input.HoldID, DeviceID: input.DeviceID, SessionID: input.SessionID, EvidenceRefs: refs}
	gate := &a.Store.EvidenceState().Gate
	gate.Lock()
	docs := []store.Doc{{Kind: "input_act_evidence", ID: input.InputID, Workspace: workspace, Value: record, CreateOnly: true}}
	var err error
	for _, ref := range refs {
		var item contracts.EvidenceItem
		var revision int64
		revision, err = a.Store.GetInWorkspace(ctx, "evidence", ref, workspace, &item)
		if err != nil {
			break
		}
		item.CaptureSeq, item.AppContext, item.AfterInput = after.CaptureSeq, after.AppContext, input.InputID
		if item.Kind == "act_tree_diff" {
			item.Truncated = after.TreeDiffTruncated
		}
		docs = append(docs, store.Doc{Kind: "evidence", ID: ref, Workspace: workspace, Value: item, Expected: &revision})
	}
	if err == nil {
		err = a.Store.BatchEvidence(ctx, docs, "input.evidence_ready", input.InputID, nil, store.EvidenceGuard{Workspace: workspace})
	}
	gate.Unlock()
	if err != nil {
		release()
		return nil, func() {}, err
	}
	return refs, release, nil
}
