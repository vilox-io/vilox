package webview

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"errors"
	"testing"
)

type recoveryAdapter struct {
	confirmed bool
	reads     int
}

func (*recoveryAdapter) Open(context.Context, contracts.Device, string, Options, Resources) (Browser, error) {
	return nil, errors.New("recovery must not open a protocol or create a forward")
}

func (a *recoveryAdapter) ConfirmForwardAbsent(context.Context, map[string]any) (string, error) {
	a.reads++
	if !a.confirmed {
		return "", errors.New("forward absence unconfirmed")
	}
	return "complete-platform-inventory:forward-absent", nil
}

func TestHostRecoveryRequiresPlatformProofAndPreservesUnknownInputHistory(t *testing.T) {
	ctx := context.Background()
	m, db, s, d, _, _ := managerFixture(t)
	adapter := &recoveryAdapter{}
	m.adapters["android"] = adapter
	for _, item := range []struct{ id, kind string }{{"browser", "webview_browser"}, {"forward", "webview_forward"}} {
		resource := contracts.ResourceClosure{ResourceID: item.id, Kind: item.kind, OwnerScope: s.OwnerScope, OwnerID: s.OwnerID, DeviceID: d.DeviceID, Critical: true, RequiredForVerdict: true, Status: "unresolved", Metadata: map[string]any{"platform": "android", "attemptId": "attempt"}}
		if err := db.Put(ctx, "closure", item.id, s.WorkspaceID, resource); err != nil {
			t.Fatal(err)
		}
	}
	for _, item := range []struct{ id, kind string }{{"neighbor-browser", "webview_browser"}, {"neighbor-inspector", "webview_inspector"}} {
		resource := contracts.ResourceClosure{ResourceID: item.id, Kind: item.kind, OwnerScope: s.OwnerScope, OwnerID: s.OwnerID, DeviceID: "another-device", Status: "pending", Metadata: map[string]any{"attemptId": "neighbor-attempt"}}
		if err := db.Put(ctx, "closure", item.id, s.WorkspaceID, resource); err != nil {
			t.Fatal(err)
		}
	}
	unknown := contracts.NativeInput{InputID: "unknown", OwnerID: s.OwnerID, DeviceID: d.DeviceID, Operation: "web.click", Settlement: "interrupted"}
	history := contracts.Attempt{AttemptID: "attempt", RunID: s.OwnerID, DeviceID: d.DeviceID, SealedAt: "original-seal", Inputs: []contracts.NativeInput{unknown}}
	if err := db.Put(ctx, "input", unknown.InputID, s.WorkspaceID, unknown); err != nil {
		t.Fatal(err)
	}
	if err := db.Put(ctx, "attempt", history.AttemptID, s.WorkspaceID, history); err != nil {
		t.Fatal(err)
	}
	for _, confirmed := range []bool{false, true} {
		adapter.confirmed = confirmed
		if err := m.RecoverOwner(ctx, s.WorkspaceID, s.OwnerID); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{"browser", "forward"} {
			var resource contracts.ResourceClosure
			if _, err := db.GetInWorkspace(ctx, "closure", id, s.WorkspaceID, &resource); err != nil {
				t.Fatal(err)
			}
			if confirmed != (resource.Status == "closed" && resource.ProofRef != "") {
				t.Fatal("local host exit substituted for forwarding proof", resource)
			}
		}
		var neighbor contracts.ResourceClosure
		if _, err := db.GetInWorkspace(ctx, "closure", "neighbor-browser", s.WorkspaceID, &neighbor); err != nil || neighbor.Status != "pending" || neighbor.ProofRef != "" {
			t.Fatal("another device's unconfirmed inspector was declared closed", neighbor, err)
		}
		var input contracts.NativeInput
		var attempt contracts.Attempt
		if _, err := db.Get(ctx, "input", unknown.InputID, &input); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Get(ctx, "attempt", history.AttemptID, &attempt); err != nil {
			t.Fatal(err)
		}
		before, _ := json.Marshal(history)
		after, _ := json.Marshal(attempt)
		if input.Settlement != "interrupted" || string(before) != string(after) {
			t.Fatal("producer recovery rewrote input effects or the sealed attempt")
		}
	}
	if adapter.reads != 2 {
		t.Fatal("recovery did not inspect the actual platform resource", adapter.reads)
	}
}
