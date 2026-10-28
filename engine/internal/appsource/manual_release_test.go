package appsource

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestManualReleaseClosesOnlyLocalGateAndPreservesUnknownJournal(t *testing.T) {
	m, spec, _ := sourceFixture(t, "late-failure")
	ctx := context.Background()
	b, err := m.Prepare(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.Dispatch(ctx, b); err != nil {
		t.Fatal(err)
	}
	original := awaitSource(t, m, b, func(s Snapshot) bool { return s.Closed && s.Journal.Result != nil })
	dir, _ := m.directory(spec)
	before, err := os.ReadFile(filepath.Join(dir, "journal.json"))
	if err != nil {
		t.Fatal(err)
	}
	closed, err := m.CloseForManualRelease(ctx, b)
	if err != nil || closed.Gate != "closed" || !CanManuallyRelease(closed) || !reflect.DeepEqual(closed.Journal, original.Journal) {
		t.Fatal("manual release invented a native result", closed, err)
	}
	after, err := os.ReadFile(filepath.Join(dir, "journal.json"))
	if err != nil || string(after) != string(before) {
		t.Fatal("original journal changed", err)
	}
	for _, name := range []string{"retirement.json", "resolution.json"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatal("fabricated terminal evidence", name, err)
		}
	}
	if _, err = m.CloseForManualRelease(ctx, b); err != nil {
		t.Fatal("closed gate is not idempotent", err)
	}
	for _, change := range []func(*Snapshot){
		func(s *Snapshot) { s.Alive = true },
		func(s *Snapshot) { s.Closed = false },
		func(s *Snapshot) { s.Journal.Commands[0].ChildrenClosed = false },
		func(s *Snapshot) { s.Journal.Commands[0].OutputComplete = false },
		func(s *Snapshot) { s.Journal.Transactions["remote"] = map[string]string{"id": "active"} },
	} {
		s, err := m.Inspect(ctx, b)
		if err != nil {
			t.Fatal(err)
		}
		change(&s)
		if CanManuallyRelease(s) {
			t.Fatal("unclosed producer or transaction accepted")
		}
	}
}
