package orchestrator

import (
	"context"
	"testing"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
)

func TestAttemptNetworkFactsKeepAuthorityAndEvidenceProvenance(t *testing.T) {
	base, run, hold, session, _ := managedNetworkFixture(t, nil)
	o := New(base.Store, base.Authority, authz.New(base.Store), base.Authority.Evidence, base.Net, nil)
	ctx := context.Background()
	run.DefinitionHash = "definition"
	if err := o.Store.Put(ctx, "run", run.RunID, "w", run); err != nil {
		t.Fatal(err)
	}
	if err := o.Store.Put(ctx, "definition", run.DefinitionHash, "w", map[string]any{"workspaceId": "w", "config": map[string]any{"workspaceSnapshot": map[string]any{"apps": map[string]any{"android": "dev.vilox.fixture"}}}}); err != nil {
		t.Fatal(err)
	}
	binding, err := o.Net.ActivateRun(ctx, "w", hold.DeviceID, run.RunID, session.SessionID, "facts-attempt", contracts.NetworkEndpointClient{AppID: "dev.vilox.fixture", DefinitionHash: run.DefinitionHash, ClientGeneration: hold.HoldID}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	a := contracts.Attempt{AttemptID: "facts-attempt", RunID: run.RunID, DefinitionHash: run.DefinitionHash, DeviceID: hold.DeviceID, HoldID: hold.HoldID, EpochAtStart: hold.Epoch, BindingID: binding.BindingID, Lifecycle: "running"}
	if err = o.Store.Put(ctx, "attempt", a.AttemptID, "w", a); err != nil {
		t.Fatal(err)
	}
	principal := authz.Principal{Kind: "worker", AttemptID: a.AttemptID, Scopes: []string{"attempt"}, Workspaces: []string{"w"}}
	value, err := o.Op(ctx, principal, "w", a.AttemptID, "net.flows", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if err = contracts.Validate("NetworkFlowsReadResult", value); err != nil {
		t.Fatal(err)
	}
	result := value.(map[string]any)
	facts := result["facts"].(contracts.NetworkFlowFacts)
	if facts.BindingID != binding.BindingID || len(facts.Flows) != 0 {
		t.Fatal("facts did not use actual attempt binding", facts)
	}
	var after contracts.Attempt
	if _, err = o.Store.Get(ctx, "attempt", a.AttemptID, &after); err != nil || !contains(after.EvidenceRefs, result["evidenceId"].(string)) || len(after.Checks) != 0 {
		t.Fatal("read snapshot missing or relabeled as an oracle", after, err)
	}
	wrong := principal
	wrong.AttemptID = "another-attempt"
	if _, err = o.Op(ctx, wrong, "w", a.AttemptID, "net.flows", map[string]any{}); err == nil || err.Error() != "FORBIDDEN" {
		t.Fatal("cross-attempt delegation accepted", err)
	}
	run.CancelRequested = true
	if err = o.Store.Put(ctx, "run", run.RunID, "w", run); err != nil {
		t.Fatal(err)
	}
	if _, err = o.Op(ctx, principal, "w", a.AttemptID, "net.flows", map[string]any{}); err == nil || err.Error() != "ATTEMPT_CANCELLED" {
		t.Fatal("cancelled worker admitted new reads", err)
	}
}
