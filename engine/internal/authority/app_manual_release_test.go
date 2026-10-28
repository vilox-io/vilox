package authority

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"dev.vilox/engine/internal/appsource"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

type failManualReleaseClosure struct{ AppSourceManager }

func (m failManualReleaseClosure) CloseForManualRelease(context.Context, appsource.Binding) (appsource.Snapshot, error) {
	return appsource.Snapshot{}, errors.New("LOCAL_GATE_WRITE_FAILED")
}

func TestManualAppReleasePreservesUnknownAndSurvivesInterruptedClosure(t *testing.T) {
	a, p := appManagement(t)
	p.identity = func(context.Context, string) (string, error) { return "example.app", nil }
	artifact := filepath.Join(t.TempDir(), "original.apk")
	if err := os.WriteFile(artifact, []byte("original package"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	original, err := a.ManageApp(ctx, "", "principal", "operation", "device", providers.AppRequest{Action: "install", AppID: "example.app", Artifact: artifact, Module: "unknown"})
	if err != nil || original.State != "unknown" {
		t.Fatal(original, err)
	}
	source, err := a.appSource(ctx, original)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := a.AppSources.Inspect(ctx, source.Binding)
	if err != nil {
		t.Fatal(err)
	}
	manager := a.AppSources
	a.AppSources = failManualReleaseClosure{manager}
	if _, err = a.ReleaseUnknownApp(ctx, "", "human", original.OperationID); err == nil {
		t.Fatal("failed closure released hold")
	}
	device, _ := a.Device(ctx, "device")
	if device.HoldID != original.HoldID {
		t.Fatal("closure failure discarded ownership", device)
	}
	// Restart after the decision was recorded, before ownership was released.
	a = New(a.Store, nil, []providers.Provider{p})
	a.AppSources = manager
	final, err := a.ReleaseUnknownApp(ctx, "", "human", original.OperationID)
	if err != nil || final.State != "unknown" || final.Resolution != "manually_released" || final.ReceiptID == "" {
		t.Fatal(final, err)
	}
	unchanged := final
	unchanged.Resolution, unchanged.ReceiptID, unchanged.UpdatedAt = original.Resolution, original.ReceiptID, original.UpdatedAt
	if !reflect.DeepEqual(unchanged, original) {
		t.Fatal("release rewrote original outcome", final)
	}
	var decision appReleaseDecision
	if _, err = a.Store.Get(ctx, "app_release_decision", final.ReceiptID, &decision); err != nil || decision.PrincipalID != "human" || !reflect.DeepEqual(decision.Original, original) {
		t.Fatal(decision, err)
	}
	if _, err = a.Store.Get(ctx, "app_execution_receipt", final.ReceiptID, &appExecutionReceipt{}); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("human decision became execution evidence", err)
	}
	closed, err := manager.Inspect(ctx, source.Binding)
	if err != nil || closed.Gate != "closed" || !reflect.DeepEqual(closed.Journal, snapshot.Journal) {
		t.Fatal("release rewrote journal", closed, err)
	}
	device, _ = a.Device(ctx, "device")
	if device.HoldID != "" || p.calls() != 1 {
		t.Fatal("release retained hold or dispatched effect", device, p.calls())
	}
	for n := 0; n < 2; n++ {
		again, err := a.ReleaseUnknownApp(ctx, "", "human", original.OperationID)
		if err != nil || !reflect.DeepEqual(again, final) || p.calls() != 1 {
			t.Fatal("release retry changed history", again, err)
		}
	}
	if next, err := a.ManageApp(ctx, "", "principal", "next", "device", providers.AppRequest{Action: "launch", AppID: "example.other"}); err != nil || next.State != "settled_ok" || p.calls() != 2 {
		t.Fatal("new operation unavailable", next, err, p.calls())
	}
}

func TestManualAppReleaseDoesNotPreemptLiveOrTransactionalSources(t *testing.T) {
	for _, mode := range []string{"block", "installer-unknown", ""} {
		t.Run(mode, func(t *testing.T) {
			a, p := appManagement(t)
			ctx := context.Background()
			var op contracts.AppOperation
			if mode == "block" {
				cancel, done := blockApp(t, a, p)
				defer func() {
					releaseApp(t, p)
					cancel()
					<-done
					waitApp(t, a, "operation", func(op contracts.AppOperation) bool { return op.State != "dispatching" })
				}()
				op = waitApp(t, a, "operation", func(op contracts.AppOperation) bool { return op.State == "dispatching" })
			} else {
				var err error
				op, err = a.ManageApp(ctx, "", "principal", "operation", "device", providers.AppRequest{Action: "launch", AppID: "example.app", Module: mode})
				if err != nil {
					t.Fatal(err)
				}
			}
			if _, err := a.ReleaseUnknownApp(ctx, "", "human", op.OperationID); err == nil {
				t.Fatal("live, terminal or remote transaction source released")
			}
			current, _ := a.AppOperation(ctx, "", op.OperationID)
			if !reflect.DeepEqual(current, op) {
				t.Fatal("rejected release changed operation", current, op)
			}
		})
	}
}
