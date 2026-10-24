package evidence

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"testing"
	"time"
)

func TestManualSnapshotProtectsLiveEvidenceWithoutExtendingRetention(t *testing.T) {
	ev, _, _ := exportFixture(t)
	ctx := context.Background()
	live, err := ev.Put(ctx, "w", "response_body", []byte("live-body"))
	if err != nil {
		t.Fatal(err)
	}
	expired, err := ev.Put(ctx, "w", "response_body", []byte("expired-body"))
	if err != nil {
		t.Fatal(err)
	}
	expired.ExpiresAt = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	if err = ev.DB.Put(ctx, "evidence", expired.EvidenceID, "w", expired); err != nil {
		t.Fatal(err)
	}

	snapshot := map[string]any{"workspaceId": "w", "expiresAt": time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano), "flows": []any{map[string]any{"body": live.EvidenceID, "expiredBody": expired.EvidenceID}}}
	if err = ev.DB.Put(ctx, "manual_network_snapshot", "snapshot", "w", snapshot); err != nil {
		t.Fatal(err)
	}
	if err = ev.Collect(ctx, "w", time.Now()); err != nil {
		t.Fatal(err)
	}
	var stored contracts.EvidenceItem
	_, _ = ev.DB.Get(ctx, "evidence", live.EvidenceID, &stored)
	if stored.Availability != "available" {
		t.Fatal("snapshot evidence lost with old binding", stored)
	}
	_, _ = ev.DB.Get(ctx, "evidence", expired.EvidenceID, &stored)
	if stored.Availability != "expired" {
		t.Fatal("snapshot extended object retention", stored)
	}
	live.ExpiresAt = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	if err = ev.DB.Put(ctx, "evidence", live.EvidenceID, "w", live); err != nil {
		t.Fatal(err)
	}
	snapshot["expiresAt"] = time.Now().Add(-time.Second).UTC().Format(time.RFC3339Nano)
	if err = ev.DB.Put(ctx, "manual_network_snapshot", "snapshot", "w", snapshot); err != nil {
		t.Fatal(err)
	}
	if err = ev.Collect(ctx, "w", time.Now()); err != nil {
		t.Fatal(err)
	}
	_, _ = ev.DB.Get(ctx, "evidence", live.EvidenceID, &stored)
	if stored.Availability != "expired" {
		t.Fatal("expired snapshot pinned evidence forever", stored)
	}
}
