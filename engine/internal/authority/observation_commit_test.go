package authority

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

func TestObservationSealsCaptureTimingReferencesAndNotifications(t *testing.T) {
	a, _, hold := setup(t)
	ctx := context.Background()
	observation, err := a.Observe(ctx, "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var retained contracts.Observation
	if _, err = a.Store.Get(ctx, "observation", observation.ObsID, &retained); err != nil || retained.TreeRef != observation.TreeRef || retained.ScreenshotRef != observation.ScreenshotRef {
		t.Fatal("observation returned before its capture references were retained", retained, err)
	}
	events, err := a.Store.Events(ctx, 0, "w", 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{observation.TreeRef, observation.ScreenshotRef} {
		body, item, release, err := a.Evidence.ReadModelOwned(ctx, ref, "w")
		if err != nil {
			t.Fatal("capture provenance was not retained", ref, err)
		}
		release()
		if len(body) == 0 || item.StudioStart != observation.StudioStart || item.StudioEnd == "" || item.CaptureSeq != observation.CaptureSeq || item.AppContext != observation.AppContext {
			t.Fatal("capture metadata does not describe its retained observation", item, observation)
		}
		notified := false
		for _, event := range events {
			if event.Kind == "evidence.updated" && event.SubjectID == ref {
				notified = true
			}
		}
		if !notified {
			t.Fatal("capture publication notification was lost", ref)
		}
	}
	if events[len(events)-1].Kind != "observation.updated" || events[len(events)-1].SubjectID != observation.ObsID {
		t.Fatal("observation notification no longer follows its evidence", events)
	}
}

func TestObservationSealFailureRollsBackTimingAndReferencesAndBlocksDispatch(t *testing.T) {
	a, p, hold := setup(t)
	ctx := context.Background()
	// Reject the last notification after all metadata/reference writes have
	// reached SQLite. Published capture objects remain pinned until return.
	_, err := a.Store.DB.ExecContext(ctx, `CREATE TRIGGER reject_observation_seal BEFORE INSERT ON events WHEN NEW.kind='observation.updated' BEGIN SELECT RAISE(ABORT,'injected observation seal failure'); END;`)
	if err != nil {
		t.Fatal(err)
	}
	observation, err := a.Observe(ctx, "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{})
	if err == nil {
		t.Fatal("failed evidence seal returned success", observation)
	}
	var retained contracts.Observation
	if _, err = a.Store.Get(ctx, "observation", observation.ObsID, &retained); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("failed seal retained an observation", retained, err)
	}
	rows, err := a.Store.List(ctx, "evidence", "w")
	if err != nil || len(rows) != 2 {
		t.Fatal("independently published capture facts were lost", len(rows), err)
	}
	for _, row := range rows {
		var item contracts.EvidenceItem
		if err := json.Unmarshal(row, &item); err != nil {
			t.Fatal(err)
		}
		if item.StudioStart != "" || item.StudioEnd != "" {
			t.Fatal("failed seal published only part of its timing metadata", item)
		}
		_, _, release, err := a.Evidence.ReadModelOwned(ctx, item.EvidenceID, "w")
		if err != nil {
			t.Fatal("earlier durable capture became unreadable", err)
		}
		release()
	}
	if a.Store.DispatchError() == nil {
		t.Fatal("real seal failure did not fence durability")
	}
	if _, err = a.Input(ctx, "w", hold.HoldID, "", "after-seal-failure", "launch", map[string]any{"app": "dev.vilox.fixture"}, ""); err == nil || err.Error() != "STUDIO_DURABILITY_UNAVAILABLE" || len(p.Commands()) != 0 {
		t.Fatal("failed observation seal allowed a later external effect", err)
	}
}

func TestCandidateRejectsOwnershipChangesDuringRead(t *testing.T) {
	for _, mode := range []string{"hold", "connection", "fenced"} {
		t.Run(mode, func(t *testing.T) {
			a, p, hold := compoundFixture(t)
			ctx := context.Background()
			scope, err := a.nativeScope(ctx, "w", hold.HoldID, "")
			if err != nil {
				t.Fatal(err)
			}
			p.candidate = func(ctx context.Context, _ int, _ *contracts.NativeCandidate) error {
				lane := a.lane(hold.DeviceID)
				lane.Lock()
				defer lane.Unlock()
				if mode == "hold" {
					current, err := a.Hold(ctx, hold.HoldID, "w")
					if err != nil {
						return err
					}
					current.State = "released"
					return a.Store.Put(ctx, "hold", current.HoldID, "w", current)
				}
				current, err := a.Device(ctx, hold.DeviceID)
				if err != nil {
					return err
				}
				if mode == "connection" {
					current.SessionID = "replacement"
				} else {
					current.Fenced = true
				}
				return a.Store.Put(ctx, "device", current.DeviceID, "", current)
			}
			observation, err := scope.readFacts(ctx, false, providers.CaptureOptions{})
			if err == nil || observation.DeviceID != "" || scope.capture != nil || len(scope.observations) != 0 || len(p.inputs()) != 0 {
				t.Fatal("candidate adopted changed ownership from a later lane generation", observation, err)
			}
			code := "ACTIONABILITY_IDENTITY_CHANGED"
			if mode == "fenced" {
				code = "INPUT_FENCED"
			}
			if err.Error() != code {
				t.Fatal("ownership change lost its cause", mode, err)
			}
		})
	}
}
