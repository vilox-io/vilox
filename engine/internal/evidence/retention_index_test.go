package evidence

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestRoutinePublicationDoesNotEnumerateUnrelatedActiveReferences(t *testing.T) {
	ev, _, _ := rawExportFixture(t)
	ctx := context.Background()
	// A broken active attempt reference must be diagnosed if eviction needs its
	// protection set, but it cannot force every unrelated normal Put to scan it.
	if err := ev.DB.Put(ctx, "run", "active", "w", contracts.Run{RunID: "active", WorkspaceID: "w", AttemptIDs: []string{"not-yet-published"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := ev.Put(ctx, "w", "response_body", []byte("new ordinary evidence"), true, "unmasked"); err != nil {
		t.Fatal("normal publication enumerated active references", err)
	}
}

func TestPinnedPublicationIsProtectedBeforeItsWakeCanCollectThroughAnotherFacade(t *testing.T) {
	ev, _, _ := rawExportFixture(t)
	ctx := context.Background()
	other, err := New(ev.DB, ev.Privacy)
	if err != nil {
		t.Fatal(err)
	}
	wake := ev.DB.Wake()
	collected := make(chan error, 1)
	go func() { <-wake; collected <- other.Collect(ctx, "w", time.Now().Add(8*24*time.Hour)) }()
	item, release, err := ev.PutPinned(ctx, "w", "response_body", []byte("atomically pinned"), true, "unmasked")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := <-collected; err != nil {
		t.Fatal(err)
	}
	if _, _, err := readTest(t, other, ctx, item.EvidenceID, "w", "reader", true); err != nil {
		t.Fatal("publication wake preceded its protective pin", err)
	}
	release()
	release()
	if err = other.Collect(ctx, "w", time.Now().Add(8*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, _, err = readTest(t, ev, ctx, item.EvidenceID, "w", "reader", true); err == nil {
		t.Fatal("released pin survived collection")
	}
}

func TestConcurrentPinnedPublishersCannotExceedWorkspaceQuota(t *testing.T) {
	ev, _, _ := rawExportFixture(t)
	ctx := context.Background()
	var w contracts.Workspace
	if _, err := ev.DB.Get(ctx, "workspace", "w", &w); err != nil {
		t.Fatal(err)
	}
	w.Privacy = map[string]any{"maxBytes": "1048576"}
	if err := ev.DB.Put(ctx, "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	other, err := New(ev.DB, ev.Privacy)
	if err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	releases := make(chan func(), 8)
	failures := make(chan error, 8)
	for i := 0; i < 8; i++ {
		group.Add(1)
		go func(i int) {
			defer group.Done()
			target := ev
			if i%2 != 0 {
				target = other
			}
			_, release, err := target.PutPinned(ctx, "w", "response_body", bytes.Repeat([]byte{byte(i)}, 256<<10), true, "unmasked")
			if err != nil {
				failures <- err
				return
			}
			releases <- release
		}(i)
	}
	group.Wait()
	close(releases)
	close(failures)
	success := 0
	for release := range releases {
		success++
		defer release()
	}
	for err := range failures {
		if !errors.Is(err, store.ErrEvidenceQuota) {
			t.Fatal(err)
		}
	}
	usage, err := ev.DB.EvidenceUsage(ctx, "w")
	if err != nil || success != 3 || usage != 3*((256<<10)+28) || ev.DB.DispatchError() != nil {
		t.Fatal(success, usage, err, ev.DB.DispatchError())
	}
}

func TestCrossWorkspaceSharedObjectSurvivesOtherWorkspaceExpiry(t *testing.T) {
	ev, _, _ := rawExportFixture(t)
	ctx := context.Background()
	if err := ev.DB.Put(ctx, "workspace", "other", "other", contracts.Workspace{WorkspaceID: "other", Policy: map[string]any{}, Privacy: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	a, err := ev.Put(ctx, "w", "response_body", []byte("shared-public-bytes"), false, "masked")
	if err != nil {
		t.Fatal(err)
	}
	b, err := ev.Put(ctx, "other", "response_body", []byte("shared-public-bytes"), false, "masked")
	if err != nil {
		t.Fatal(err)
	}
	if a.Hash != b.Hash {
		t.Fatal("test did not share physical object")
	}
	a.ExpiresAt = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	if err = ev.DB.Put(ctx, "evidence", a.EvidenceID, "w", a); err != nil {
		t.Fatal(err)
	}
	if err = ev.Collect(ctx, "w", time.Now()); err != nil {
		t.Fatal(err)
	}
	if data, _, err := readTest(t, ev, ctx, b.EvidenceID, "other", "reader", false); err != nil || string(data) != "shared-public-bytes" {
		t.Fatal("foreign available reference was unlinked", string(data), err)
	}
	usage, err := ev.DB.EvidenceUsage(ctx, "other")
	if err != nil || usage != int64(len("shared-public-bytes")) {
		t.Fatal(usage, err)
	}
}

func TestBlobReopenPreservesAvailableEvidenceWithoutFileFallback(t *testing.T) {
	ev, _, _ := rawExportFixture(t)
	ctx := context.Background()
	item, err := ev.Put(ctx, "w", "response_body", []byte("keep"), true, "unmasked")
	if err != nil {
		t.Fatal(err)
	}
	root := ev.DB.Root
	if err = ev.DB.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	reopened, err := New(db, ev.Privacy)
	if err != nil {
		t.Fatal(err)
	}
	if body, _, err := readTest(t, reopened, ctx, item.EvidenceID, "w", "reader", true); err != nil || string(body) != "keep" {
		t.Fatal("reopen lost an atomic object", string(body), err)
	}
	if _, err := os.Stat(filepath.Join(root, "objects")); !os.IsNotExist(err) {
		t.Fatal("obsolete file representation was created", err)
	}
}

func TestEvidenceCommitFailureRollsBackProjectionAndItsNewBlob(t *testing.T) {
	ev, _, _ := policyStore(t)
	ctx := context.Background()
	if _, err := ev.DB.DB.ExecContext(ctx, `CREATE TRIGGER reject_evidence_event BEFORE INSERT ON events WHEN NEW.kind='evidence.updated' BEGIN SELECT RAISE(ABORT,'injected evidence commit failure'); END;`); err != nil {
		t.Fatal(err)
	}
	_, release, err := ev.PutPinned(ctx, "w", "response_body", []byte("must not become available"), true, "unmasked")
	if err == nil || release != nil {
		t.Fatal("failed commit returned a published pin", err)
	}
	usage, err := ev.DB.EvidenceUsage(ctx, "w")
	if err != nil || usage != 0 {
		t.Fatal("failed transaction leaked quota", usage, err)
	}
	for _, kind := range []string{"evidence", "evidence_policy"} {
		rows, err := ev.DB.List(ctx, kind, "w")
		if err != nil || len(rows) != 0 {
			t.Fatal("failed commit leaked authoritative metadata", kind, len(rows), err)
		}
	}
	var objects int
	if err := ev.DB.DB.QueryRowContext(ctx, "SELECT count(*) FROM evidence_objects").Scan(&objects); err != nil || objects != 0 {
		t.Fatal("failed stage left object bytes", objects, err)
	}

	if ev.DB.DispatchError() == nil {
		t.Fatal("durable storage failure did not fence later effects")
	}
}

func TestActiveRunAndCapturedPinRetainEvidenceUntilTheirActualRelease(t *testing.T) {
	ev, _, _ := policyStore(t)
	ctx := context.Background()
	capture := policyCapture(t, ev)
	item, release, err := ev.PutCapturedPinned(ctx, "w", "tree", capture)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err = ev.DB.Put(ctx, "attempt", "attempt", "w", contracts.Attempt{AttemptID: "attempt", EvidenceRefs: []string{item.EvidenceID}}); err != nil {
		t.Fatal(err)
	}
	run := contracts.Run{RunID: "run", WorkspaceID: "w", AttemptIDs: []string{"attempt"}}
	if err = ev.DB.Put(ctx, "run", run.RunID, "w", run); err != nil {
		t.Fatal(err)
	}
	release()
	if err = ev.Collect(ctx, "w", time.Now().Add(91*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, _, err = readTest(t, ev, ctx, item.EvidenceID, "w", "reader", false); err != nil {
		t.Fatal("active run lost captured evidence", err)
	}
	run.SealedAt = store.Now()
	if err = ev.DB.Put(ctx, "run", run.RunID, "w", run); err != nil {
		t.Fatal(err)
	}
	if err = ev.Collect(ctx, "w", time.Now().Add(91*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, _, err = readTest(t, ev, ctx, item.EvidenceID, "w", "reader", false); err == nil {
		t.Fatal("sealed run extended retention without a live lease")
	}
}
