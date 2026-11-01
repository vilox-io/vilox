package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"testing"
	"time"
)

func TestSealedAttemptIncludesOnlyItsExactRunOwnedWebViewReceipts(t *testing.T) {
	o, _, definition, started, _ := shutdownFixture(t)
	run, err := o.Start(context.Background(), "w", definition, []string{"fake-device"}, "regression", false, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	shutdownFile(t, started)
	attempt := shutdownAttempt(t, o, run)
	rows := []store.Doc{}
	for _, id := range []string{"matching", "other-device", "other-attempt", "other-run", "other-kind", "other-scope"} {
		resource := contracts.ResourceClosure{ResourceID: id, Kind: "webview_forward", OwnerScope: "run", OwnerID: run.RunID,
			DeviceID: attempt.DeviceID, Critical: true, RequiredForVerdict: true, Status: "closed", ProofRef: "isolated-closure-fixture",
			Metadata: map[string]any{"attemptId": attempt.AttemptID}}
		switch id {
		case "other-device":
			resource.DeviceID = "another-device"
		case "other-attempt":
			resource.Metadata["attemptId"] = "another-attempt"
		case "other-run":
			resource.OwnerID = "another-run"
		case "other-kind":
			resource.Kind = "unrelated-producer"
		case "other-scope":
			resource.OwnerScope = "manual"
		}
		rows = append(rows, store.Doc{Kind: "closure", ID: id, Workspace: "w", Value: resource})
	}
	if err = o.Store.Batch(context.Background(), rows, "fixture", "attempt-closure-association", nil); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err = o.Close(ctx); err != nil {
		t.Fatal(err)
	}
	attempt = shutdownAttempt(t, o, run)
	if attempt.SealedAt == "" {
		t.Fatal("attempt not sealed")
	}
	matching := false
	for _, resource := range attempt.Cleanup {
		if resource.ResourceID == "matching" {
			matching = true
		}
		for _, id := range []string{"other-device", "other-attempt", "other-run", "other-kind", "other-scope"} {
			if resource.ResourceID == id {
				t.Fatal("unrelated resource entered the immutable attempt report", resource)
			}
		}
	}
	if !matching {
		t.Fatal("attempt report omitted its real run-owned WebView receipt", attempt.Cleanup)
	}
}
