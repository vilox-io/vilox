package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"dev.vilox/engine/internal/runtimecontrol"
	"dev.vilox/engine/internal/store"
)

const transportDiscardBoundary = "Discard only the reviewed invalid network_binding_source document. This is local history discard, not source retirement or successful settlement of an unknown external effect. All other documents, events, requests, input_generation, evidence, files, runtime logs and stopped-instance ownership remain unchanged. The existing source DELETE trigger advances only this workspace's evidence_reference_revision."

type transportDiscardPlan struct {
	Operation         string                            `json:"operation"`
	RuntimeRoot       string                            `json:"runtimeRoot"`
	StoppedRuntimeID  string                            `json:"stoppedRuntimeId"`
	StoppedShutdownID string                            `json:"stoppedShutdownId"`
	InstanceSHA256    string                            `json:"instanceSha256"`
	Inventory         store.OfflineTransportDiscardPlan `json:"inventory"`
	DiscardBoundary   string                            `json:"discardBoundary"`
}

// run has already acquired bootstrap, engine and Singleton locks and verified
// this state root's formal normal-stop receipt. No global-reset action follows.
func runTransportDiscard(ctx context.Context, root, runtimeRoot string, stopped runtimecontrol.Instance, instanceRaw []byte, target store.OfflineTransportDiscardTarget, planPath, applyPath, receipt string) error {
	inventory, err := store.PlanOfflineTransportDiscard(ctx, root, target)
	if err != nil {
		return err
	}
	if inventory.StoreID != stopped.StoreID {
		return errors.New("stopped instance store identity mismatch")
	}
	p := transportDiscardPlan{store.OfflineTransportDiscardScope, runtimeRoot, stopped.RuntimeID, stopped.ShutdownID, digest(instanceRaw), inventory, transportDiscardBoundary}
	if planPath != "" {
		if err = writeNew(planPath, p); err != nil {
			return err
		}
		fmt.Printf("single-source discard plan written; document=%s revision=%d anchors=%d\n", target.DocumentID, target.Revision, len(inventory.Anchors))
		return nil
	}
	raw, err := os.ReadFile(applyPath)
	if err != nil {
		return err
	}
	var approved transportDiscardPlan
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&approved) != nil || decoder.Decode(new(any)) != io.EOF {
		return errors.New("OFFLINE_TRANSPORT_DISCARD_APPROVED_PLAN_INVALID")
	}
	a, _ := json.Marshal(p)
	b, _ := json.Marshal(approved)
	if !bytes.Equal(a, b) {
		return errors.New("reviewed single-source discard plan no longer matches current stopped state")
	}
	if _, err = os.Lstat(receipt + ".completed.json"); !os.IsNotExist(err) {
		return errors.New("completed result receipt must not exist")
	}
	started := map[string]any{"state": "started", "scope": p.Operation, "planSha256": digest(raw), "discardBoundary": transportDiscardBoundary, "target": target, "proofRefs": inventory.ProofRefs, "evidenceReferenceRevisionBefore": inventory.EvidenceReferenceRevision, "evidenceReferenceRevisionAfter": inventory.EvidenceReferenceRevision + 1}
	if err = writeNew(receipt, started); err != nil {
		return err
	}
	if err = store.ApplyOfflineTransportDiscard(ctx, inventory); err != nil {
		return err
	}
	// Do not clear stopped.PendingResources or remove engine.log. Unrelated
	// remote owners and the original shutdown inventory retain their authority.
	completed := map[string]any{"state": "completed", "scope": p.Operation, "planSha256": digest(raw), "discardBoundary": transportDiscardBoundary, "discarded": target, "proofRefs": inventory.ProofRefs, "evidenceReferenceRevisionBefore": inventory.EvidenceReferenceRevision, "evidenceReferenceRevisionAfter": inventory.EvidenceReferenceRevision + 1, "sourceRetirementPerformed": false}
	return writeNew(receipt+".completed.json", completed)
}
