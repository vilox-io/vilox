package authority

import (
	"context"
	"dev.vilox/engine/internal/providers"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestObservePersistsOnlyTheRequestedProjection(t *testing.T) {
	for _, projection := range []contracts.ObservationProjection{contracts.ObserveTree, contracts.ObservePixels, contracts.ObserveCombined} {
		t.Run(projection, func(t *testing.T) {
			a, _, hold := setup(t)
			ctx := context.Background()
			observation, err := a.Observe(ctx, "w", hold.HoldID, projection, providers.CaptureOptions{Keyboard: true})
			if err != nil {
				t.Fatal(err)
			}
			if err := contracts.Validate("Observation", observation); err != nil {
				t.Fatal(err)
			}
			if observation.Projection != projection || (observation.TreeRef != "") != contracts.ObservationHasTree(projection) ||
				(observation.ScreenshotRef != "") != contracts.ObservationHasPixels(projection) {
				t.Fatalf("requested %q but published %#v", projection, observation)
			}
			items, err := a.Store.List(ctx, "evidence", "w")
			want := 1
			if projection == contracts.ObserveCombined {
				want = 2
			}
			if err != nil || len(items) != want {
				t.Fatalf("unrequested evidence persisted: %d, %v", len(items), err)
			}
			if projection == contracts.ObserveTree && observation.ContentHash != "" {
				t.Fatal("tree capture claims a screenshot hash")
			}
		})
	}
}
