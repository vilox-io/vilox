package authority

import (
	"context"
	"reflect"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestDeviceStopAndRecoveryKeepEachWorkspaceFence(t *testing.T) {
	a, _, hold := setup(t)
	ctx := context.Background()
	var previous contracts.JournalProof
	for index, workspace := range []string{"w", "second-workspace", "w"} {
		if index > 0 {
			if err := a.Store.Put(ctx, "workspace", workspace, workspace, contracts.Workspace{WorkspaceID: workspace, Apps: map[string]string{"android": "dev.vilox.fixture"}, Policy: map[string]any{}, Evidence: map[string]any{}}); err != nil {
				t.Fatal(err)
			}
			var err error
			hold, err = a.Acquire(ctx, workspace, hold.DeviceID, "owner", "manual")
			if err != nil {
				t.Fatal(err)
			}
		}
		stopped, err := a.Stop(ctx, workspace, capturedRecoveryDevice(t, a, ctx, hold.DeviceID))
		if err != nil {
			t.Fatal("another workspace's fence prevented a native stop", err)
		}
		var proof contracts.JournalProof
		if _, err := a.Store.GetInWorkspace(ctx, "fence", fenceRecordID(workspace, hold.DeviceID), workspace, &proof); err != nil || contracts.ValidateJournal(proof, stopped) != nil {
			t.Fatal("matching scoped proof was not persisted", proof, err)
		}
		if index == 1 {
			var first contracts.JournalProof
			if _, err := a.Store.GetInWorkspace(ctx, "fence", fenceRecordID("w", hold.DeviceID), "w", &first); err != nil || !reflect.DeepEqual(first, previous) {
				t.Fatal("a new owner overwrote the previous workspace's fence", first, err)
			}
			if err := a.Reconcile(ctx, "w", stopped); err == nil {
				t.Fatal("a foreign workspace reconciled the current holder")
			}
		}
		if err := a.Reconcile(ctx, workspace, stopped); err != nil {
			t.Fatal("same owner could not reconcile its actual native fence", err)
		}
		current := capturedRecoveryDevice(t, a, ctx, hold.DeviceID)
		if current.Fenced || current.HoldID != "" || current.ActiveInputID != "" || a.poisoned.Load() || a.Store.DispatchError() != nil {
			t.Fatal("successful cross-workspace recovery left admission blocked", current)
		}
		previous = proof
	}
}

func TestFenceRecordScopeFramingCannotAlias(t *testing.T) {
	if fenceRecordID("a", "bc") == fenceRecordID("ab", "c") || fenceRecordID("", "1:ab") == fenceRecordID("1", ":ab") {
		t.Fatal("different workspace/device pairs share a fence record")
	}
}
