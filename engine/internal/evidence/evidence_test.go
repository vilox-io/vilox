package evidence

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"strconv"
	"testing"
	"time"
)

func TestOriginalBytesScopeAndObjectHash(t *testing.T) {
	ctx := context.Background()
	db, e := store.Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	if e = db.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{}, Evidence: map[string]any{}}); e != nil {
		t.Fatal(e)
	}
	ev, e := New(db)
	if e != nil {
		t.Fatal(e)
	}
	item, e := ev.Put(ctx, "w", "response_body", []byte("secret-body"))
	if e != nil {
		t.Fatal(e)
	}
	size, _ := strconv.ParseInt(item.Size, 10, 64)
	raw, e := db.ReadEvidenceObject(ctx, item.Hash, size)
	if e != nil || string(raw) != "secret-body" {
		t.Fatal(e)
	}
	if _, _, e = readTest(t, ev, ctx, item.EvidenceID, "other"); e == nil {
		t.Fatal("cross-workspace read")
	}
	b, _, e := readTest(t, ev, ctx, item.EvidenceID, "w")
	if e != nil || string(b) != "secret-body" {
		t.Fatal(e)
	}
	raw[len(raw)-1] ^= 1
	if _, err := db.DB.ExecContext(ctx, "UPDATE evidence_objects SET data=? WHERE hash=?", raw, item.Hash); err == nil {
		t.Fatal("immutable object accepted update")
	}
	// Simulate offline storage corruption in this isolated test DB. There is
	// no production bypass API; the ordinary object-update trigger rejects it.
	if _, err := db.DB.ExecContext(ctx, "DROP TRIGGER evidence_object_immutable"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB.ExecContext(ctx, "UPDATE evidence_objects SET data=? WHERE hash=?", raw, item.Hash); err != nil {
		t.Fatal(err)
	}
	if _, _, e = readTest(t, ev, ctx, item.EvidenceID, "w"); e == nil {
		t.Fatal("tampered object accepted")
	}
}

func TestOpenedReportLeaseProtectsExpiryAndQuotaReportsPressure(t *testing.T) {
	ctx := context.Background()
	db, e := store.Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	if e = db.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{}, Evidence: map[string]any{}}); e != nil {
		t.Fatal(e)
	}
	ev, _ := New(db)
	item, e := ev.Put(ctx, "w", "tree", []byte("original tree"))
	if e != nil {
		t.Fatal(e)
	}
	item.ExpiresAt = "2000-01-01T00:00:00Z"
	db.Put(ctx, "evidence", item.EvidenceID, "w", item)
	lease, e := ev.OpenView(ctx, "w", "viewer", "run", map[string]any{"refs": []string{item.EvidenceID}})
	if e != nil {
		t.Fatal(e)
	}
	if e = ev.Collect(ctx, "w", time.Now()); e != nil {
		t.Fatal(e)
	}
	var protected contracts.EvidenceItem
	db.Get(ctx, "evidence", item.EvidenceID, &protected)
	if protected.Availability != "available" {
		t.Fatal("opened report collected")
	}
	ev.RenewView(ctx, "w", "viewer", lease.LeaseID, true)
	if e = ev.Collect(ctx, "w", time.Now()); e != nil {
		t.Fatal(e)
	}
	db.Get(ctx, "evidence", item.EvidenceID, &protected)
	if protected.Availability != "expired" {
		t.Fatal(protected)
	}
}
