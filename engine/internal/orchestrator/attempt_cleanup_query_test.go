package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"fmt"
	"reflect"
	"testing"
	"time"
)

func TestAttemptCleanupQueryPreservesOwnersProofsAndGlobalOrder(t *testing.T) {
	o, _, definition, started, _ := shutdownFixture(t)
	ctx := context.Background()
	docs := []store.Doc{}
	for i := 0; i < 2048; i++ {
		id := fmt.Sprintf("unrelated-history-%04d", i)
		resource := contracts.ResourceClosure{ResourceID: id, Kind: "worker_context", OwnerScope: "attempt", OwnerID: "historical-attempt", DeviceID: "fake-device", Status: "closed", ProofRef: "history-proof"}
		docs = append(docs, store.Doc{Kind: "closure", ID: id, Workspace: "w", Value: resource})
	}
	// History exists before the live owner. Seeding a large historical inventory
	// while its worker's 20 s test deadline runs can instead exercise timeout
	// cleanup, obscuring the query's ownership and ordering contract.
	if err := o.Store.Batch(ctx, docs, "fixture.seed", "attempt-cleanup-history", nil); err != nil {
		t.Fatal(err)
	}
	run, err := o.Start(ctx, "w", definition, []string{"fake-device"}, "regression", false, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	shutdownFile(t, started)
	attempt := shutdownAttempt(t, o, run)
	docs = nil
	wantIDs := map[string]bool{attempt.AttemptID + ":worker": true, attempt.AttemptID + ":operations": true}
	for _, id := range []string{"attempt-fixture", "webview-matching", "attempt-other-device", "other-attempt", "attempt-other-scope", "webview-other-device", "webview-other-attempt", "webview-other-run", "webview-other-kind", "webview-other-scope", "webview-missing-attempt", "other-workspace"} {
		resource := contracts.ResourceClosure{ResourceID: id, Kind: "webview_forward", OwnerScope: "run", OwnerID: run.RunID, DeviceID: attempt.DeviceID, Critical: true, RequiredForVerdict: true, Status: "closed", ProofRef: "original-proof:" + id, Metadata: map[string]any{"attemptId": attempt.AttemptID}}
		workspace := "w"
		switch id {
		case "attempt-fixture":
			resource.Kind, resource.OwnerScope, resource.OwnerID = "fixture", "attempt", attempt.AttemptID
			resource.Critical, resource.Status, resource.ProofRef, resource.Reason = false, "unresolved", "", "remote effect remains unresolved"
			wantIDs[id] = true
		case "attempt-other-device":
			resource.OwnerScope, resource.OwnerID, resource.DeviceID = "attempt", attempt.AttemptID, "other-device"
			wantIDs[id] = true // Exact attempt ownership is authoritative without the WebView-only device filter.
		case "attempt-other-scope":
			resource.OwnerScope, resource.OwnerID = "manual", attempt.AttemptID
			wantIDs[id] = true // Preserve the existing exact-owner predicate, including its scope semantics.
		case "webview-matching":
			wantIDs[id] = true
		case "other-attempt":
			resource.OwnerScope, resource.OwnerID = "attempt", "other-attempt"
		case "webview-other-device":
			resource.DeviceID = "other-device"
		case "webview-other-attempt":
			resource.Metadata["attemptId"] = "other-attempt"
		case "webview-other-run":
			resource.OwnerID = "other-run"
		case "webview-other-kind":
			resource.Kind = "unrelated-producer"
		case "webview-other-scope":
			resource.OwnerScope = "manual"
		case "webview-missing-attempt":
			resource.Metadata = nil
		case "other-workspace":
			workspace = "other-workspace"
			resource.OwnerID = attempt.AttemptID
		}
		docs = append(docs, store.Doc{Kind: "closure", ID: id, Workspace: workspace, Value: resource})
	}
	if err := o.Store.Batch(ctx, docs, "fixture.seed", "attempt-cleanup-query", nil); err != nil {
		t.Fatal(err)
	}
	closeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := o.Close(closeCtx); err != nil {
		t.Fatal(err)
	}
	attempt = shutdownAttempt(t, o, run)
	if attempt.SealedAt == "" || !attempt.EvidenceComplete {
		t.Fatal("attempt did not retain its complete closure inventory", attempt)
	}
	rows, err := o.Store.List(ctx, "closure", "w")
	if err != nil {
		t.Fatal(err)
	}
	want := []contracts.ResourceClosure{}
	for _, raw := range rows {
		var resource contracts.ResourceClosure
		if err := contracts.DecodeJSON(raw, &resource); err != nil {
			t.Fatal(err)
		}
		if wantIDs[resource.ResourceID] {
			want = append(want, resource)
		}
	}
	if len(want) != len(wantIDs) || !reflect.DeepEqual(attempt.Cleanup, want) {
		t.Fatal("bounded cleanup changed ownership, proof/status values or the global Store order", attempt.Cleanup, want)
	}
}

func TestAttemptCleanupQueryKeepsMalformedOwnedReceiptIncomplete(t *testing.T) {
	o, _, definition, started, _ := shutdownFixture(t)
	ctx := context.Background()
	run, err := o.Start(ctx, "w", definition, []string{"fake-device"}, "regression", false, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	shutdownFile(t, started)
	attempt := shutdownAttempt(t, o, run)
	if err := o.Store.Put(ctx, "closure", "malformed-owned", "w", map[string]any{"resourceId": "malformed-owned", "ownerId": attempt.AttemptID, "critical": "invalid-bool"}); err != nil {
		t.Fatal(err)
	}
	closeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// The invalid receipt can also make the enclosing run cleanup unresolved;
	// this check is specifically about the immutable attempt's evidence flag.
	_ = o.Close(closeCtx)
	attempt = shutdownAttempt(t, o, run)
	if attempt.SealedAt == "" || attempt.EvidenceComplete {
		t.Fatal("malformed owned closure was hidden by the bounded query", attempt)
	}
	if len(attempt.Cleanup) != 2 {
		t.Fatal("valid worker/operation receipts were dropped with the invalid row", attempt.Cleanup)
	}
}
