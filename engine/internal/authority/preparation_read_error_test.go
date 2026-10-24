package authority

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/testsupport/device"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

type preparationReadErrorProvider struct {
	*testdevice.Provider
	platform       *providers.PlatformProvider
	endpoint       string
	spoof          bool
	prepareFailure bool
}

func (p *preparationReadErrorProvider) PlanPreparation(_ context.Context, record contracts.PreparationRecord, _ providers.Preparation) (contracts.PreparationRecord, error) {
	providers.AddStep(&record, "native_connect", "native_transport")
	return record, nil
}

func (p *preparationReadErrorProvider) ExecutePreparation(ctx context.Context, record contracts.PreparationRecord, index int) (providers.PreparationResult, error) {
	if p.prepareFailure {
		return providers.PreparationResult{Binding: map[string]any{"installCommitFailure": "INSTALL_FAILED_VERSION_DOWNGRADE"}}, &providers.PrepareError{Code: "ANDROID_INSTALL_FAILED_VERSION_DOWNGRADE"}
	}
	if p.spoof {
		return providers.PreparationResult{}, errors.New("NATIVE_OBSERVATION_CAPTURE_FAILED")
	}
	return p.platform.ConnectPrepared(ctx, record, index, p.endpoint, record.BaseDevice.ControllerBinding)
}

// This is a real HTTP protocol/authority fixture, not native device acceptance.
func TestPreparationPersistsOnlyTypedCanonicalReadFailuresWithoutReplay(t *testing.T) {
	for _, mode := range []string{"native-error", "decode-error", "invalid-observation", "untyped-text", "platform-refusal"} {
		t.Run(mode, func(t *testing.T) {
			a, testProvider, hold := setup(t)
			ctx := context.Background()
			if err := a.Release(ctx, "w", hold.HoldID); err != nil {
				t.Fatal(err)
			}
			base, err := a.Device(ctx, hold.DeviceID)
			if err != nil {
				t.Fatal(err)
			}
			native := base
			native.ProviderInstance = "fresh-native-runtime"
			native.JournalInstanceID = "native-read-error-journal"
			if native.ControllerBinding == "" {
				native.ControllerBinding = "native-read-error-owner"
				base.ControllerBinding = native.ControllerBinding
			}
			if err = a.Store.Put(ctx, "device", base.DeviceID, "", base); err != nil {
				t.Fatal(err)
			}
			var pixels bytes.Buffer
			if err = png.Encode(&pixels, image.NewRGBA(image.Rect(0, 0, 4, 8))); err != nil {
				t.Fatal(err)
			}
			observation := providers.RawObservation{TreeStructure: "hierarchical", Tree: []contracts.UINode{}, Screenshot: pixels.Bytes(), AppContext: "dev.vilox.demo", ProviderInstance: native.ProviderInstance, Epoch: native.Epoch, CaptureSeq: "1", Viewport: map[string]any{"physicalSize": []int{4, 8}, "logicalSize": []int{4, 8}, "orientation": "portrait", "transform": []int{1, 0, 0, 1, 0, 0}}}
			var observations, inputs atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/hello":
					_ = json.NewEncoder(w).Encode(contracts.NativeHello{ProtocolVersion: contracts.ProtocolVersion, SchemaHash: contracts.SchemaHash, SourceHash: contracts.NativeSourceHashes["android"], Device: native})
				case "/v1/observe":
					observations.Add(1)
					w.Header().Set("Content-Type", "application/json")
					if mode == "native-error" {
						w.WriteHeader(500)
						_ = json.NewEncoder(w).Encode(contracts.NativeReadError{Method: "observe", Code: "NATIVE_OBSERVATION_CAPTURE_SHAPE_INVALID"})
					} else if mode == "decode-error" {
						_, _ = w.Write([]byte(`{"tree":`))
					} else {
						observation.Screenshot = nil
						_ = json.NewEncoder(w).Encode(observation)
					}
				case "/v1/input":
					inputs.Add(1)
					http.Error(w, "unexpected input", 500)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			registry := providers.NewRegistry()
			registry.Root = t.TempDir()
			adapter := &preparationReadErrorProvider{Provider: testProvider, platform: &providers.PlatformProvider{Name: "android", Registry: registry}, endpoint: server.URL, spoof: mode == "untyped-text", prepareFailure: mode == "platform-refusal"}
			a.providers["android"] = adapter
			_, err = a.Prepare(ctx, base.DeviceID, providers.Preparation{WorkspaceID: "w"})
			want := "NATIVE_OBSERVATION_CAPTURE_SHAPE_INVALID"
			if mode == "decode-error" {
				want = "NATIVE_OBSERVATION_DECODE_FAILED"
			}
			if mode == "invalid-observation" {
				want = "NATIVE_OBSERVATION_VALIDATION_FAILED"
			}
			if mode == "untyped-text" {
				want = "PREPARATION_EFFECT_UNCONFIRMED"
			}
			if mode == "platform-refusal" {
				want = "ANDROID_INSTALL_FAILED_VERSION_DOWNGRADE"
			}
			if err == nil {
				t.Fatal("read failure hidden")
			}
			if mode != "untyped-text" && mode != "platform-refusal" && (err.Error() != want || providers.NativeReadFailureCode(err) != want) {
				t.Fatal("canonical return code lost", err)
			}
			records, err := a.Preparations(ctx, "w", base.DeviceID)
			if err != nil || len(records) != 1 {
				t.Fatal(records, err)
			}
			record := records[0]
			if mode == "platform-refusal" && record.BindingProof["installCommitFailure"] != "INSTALL_FAILED_VERSION_DOWNGRADE" {
				t.Fatal("system refusal was lost", record)
			}
			if record.ErrorCode != want || record.Steps[0].ErrorCode != want || record.Steps[0].State != "unknown" || record.State != "needs_attention" {
				t.Fatal("durable failure code/state changed", record)
			}
			if record.CandidateDevice.DeviceID != "" || len(record.Resources) != 1 || record.Resources[0].Status != "pending" {
				t.Fatal("failed read published readiness or fabricated resource closure", record)
			}
			if mode == "untyped-text" || mode == "platform-refusal" {
				if record.BindingProof["nativeIdentityVerified"] != nil {
					t.Fatal("unverified source gained a cleanup identity", record.BindingProof)
				}
			} else {
				// A matching hello is retained solely for exact-source cleanup.
				// It is not a valid observation, Registry binding or ready device.
				wantBinding := map[string]any{"nativeIdentityVerified": true, "endpoint": server.URL, "controllerBinding": native.ControllerBinding, "schemaHash": contracts.SchemaHash, "sourceHash": contracts.NativeSourceHashes["android"]}
				if len(record.BindingProof) != len(wantBinding) {
					t.Fatal("failed read lost or expanded its cleanup-only binding", record.BindingProof)
				}
				for key, value := range wantBinding {
					if record.BindingProof[key] != value {
						t.Fatal("failed read changed its verified cleanup identity", key, record.BindingProof)
					}
				}
			}
			if _, err = registry.Get(native); err == nil {
				t.Fatal("failed transport bound")
			}
			device, err := a.Device(ctx, base.DeviceID)
			if err != nil || !device.Fenced || device.ActiveInputID != "" || device.ProviderInstance != base.ProviderInstance || device.JournalInstanceID != base.JournalInstanceID {
				t.Fatal(device, err)
			}
			if _, err = a.Prepare(ctx, base.DeviceID, providers.Preparation{WorkspaceID: "w"}); err == nil {
				t.Fatal("unknown preparation replayed")
			}
			wantReads := int32(1)
			if mode == "untyped-text" || mode == "platform-refusal" {
				wantReads = 0
			}
			if observations.Load() != wantReads || inputs.Load() != 0 {
				t.Fatal("failure retried or native input dispatched", observations.Load(), inputs.Load())
			}
		})
	}
}
