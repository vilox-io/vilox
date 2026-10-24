package authority

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/testsupport/device"
)

type preparationFailureProvider struct {
	*testdevice.Provider
	typed bool
	calls atomic.Int32
}

func (p *preparationFailureProvider) PlanPreparation(_ context.Context, record contracts.PreparationRecord, _ providers.Preparation) (contracts.PreparationRecord, error) {
	providers.AddStep(&record, "install", "package_install_session")
	return record, nil
}

func (p *preparationFailureProvider) ExecutePreparation(context.Context, contracts.PreparationRecord, int) (providers.PreparationResult, error) {
	p.calls.Add(1)
	if p.typed {
		return providers.PreparationResult{Binding: map[string]any{"installCommitFailure": "INSTALL_FAILED_VERSION_DOWNGRADE"}}, &providers.PrepareError{Code: "ANDROID_INSTALL_FAILED_VERSION_DOWNGRADE"}
	}
	return providers.PreparationResult{}, errors.New("NATIVE_OBSERVATION_CAPTURE_FAILED")
}

func TestPreparationDoesNotReplayTypedPlatformOrUntypedFailures(t *testing.T) {
	for _, typed := range []bool{false, true} {
		t.Run(map[bool]string{false: "untyped-text", true: "platform-refusal"}[typed], func(t *testing.T) {
			a, baseProvider, hold := setup(t)
			ctx := context.Background()
			if err := a.Release(ctx, "w", hold.HoldID); err != nil {
				t.Fatal(err)
			}
			base, err := a.Device(ctx, hold.DeviceID)
			if err != nil {
				t.Fatal(err)
			}
			adapter := &preparationFailureProvider{Provider: baseProvider, typed: typed}
			a.providers["android"] = adapter
			if _, err = a.Prepare(ctx, base.DeviceID, providers.Preparation{WorkspaceID: "w"}); err == nil {
				t.Fatal("preparation failure hidden")
			}
			want := "PREPARATION_EFFECT_UNCONFIRMED"
			if typed {
				want = "ANDROID_INSTALL_FAILED_VERSION_DOWNGRADE"
			}
			records, err := a.Preparations(ctx, "w", base.DeviceID)
			if err != nil || len(records) != 1 {
				t.Fatal(records, err)
			}
			record := records[0]
			if record.ErrorCode != want || record.Steps[0].ErrorCode != want || record.Steps[0].State != "unknown" || record.State != "needs_attention" {
				t.Fatal("failure code/state changed", record)
			}
			if record.CandidateDevice.DeviceID != "" || len(record.Resources) != 1 || record.Resources[0].Status != "pending" {
				t.Fatal("failed step published readiness or fabricated closure", record)
			}
			if typed && record.BindingProof["installCommitFailure"] != "INSTALL_FAILED_VERSION_DOWNGRADE" {
				t.Fatal("platform refusal lost", record.BindingProof)
			}
			if record.BindingProof["nativeIdentityVerified"] != nil {
				t.Fatal("unverified source gained a cleanup identity", record.BindingProof)
			}
			current, err := a.Device(ctx, base.DeviceID)
			if err != nil || !current.Fenced || current.ActiveInputID != "" || current.SessionID != base.SessionID {
				t.Fatal(current, err)
			}
			if _, err = a.Prepare(ctx, base.DeviceID, providers.Preparation{WorkspaceID: "w"}); err == nil {
				t.Fatal("unknown preparation replayed")
			}
			if adapter.calls.Load() != 1 {
				t.Fatal("failed effect was dispatched again", adapter.calls.Load())
			}
		})
	}
}
