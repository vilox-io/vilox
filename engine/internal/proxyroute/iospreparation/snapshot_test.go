package iospreparation

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func snapshotOnlyHooks(t *testing.T) Hooks {
	t.Helper()
	unavailable := func() error { t.Error("snapshot entered lifecycle hooks"); return ErrInvalid }
	return Hooks{
		ValidateLive:    func(context.Context, Binding) error { return unavailable() },
		ValidateCleanup: func(context.Context, Record) error { return unavailable() },
		Claim:           func(context.Context, Record) error { return unavailable() },
		Publish:         func(context.Context, Record) error { return unavailable() },
		BeforeRestore:   func(context.Context, Plan) error { return unavailable() },
	}
}

func requireSnapshotJournalEmpty(t *testing.T, root string) {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatal("snapshot created a journal or lock file", entries, err)
	}
}

func TestSnapshotPreservesFreshHostFactsWithoutJournalOrLifecycleHooks(t *testing.T) {
	p := &memoryPlatform{s: snapshotFixture()}
	root := filepath.Join(t.TempDir(), "lease")
	m, err := New(root, p, snapshotOnlyHooks(t))
	if err != nil {
		t.Fatal(err)
	}
	first, err := m.Snapshot(ctx)
	if err != nil || !reflect.DeepEqual(first, p.s) {
		t.Fatal(first, err)
	}
	// This lock is held by another lifecycle owner. Reading host facts must not
	// contend for that owner's journal or make its current record a prerequisite.
	unlock, err := lockFile(journalPath(root, p.s.HostID) + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	p.s.PrimaryRoutes[0].Interface = "en7"
	second, err := m.Snapshot(ctx)
	unlock()
	if err != nil || second.PrimaryRoutes[0].Interface != "en7" || first.PrimaryRoutes[0].Interface == "en7" {
		t.Fatal("snapshot reused cached routes or entered journal lock", first, second, err)
	}
	if err := os.Remove(journalPath(root, p.s.HostID) + ".lock"); err != nil {
		t.Fatal(err)
	}
	requireSnapshotJournalEmpty(t, root)
	if p.writes != 0 {
		t.Fatal("snapshot dispatched preferences", p.writes)
	}
}

func TestSnapshotRejectsUnavailableOrInconsistentHostFacts(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*memoryPlatform)
		want error
	}{
		{"read-error", func(p *memoryPlatform) { p.readError = context.Canceled }, context.Canceled},
		{"host-id-missing", func(p *memoryPlatform) { p.s.HostID = "" }, ErrInvalid},
		{"route-missing", func(p *memoryPlatform) { p.s.PrimaryRoutes = nil }, ErrInvalid},
		{"route-service-missing", func(p *memoryPlatform) { p.s.PrimaryRoutes[0].ServiceID = "absent" }, ErrInvalid},
		{"route-service-disabled", func(p *memoryPlatform) { p.s.Services[0].Enabled = false }, ErrInvalid},
		{"index-mismatch", func(p *memoryPlatform) { p.s.PrimaryServices = []string{"absent"} }, ErrInvalid},
		{"interface-missing", func(p *memoryPlatform) { p.s.PrimaryRoutes[0].Interface = "" }, ErrInvalid},
		{"family-repeated", func(p *memoryPlatform) { p.s.PrimaryRoutes = append(p.s.PrimaryRoutes, p.s.PrimaryRoutes[0]) }, ErrInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &memoryPlatform{s: snapshotFixture()}
			tc.edit(p)
			root := filepath.Join(t.TempDir(), "lease")
			m, err := New(root, p, snapshotOnlyHooks(t))
			if err != nil {
				t.Fatal(err)
			}
			got, err := m.Snapshot(ctx)
			if !errors.Is(err, tc.want) || !reflect.DeepEqual(got, Snapshot{}) {
				t.Fatal(got, err)
			}
			requireSnapshotJournalEmpty(t, root)
			if p.writes != 0 {
				t.Fatal("invalid snapshot dispatched preferences", p.writes)
			}
		})
	}
}
