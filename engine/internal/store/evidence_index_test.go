package store

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"errors"
	"strconv"
	"testing"
	"time"
)

func indexedItem(id, workspace, hash string, size int64) contracts.EvidenceItem {
	return contracts.EvidenceItem{EvidenceID: id, WorkspaceID: workspace, Kind: "response_body", Hash: hash, Size: strconv.FormatInt(size, 10), Availability: "available", Sensitive: true, CreatedAt: Now(), ExpiresAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)}
}
func seedIndexedObject(t *testing.T, s *Store, seed string, size int64) string {
	t.Helper()
	body := bytes.Repeat([]byte(seed), int(size)/len(seed)+1)[:size]
	hash := evidenceObjectHash(body)
	if _, err := s.DB.ExecContext(context.Background(), "INSERT INTO evidence_objects(hash,size,data) VALUES(?,?,?) ON CONFLICT(hash) DO NOTHING", hash, len(body), body); err != nil {
		t.Fatal(err)
	}
	return hash
}
func requireUsage(t *testing.T, s *Store, workspace string, want int64) {
	t.Helper()
	actual, err := s.EvidenceUsage(context.Background(), workspace)
	if err != nil || actual != want {
		t.Fatal(workspace, actual, want, err)
	}
}

func TestEvidenceIndexCountsUpdatesDeletesAndSharedWorkspaceObjects(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	hash := seedIndexedObject(t, s, "a", 7)
	a, b, c := indexedItem("a", "one", hash, 7), indexedItem("b", "one", hash, 7), indexedItem("c", "two", hash, 7)
	for _, item := range []contracts.EvidenceItem{a, b, c} {
		if err = s.Put(ctx, "evidence", item.EvidenceID, item.WorkspaceID, item); err != nil {
			t.Fatal(err)
		}
	}
	requireUsage(t, s, "one", 7)
	requireUsage(t, s, "two", 7)
	a.Hash = seedIndexedObject(t, s, "b", 11)
	a.Size = "11"
	if err = s.Put(ctx, "evidence", a.EvidenceID, "one", a); err != nil {
		t.Fatal(err)
	}
	requireUsage(t, s, "one", 18)
	b.Availability = "expired"
	if err = s.Put(ctx, "evidence", b.EvidenceID, "one", b); err != nil {
		t.Fatal(err)
	}
	requireUsage(t, s, "one", 11)
	if referenced, err := s.EvidenceObjectReferenced(ctx, hash); err != nil || !referenced {
		t.Fatal("foreign workspace lost shared object", referenced, err)
	}
	revision, err := s.Get(ctx, "evidence", c.EvidenceID, &c)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Batch(ctx, []Doc{{Kind: "evidence", ID: c.EvidenceID, Workspace: "two", Expected: &revision, Delete: true}}, "evidence.deleted", c.EvidenceID, nil); err != nil {
		t.Fatal(err)
	}
	requireUsage(t, s, "two", 0)
	if referenced, err := s.EvidenceObjectReferenced(ctx, hash); err != nil || referenced {
		t.Fatal("last object reference leaked", referenced, err)
	}
	if _, err = s.Get(ctx, "evidence", c.EvidenceID, &c); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestEvidenceProjectionAndQuotaRollbackWithItsDocumentAndEvents(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	item := indexedItem("rollback", "w", seedIndexedObject(t, s, "c", 10), 10)
	missing := int64(1)
	err = s.Batch(ctx, []Doc{{Kind: "evidence", ID: item.EvidenceID, Workspace: "w", Value: item}, {Kind: "workspace", ID: "missing", Workspace: "w", Expected: &missing, ReadOnly: true}}, "must.rollback", item.EvidenceID, nil)
	if !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	requireUsage(t, s, "w", 0)
	if found, err := s.EvidenceObjectReferenced(ctx, item.Hash); err != nil || found {
		t.Fatal(found, err)
	}
	limit := int64(9)
	s.EvidenceState().Gate.Lock()
	err = s.BatchEvidence(ctx, []Doc{{Kind: "evidence", ID: item.EvidenceID, Workspace: "w", Value: item}}, "quota.rejected", item.EvidenceID, nil, EvidenceGuard{Workspace: "w", QuotaBytes: &limit})
	s.EvidenceState().Gate.Unlock()
	if !errors.Is(err, ErrEvidenceQuota) {
		t.Fatal(err)
	}
	requireUsage(t, s, "w", 0)
	if _, err = s.Get(ctx, "evidence", item.EvidenceID, &item); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if seq, err := s.Seq(ctx); err != nil || seq != "0" || s.DispatchError() != nil {
		t.Fatal(seq, err, s.DispatchError())
	}
}

func TestEvidenceReferenceGuardRejectsViewInsertedAfterProtectionRead(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	item := indexedItem("leased", "w", seedIndexedObject(t, s, "d", 10), 10)
	if err = s.Put(ctx, "evidence", item.EvidenceID, "w", item); err != nil {
		t.Fatal(err)
	}
	revision, err := s.Get(ctx, "evidence", item.EvidenceID, &item)
	if err != nil {
		t.Fatal(err)
	}
	refs, err := s.EvidenceReferenceRevision(ctx, "w")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Put(ctx, "view_lease", "new-view", "w", map[string]any{"evidenceIds": []string{item.EvidenceID}}); err != nil {
		t.Fatal(err)
	}
	item.Availability = "expired"
	s.EvidenceState().Gate.Lock()
	err = s.BatchEvidence(ctx, []Doc{{Kind: "evidence", ID: item.EvidenceID, Workspace: "w", Value: item, Expected: &revision}}, "stale.collect", item.EvidenceID, nil, EvidenceGuard{Workspace: "w", ReferenceRevision: &refs})
	s.EvidenceState().Gate.Unlock()
	if !errors.Is(err, ErrConflict) {
		t.Fatal("new reference escaped atomic retention guard", err)
	}
	requireUsage(t, s, "w", 10)
	if _, err = s.Get(ctx, "evidence", item.EvidenceID, &item); err != nil || item.Availability != "available" {
		t.Fatal(item, err)
	}
}

func TestEvidenceIndexRebuildReconcilesDerivedStateWithoutRewritingDocs(t *testing.T) {
	root := t.TempDir()
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	item := indexedItem("persisted", "w", seedIndexedObject(t, s, "e", 17), 17)
	if err = s.Put(ctx, "evidence", item.EvidenceID, "w", item); err != nil {
		t.Fatal(err)
	}
	revision, err := s.Get(ctx, "evidence", item.EvidenceID, &item)
	if err != nil {
		t.Fatal(err)
	}
	seq, _ := s.Seq(ctx)
	if _, err = s.DB.ExecContext(ctx, "UPDATE evidence_workspace_usage SET bytes=0; UPDATE evidence_object_refs SET refs=99"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	requireUsage(t, s, "w", 17)
	after, err := s.Get(ctx, "evidence", item.EvidenceID, &item)
	if err != nil || after != revision {
		t.Fatal("rebuild changed authoritative document", after, err)
	}
	afterSeq, _ := s.Seq(ctx)
	if afterSeq != seq {
		t.Fatal("rebuild emitted synthetic source events", seq, afterSeq)
	}
	var count int
	if err = s.DB.QueryRowContext(ctx, "SELECT refs FROM evidence_object_refs WHERE hash=?", item.Hash).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}
