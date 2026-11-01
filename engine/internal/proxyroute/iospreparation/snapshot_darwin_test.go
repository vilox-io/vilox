//go:build darwin

package iospreparation

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"howett.net/plist"
)

func TestSnapshotRealComponentFreshRoutesWithoutJournalClaimOrSwap(t *testing.T) {
	dir := t.TempDir()
	prefs, calls := filepath.Join(dir, "preferences.plist"), filepath.Join(dir, "calls.log")
	// This is a read-only fixture: its owner writes private input data directly,
	// so neither the fixture writer nor the real preferences writer is invoked.
	writeFixture := func(s Snapshot) {
		raw, _ := json.Marshal(s)
		var value map[string]any
		if err := json.Unmarshal(raw, &value); err != nil {
			t.Fatal(err)
		}
		data, err := plist.Marshal(value, plist.BinaryFormat)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(prefs, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeFixture(snapshotFixture())
	wrapper := filepath.Join(dir, "read-component")
	script := "#!/bin/sh\nset -eu\nprintf '%s\\n' \"$1\" >> " + shQuote(calls) + "\n[ \"$1\" = read ] || exit 71\nexec " + shQuote(realComponent) + " fixture-read " + shQuote(prefs) + "\n"
	if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	c := Command{Executable: wrapper}
	root := filepath.Join(t.TempDir(), "lease")
	m, err := New(root, c, snapshotOnlyHooks(t))
	if err != nil {
		t.Fatal(err)
	}
	first, err := m.Snapshot(ctx)
	if err != nil || !frozenEqual(first, snapshotFixture()) {
		t.Fatal(first, err)
	}
	changed := clone(first)
	changed.PrimaryRoutes[0].Interface = "fixture-new-primary-interface"
	writeFixture(changed)
	second, err := m.Snapshot(ctx)
	if err != nil || !frozenEqual(second, changed) {
		t.Fatal("actual component route read was not fresh", second, err)
	}
	log, err := os.ReadFile(calls)
	if err != nil || string(log) != "read\nread\n" {
		t.Fatal("unexpected component dispatch", string(log), err)
	}
	requireSnapshotJournalEmpty(t, root)
}

func TestSnapshotActualMacReadOnlyThroughManager(t *testing.T) {
	c := Command{Executable: realComponent}
	before, err := c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "lease")
	m, err := New(root, c, snapshotOnlyHooks(t))
	if err != nil {
		t.Fatal(err)
	}
	current, err := m.Snapshot(ctx)
	if err != nil || !frozenEqual(current, before) {
		t.Fatal("actual host snapshot changed or failed validation", current, err)
	}
	after, err := c.Read(ctx)
	if err != nil || !frozenEqual(after, before) {
		t.Fatal("snapshot mutated actual Mac preferences", after, err)
	}
	requireSnapshotJournalEmpty(t, root)
}
