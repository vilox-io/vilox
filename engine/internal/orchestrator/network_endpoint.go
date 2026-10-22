package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
	"time"
)

// Managed run endpoints name the frozen App as their native client. Closing a
// run therefore retires that App process once, without clearing its data. Pure
// capture and attempts that never requested net.proxy do not enter this path.
func (o *Orchestrator) retireNetworkClients(ctx context.Context, r contracts.Run, device string, hold contracts.Hold) error {
	endpoints, err := o.Net.RunEndpoints(ctx, r.WorkspaceID, r.RunID, device)
	if err != nil {
		return err
	}
	delivered := []contracts.NetworkAttemptEndpoint{}
	for _, e := range endpoints {
		if e.Delivered && e.RetirementStatus != "reclaimable" {
			delivered = append(delivered, e)
		}
	}
	if len(delivered) == 0 {
		return o.Net.ReclaimRunEndpoints(ctx, r.WorkspaceID, r.RunID, device, "")
	}
	first := delivered[0]
	for _, e := range delivered {
		if e.AppID == "" || e.AppID != first.AppID || e.DefinitionHash != first.DefinitionHash || e.ClientGeneration != hold.Epoch || e.State != "closed" {
			return errors.New("NETWORK_CLIENT_OWNER_UNCONFIRMED")
		}
	}
	resource := contracts.ResourceClosure{ResourceID: r.RunID + ":" + device + ":network_clients", Kind: "managed_network_client", OwnerScope: "run", OwnerID: r.RunID, DeviceID: device, Critical: true, RequiredForVerdict: true, Status: "pending"}
	var previous contracts.ResourceClosure
	revision, readErr := o.Store.GetInWorkspace(ctx, "closure", resource.ResourceID, r.WorkspaceID, &previous)
	if readErr != nil && !errors.Is(readErr, store.ErrNotFound) {
		return readErr
	}
	if readErr == nil {
		resource = previous
	}
	doc := store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: r.WorkspaceID, Value: resource, CreateOnly: readErr != nil}
	if readErr == nil {
		doc.Expected = &revision
	}
	if err := o.Store.Batch(ctx, []store.Doc{doc}, "network.client_retirement_planned", r.RunID, nil); err != nil {
		return err
	}
	finish := func(failure error) error {
		persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		resource.Status, resource.ProofRef, resource.Reason = "closed", "managed-network-clients-retired:"+r.RunID+":"+device, ""
		if failure != nil {
			resource.Status, resource.ProofRef, resource.Reason = "unresolved", "", failure.Error()
			failure = errors.Join(failure, o.Net.MarkClientRetirementUnresolved(persist, r.WorkspaceID, r.RunID, device))
		}
		return errors.Join(failure, o.Store.Put(persist, "closure", resource.ResourceID, r.WorkspaceID, resource))
	}
	for _, endpoint := range delivered {
		for _, kind := range []struct{ suffix, kind string }{{"worker", "worker_process"}, {"operations", "attempt_operations"}} {
			var closed contracts.ResourceClosure
			if _, err := o.Store.GetInWorkspace(ctx, "closure", endpoint.AttemptID+":"+kind.suffix, r.WorkspaceID, &closed); err != nil || closed.OwnerScope != "attempt" || closed.OwnerID != endpoint.AttemptID || closed.Kind != kind.kind || closed.DeviceID != device || closed.Status != "closed" || closed.ProofRef == "" {
				return finish(errors.New("NETWORK_CLIENT_PRODUCER_NOT_RETIRED"))
			}
		}
	}
	inputs, err := o.Authority.Inputs(ctx, r.RunID)
	if err != nil {
		return finish(err)
	}
	var latest contracts.NativeInput
	for _, input := range inputs {
		if input.DeviceID != device {
			continue
		}
		if input.Settlement == "unknown_in_flight" || input.Settlement == "unknown_maybe_dispatched" {
			return finish(errors.New("NETWORK_CLIENT_INPUT_UNCERTAIN"))
		}
		if input.Settlement != "not_sent" && input.Settlement != "rejected_before_effect" && input.CreatedAt > latest.CreatedAt {
			latest = input
		}
	}
	candidate := ""
	if payload, ok := latest.Payload.(map[string]any); ok && latest.Settlement == "settled_ok" && latest.Epoch == hold.Epoch && payload["app"] == first.AppID && (latest.Operation == "terminate" || latest.Operation == "reset" && payload["mode"] == "reinstall") {
		candidate = latest.InputID
	}
	if candidate == "" {
		candidate = store.ID("network_retire")
	}
	inputID, err := o.Net.ClaimRetirementInput(ctx, r.WorkspaceID, r.RunID, device, candidate)
	if err != nil {
		return finish(err)
	}
	var input contracts.NativeInput
	_, readErr = o.Store.GetInWorkspace(ctx, "input", inputID, r.WorkspaceID, &input)
	if errors.Is(readErr, store.ErrNotFound) {
		if first.RetirementStatus == "unresolved" {
			return finish(errors.New("NETWORK_CLIENT_RETIREMENT_REQUIRES_RECOVERY"))
		}
		// A pinned id that was already claimed by an earlier finalizer is safe to
		// dispatch only while it has no ledger entry; Authority writes before I/O.
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		input, err = o.Authority.Input(stop, r.WorkspaceID, hold.HoldID, "", inputID, "terminate", map[string]any{"app": first.AppID}, "")
		cancel()
	} else {
		err = readErr
	}
	if err != nil || input.Settlement != "settled_ok" {
		return finish(errors.Join(err, errors.New("NETWORK_CLIENT_TERMINATION_UNCONFIRMED")))
	}
	return finish(o.Net.ReclaimRunEndpoints(ctx, r.WorkspaceID, r.RunID, device, inputID))
}
