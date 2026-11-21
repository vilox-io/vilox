package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/proxyroute"
	"dev.vilox/engine/internal/workersup"
)

func TestPreparationFailureRetainsWrappedCommandDiagnosticsInOwnedEvidence(t *testing.T) {
	o, w := boundaryOrchestrator(t)
	ctx := context.Background()
	a := contracts.Attempt{AttemptID: "attempt", RunID: "run", DeviceID: "device", Lifecycle: "running", EvidenceComplete: true}
	if err := o.Store.Put(ctx, "attempt", a.AttemptID, w.WorkspaceID, a); err != nil {
		t.Fatal(err)
	}
	cause := &providers.CommandError{ExitCode: 1, Stdout: []byte("partial output\n"), Stderr: []byte("cannot bind listener: Address already in use\n"), OutputComplete: true}
	wrapped := &proxyroute.Error{Code: "PROXY_ROUTE_CARRIER_UNCONFIRMED",
		Cause: errors.Join(fmt.Errorf("route: %w", cause), errors.New("HDC_REVERSE_MAPPING_MISSING"))}
	if err := o.recordPreparationFailure(ctx, w.WorkspaceID, a, "network.activate", wrapped); err != nil {
		t.Fatal(err)
	}
	if _, err := o.Store.Get(ctx, "attempt", a.AttemptID, &a); err != nil || len(a.EvidenceRefs) != 1 {
		t.Fatal(a, err)
	}
	body, _, release, err := o.Evidence.ReadOwned(ctx, a.EvidenceRefs[0], w.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	var diagnostic struct {
		Error, Stage string
		Causes       []string
		Command      struct {
			ExitCode       int
			Stdout, Stderr string
			OutputComplete bool
		}
	}
	if err := json.Unmarshal(body, &diagnostic); err != nil || diagnostic.Error != wrapped.Code || diagnostic.Stage != "network.activate" ||
		!slices.Contains(diagnostic.Causes, "HDC_REVERSE_MAPPING_MISSING") || !slices.Contains(diagnostic.Causes, "PLATFORM_COMMAND_FAILED") ||
		diagnostic.Command.ExitCode != 1 || diagnostic.Command.Stdout != string(cause.Stdout) || diagnostic.Command.Stderr != string(cause.Stderr) || !diagnostic.Command.OutputComplete {
		t.Fatal(string(body), err)
	}
}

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
				"run":               map[string]any{"timeouts": map[string]any{"lifecycleSettle": "3m"}},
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
			run, assignment := resetRunCellForTest(t, o, run, device.DeviceID, "preparation-"+scenario.name)
			attempt := runAttemptForTest(t, o, ctx, run, definition, networkScopeTest(scenario.scope), device, hold, attemptNetwork{sessionID: selected}, 0, "", "", assignment)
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
