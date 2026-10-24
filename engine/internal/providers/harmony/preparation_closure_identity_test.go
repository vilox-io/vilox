package harmony

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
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

func TestPublicUiTestSourceSurvivesFailedObservationWithoutPublishingControl(t *testing.T) {
	for _, mode := range []string{"invalid-observation", "observation-error", "wrong-hello"} {
		t.Run(mode, func(t *testing.T) { testPublicUiTestFailedQualification(t, mode) })
	}
}

func testPublicUiTestFailedQualification(t *testing.T, mode string) {
	t.Helper()
	ctx := context.Background()
	r := ownedPreparation()
	r.WorkspaceID, r.Kind, r.State = "w", "native", "preparing"
	r.BaseDevice.DeviceID, r.BaseDevice.Kind = r.DeviceID, "physical"
	r.BaseDevice.Fenced = true
	r.BaseDevice.Control.Status = "unprepared"
	r.Steps = append(r.Steps, contracts.PreparationStep{Kind: "launch", State: "completed"})
	providers.AddStep(&r, "native_connect", "native_transport")
	index := len(r.Steps) - 1
	r.Steps[index].State = "dispatching"
	d := contracts.Device{DeviceID: r.DeviceID, Platform: "harmony", Kind: "physical", Epoch: "1", ProviderInstance: "original-provider", JournalInstanceID: "original-journal", ControllerBinding: "original-controller"}
	var pixels bytes.Buffer
	if err := png.Encode(&pixels, image.NewRGBA(image.Rect(0, 0, 4, 8))); err != nil {
		t.Fatal(err)
	}
	observation := providers.RawObservation{TreeStructure: "hierarchical", Tree: []contracts.UINode{}, Screenshot: pixels.Bytes(), AppContext: "dev.vilox.mobile", ProviderInstance: d.ProviderInstance, Epoch: d.Epoch, CaptureSeq: "1", Viewport: map[string]any{"physicalSize": []int{4, 8}, "logicalSize": []int{4, 8}, "orientation": "portrait", "transform": []int{1, 0, 0, 1, 0, 0}}}
	observation.Capture, _ = json.Marshal(map[string]any{"method": "harmony-uitest-bookends-v1", "source": contracts.NativeCaptureSource{JournalInstanceID: d.JournalInstanceID, ControllerBinding: d.ControllerBinding}, "peerTree": []contracts.UINode{}})
	var hellos atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/v1/hello":
			hello := contracts.NativeHello{ProtocolVersion: contracts.ProtocolVersion, SchemaHash: contracts.SchemaHash, SourceHash: contracts.NativeSourceHashes["harmony"], Device: d}
			if hellos.Add(1) > 1 && mode == "control" {
				hello.Device.ProviderInstance = "changed-provider"
			}
			if mode == "wrong-hello" {
				hello.SourceHash = "other-build"
			}
			_ = json.NewEncoder(w).Encode(hello)
		case "/v1/observe":
			if mode == "observation-error" {
				http.Error(w, "capture failed", http.StatusInternalServerError)
				return
			}
			if mode == "invalid-observation" {
				observation.Screenshot = nil
			}
			_ = json.NewEncoder(w).Encode(observation)
		default:
			http.NotFound(w, request)
		}
	}))
	defer server.Close()
	registry := providers.NewRegistry()
	registry.Root = t.TempDir()
	p := New(publicSessionTool(t, "dev.vilox.mobile@111@1001@1", "PID NAME\\n111 dev.vilox.mobile\\n222 uitest\\n"), registry)
	r.BindingProof["endpoint"], r.BindingProof["controllerBinding"], r.BindingProof["harmonyUiTestBackend"] = server.URL, d.ControllerBinding, "public-api26"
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
		if mode == "wrong-hello" {
			if result.Binding["harmonyPublicSession"] != nil || result.Binding["nativeIdentityVerified"] == true {
				t.Fatal("unmatched hello acquired closure identity", result.Binding)
			}
			return
		}
	}
	source, ok := result.Binding["harmonyPublicSession"].(publicUiTestSession)
	if !ok || source.PID != 222 || source.Start != "9999" || source.AppPID != 111 || source.AppStart != "8888" || source.Token != "dev.vilox.mobile@111@1001@1" {
		t.Fatal("control failure discarded the measured source", result.Binding)
	}
	receipt, err := lifecycle.Receipt(r, index, result.Resources, result.Device, result.Binding, &lifecycle.StepFailure{Code: effectErr.Error()}, store.Now())
	if err != nil || receipt.State != "needs_attention" || receipt.Steps[index].State != "unknown" || !receipt.BaseDevice.Fenced || receipt.BaseDevice.Control.Status != "unprepared" {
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
