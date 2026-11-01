package store

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func TestDocumentBlockPreservesOriginalBodyBytesAndBlobType(t *testing.T) {
	s := studioTestStore(t)
	values := []any{
		json.RawMessage(`{"z":1e+09,"a":"\\\\","unicode":"你好💡","null":null}`),
		map[string]any{"text": "<script>\n\t\x00\\\\literal", "binary": []byte{0, 255, 128, 92}, "large": json.Number("9007199254740993"), "bool": false},
		json.Number("1.2300e+12"), json.Number("-9007199254740993"), nil, []byte{0, 1, 255},
		struct {
			Z string
			A string
		}{Z: "first key", A: "second key"},
		[]any{nil, true, "null", "双反斜线\\\\", json.Number("123456789012345678901234567890")},
	}
	docs := []Doc{}
	for index, value := range values {
		docs = append(docs, Doc{Kind: "fact", ID: fmt.Sprint(index), Workspace: "w", Value: value})
	}
	// Create-only rows are real product writes on the original scalar path and
	// serve as the storage-byte reference, not re-encoded SQL JSON values.
	for index, value := range values {
		docs = append(docs, Doc{Kind: "reference", ID: fmt.Sprint(index), Workspace: "w", Value: value, CreateOnly: true})
	}
	if err := s.Batch(t.Context(), docs, "fixture", "body-bytes", nil); err != nil {
		t.Fatal(err)
	}
	for index, value := range values {
		want, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		for _, kind := range []string{"fact", "reference"} {
			var body []byte
			var storageType string
			if err := s.DB.QueryRow("SELECT body,typeof(body) FROM docs WHERE kind=? AND id=?", kind, fmt.Sprint(index)).Scan(&body, &storageType); err != nil {
				t.Fatal(err)
			}
			if storageType != "blob" || !bytes.Equal(body, want) {
				t.Fatal("body was parsed/re-encoded or changed storage type", index, kind, string(body), string(want), storageType)
			}
		}
	}
}

func TestDocumentBlockDuplicateOrderAdvancesRealTriggersAndPreservesCreated(t *testing.T) {
	s := studioTestStore(t)
	input := contracts.NativeInput{InputID: "same", OwnerID: "r", DeviceID: "d", Settlement: "not_sent"}
	if err := s.Put(t.Context(), "input", input.InputID, "w", input); err != nil {
		t.Fatal(err)
	}
	var created string
	if err := s.DB.QueryRow("SELECT created FROM docs WHERE kind='input' AND id='same'").Scan(&created); err != nil {
		t.Fatal(err)
	}
	docs := []Doc{}
	for index := 0; index < 16; index++ {
		value := input
		value.Payload = map[string]any{"ordinal": index}
		docs = append(docs, Doc{Kind: "input", ID: input.InputID, Workspace: "w", Value: value})
	}
	if err := s.Batch(t.Context(), docs, "fixture", "duplicate-order", nil); err != nil {
		t.Fatal(err)
	}
	var afterCreated string
	var raw []byte
	var revision int64
	if err := s.DB.QueryRow("SELECT created,body,revision FROM docs WHERE kind='input' AND id='same'").Scan(&afterCreated, &raw, &revision); err != nil {
		t.Fatal(err)
	}
	var final contracts.NativeInput
	if err := json.Unmarshal(raw, &final); err != nil {
		t.Fatal(err)
	}
	state, err := s.InputState(t.Context(), "r", "d")
	payload, _ := final.Payload.(map[string]any)
	if err != nil || revision != 17 || state.Revision != 17 || payload["ordinal"] != float64(15) || afterCreated != created {
		t.Fatal("numeric row ordinal, per-row revision/trigger or original creation changed", revision, state, final, created, afterCreated, err)
	}
}

func TestDocumentBlockConditionalWritesAreSequenceBarriers(t *testing.T) {
	s := studioTestStore(t)
	if err := s.Put(t.Context(), "fact", "x", "w", "original"); err != nil {
		t.Fatal(err)
	}
	second, fourth := int64(2), int64(4)
	docs := []Doc{
		{Kind: "fact", ID: "x", Workspace: "w", Value: "plain-2"},
		{Kind: "fact", ID: "first-peer", Workspace: "w", Value: true},
		{Kind: "fact", ID: "x", Workspace: "w", Value: "cas-3", Expected: &second},
		{Kind: "fact", ID: "x", Workspace: "w", Value: "plain-4"},
		{Kind: "fact", ID: "second-peer", Workspace: "w", Value: true},
		{Kind: "fact", ID: "x", Workspace: "w", ReadOnly: true, Expected: &fourth},
		{Kind: "fact", ID: "x", Workspace: "w", Delete: true, Expected: &fourth},
		{Kind: "fact", ID: "x", Workspace: "w", Value: "recreated-1", CreateOnly: true},
		{Kind: "fact", ID: "x", Workspace: "w", Value: "final-2"},
		{Kind: "fact", ID: "third-peer", Workspace: "w", Value: true},
	}
	if err := s.Batch(t.Context(), docs, "fixture", "barriers", nil); err != nil {
		t.Fatal(err)
	}
	var final string
	if revision, err := s.Get(t.Context(), "fact", "x", &final); err != nil || revision != 2 || final != "final-2" {
		t.Fatal("barrier was reordered or skipped", revision, final, err)
	}
	before, err := s.Seq(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	wake := s.Wake()
	bad := int64(20)
	err = s.Batch(t.Context(), []Doc{
		{Kind: "case_draft", ID: "rollback-a", Workspace: "w", Value: true},
		{Kind: "case_draft", ID: "rollback-b", Workspace: "w", Value: true},
		{Kind: "fact", ID: "x", Workspace: "w", Expected: &bad, ReadOnly: true},
	}, "must-not-notify", "bad-guard", nil)
	if !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	for _, id := range []string{"rollback-a", "rollback-b"} {
		if _, err := s.Get(t.Context(), "case_draft", id, new(any)); !errors.Is(err, ErrNotFound) {
			t.Fatal("guard failure leaked an earlier block", id, err)
		}
	}
	if revision, err := s.StudioRevision(t.Context(), "case_draft", "w"); err != nil || revision != 0 {
		t.Fatal("rollback left collection trigger changes", revision, err)
	}
	if seq, err := s.Seq(t.Context()); err != nil || seq != before || s.DispatchError() != nil {
		t.Fatal(seq, before, err, s.DispatchError())
	}
	select {
	case <-wake:
		t.Fatal("failed block woke subscribers")
	default:
	}
}

func TestDocumentBlockScopeCollisionRollsBackEveryRowAndTrigger(t *testing.T) {
	for _, position := range []int{0, 1, 2} {
		t.Run(fmt.Sprint(position), func(t *testing.T) {
			s := studioTestStore(t)
			input := contracts.NativeInput{InputID: "owned", OwnerID: "r", DeviceID: "d", Settlement: "not_sent"}
			if err := s.Put(t.Context(), "input", input.InputID, "w", input); err != nil {
				t.Fatal(err)
			}
			before, err := s.InputState(t.Context(), "r", "d")
			if err != nil {
				t.Fatal(err)
			}
			seq, err := s.Seq(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			wake := s.Wake()
			docs := []Doc{}
			for index := 0; index < 3; index++ {
				value := input
				value.InputID = fmt.Sprint(index)
				doc := Doc{Kind: "input", ID: value.InputID, Workspace: "w", Value: value}
				if index == position {
					value.InputID = "owned"
					doc.ID, doc.Workspace, doc.Value = "owned", "other", value
				}
				docs = append(docs, doc)
			}
			if err := s.Batch(t.Context(), docs, "must-not-notify", "scope-collision", nil); !errors.Is(err, ErrConflict) {
				t.Fatal(err)
			}
			if state, err := s.InputState(t.Context(), "r", "d"); err != nil || state != before {
				t.Fatal("scope collision leaked trigger mutations", state, before, err)
			}
			for index := 0; index < 3; index++ {
				if _, err := s.Get(t.Context(), "input", fmt.Sprint(index), new(any)); !errors.Is(err, ErrNotFound) {
					t.Fatal("scope collision leaked another row", index, err)
				}
			}
			if after, err := s.Seq(t.Context()); err != nil || after != seq || s.DispatchError() != nil {
				t.Fatal(after, seq, err, s.DispatchError())
			}
			select {
			case <-wake:
				t.Fatal("scope collision notified subscribers")
			default:
			}
		})
	}
}

func TestDocumentBlockStopsAtFirstConflictAndKeepsOriginalErrorPriority(t *testing.T) {
	for _, mode := range []string{"existing-conflict-first", "new-duplicate-conflict-first", "storage-failure-first", "storage-before-encoding", "scope-before-encoding", "encoding-before-scope"} {
		t.Run(mode, func(t *testing.T) {
			s := studioTestStore(t)
			if err := s.Put(t.Context(), "fact", "owned", "w", "original"); err != nil {
				t.Fatal(err)
			}
			if _, err := s.DB.Exec(`CREATE TRIGGER fail_later_document BEFORE INSERT ON docs
 WHEN NEW.kind='fact' AND NEW.id='bad' BEGIN SELECT RAISE(ABORT,'STORAGE_FAILURE_AT_THIS_ROW'); END`); err != nil {
				t.Fatal(err)
			}
			conflict := Doc{Kind: "fact", ID: "owned", Workspace: "other", Value: "foreign"}
			bad := Doc{Kind: "fact", ID: "bad", Workspace: "w", Value: true}
			docs := []Doc{conflict, bad}
			if mode == "new-duplicate-conflict-first" {
				docs = []Doc{{Kind: "fact", ID: "new", Workspace: "w", Value: true}, {Kind: "fact", ID: "new", Workspace: "other", Value: true}, bad}
			}
			if mode == "storage-failure-first" {
				docs = []Doc{bad, conflict}
			}
			unencodable := Doc{Kind: "fact", ID: "unencodable", Workspace: "w", Value: math.NaN()}
			if mode == "storage-before-encoding" {
				docs = []Doc{bad, {Kind: "fact", ID: "prefix-peer", Workspace: "w", Value: true}, unencodable}
			}
			if mode == "scope-before-encoding" {
				docs = []Doc{conflict, unencodable}
			}
			if mode == "encoding-before-scope" {
				docs = []Doc{unencodable, conflict}
			}
			seq, err := s.Seq(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			wake := s.Wake()
			err = s.Batch(t.Context(), docs, "must-not-notify", mode, nil)
			if mode == "storage-failure-first" || mode == "storage-before-encoding" {
				if err == nil || errors.Is(err, ErrConflict) || s.DispatchError() == nil {
					t.Fatal("earlier storage error was hidden by a later scope conflict", err, s.DispatchError())
				}
				if !strings.Contains(err.Error(), "STORAGE_FAILURE_AT_THIS_ROW") {
					t.Fatal("later encoding error replaced original SQLite failure", err)
				}
			} else if mode == "encoding-before-scope" {
				var unsupported *json.UnsupportedValueError
				if !errors.As(err, &unsupported) {
					t.Fatal("later scope rejection replaced earlier encoding error", err)
				}
			} else if !errors.Is(err, ErrConflict) || s.DispatchError() != nil {
				t.Fatal("later row replaced expected scope rejection/fenced storage", err, s.DispatchError())
			}
			var owner string
			if _, err := s.GetInWorkspace(t.Context(), "fact", "owned", "w", &owner); err != nil || owner != "original" {
				t.Fatal(owner, err)
			}
			if _, err := s.Get(t.Context(), "fact", "new", new(any)); !errors.Is(err, ErrNotFound) {
				t.Fatal("failed prefix escaped rollback", err)
			}
			if after, err := s.Seq(t.Context()); err != nil || after != seq {
				t.Fatal(after, seq, err)
			}
			select {
			case <-wake:
				t.Fatal("failed prefix notified observers")
			default:
			}
		})
	}
}

func TestDocumentBlockEvidenceProjectionIsAnImmediateBarrier(t *testing.T) {
	s := studioTestStore(t)
	// The following ordinary document's real trigger requires the evidence
	// projection to have been updated already, inside the same transaction.
	if _, err := s.DB.Exec(`CREATE TRIGGER verify_evidence_barrier BEFORE INSERT ON docs
 WHEN NEW.kind='fact' AND NEW.id='after-1' BEGIN
 SELECT CASE WHEN EXISTS(SELECT 1 FROM evidence_index WHERE id='asset') THEN 1 ELSE RAISE(ABORT,'EVIDENCE_INDEX_NOT_YET_WRITTEN') END; END`); err != nil {
		t.Fatal(err)
	}
	body := []byte("actual immutable object")
	item := indexedItem("asset", "w", evidenceObjectHash(body), int64(len(body)))
	quota := int64(len(body))
	group := EvidenceCommit{Objects: []EvidenceObject{{Hash: item.Hash, Data: body}}, Guard: EvidenceGuard{Workspace: "w", QuotaBytes: &quota}, Docs: []Doc{
		{Kind: "fact", ID: "before-1", Workspace: "w", Value: true},
		{Kind: "fact", ID: "before-2", Workspace: "w", Value: true},
		{Kind: "evidence", ID: item.EvidenceID, Workspace: "w", Value: item},
		{Kind: "fact", ID: "after-1", Workspace: "w", Value: map[string]any{"bodyRef": item.EvidenceID}},
		{Kind: "fact", ID: "after-2", Workspace: "w", Value: true},
	}, Events: []EventData{{Workspace: "w", Kind: "fixture", Subject: "barrier"}}}
	s.evidence.Gate.Lock()
	results, err := s.CommitEvidenceGroups(t.Context(), []EvidenceCommit{group})
	s.evidence.Gate.Unlock()
	if err != nil || len(results) != 1 || results[0].Err != nil {
		t.Fatal(results, err)
	}
	requireUsage(t, s, "w", int64(len(body)))
	if stored, err := s.ReadEvidenceObject(t.Context(), item.Hash, int64(len(body))); err != nil || !bytes.Equal(stored, body) {
		t.Fatal(stored, err)
	}
}

func TestDocumentBlockEvidenceSavepointsKeepOnlyTheSuccessfulNeighbor(t *testing.T) {
	s := studioTestStore(t)
	if err := s.Put(t.Context(), "fact", "owned", "w", "original-owner"); err != nil {
		t.Fatal(err)
	}
	body := []byte("rolled-back immutable object")
	item := indexedItem("rolled-back-asset", "w", evidenceObjectHash(body), int64(len(body)))
	zeroQuota := int64(0)
	groups := []EvidenceCommit{
		{Objects: []EvidenceObject{{Hash: item.Hash, Data: body}}, Guard: EvidenceGuard{Workspace: "w", QuotaBytes: &zeroQuota}, Docs: []Doc{
			{Kind: "case_draft", ID: "quota-a", Workspace: "w", Value: true},
			{Kind: "case_draft", ID: "quota-b", Workspace: "w", Value: true},
			{Kind: "evidence", ID: item.EvidenceID, Workspace: "w", Value: item},
		}, Events: []EventData{{Workspace: "w", Kind: "must-not-publish-quota"}}},
		{Guard: EvidenceGuard{Workspace: "w"}, Docs: []Doc{
			{Kind: "case_draft", ID: "conflict-a", Workspace: "w", Value: true},
			{Kind: "fact", ID: "owned", Workspace: "other", Value: "foreign"},
			{Kind: "case_draft", ID: "conflict-b", Workspace: "w", Value: true},
		}, Events: []EventData{{Workspace: "w", Kind: "must-not-publish-scope"}}},
		{Guard: EvidenceGuard{Workspace: "w"}, Docs: []Doc{
			{Kind: "case_draft", ID: "good-a", Workspace: "w", Value: true},
			{Kind: "case_draft", ID: "good-b", Workspace: "w", Value: true},
		}, Events: []EventData{{Workspace: "w", Kind: "neighbor-committed"}}},
	}
	s.evidence.Gate.Lock()
	results, err := s.CommitEvidenceGroups(t.Context(), groups)
	s.evidence.Gate.Unlock()
	if err != nil || len(results) != 3 || !errors.Is(results[0].Err, ErrEvidenceQuota) || !errors.Is(results[1].Err, ErrConflict) || results[2].Err != nil || s.DispatchError() != nil {
		t.Fatal(results, err, s.DispatchError())
	}
	requireUsage(t, s, "w", 0)
	if _, err := s.ReadEvidenceObject(t.Context(), item.Hash, int64(len(body))); !errors.Is(err, ErrNotFound) {
		t.Fatal("quota rollback leaked object", err)
	}
	for _, id := range []string{"quota-a", "quota-b", "conflict-a", "conflict-b"} {
		if _, err := s.Get(t.Context(), "case_draft", id, new(any)); !errors.Is(err, ErrNotFound) {
			t.Fatal("savepoint rollback leaked block row", id, err)
		}
	}
	for _, id := range []string{"good-a", "good-b"} {
		var value bool
		if _, err := s.Get(t.Context(), "case_draft", id, &value); err != nil || !value {
			t.Fatal("independent neighbor was lost", id, err)
		}
	}
	if revision, err := s.StudioRevision(t.Context(), "case_draft", "w"); err != nil || revision != 2 {
		t.Fatal("failed savepoint leaked trigger revisions", revision, err)
	}
	var owner string
	if _, err := s.GetInWorkspace(t.Context(), "fact", "owned", "w", &owner); err != nil || owner != "original-owner" {
		t.Fatal(owner, err)
	}
	events, err := s.Events(t.Context(), 0, "w", 10)
	if err != nil || len(events) != 2 || events[1].Kind != "neighbor-committed" {
		t.Fatal("failed savepoint published an event", events, err)
	}
}

func TestDocumentBlockChunkingDoesNotLimitDocumentsOrAddCommits(t *testing.T) {
	s := studioTestStore(t)
	values := []string{strings.Repeat("界", documentBlockBytes/5), strings.Repeat("\\", documentBlockBytes/3), strings.Repeat("x", 2*documentBlockBytes), "after-1", "after-2"}
	docs := []Doc{}
	for index, value := range values {
		docs = append(docs, Doc{Kind: "fact", ID: fmt.Sprint(index), Workspace: "w", Value: value})
	}
	if _, err := s.DB.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	if err := s.Batch(t.Context(), docs, "fixture", "large-batch", nil); err != nil {
		t.Fatal(err)
	}
	for index, value := range values {
		var stored string
		if _, err := s.Get(t.Context(), "fact", fmt.Sprint(index), &stored); err != nil || stored != value {
			t.Fatal("internal chunking clipped/refused a body", index, len(stored), len(value), err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(s.Root, "state.sqlite-wal"))
	if err != nil || len(raw) < 32 {
		t.Fatal(len(raw), err)
	}
	page := int(binary.BigEndian.Uint32(raw[8:12]))
	if page < 512 || page > 65536 || (len(raw)-32)%(24+page) != 0 {
		t.Fatal("incomplete WAL frames", page, len(raw))
	}
	commits := 0
	for offset := 32; offset < len(raw); offset += 24 + page {
		if !bytes.Equal(raw[offset+8:offset+16], raw[16:24]) {
			t.Fatal("stale WAL after isolated truncate")
		}
		if binary.BigEndian.Uint32(raw[offset+4:offset+8]) != 0 {
			commits++
		}
	}
	if commits != 1 {
		t.Fatal("statement chunks changed the single FULL transaction", commits)
	}
}

func TestDocumentBlockUsesOneParameterUnderRealLoweredSQLiteLimit(t *testing.T) {
	s := studioTestStore(t)
	conn, err := s.DB.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sqlite.Limit(conn, sqlite3.SQLITE_LIMIT_VARIABLE_NUMBER, 10); err != nil {
		t.Fatal(err)
	}
	actual, err := sqlite.Limit(conn, sqlite3.SQLITE_LIMIT_VARIABLE_NUMBER, -1)
	if err != nil || actual != 10 {
		t.Fatal(actual, err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	docs := []Doc{}
	for index := 0; index < 100; index++ {
		docs = append(docs, Doc{Kind: "fact", ID: fmt.Sprint(index), Workspace: "w", Value: index})
	}
	if err := s.Batch(t.Context(), docs, "fixture", "real-variable-limit", nil); err != nil {
		t.Fatal("block depended on an assumed SQLite variable limit", err)
	}
	var value int
	if _, err := s.Get(t.Context(), "fact", "99", &value); err != nil || value != 99 {
		t.Fatal(value, err)
	}
	rows, err := s.DB.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+documentBlockSQL, "[]")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(detail + "\n")
	}
	if rows.Err() != nil || !strings.Contains(plan.String(), "VIRTUAL TABLE INDEX") || !strings.Contains(plan.String(), "ORDER BY") || !strings.Contains(plan.String(), "SEARCH d USING INDEX sqlite_autoindex_docs_1 (kind=? AND id=?)") || strings.Contains(plan.String(), "CORRELATED") {
		t.Fatal("block did not traverse/sort actual array ordinals", plan.String(), rows.Err())
	}
	t.Log("actual SQLite block plan:\n" + plan.String())
}

func BenchmarkDocumentBlockBatchSizes(b *testing.B) {
	for _, count := range []int{1, 2, 4, 16} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			s, err := Open(b.TempDir())
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() {
				if err := s.Close(); err != nil {
					b.Error(err)
				}
			})
			docs := []Doc{}
			for index := 0; index < count; index++ {
				id := fmt.Sprint(index)
				docs = append(docs, Doc{Kind: "run", ID: id, Workspace: "w", Value: contracts.Run{RunID: id, WorkspaceID: "w", Lifecycle: "finished", SealedAt: "sealed"}})
			}
			if err := s.Batch(context.Background(), docs, "fixture", "warm", nil); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for index := 0; index < b.N; index++ {
				if err := s.Batch(context.Background(), docs, "fixture", "bench", nil); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
