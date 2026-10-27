package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"reflect"
	"strconv"
	"testing"
	"time"
)

func TestDerivedCaptureReadDoesNotGrantFreshInputAuthority(t *testing.T) {
	for _, projection := range []contracts.ObservationProjection{contracts.ObserveTree, contracts.ObservePixels, contracts.ObserveCombined} {
		t.Run(string(projection), func(t *testing.T) {
			a, _, hold := setup(t)
			ctx := context.Background()
			observation, err := a.Observe(ctx, "w", hold.HoldID, projection, providers.CaptureOptions{Keyboard: true})
			if err != nil {
				t.Fatal(err)
			}
			original := observation
			// Advance this isolated Authority's monotonic age, without sleeping or
			// modifying capture time. No production authority/clock is changed.
			a.start = a.start.Add(-8 * time.Second)
			if err = a.CurrentObservation(ctx, "w", hold.HoldID, observation); err == nil || err.Error() != "STALE_OBSERVATION" {
				t.Fatal("old capture became dispatch authority", err)
			}
			if err = a.ValidateCaptureRead(ctx, "w", hold.HoldID, observation); err != nil {
				t.Fatal("immutable derivation rejected solely because recognition was slow", err)
			}
			if !reflect.DeepEqual(original, observation) {
				t.Fatal("read fabricated a refreshed observation")
			}
			for _, mutate := range []func(*contracts.Observation){
				func(o *contracts.Observation) { o.StudioInstanceID = "another-engine" },
				func(o *contracts.Observation) { o.SessionID = "another-provider" },
				func(o *contracts.Observation) { o.InputStateHash = "another-input-state" },
				func(o *contracts.Observation) { o.StudioMonotonicStart = "-1" },
				func(o *contracts.Observation) { o.StudioMonotonicEnd = "not-a-time" },
				func(o *contracts.Observation) { o.StudioMonotonicStart = strconv.FormatInt(int64(time.Hour), 10) },
				func(o *contracts.Observation) { o.StudioMonotonicEnd = strconv.FormatInt(int64(time.Hour), 10) },
			} {
				changed := observation
				mutate(&changed)
				if err = a.ValidateCaptureRead(ctx, "w", hold.HoldID, changed); err == nil {
					t.Fatal("derived read accepted an invalid identity or interval")
				}
			}
			cancelled, cancel := context.WithCancel(ctx)
			cancel()
			if err = a.ValidateCaptureRead(cancelled, "w", hold.HoldID, observation); !errors.Is(err, context.Canceled) {
				t.Fatal("cancelled derived read was admitted", err)
			}
			if err = a.StopOwned(ctx, "w", hold); err != nil {
				t.Fatal(err)
			}
			if err = a.ValidateCaptureRead(ctx, "w", hold.HoldID, observation); err == nil {
				t.Fatal("fenced capture retained read authority")
			}
		})
	}
}
