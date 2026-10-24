package store

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestDocumentCreationKeyPreservesOriginalCreationAndPublicTime(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	const publicTime = "2026-10-22T10:20:30.1Z"
	for _, createOnly := range []bool{false, true} {
		id := ID("document")
		body := map[string]any{"createdAt": publicTime}
		if err := s.Batch(ctx, []Doc{{Kind: "run", ID: id, Workspace: "w", Value: body, CreateOnly: createOnly}}, "", "", nil); err != nil {
			t.Fatal(err)
		}
		var first, updated string
		var revision int64
		if err := s.DB.QueryRowContext(ctx, "SELECT created,revision FROM docs WHERE kind='run' AND id=?", id).Scan(&first, &revision); err != nil {
			t.Fatal(err)
		}
		if _, err := time.Parse("2006-01-02T15:04:05.000000000Z", first); err != nil || len(first) != 30 {
			t.Fatal("creation key has variable precision", first, err)
		}
		body["sealedAt"] = Now()
		if err := s.Batch(ctx, []Doc{{Kind: "run", ID: id, Workspace: "w", Value: body, Expected: &revision}}, "", "", nil); err != nil {
			t.Fatal(err)
		}
		var raw []byte
		if err := s.DB.QueryRowContext(ctx, "SELECT created,body FROM docs WHERE kind='run' AND id=?", id).Scan(&updated, &raw); err != nil {
			t.Fatal(err)
		}
		var stored map[string]any
		if err := json.Unmarshal(raw, &stored); err != nil || stored["createdAt"] != publicTime || updated != first {
			t.Fatal("update changed creation order or public timestamp", first, updated, stored, err)
		}
	}
}
