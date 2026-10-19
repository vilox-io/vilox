package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
)

// Called only at host startup after acquiring the UID singleton: old TCP listeners and Go handlers no longer exist.
// Remote business effects and missing capture buffers are not declared settled by this local transport proof.
func (n *Netplane) Recover(ctx context.Context) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.listeners) != 0 {
		return errors.New("NETWORK_RECOVERY_REQUIRES_STARTUP")
	}
	rows, err := n.DB.List(ctx, "network_session", "")
	if err != nil {
		return err
	}
	for _, raw := range rows {
		var session Session
		if err = json.Unmarshal(raw, &session); err != nil {
			return err
		}
		if session.State == "ended" {
			continue
		}
		session.State = "paused"
		docs := []store.Doc{{Kind: "network_session", ID: session.SessionID, Workspace: session.WorkspaceID, Value: session}}
		bindings, err := n.DB.List(ctx, "binding", session.WorkspaceID)
		if err != nil {
			return err
		}
		for _, raw := range bindings {
			var binding contracts.Binding
			if err = json.Unmarshal(raw, &binding); err != nil {
				return err
			}
			if binding.DeviceID != session.DeviceID || binding.State == "sealed" {
				continue
			}
			binding.State = "sealed"
			binding.Ready = false
			binding.ClosedAt = store.Now()
			docs = append(docs, store.Doc{Kind: "binding", ID: binding.BindingID, Workspace: session.WorkspaceID, Value: binding})
			resource := lifecycle.BindingResource(binding)
			resource.Status = "closed"
			resource.ProofRef = "host-restarted-transport-closed:" + binding.BindingID
			docs = append(docs, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: session.WorkspaceID, Value: resource})
		}
		if err = n.DB.Batch(ctx, docs, "network.host_interrupted", session.SessionID, map[string]any{"captureMayBeIncomplete": true, "manualResumeRequired": true}); err != nil {
			return err
		}
	}
	return nil
}
