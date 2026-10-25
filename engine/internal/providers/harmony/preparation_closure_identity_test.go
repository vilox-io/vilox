package harmony

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

func TestPublicUiTestSourceSurvivesFailedControlQualificationAndPersistence(t *testing.T) {
	testPublicUiTestFailedQualification(t, "control")
}

func TestPublicUiTestWrongHelloRetainsOnlyMeasuredClosureSource(t *testing.T) {
	testPublicUiTestFailedQualification(t, "wrong-hello")
}

func testPublicUiTestFailedQualification(t *testing.T, mode string) {
	t.Helper()
	ctx := context.Background()
	r := ownedPreparation()
	r.WorkspaceID, r.Kind, r.State = "w", "native", "preparing"
	r.BaseDevice.DeviceID, r.BaseDevice.Kind = r.DeviceID, "physical"
	r.BaseDevice.Fenced = true
	r.BaseDevice.Control.Status = "needs_attention"
	r.Steps = append(r.Steps, contracts.PreparationStep{Kind: "launch", State: "completed"})
	providers.AddStep(&r, "native_connect", "native_transport")
	index := len(r.Steps) - 1
	r.Steps[index].State = "dispatching"
	d := contracts.Device{DeviceID: r.DeviceID, Platform: "harmony", Kind: "physical", Epoch: "1", SessionID: "original-session"}
	var hellos atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/v2/hello":
			hello := contracts.NativeHello{ProtocolVersion: contracts.NativeProtocolVersion, DeviceID: d.DeviceID, Platform: "harmony", Session: contracts.NativeExecutionStatus{SessionID: d.SessionID, State: "idle"}, Capabilities: map[string]contracts.Capability{}}
			if hellos.Add(1) > 1 && mode == "control" {
				hello.Session.SessionID = "changed-provider"
			}
			if mode == "wrong-hello" {
				hello.DeviceID = "other-device"
			}
			_ = json.NewEncoder(w).Encode(hello)
		default:
			http.NotFound(w, request)
		}
	}))
	defer server.Close()
	registry := providers.NewRegistry()
	registry.Root = t.TempDir()
	p := New(publicSessionTool(t, "dev.vilox.mobile@111@1001@1", "PID NAME\\n111 dev.vilox.mobile\\n222 uitest\\n"), registry)
	r.BindingProof["endpoint"], r.BindingProof["harmonyUiTestBackend"] = server.URL, "public-api26"
	result, effectErr := p.ExecutePreparation(ctx, r, index)
	if mode == "control" {
		if !errors.Is(effectErr, providers.ErrNativeControlIdentityChanged) || hellos.Load() != 2 {
			t.Fatal("fixture did not fail the post-source control probe", effectErr, hellos.Load())
		}
		defer registry.CloseBinding(ctx, result.Device)
	} else {
		if effectErr == nil || hellos.Load() != 1 || result.Device.DeviceID != "" || len(result.Resources) != 0 {
			t.Fatal("unqualified source published control", result, effectErr, hellos.Load())
		}
		if _, err := registry.Get(d); err == nil {
			t.Fatal("unqualified source bound a live transport")
		}
		if result.Binding["nativeIdentityVerified"] == true {
			t.Fatal("unmatched hello acquired native control", result.Binding)
		}
	}
	source, ok := result.Binding["harmonyPublicSession"].(publicUiTestSession)
	if !ok || source.PID != 222 || source.Start != "9999" || source.AppPID != 111 || source.AppStart != "8888" || source.Token != "dev.vilox.mobile@111@1001@1" {
		t.Fatal("control failure discarded the measured source", result.Binding)
	}
	receipt, err := lifecycle.Receipt(r, index, result.Resources, result.Device, result.Binding, &lifecycle.StepFailure{Code: effectErr.Error()}, store.Now())
	if err != nil || receipt.State != "needs_attention" || receipt.Steps[index].State != "unknown" || !receipt.BaseDevice.Fenced || receipt.BaseDevice.Control.Status != "needs_attention" {
		t.Fatal("closure identity granted control or changed the failed outcome", receipt, err)
	}
	if _, err := lifecycle.Complete(receipt, store.Now()); err == nil {
		t.Fatal("failed qualification became a completed preparation")
	}
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Put(ctx, "preparation", receipt.PreparationID, receipt.WorkspaceID, receipt); err != nil {
		t.Fatal(err)
	}
	var persisted contracts.PreparationRecord
	if _, err := db.Get(ctx, "preparation", receipt.PreparationID, &persisted); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(persisted.BindingProof["harmonyPublicSession"])
	var saved publicUiTestSession
	if err != nil || json.Unmarshal(raw, &saved) != nil || !reflect.DeepEqual(saved, source) || persisted.ErrorCode != effectErr.Error() {
		t.Fatal("durable receipt lost source identity or the original failure", saved, persisted.ErrorCode, err)
	}
	if err := p.confirmPublicUiTestClosed(ctx, persisted, persisted.BaseDevice); err == nil || err.Error() != "HARMONY_PUBLIC_UITEST_PROCESS_STILL_PRESENT" {
		t.Fatal("saved source was considered closed while its exact process remained", err)
	}
	absent := New(publicSessionTool(t, "", "PID NAME\\n123 hdcd\\n"), nil)
	if err := absent.confirmPublicUiTestClosed(ctx, persisted, persisted.BaseDevice); err != nil {
		t.Fatal("saved source could not use a complete later absence observation", err)
	}
	delete(persisted.BindingProof, "harmonyPublicSession")
	if err := absent.confirmPublicUiTestClosed(ctx, persisted, persisted.BaseDevice); err == nil || err.Error() != "HARMONY_PUBLIC_UITEST_SOURCE_UNCONFIRMED" {
		t.Fatal("unbound launch was released through absence alone", err)
	}
}
