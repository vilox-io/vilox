package evidence

import (
	"context"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func TestObservationRetainedThroughResultHandoffUntilHoldRelease(t *testing.T) {
	ev, _ := evidenceFixture(t)
	ctx := context.Background()
	item, err := ev.Put(ctx, "w", "tree", []byte("actual collected tree"))
	if err != nil {
		t.Fatal(err)
	}
	hold := contracts.Hold{HoldID: "hold", DeviceID: "device", WorkspaceID: "w", State: "active"}
	observation := contracts.Observation{ObsID: "capture", DeviceID: hold.DeviceID, Origin: contracts.ObservationOrigin{HoldID: hold.HoldID}, TreeRef: item.EvidenceID, ScreenshotRef: item.EvidenceID, Projection: "combined"}
	if err = ev.DB.Put(ctx, "observation", observation.ObsID, "w", observation); err != nil {
		t.Fatal(err)
	}
	operation := contracts.NativeOperationJournal{OperationID: "operation", WorkspaceID: "w", DeviceID: hold.DeviceID, HoldID: hold.HoldID,
		Outcome: contracts.NativeOperationOutcome{OperationID: "operation", Status: "running", EvidenceRefs: []string{item.EvidenceID}}}
	if err = ev.DB.Put(ctx, "hold", hold.HoldID, "w", hold); err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"running", "complete"} {
		operation.Outcome.Status = status
		if status == "complete" {
			operation.FinishedAt = store.Now()
		}
		if err = ev.DB.Put(ctx, "native_operation", operation.OperationID, "w", operation); err != nil {
			t.Fatal(err)
		}
		if err = ev.Collect(ctx, "w", time.Now().Add(91*24*time.Hour)); err != nil {
			t.Fatal(err)
		}
		if _, _, err = readTest(t, ev, ctx, item.EvidenceID, "w"); err != nil {
			t.Fatal(status, "lost referenced capture", err)
		}
	}
	// The existing run takes the references before its native hold closes.
	if err = ev.DB.Put(ctx, "attempt", "attempt", "w", contracts.Attempt{AttemptID: "attempt", EvidenceRefs: []string{item.EvidenceID}}); err != nil {
		t.Fatal(err)
	}
	run := contracts.Run{RunID: "run", WorkspaceID: "w", AttemptIDs: []string{"attempt"}}
	if err = ev.DB.Put(ctx, "run", run.RunID, "w", run); err != nil {
		t.Fatal(err)
	}
	hold.State = "released"
	if err = ev.DB.Put(ctx, "hold", hold.HoldID, "w", hold); err != nil {
		t.Fatal(err)
	}
	if err = ev.Collect(ctx, "w", time.Now().Add(91*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, _, err = readTest(t, ev, ctx, item.EvidenceID, "w"); err != nil {
		t.Fatal("hold-to-attempt handoff lost capture", err)
	}
	run.SealedAt = store.Now()
	if err = ev.DB.Put(ctx, "run", run.RunID, "w", run); err != nil {
		t.Fatal(err)
	}
	if err = ev.Collect(ctx, "w", time.Now().Add(91*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, _, err = readTest(t, ev, ctx, item.EvidenceID, "w"); err == nil {
		t.Fatal("finished journal became a permanent retention owner")
	}
}
