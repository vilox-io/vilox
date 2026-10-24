package store

import (
	"bytes"
	"context"
	"errors"
	"testing"
)

func TestSingleEvidenceCommitKeepsAtomicRollbackAndReservation(t *testing.T) {
	for _, mode := range []string{"success", "quota", "late-conflict", "storage-failure"} {
		t.Run(mode, func(t *testing.T) {
			s, err := Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			ctx := context.Background()
			body := []byte("one-job")
			item := indexedItem("single", "w", evidenceObjectHash(body), int64(len(body)))
			group := EvidenceCommit{
				Objects: []EvidenceObject{{Hash: item.Hash, Data: body}},
				Docs: []Doc{{Kind: "evidence", ID: item.EvidenceID, Workspace: "w", Value: item},
					{Kind: "flow", ID: "single-flow", Workspace: "w", Value: map[string]any{"bodyRef": item.EvidenceID}}},
				Events: []EventData{{Workspace: "w", Kind: "evidence.updated", Subject: item.EvidenceID},
					{Workspace: "w", Kind: "flow.updated", Subject: "single-flow"}},
				Guard: EvidenceGuard{Workspace: "w"},
			}
			var rejection error
			switch mode {
			case "quota":
				limit := int64(len(body) - 1)
				group.Guard.QuotaBytes = &limit
				rejection = ErrEvidenceQuota
			case "late-conflict":
				missing := int64(1)
				group.Docs = append(group.Docs, Doc{Kind: "view", ID: "absent", Workspace: "w", Expected: &missing, ReadOnly: true})
				rejection = ErrConflict
			case "storage-failure":
				// Reject the second event, after the object, documents, indexes
				// and first event have all been written inside the transaction.
				if _, err = s.DB.ExecContext(ctx, `CREATE TRIGGER abort_single BEFORE INSERT ON events WHEN NEW.kind='flow.updated' BEGIN SELECT RAISE(ABORT,'injected single failure'); END;`); err != nil {
					t.Fatal(err)
				}
			}
			state := s.EvidenceState()
			pending := &PendingEvidenceObject{Size: int64(len(body)), Refs: 1, Reserved: true}
			state.PendingWorkspaceObjects = map[string]map[string]*PendingEvidenceObject{"w": {item.Hash: pending}}
			state.PendingWorkspaceBytes = map[string]int64{"w": int64(len(body))}
			wake := s.Wake()
			state.Gate.Lock()
			results, commitErr := s.CommitEvidenceGroups(ctx, []EvidenceCommit{group})
			state.Gate.Unlock()
			if mode == "storage-failure" {
				if commitErr == nil || results != nil || s.DispatchError() == nil {
					t.Fatal("storage failure did not fence publication", results, commitErr, s.DispatchError())
				}
			} else {
				if commitErr != nil || len(results) != 1 || !errors.Is(results[0].Err, rejection) || s.DispatchError() != nil {
					t.Fatal("single job changed expected outcome or poisoned writes", results, commitErr, s.DispatchError())
				}
				select {
				case <-wake:
				default:
					t.Fatal("completed single job did not notify observers")
				}
			}
			if mode == "success" {
				requireUsage(t, s, "w", int64(len(body)))
				stored, err := s.ReadEvidenceObject(ctx, item.Hash, int64(len(body)))
				if err != nil || !bytes.Equal(stored, body) || pending.Reserved || state.PendingWorkspaceBytes["w"] != 0 {
					t.Fatal("committed object or reservation reconciliation changed", stored, err, pending, state.PendingWorkspaceBytes)
				}
				var flow map[string]any
				if _, err = s.Get(ctx, "flow", "single-flow", &flow); err != nil || flow["bodyRef"] != item.EvidenceID {
					t.Fatal("committed flow lost its object reference", flow, err)
				}
				events, err := s.Events(ctx, 0, "w", 10)
				if err != nil || len(events) != 2 || events[0].Kind != "evidence.updated" || events[1].Kind != "flow.updated" {
					t.Fatal("committed event order changed", events, err)
				}
				return
			}
			requireUsage(t, s, "w", 0)
			for _, entry := range []struct{ kind, id string }{{"evidence", item.EvidenceID}, {"flow", "single-flow"}} {
				var value any
				if _, err := s.Get(ctx, entry.kind, entry.id, &value); !errors.Is(err, ErrNotFound) {
					t.Fatal("rolled back job leaked a document", entry, value, err)
				}
			}
			if _, err = s.ReadEvidenceObject(ctx, item.Hash, int64(len(body))); !errors.Is(err, ErrNotFound) {
				t.Fatal("rolled back job leaked its immutable object", err)
			}
			if sequence, err := s.Seq(ctx); err != nil || sequence != "0" || !pending.Reserved || state.PendingWorkspaceBytes["w"] != int64(len(body)) {
				t.Fatal("rollback changed events or spent the pending reservation", sequence, err, pending, state.PendingWorkspaceBytes)
			}
			if rejection != nil {
				if err := s.Put(ctx, "view", "next", "w", map[string]any{"ok": true}); err != nil {
					t.Fatal("expected rejection poisoned a later independent write", err)
				}
			}
		})
	}
}
