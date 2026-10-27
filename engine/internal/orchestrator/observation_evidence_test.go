package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"testing"
)

func TestKeyboardInputDoesNotCaptureUnrequestedPixels(t *testing.T) {
	o, _, attempt := liveAgentAttempt(t)
	principal := authz.Principal{Kind: "worker", AttemptID: attempt.AttemptID, Scopes: []string{"attempt"}, Workspaces: []string{"w"}}
	_, err := o.Op(context.Background(), principal, "w", attempt.AttemptID, "key", map[string]any{"inputId": "keyboard-tree-only", "key": "Backspace"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = o.Store.Get(context.Background(), "attempt", attempt.AttemptID, &attempt); err != nil {
		t.Fatal(err)
	}
	if len(attempt.EvidenceRefs) != 1 {
		t.Fatal("keyboard input captured an image or lost its source tree", attempt.EvidenceRefs)
	}
	_, item, err := evidenceRead(t, o.Evidence, context.Background(), attempt.EvidenceRefs[0], "w")
	if err != nil || item.Kind != "tree" {
		t.Fatal("keyboard source is not its actual tree", item, err)
	}
}

func TestAttemptObservationEvidenceSurvivesFailedNativeAction(t *testing.T) {
	for _, operation := range []string{"observe", "tap"} {
		t.Run(operation, func(t *testing.T) {
			o, workspace, attempt := liveAgentAttempt(t)
			ctx := context.Background()
			principal := authz.Principal{Kind: "worker", AttemptID: attempt.AttemptID, Scopes: []string{"attempt"}, Workspaces: []string{"w"}}
			params := map[string]any{"projection": "combined"}
			if operation == "tap" {
				// Observation must be retained when the current foreground App
				// prevents dispatch, before any native operation is admitted.
				workspace.Apps["android"] = "dev.vilox.other"
				if err := o.Store.Put(ctx, "exploration_definition", "d", "w", ExplorationDefinition{Workspace: workspace}); err != nil {
					t.Fatal(err)
				}
				params = map[string]any{"inputId": "missing-target", "selector": map[string]any{"id": "not-on-this-page"}}
			}
			value, err := o.Op(ctx, principal, "w", attempt.AttemptID, operation, params)
			if operation == "observe" && err != nil || operation == "tap" && err == nil {
				t.Fatalf("unexpected %s result: %v, %v", operation, value, err)
			}
			if operation == "tap" && err.Error() != "APP_CONTEXT_OUT_OF_SCOPE" {
				t.Fatalf("failure did not exercise the native dispatch precondition: %v", err)
			}
			if _, err := o.Store.Get(ctx, "attempt", attempt.AttemptID, &attempt); err != nil {
				t.Fatal(err)
			}
			if len(attempt.EvidenceRefs) != 2 {
				t.Fatalf("%s discarded its source tree/screenshot: %v", operation, attempt.EvidenceRefs)
			}
			for _, ref := range attempt.EvidenceRefs {
				if _, _, err := evidenceRead(t, o.Evidence, ctx, ref, "w"); err != nil {
					t.Fatalf("linked observation evidence cannot be read: %v", err)
				}
			}
			if operation == "observe" {
				observation := value.(contracts.Observation)
				if attempt.EvidenceRefs[0] != observation.TreeRef || attempt.EvidenceRefs[1] != observation.ScreenshotRef {
					t.Fatal("attempt references a different observation")
				}
			}
			// Reusing a bound observation must not duplicate refs or change the
			// attempt revision when no evidence was added.
			before, _ := o.Store.Get(ctx, "attempt", attempt.AttemptID, &attempt)
			if err := o.addAttemptEvidence(ctx, "w", attempt.AttemptID, attempt.EvidenceRefs); err != nil {
				t.Fatal(err)
			}
			after, _ := o.Store.Get(ctx, "attempt", attempt.AttemptID, &attempt)
			if before != after || len(attempt.EvidenceRefs) != 2 {
				t.Fatal("reused observation generated duplicate evidence updates")
			}
		})
	}
}

func TestAttemptObservationRetainsOnlyTheRequestedEvidence(t *testing.T) {
	for _, projection := range []contracts.ObservationProjection{contracts.ObserveTree, contracts.ObservePixels, contracts.ObserveCombined} {
		t.Run(string(projection), func(t *testing.T) {
			o, _, attempt := liveAgentAttempt(t)
			principal := authz.Principal{Kind: "worker", AttemptID: attempt.AttemptID, Scopes: []string{"attempt"}, Workspaces: []string{"w"}}
			value, err := o.Op(context.Background(), principal, "w", attempt.AttemptID, "observe", map[string]any{"projection": string(projection)})
			if err != nil {
				t.Fatal(err)
			}
			observation := value.(contracts.Observation)
			if observation.Projection != projection || (observation.TreeRef != "") != contracts.ObservationHasTree(projection) || (observation.ScreenshotRef != "") != contracts.ObservationHasPixels(projection) {
				t.Fatal("unrequested capture work entered the author observation", observation)
			}
			if _, err := o.Store.Get(context.Background(), "attempt", attempt.AttemptID, &attempt); err != nil {
				t.Fatal(err)
			}
			want := 1
			if projection == contracts.ObserveCombined {
				want = 2
			}
			if len(attempt.EvidenceRefs) != want {
				t.Fatal("unrequested evidence was retained", attempt.EvidenceRefs)
			}
		})
	}
}
