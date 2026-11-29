package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/store"
	"errors"
	"sort"
	"time"
)

// One frozen App is retired after its input producers have ended when it owns
// delivered proxy endpoints, route sources or an interrupted DOM command. A
// normal UI-only run leaves the App running. No data is cleared and no
// interrupted input is replayed.
func (o *Orchestrator) retireRunApp(ctx context.Context, r contracts.Run, device string, hold contracts.Hold) error {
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
	sources, err := o.Net.RunSourceClients(ctx, r.WorkspaceID, r.RunID, device)
	if err != nil {
		return err
	}
	ownedSources := []lifecycle.SourceClient{}
	for _, source := range sources {
		if source.RetirementStatus != "reclaimable" {
			ownedSources = append(ownedSources, source)
		}
	}
	inputs, err := o.Authority.Inputs(ctx, r.RunID)
	if err != nil {
		return err
	}
	web := []contracts.NativeInput{}
	app := ""
	for _, input := range inputs {
		if input.DeviceID != device || input.Settlement != "interrupted" || (input.Operation != "web.click" && input.Operation != "web.fill" && input.Operation != "web.scroll") {
			continue
		}
		payload, _ := input.Payload.(map[string]any)
		value, _ := payload["app"].(string)
		if value == "" || app != "" && app != value {
			return errors.New("APP_RETIREMENT_OWNER_UNCONFIRMED")
		}
		app = value
		web = append(web, input)
	}
	if len(delivered) == 0 && len(web) == 0 && len(ownedSources) == 0 {
		err := o.Net.ReclaimRunEndpoints(ctx, r.WorkspaceID, r.RunID, device, "")
		if len(sources) > 0 {
			err = errors.Join(err, o.Net.ReclaimSourceClients(ctx, r.WorkspaceID, r.RunID, device, ""))
		}
		return err
	}
	// Read the authoritative frozen definition rather than a caller's earlier
	// run snapshot. The holder identity stays pinned throughout finalization.
	if _, err := o.Store.GetInWorkspace(ctx, "run", r.RunID, r.WorkspaceID, &r); err != nil {
		return err
	}
	for _, e := range delivered {
		if e.AppID == "" || app != "" && e.AppID != app || e.DefinitionHash != r.DefinitionHash || e.ClientGeneration != hold.HoldID || e.State != "closed" {
			return errors.New("APP_RETIREMENT_OWNER_UNCONFIRMED")
		}
		app = e.AppID
	}
	for _, source := range ownedSources {
		if source.AppID == "" || app != "" && source.AppID != app || source.DefinitionHash != r.DefinitionHash || source.ClientGeneration != hold.HoldID || source.State != "closed" || source.ProofRef == "" {
			return errors.New("APP_RETIREMENT_OWNER_UNCONFIRMED")
		}
		app = source.AppID
	}
	current, err := o.Authority.Device(ctx, device)
	if err != nil {
		return err
	}
	boot, bootRetired, err := o.Authority.RetiredKernelBoot(ctx, r.WorkspaceID, r.RunID, current)
	if err != nil {
		return err
	}
	if bootRetired {
		if current.HoldID != hold.HoldID || current.ActiveInputID != "" || len(web) != 0 || len(ownedSources) != 0 {
			return errors.New("APP_RETIREMENT_OWNER_UNCONFIRMED")
		}
		if err = o.Net.ReclaimRunEndpoints(ctx, r.WorkspaceID, r.RunID, device, ""); err != nil {
			return err
		}
		resource := contracts.ResourceClosure{ResourceID: lifecycle.AppRetirementResourceID(hold.HoldID), Kind: "managed_app_execution", OwnerScope: "run", OwnerID: r.RunID, DeviceID: device, Critical: true, RequiredForVerdict: true, Status: "closed", ProofRef: boot.ProofRef, Reason: "original App generation ended with its kernel boot; no terminate was sent to the new boot"}
		return o.Store.Put(ctx, "closure", resource.ResourceID, r.WorkspaceID, resource)
	}
	if current.HoldID != hold.HoldID || current.ActiveInputID != "" {
		return errors.New("APP_RETIREMENT_SESSION_NOT_READY")
	}
	plan := lifecycle.AppRetirement{WorkspaceID: r.WorkspaceID, RunID: r.RunID, DeviceID: device, HoldID: hold.HoldID, DefinitionHash: r.DefinitionHash, AppID: app, InputID: store.ID("app_retire")}
	for _, input := range web {
		plan.WebInputs = append(plan.WebInputs, input.InputID)
	}
	sort.Strings(plan.WebInputs)
	for _, source := range ownedSources {
		plan.SourceClients = append(plan.SourceClients, source.SourceID)
	}
	sort.Strings(plan.SourceClients)
	// Reuse an actual last termination only if no later admitted input could have
	// restarted the App. This also avoids an unnecessary SDK call in normal runs.
	state, err := o.Store.InputState(ctx, r.RunID, device)
	if err != nil {
		return err
	}
	var latest contracts.NativeInput
	for _, input := range inputs {
		if input.InputID == state.AfterInput {
			latest = input
			break
		}
	}
	payload, _ := latest.Payload.(map[string]any)
	if latest.Settlement == "settled_ok" && latest.HoldID == hold.HoldID && latest.SessionID == current.SessionID && latest.Operation == "terminate" && payload["app"] == app {
		plan.InputID = latest.InputID
	}
	var previous lifecycle.AppRetirement
	planRevision, readErr := o.Store.GetInWorkspace(ctx, "app_retirement", hold.HoldID, r.WorkspaceID, &previous)
	if readErr == nil {
		if previous.WorkspaceID != plan.WorkspaceID || previous.RunID != plan.RunID || previous.DeviceID != plan.DeviceID || previous.HoldID != plan.HoldID || previous.DefinitionHash != plan.DefinitionHash || previous.AppID != plan.AppID {
			return errors.New("APP_RETIREMENT_OWNER_UNCONFIRMED")
		}
		plan = previous
		var priorInput contracts.NativeInput
		inputRevision, inputErr := o.Store.GetInWorkspace(ctx, "input", plan.InputID, r.WorkspaceID, &priorInput)
		if inputErr == nil && contracts.NativeInputUnexecuted(priorInput) && priorInput.OwnerID == r.RunID && priorInput.DeviceID == device && priorInput.HoldID == hold.HoldID && priorInput.Operation == "terminate" {
			plan.InputID = store.ID("app_retire")
			// Persist the new admission identity before updating endpoint claims.
			// A crash between these steps resumes this same unsubmitted plan.
			if err := o.Store.Batch(ctx, []store.Doc{
				{Kind: "app_retirement", ID: hold.HoldID, Workspace: r.WorkspaceID, Value: plan, Expected: &planRevision},
				{Kind: "input", ID: priorInput.InputID, Workspace: r.WorkspaceID, Expected: &inputRevision, ReadOnly: true},
			}, "app.retirement_readmission_planned", r.RunID, map[string]any{"previousInputId": priorInput.InputID, "inputId": plan.InputID}); err != nil {
				return err
			}
		} else if inputErr != nil && !errors.Is(inputErr, store.ErrNotFound) {
			return inputErr
		}
	} else if !errors.Is(readErr, store.ErrNotFound) {
		return readErr
	}
	// Claiming network reservations pins the same single ledger input. The plan
	// is durable before native I/O and is never replaced after an unknown result.
	if len(delivered) > 0 {
		id, err := o.Net.ClaimRetirementInput(ctx, r.WorkspaceID, r.RunID, device, plan.InputID)
		if err != nil {
			return err
		}
		if readErr == nil && id != plan.InputID {
			return errors.New("APP_RETIREMENT_INPUT_CHANGED")
		}
		plan.InputID = id
	}
	if len(ownedSources) > 0 {
		id, err := o.Net.ClaimSourceRetirementInput(ctx, r.WorkspaceID, r.RunID, device, plan.InputID)
		if err != nil {
			return err
		}
		if id != plan.InputID && (readErr == nil || len(delivered) > 0) {
			return errors.New("APP_RETIREMENT_INPUT_CHANGED")
		}
		plan.InputID = id
	}
	if errors.Is(readErr, store.ErrNotFound) {
		if err := o.Store.Batch(ctx, []store.Doc{{Kind: "app_retirement", ID: hold.HoldID, Workspace: r.WorkspaceID, Value: plan, CreateOnly: true}}, "app.retirement_planned", r.RunID, nil); err != nil {
			return err
		}
	}
	resource := contracts.ResourceClosure{ResourceID: lifecycle.AppRetirementResourceID(hold.HoldID), Kind: "managed_app_execution", OwnerScope: "run", OwnerID: r.RunID, DeviceID: device, Critical: true, RequiredForVerdict: true, Status: "pending"}
	if err := o.Store.Put(ctx, "closure", resource.ResourceID, r.WorkspaceID, resource); err != nil {
		return err
	}
	finish := func(failure error) error {
		persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		resource.Status, resource.ProofRef = "closed", plan.InputID
		if failure != nil {
			resource.Status, resource.ProofRef, resource.Reason = "unresolved", "", failure.Error()
			failure = errors.Join(failure, o.Net.MarkClientRetirementUnresolved(persist, r.WorkspaceID, r.RunID, device))
			if len(sources) > 0 {
				failure = errors.Join(failure, o.Net.MarkSourceClientRetirementUnresolved(persist, r.WorkspaceID, r.RunID, device))
			}
		}
		return errors.Join(failure, o.Store.Put(persist, "closure", resource.ResourceID, r.WorkspaceID, resource))
	}
	// Producer proofs are required even when the pinned termination already has
	// a terminal ledger entry from an earlier finalizer.
	attempts := map[string]bool{}
	for _, endpoint := range delivered {
		attempts[endpoint.AttemptID] = true
	}
	for _, input := range web {
		attempts[input.AttemptID] = true
	}
	for _, source := range ownedSources {
		attempts[source.AttemptID] = true
	}
	for attempt := range attempts {
		for _, kind := range []struct{ suffix, kind string }{{"worker", "worker_context"}, {"operations", "attempt_operations"}} {
			var closed contracts.ResourceClosure
			if _, err := o.Store.GetInWorkspace(ctx, "closure", attempt+":"+kind.suffix, r.WorkspaceID, &closed); err != nil || closed.OwnerScope != "attempt" || closed.OwnerID != attempt || closed.Kind != kind.kind || closed.DeviceID != device || closed.Status != "closed" || closed.ProofRef == "" {
				return finish(errors.New("APP_RETIREMENT_PRODUCER_NOT_RETIRED"))
			}
		}
	}
	var input contracts.NativeInput
	_, readErr = o.Store.GetInWorkspace(ctx, "input", plan.InputID, r.WorkspaceID, &input)
	if errors.Is(readErr, store.ErrNotFound) {
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		input, err = o.Authority.RetireRunApp(stop, r.WorkspaceID, hold.HoldID, plan.InputID, app)
		cancel()
	} else if readErr == nil && input.Settlement == "interrupted" && input.Operation == "terminate" {
		// A prior finalizer's terminate was interrupted when its executor died.
		// The ledger input exists but is not terminal; RetireRunApp first proves
		// the end state through the platform's independent process inventory
		// (reconciliation) before considering any platform-manager redispatch.
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		input, err = o.Authority.RetireRunApp(stop, r.WorkspaceID, hold.HoldID, plan.InputID, app)
		cancel()
	} else {
		err = readErr
	}
	if err != nil || input.Settlement != "settled_ok" {
		return finish(errors.Join(err, errors.New("APP_RETIREMENT_TERMINATION_UNCONFIRMED")))
	}
	reclaimErr := o.Net.ReclaimRunEndpoints(ctx, r.WorkspaceID, r.RunID, device, input.InputID)
	if len(sources) > 0 {
		reclaimErr = errors.Join(reclaimErr, o.Net.ReclaimSourceClients(ctx, r.WorkspaceID, r.RunID, device, input.InputID))
	}
	return finish(reclaimErr)
}
