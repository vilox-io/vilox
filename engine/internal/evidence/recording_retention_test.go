package evidence

import (
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
)

func TestReplayArchiveKeepsItsSourcesUntilArchiveRetentionExpires(t *testing.T) {
	ev, _ := evidenceFixture(t)
	ctx := t.Context()
	source, err := ev.Put(ctx, "w", "response_body", []byte("original response"))
	if err != nil {
		t.Fatal(err)
	}
	archive, err := ev.Put(ctx, "w", "network_replay", []byte("immutable archive"))
	if err != nil {
		t.Fatal(err)
	}
	// The source may predate completion of a long recording window.
	source.ExpiresAt = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	if err := ev.DB.Put(ctx, "evidence", source.EvidenceID, "w", source); err != nil {
		t.Fatal(err)
	}
	before, err := ev.DB.EvidenceReferenceRevision(ctx, "w")
	if err != nil {
		t.Fatal(err)
	}
	recording := contracts.NetworkRecording{RecordingID: "recording", State: "complete", ArchiveEvidenceID: archive.EvidenceID, EvidenceRefs: []string{source.EvidenceID, archive.EvidenceID}}
	if err := ev.DB.Put(ctx, "network_recording", recording.RecordingID, "w", recording); err != nil {
		t.Fatal(err)
	}
	after, err := ev.DB.EvidenceReferenceRevision(ctx, "w")
	if err != nil || after <= before {
		t.Fatal("recording publication did not invalidate GC reference snapshot", before, after, err)
	}
	if err := ev.Collect(ctx, "w", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readTest(t, ev, ctx, source.EvidenceID, "w"); err != nil {
		t.Fatal("archive lost its source in caller handoff", err)
	}
	if err := ev.Collect(ctx, "w", time.Now().Add(100*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readTest(t, ev, ctx, source.EvidenceID, "w"); err == nil {
		t.Fatal("expired archive permanently pinned its sources")
	}
}
