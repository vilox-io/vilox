package evidence

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRawExpiryIsImmediateWhileWALReclamationWaitsForActualReader(t *testing.T) {
	ev, _, _ := policyStore(t)
	ctx := context.Background()
	item, err := ev.Put(ctx, "w", "response_body", bytes.Repeat([]byte("raw-fixture"), 96<<10), true, "unmasked")
	if err != nil {
		t.Fatal(err)
	}
	entered, resume, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		_, _, err := ev.DB.Snapshot(ctx, func(snapshot context.Context) (any, error) {
			var prior contracts.EvidenceItem
			if _, err := ev.DB.Get(snapshot, "evidence", item.EvidenceID, &prior); err != nil {
				return nil, err
			}
			close(entered)
			<-resume
			return prior, nil
		})
		done <- err
	}()
	resumed := false
	defer func() {
		if !resumed {
			close(resume)
			<-done
		}
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("read-only snapshot did not establish its actual WAL view")
	}
	item.ExpiresAt = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	if err := ev.DB.Put(ctx, "evidence", item.EvidenceID, "w", item); err != nil {
		t.Fatal(err)
	}
	if err := ev.Collect(ctx, "w", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, _, release, err := ev.ReadOwned(ctx, item.EvidenceID, "w", "new-reader", true); err == nil || release != nil {
		t.Fatal("expired raw object remained available to a new API read")
	}
	var objects int
	if err := ev.DB.DB.QueryRowContext(ctx, "SELECT count(*) FROM evidence_objects WHERE hash=?", item.Hash).Scan(&objects); err != nil || objects != 0 {
		t.Fatal("logical expiry left a current BLOB row", objects, err)
	}
	var busy, logFrames, checkpointed int
	if err := ev.DB.DB.QueryRowContext(ctx, "PRAGMA wal_checkpoint(PASSIVE)").Scan(&busy, &logFrames, &checkpointed); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(filepath.Join(ev.DB.Root, "state.sqlite-wal"))
	if err != nil || checkpointed >= logFrames || before.Size() == 0 {
		t.Fatal("an active reader was falsely reported physically reclaimed", busy, logFrames, checkpointed, err)
	}
	t.Logf("held reader: busy=%d logFrames=%d checkpointed=%d WALbytes=%d", busy, logFrames, checkpointed, before.Size())
	close(resume)
	resumed = true
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := ev.DB.DB.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logFrames, &checkpointed); err != nil || busy != 0 {
		t.Fatal(busy, logFrames, checkpointed, err)
	}
	after, err := os.Stat(filepath.Join(ev.DB.Root, "state.sqlite-wal"))
	if err != nil || after.Size() != 0 {
		t.Fatal("completed truncate did not actually reclaim WAL length", err)
	}
	t.Logf("reader ended: busy=%d logFrames=%d checkpointed=%d WALbytes=%d; no forensic-erasure claim", busy, logFrames, checkpointed, after.Size())
}

func TestReadOwnedKeepsReservationUntilConsumerRelease(t *testing.T) {
	ev, _, _ := policyStore(t)
	ctx := context.Background()
	item, err := ev.Put(ctx, "w", "response_body", []byte("owned response"), true, "unmasked")
	if err != nil {
		t.Fatal(err)
	}
	data, _, release, err := ev.ReadOwned(ctx, item.EvidenceID, "w", "consumer", true)
	if err != nil || release == nil || string(data) != "owned response" {
		t.Fatal(err)
	}
	defer release()
	state := ev.DB.EvidenceState()
	state.ReadGate.Lock()
	used := state.ReadBytes
	state.ReadGate.Unlock()
	if used == 0 {
		t.Fatal("read returned bytes after releasing their reservation")
	}
	release()
	release()
	state.ReadGate.Lock()
	defer state.ReadGate.Unlock()
	if state.ReadBytes != 0 {
		t.Fatal("consumer release leaked its reservation", state.ReadBytes)
	}
}
