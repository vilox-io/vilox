package webview

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"strings"
)

// ForwardClosureVerifier reads the platform's complete host-side inventory.
// It never creates/removes a route or sends commands to a replacement device.
type ForwardClosureVerifier interface {
	ConfirmForwardAbsent(context.Context, map[string]any) (string, error)
}

// RecoverOwner runs only at Engine startup, after the exclusive host lock and
// author revocation. The prior host's local protocol producers have exited;
// their persistent forwarding rules still need independent platform proof.
// Historical attempts and native input results are never modified here.
func (m *Manager) RecoverOwner(ctx context.Context, workspace, owner string) error {
	rows, err := m.db.ListOwned(ctx, "closure", workspace, owner)
	if err != nil {
		return err
	}
	resources := []contracts.ResourceClosure{}
	for _, raw := range rows {
		var resource contracts.ResourceClosure
		if err := json.Unmarshal(raw, &resource); err != nil {
			return err
		}
		if strings.HasPrefix(resource.Kind, "webview_") {
			resources = append(resources, resource)
		}
	}
	docs := []store.Doc{}
	for index, resource := range resources {
		if resource.Kind != "webview_forward" || resource.Status == "closed" {
			continue
		}
		platform, _ := resource.Metadata["platform"].(string)
		verifier, ok := m.adapters[platform].(ForwardClosureVerifier)
		if !ok {
			continue
		}
		proof, err := verifier.ConfirmForwardAbsent(ctx, resource.Metadata)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			resource.Status, resource.ProofRef, resource.Reason = "unresolved", "", err.Error()
		} else {
			if proof == "" {
				return errors.New("WEBVIEW_CLOSURE_PROOF_REQUIRED")
			}
			resource.Status, resource.ProofRef, resource.Reason = "closed", proof, ""
		}
		resources[index] = resource
		docs = append(docs, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: workspace, Value: resource})
	}
	type group struct{ device, attempt string }
	key := func(resource contracts.ResourceClosure) group {
		attempt, _ := resource.Metadata["attemptId"].(string)
		return group{resource.DeviceID, attempt}
	}
	blocked := map[group]bool{}
	for _, resource := range resources {
		if resource.Kind != "webview_browser" && (resource.Status != "closed" || resource.ProofRef == "") {
			blocked[key(resource)] = true
		}
	}
	for _, resource := range resources {
		if resource.Kind != "webview_browser" || resource.Status == "closed" {
			continue
		}
		if !blocked[key(resource)] {
			resource.Status, resource.ProofRef, resource.Reason = "closed", "host-restart-webview-producers-closed", "prior local host exited; platform forwarding resources independently confirmed closed"
			docs = append(docs, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: workspace, Value: resource})
		}
	}
	if len(docs) == 0 {
		return nil
	}
	return m.db.Batch(ctx, docs, "webview.sources_recovered", owner, map[string]any{"remoteEffectsUnchanged": true})
}
