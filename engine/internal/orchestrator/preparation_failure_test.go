package orchestrator

import (
	"context"
	"encoding/json"
	"testing"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/workersup"
)

func TestPreparationFailureRetainsActualStageAndCauseWithoutAuthorOrInput(t *testing.T) {
	for _, scenario := range []struct{ name, scope, session, stage, cause string }{
		{"admission", "capture", "", "network.admission", "REQUIRED_NETWORK_BINDING_NOT_CONFIGURED"},
		{"rules", "missing", "original", "network.rules", "FROZEN_MOCK_SCOPE_MISSING"},
		{"activation", "capture", "not-admitted", "network.activate", "NETWORK_RUN_ADMISSION_CHANGED"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			base, run, hold, session, _ := managedNetworkFixture(t, nil)
			ctx := context.Background()
			o := New(base.Store, base.Authority, authz.New(base.Store), base.Authority.Evidence, base.Net, nil)
			definition := workersup.Definition{DefinitionHash: "definition", WorkspaceID: "w", Config: map[string]any{
				"workspaceSnapshot": map[string]any{"apps": map[string]any{"android": "dev.vilox.fixture"}},
				"mockScopes":        map[string]any{"capture": []any{}},
			}}
			run.DefinitionHash = definition.DefinitionHash
			if err := o.Store.Put(ctx, "run", run.RunID, "w", run); err != nil {
				t.Fatal(err)
			}
			if err := o.Store.Put(ctx, "definition", definition.DefinitionHash, "w", definition); err != nil {
				t.Fatal(err)
			}
			device, err := o.Authority.Device(ctx, hold.DeviceID)
			if err != nil {
				t.Fatal(err)
			}
			selected := scenario.session
			if selected == "original" {
				selected = session.SessionID
			}
			attempt := o.runAttempt(ctx, run, definition, networkScopeTest(scenario.scope), device, hold, selected, 0, "", "")
			if attempt.Lifecycle != "prepare_failed" || attempt.SealedAt == "" || len(attempt.AuthorFailures) != 0 || len(attempt.Inputs) != 0 || len(attempt.EvidenceRefs) != 1 || !attempt.EvidenceComplete {
				t.Fatal("preparation failed without its durable original evidence", attempt)
			}
			body, item, release, err := o.Evidence.ReadOwned(ctx, attempt.EvidenceRefs[0], "w")
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			var diagnostic struct{ AttemptID, RunID, DeviceID, Stage, Error string }
			if err := json.Unmarshal(body, &diagnostic); err != nil || item.Kind != "attempt_preparation" || diagnostic.AttemptID != attempt.AttemptID || diagnostic.RunID != run.RunID || diagnostic.DeviceID != device.DeviceID || diagnostic.Stage != scenario.stage || diagnostic.Error != scenario.cause {
				t.Fatal("preparation cause was replaced or detached", diagnostic, item, err)
			}
			if err := contracts.Validate("Attempt", attempt); err != nil {
				t.Fatal(err)
			}
		})
	}
}
