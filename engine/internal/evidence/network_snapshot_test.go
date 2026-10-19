package evidence

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"testing"
	"time"
)

func TestManualSnapshotProtectsHistoricalEvidenceWithoutExtendingRawRetention(t *testing.T) {
	ev, _, _ := rawExportFixture(t)
	ctx := context.Background()
	masked, err := ev.Put(ctx, "w", "response_body", []byte("public"), false, "masked")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := ev.Put(ctx, "w", "response_body", []byte("private"), true, "unmasked")
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []*contracts.EvidenceItem{&masked, &raw} {
		item.ExpiresAt = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
		if err = ev.DB.Put(ctx, "evidence", item.EvidenceID, "w", *item); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := map[string]any{"workspaceId": "w", "expiresAt": time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano), "flows": []any{map[string]any{"body": masked.EvidenceID, "rawBody": raw.EvidenceID}}}
	if err = ev.DB.Put(ctx, "manual_network_snapshot", "snapshot", "w", snapshot); err != nil {
		t.Fatal(err)
	}
	if err = ev.Collect(ctx, "w", time.Now()); err != nil {
		t.Fatal(err)
	}
	var stored contracts.EvidenceItem
	_, _ = ev.DB.Get(ctx, "evidence", masked.EvidenceID, &stored)
	if stored.Availability != "available" {
		t.Fatal("snapshot evidence lost with old binding", stored)
	}
	_, _ = ev.DB.Get(ctx, "evidence", raw.EvidenceID, &stored)
	if stored.Availability != "expired" {
		t.Fatal("snapshot extended raw retention", stored)
	}
	snapshot["expiresAt"] = time.Now().Add(-time.Second).UTC().Format(time.RFC3339Nano)
	if err = ev.DB.Put(ctx, "manual_network_snapshot", "snapshot", "w", snapshot); err != nil {
		t.Fatal(err)
	}
	if err = ev.Collect(ctx, "w", time.Now()); err != nil {
		t.Fatal(err)
	}
	_, _ = ev.DB.Get(ctx, "evidence", masked.EvidenceID, &stored)
	if stored.Availability != "expired" {
		t.Fatal("expired snapshot pinned evidence forever", stored)
	}
}
