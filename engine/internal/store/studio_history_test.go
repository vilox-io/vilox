package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func studioTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}
func studioIDs(t *testing.T, page StudioRows) []string {
	t.Helper()
	out := []string{}
	for _, raw := range page.Items {
		var item map[string]any
		if err := json.Unmarshal(raw, &item); err != nil {
			t.Fatal(err)
		}
		out = append(out, item["id"].(string))
	}
	return out
}

func TestStudioRevisionTracksOnlyCommittedCollectionChanges(t *testing.T) {
	s := studioTestStore(t)
	ctx := context.Background()
	check := func(kind, ws string, want int64) {
		t.Helper()
		got, err := s.StudioRevision(ctx, kind, ws)
		if err != nil || got != want {
			t.Fatal(kind, ws, got, want, err)
		}
	}
	check("case_draft", "w", 0)
	if err := s.Put(ctx, "case_draft", "a", "w", map[string]any{"id": "a"}); err != nil {
		t.Fatal(err)
	}
	check("case_draft", "w", 1)
	var value any
	revision, err := s.Get(ctx, "case_draft", "a", &value)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Batch(ctx, []Doc{{Kind: "case_draft", ID: "a", Workspace: "w", Expected: &revision, ReadOnly: true}}, "", "", nil); err != nil {
		t.Fatal(err)
	}
	check("case_draft", "w", 1)
	bad := revision + 1
	if err = s.Batch(ctx, []Doc{{Kind: "case_draft", ID: "rolled-back", Workspace: "w", Value: map[string]any{}}, {Kind: "case_draft", ID: "a", Workspace: "w", Expected: &bad, ReadOnly: true}}, "test", "", nil); err != ErrConflict {
		t.Fatal(err)
	}
	check("case_draft", "w", 1)
	if err = s.Put(ctx, "case_draft", "b", "other", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if err = s.Put(ctx, "case_version", "v", "w", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if err = s.Append(ctx, "w", "unrelated", "", nil); err != nil {
		t.Fatal(err)
	}
	check("case_draft", "w", 1)
	if err = s.Put(ctx, "case_draft", "a", "w", map[string]any{"id": "a", "new": true}); err != nil {
		t.Fatal(err)
	}
	check("case_draft", "w", 2)
	revision, err = s.Get(ctx, "case_draft", "a", &value)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Batch(ctx, []Doc{{Kind: "case_draft", ID: "a", Workspace: "w", Expected: &revision, Delete: true}}, "deleted", "a", nil); err != nil {
		t.Fatal(err)
	}
	check("case_draft", "w", 3)
}

func TestStudioKeysetBoundsQueryAndBodyAcrossHistorySizes(t *testing.T) {
	for _, count := range []int{100, 1000, 10000} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			s := studioTestStore(t)
			ctx := context.Background()
			docs := make([]Doc, count)
			for i := range docs {
				id := fmt.Sprintf("%06d", i)
				docs[i] = Doc{Kind: "case_draft", ID: id, Workspace: "w", Value: map[string]any{"id": id, "source": strings.Repeat("x", 128)}}
			}
			if err := s.Batch(ctx, docs, "seed", "", nil); err != nil {
				t.Fatal(err)
			}
			if _, err := s.DB.Exec(`UPDATE docs SET created='same' WHERE kind='case_draft'`); err != nil {
				t.Fatal(err)
			}
			var after *StudioPosition
			seen := map[string]bool{}
			expected := count - 1
			started := time.Now()
			page, err := s.StudioRows(ctx, "case_draft", "w", nil, 50, 8<<20)
			elapsed := time.Since(started)
			if err != nil || len(page.Items) != 50 {
				t.Fatal(err, len(page.Items))
			}
			encoded, _ := json.Marshal(page.Items)
			t.Logf("history=%d first-page=50 response-body=%d query=%s", count, len(encoded), elapsed)
			for {
				page, err := s.StudioRows(ctx, "case_draft", "w", after, 50, 8<<20)
				if err != nil {
					t.Fatal(err)
				}
				for _, id := range studioIDs(t, page) {
					if seen[id] || id != fmt.Sprintf("%06d", expected) {
						t.Fatal("unstable/repeated keyset", id, expected)
					}
					seen[id] = true
					expected--
				}
				if page.Next == nil {
					break
				}
				after = page.Next
			}
			if len(seen) != count {
				t.Fatal("skipped", len(seen), count)
			}
			for _, suffix := range []string{"", ` AND (created,id)<(?,?)`} {
				args := []any{(8 << 20) - 4096, "case_draft", "w"}
				if suffix != "" {
					args = append(args, "same", "000050")
				}
				args = append(args, 51)
				rows, err := s.DB.Query("EXPLAIN QUERY PLAN "+studioPageSQL+suffix+` ORDER BY created DESC,id DESC LIMIT ?`, args...)
				if err != nil {
					t.Fatal(err)
				}
				var details []string
				for rows.Next() {
					var a, b, c int
					var detail string
					if err = rows.Scan(&a, &b, &c, &detail); err != nil {
						t.Fatal(err)
					}
					details = append(details, detail)
				}
				rows.Close()
				plan := strings.Join(details, "\n")
				if !strings.Contains(plan, "docs_studio_page") || strings.Contains(plan, "TEMP B-TREE") || strings.Contains(plan, "SCAN docs") {
					t.Fatal(plan)
				}
			}
		})
	}
}
func TestStudioPageDoesNotDecodeOutsidePageAndNeverTruncatesItem(t *testing.T) {
	s := studioTestStore(t)
	ctx := context.Background()
	for _, id := range []string{"old", "new"} {
		if err := s.Put(ctx, "case_draft", id, "w", map[string]any{"id": id}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.DB.Exec(`UPDATE docs SET body='not-json' WHERE kind='case_draft' AND id='old'`); err != nil {
		t.Fatal(err)
	}
	first, err := s.StudioRows(ctx, "case_draft", "w", nil, 1, 8192)
	if err != nil || len(first.Items) != 1 || first.Next == nil {
		t.Fatal(first, err)
	}
	if _, err = s.StudioRows(ctx, "case_draft", "w", first.Next, 1, 8192); err == nil || err.Error() != "STUDIO_PAGE_DOCUMENT_INVALID" {
		t.Fatal(err)
	}
	if err = s.Put(ctx, "case_draft", "old", "w", map[string]any{"id": "old", "source": strings.Repeat("x", 8192)}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.StudioRows(ctx, "case_draft", "w", first.Next, 1, 8192); err == nil || err.Error() != "STUDIO_PAGE_ITEM_TOO_LARGE" {
		t.Fatal(err)
	}
}
func TestStudioRevisionAndPageUseSameReadViewWhileWriterCommits(t *testing.T) {
	s := studioTestStore(t)
	ctx := context.Background()
	if err := s.Put(ctx, "run", "before", "w", map[string]any{"id": "before"}); err != nil {
		t.Fatal(err)
	}
	_, _, err := s.Snapshot(ctx, func(snapshot context.Context) (any, error) {
		before, e := s.StudioRevision(snapshot, "run", "w")
		if e != nil {
			return nil, e
		}
		if e = s.Put(ctx, "run", "after", "w", map[string]any{"id": "after"}); e != nil {
			return nil, e
		}
		page, e := s.StudioRows(snapshot, "run", "w", nil, 50, 8<<20)
		if e != nil {
			return nil, e
		}
		final, e := s.StudioRevision(snapshot, "run", "w")
		if e != nil {
			return nil, e
		}
		if before != final || len(page.Items) != 1 || studioIDs(t, page)[0] != "before" {
			t.Fatal(before, final, page)
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	revision, err := s.StudioRevision(ctx, "run", "w")
	if err != nil || revision != 2 {
		t.Fatal(revision, err)
	}
}

func TestStudioPageBudgetCountsEncodedRawBodiesAndKeepsWholeItems(t *testing.T) {
	s := studioTestStore(t)
	ctx := context.Background()
	for _, id := range []string{"old", "new"} {
		if err := s.Put(ctx, "case_draft", id, "w", map[string]any{"id": id}); err != nil {
			t.Fatal(err)
		}
		// Literal source bytes can enter canonical documents without having
		// encoding/json's HTML escaping applied to their strings beforehand.
		body := []byte(`{"id":"` + id + `","source":"` + strings.Repeat("<", 600) + `"}`)
		if _, err := s.DB.Exec(`UPDATE docs SET body=? WHERE kind='case_draft' AND id=?`, body, id); err != nil {
			t.Fatal(err)
		}
	}
	first, err := s.StudioRows(ctx, "case_draft", "w", nil, 50, 8192)
	if err != nil || len(first.Items) != 1 || first.Next == nil {
		t.Fatal(first.Next, len(first.Items), err)
	}
	encoded, err := json.Marshal(first.Items)
	if err != nil || len(encoded) > 8192 || !strings.Contains(string(encoded), `\u003c`) {
		t.Fatal(len(encoded), err)
	}
	second, err := s.StudioRows(ctx, "case_draft", "w", first.Next, 50, 8192)
	if err != nil || len(second.Items) != 1 || second.Next != nil {
		t.Fatal(second.Next, len(second.Items), err)
	}
	var decoded map[string]string
	if err = json.Unmarshal(second.Items[0], &decoded); err != nil || decoded["source"] != strings.Repeat("<", 600) {
		t.Fatal("body content was truncated or changed", err)
	}
	tooLarge := []byte(`{"id":"old","source":"` + strings.Repeat("<", 1000) + `"}`)
	if _, err = s.DB.Exec(`UPDATE docs SET body=? WHERE kind='case_draft' AND id='old'`, tooLarge); err != nil {
		t.Fatal(err)
	}
	if _, err = s.StudioRows(ctx, "case_draft", "w", first.Next, 50, 8192); err == nil || err.Error() != "STUDIO_PAGE_ITEM_TOO_LARGE" {
		t.Fatal("raw body fits but its encoded envelope does not", err)
	}
}

func TestStudioJSONSizeCoversJSONRawMessageExpansionWithoutEncoding(t *testing.T) {
	for _, body := range []string{`{"value":"plain"}`, `{"value":"<&>"}`, "{\"value\":\"\u2028\u2029\"}", ` { "value" : "< & >" } `} {
		encoded, err := json.Marshal(json.RawMessage(body))
		if err != nil || studioJSONSize([]byte(body)) < len(encoded) {
			t.Fatal(body, len(encoded), studioJSONSize([]byte(body)), err)
		}
	}
}

func TestStudioIndexInstallationNormalizesOnlyCreatedMetadataOnce(t *testing.T) {
	s := studioTestStore(t)
	ctx := context.Background()
	values := []struct{ id, created string }{{"whole", "2026-10-22T12:00:00Z"}, {"early-a", "2026-10-22T12:00:00.1Z"}, {"early-b", "2026-10-22T12:00:00.1Z"}, {"later", "2026-10-22T12:00:00.11Z"}, {"fixed", "2026-10-22T12:00:00.000000001Z"}}
	for _, value := range values {
		if err := s.Put(ctx, "case_draft", value.id, "w", map[string]any{"id": value.id, "original": "unchanged"}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.DB.Exec("UPDATE docs SET created=? WHERE kind='case_draft' AND id=?", value.created, value.id); err != nil {
			t.Fatal(err)
		}
	}
	before, err := s.StudioRevision(ctx, "case_draft", "w")
	if err != nil {
		t.Fatal(err)
	}
	seq, _ := s.Seq(ctx)
	if _, err = s.DB.Exec("DROP INDEX docs_studio_page"); err != nil {
		t.Fatal(err)
	}
	if err = s.installStudioHistory(ctx); err != nil {
		t.Fatal(err)
	}
	after, err := s.StudioRevision(ctx, "case_draft", "w")
	if err != nil || after != before {
		t.Fatal(before, after, err)
	}
	finalSeq, _ := s.Seq(ctx)
	if finalSeq != seq {
		t.Fatal("metadata migration published fictitious events", seq, finalSeq)
	}
	page, err := s.StudioRows(ctx, "case_draft", "w", nil, 2, 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(studioIDs(t, page), ","); got != "later,early-b" {
		t.Fatal(got)
	}
	next, err := s.StudioRows(ctx, "case_draft", "w", page.Next, 50, 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(studioIDs(t, next), ","); got != "early-a,fixed,whole" {
		t.Fatal(got)
	}
	for _, value := range values {
		var body map[string]any
		revision, err := s.Get(ctx, "case_draft", value.id, &body)
		if err != nil || revision != 1 || body["original"] != "unchanged" {
			t.Fatal(value.id, revision, body, err)
		}
		var created string
		if err = s.DB.QueryRow("SELECT created FROM docs WHERE kind='case_draft' AND id=?", value.id).Scan(&created); err != nil {
			t.Fatal(err)
		}
		if len(created) != 30 {
			t.Fatal("timestamp not fixed width", created)
		}
	}
	// A correct existing index must not scan or normalize this metadata again.
	if _, err = s.DB.Exec("UPDATE docs SET created='not-a-date' WHERE kind='case_draft' AND id='whole'"); err != nil {
		t.Fatal(err)
	}
	if err = s.installStudioHistory(ctx); err != nil {
		t.Fatal("existing correct index rescanned history", err)
	}
}
func TestStudioIndexDefinitionUpgradeAndNormalizationRollBackTogether(t *testing.T) {
	s := studioTestStore(t)
	ctx := context.Background()
	for _, id := range []string{"a", "b"} {
		if err := s.Put(ctx, "case_draft", id, "w", map[string]any{"id": id}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.DB.Exec("DROP INDEX docs_studio_page; CREATE INDEX docs_studio_page ON docs(kind,workspace); UPDATE docs SET created=CASE id WHEN 'a' THEN '2026-10-22T12:00:00.1Z' ELSE 'bad' END WHERE kind='case_draft'"); err != nil {
		t.Fatal(err)
	}
	if err := s.installStudioHistory(ctx); err == nil || err.Error() != "STUDIO_HISTORY_CREATED_INVALID" {
		t.Fatal(err)
	}
	var created, definition string
	if err := s.DB.QueryRow("SELECT created FROM docs WHERE kind='case_draft' AND id='a'").Scan(&created); err != nil {
		t.Fatal(err)
	}
	if created != "2026-10-22T12:00:00.1Z" {
		t.Fatal("partial metadata normalization committed", created)
	}
	if err := s.DB.QueryRow("SELECT sql FROM sqlite_master WHERE name='docs_studio_page'").Scan(&definition); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(definition, "created") {
		t.Fatal("failed rebuild changed index", definition)
	}
	if _, err := s.DB.Exec("UPDATE docs SET created='2026-10-22T12:00:00Z' WHERE kind='case_draft' AND id='b'"); err != nil {
		t.Fatal(err)
	}
	if err := s.installStudioHistory(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.QueryRow("SELECT sql FROM sqlite_master WHERE name='docs_studio_page'").Scan(&definition); err != nil || !strings.Contains(definition, "created DESC") {
		t.Fatal(definition, err)
	}
}
