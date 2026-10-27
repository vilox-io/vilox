package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"testing"
)

type failingObservation struct {
	providers.Provider
	failure error
}

func (p failingObservation) Observe(context.Context, contracts.Device, contracts.ObservationProjection, providers.CaptureOptions) (providers.RawObservation, error) {
	return providers.RawObservation{}, p.failure
}

func TestObservationFailureRetainsStageWithoutPublishingNativeMessage(t *testing.T) {
	a, provider, hold := setup(t)
	private := errors.New("native failed reading private field")
	a.providers[provider.Platform()] = failingObservation{provider, private}
	_, err := a.Observe(context.Background(), "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
	if err == nil || err.Error() != "OBSERVATION_NATIVE_CAPTURE_FAILED" || !errors.Is(err, private) || ObservationFailureCode(err) != "OBSERVATION_NATIVE_CAPTURE_FAILED" {
		t.Fatal("native failure lost its stage or exposed its content", err)
	}
	for _, test := range []struct {
		err  error
		code string
	}{
		{private, "OBSERVATION_UNAVAILABLE"},
		{&observationError{"OBSERVATION_NATIVE_CAPTURE_FAILED", context.DeadlineExceeded}, "OBSERVATION_TIMEOUT"},
		{&observationError{"OBSERVATION_NATIVE_CAPTURE_FAILED", context.Canceled}, "OBSERVATION_CANCELLED"},
	} {
		if got := ObservationFailureCode(test.err); got != test.code {
			t.Fatal(got, test.code)
		}
	}
}
