package store

import (
	"bytes"
	"context"
	"errors"
	"testing"
)

func TestEvidenceGroupSavepointsIsolateConflictsQuotaAndEvents(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	missing := int64(1)
	limit := int64(10)
	badBody := bytes.Repeat([]byte("1"), 11)
	bad := indexedItem("too-large", "w", evidenceObjectHash(badBody), 11)
	goodBody := bytes.Repeat([]byte("2"), 7)
	good := indexedItem("good", "w", evidenceObjectHash(goodBody), 7)
	groups := []EvidenceCommit{
		{Docs: []Doc{{Kind: "view", ID: "missing", Workspace: "w", Expected: &missing, ReadOnly: true}}, Events: []EventData{{Workspace: "w", Kind: "bad.conflict"}}, Guard: EvidenceGuard{Workspace: "w"}},
		{Objects: []EvidenceObject{{Hash: bad.Hash, Data: badBody}}, Docs: []Doc{{Kind: "evidence", ID: bad.EvidenceID, Workspace: "w", Value: bad}}, Events: []EventData{{Workspace: "w", Kind: "bad.quota"}}, Guard: EvidenceGuard{Workspace: "w", QuotaBytes: &limit}},
		{Objects: []EvidenceObject{{Hash: good.Hash, Data: goodBody}}, Docs: []Doc{{Kind: "evidence", ID: good.EvidenceID, Workspace: "w", Value: good}, {Kind: "flow", ID: "flow", Workspace: "w", Value: map[string]any{"bodyRef": good.EvidenceID}}}, Events: []EventData{{Workspace: "w", Kind: "evidence.updated", Subject: good.EvidenceID}, {Workspace: "w", Kind: "flow.updated", Subject: "flow"}}, Guard: EvidenceGuard{Workspace: "w", QuotaBytes: &limit}},
	}
	s.EvidenceState().Gate.Lock()
	results, err := s.CommitEvidenceGroups(ctx, groups)
	s.EvidenceState().Gate.Unlock()
	if err != nil || len(results) != 3 || !errors.Is(results[0].Err, ErrConflict) || !errors.Is(results[1].Err, ErrEvidenceQuota) || results[2].Err != nil {
		t.Fatal(results, err)
	}
	requireUsage(t, s, "w", 7)
	var value any
	if _, err = s.Get(ctx, "evidence", bad.EvidenceID, &value); !errors.Is(err, ErrNotFound) {
		t.Fatal("quota savepoint leaked a doc", err)
	}
	events, err := s.Events(ctx, 0, "w", 10)
	if err != nil || len(events) != 2 || events[0].Kind != "evidence.updated" || events[1].Kind != "flow.updated" {
		t.Fatal(events, err)
	}
}

func TestEvidenceGroupStorageFailureRollsBackEveryJob(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if _, err = s.DB.ExecContext(ctx, `CREATE TRIGGER abort_group BEFORE INSERT ON events WHEN NEW.kind='fail' BEGIN SELECT RAISE(ABORT,'injected group failure'); END;`); err != nil {
		t.Fatal(err)
	}
	body := bytes.Repeat([]byte("3"), 7)
	item := indexedItem("rollback-group", "w", evidenceObjectHash(body), 7)
	groups := []EvidenceCommit{{Objects: []EvidenceObject{{Hash: item.Hash, Data: body}}, Docs: []Doc{{Kind: "evidence", ID: item.EvidenceID, Workspace: "w", Value: item}}, Events: []EventData{{Workspace: "w", Kind: "evidence.updated"}}, Guard: EvidenceGuard{Workspace: "w"}}, {Events: []EventData{{Workspace: "w", Kind: "fail"}}, Guard: EvidenceGuard{Workspace: "w"}}}
	s.EvidenceState().Gate.Lock()
	_, err = s.CommitEvidenceGroups(ctx, groups)
	s.EvidenceState().Gate.Unlock()
	if err == nil {
		t.Fatal("failed shared commit returned success")
	}
	requireUsage(t, s, "w", 0)
	var value any
	if _, err = s.Get(ctx, "evidence", item.EvidenceID, &value); !errors.Is(err, ErrNotFound) {
		t.Fatal("failed shared commit leaked source doc", err)
	}
	if seq, err := s.Seq(ctx); err != nil || seq != "0" || s.DispatchError() == nil {
		t.Fatal(seq, err, s.DispatchError())
	}
}
