package netplane

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIOSPreparationSnapshotUsesPinnedReadWithoutNetworkSessionOrClaims(t *testing.T) {
	n := setupNet(t)
	dir := t.TempDir()
	state, calls := filepath.Join(dir, "state.json"), filepath.Join(dir, "calls.log")
	component, lease := filepath.Join(dir, "component"), filepath.Join(dir, "lease")
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
	script := []byte("#!/bin/sh\nset -eu\nprintf '%s\\n' \"$1\" >> " + quote(calls) + "\n[ \"$1\" = read ] || exit 71\nexec /bin/cat " + quote(state) + "\n")
	if err := os.WriteFile(component, script, 0700); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(script)
	if err := n.ConfigureIOSPreparation(IOSPreparationConfig{EngineInstance: "engine-snapshot", ComponentPath: component, ComponentSHA256: hex.EncodeToString(digest[:]), SharedLeaseDirectory: lease}); err != nil {
		t.Fatal(err)
	}
	var docsBefore, eventsBefore int
	if err := n.DB.DB.QueryRow("SELECT count(*) FROM docs").Scan(&docsBefore); err != nil {
		t.Fatal(err)
	}
	if err := n.DB.DB.QueryRow("SELECT count(*) FROM events").Scan(&eventsBefore); err != nil {
		t.Fatal(err)
	}
	fixture := fixtureIOSPreferences().state
	writeState := func() {
		raw, err := json.Marshal(fixture)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(state, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeState()
	first, err := n.IOSPreparation.Snapshot(context.Background())
	if err != nil || first.HostID != fixture.HostID || first.PrimaryRoutes[0].Interface != "fixture0" {
		t.Fatal(first, err)
	}
	fixture.PrimaryRoutes[0].Interface = "fixture1"
	writeState()
	second, err := n.IOSPreparation.Snapshot(context.Background())
	if err != nil || second.PrimaryRoutes[0].Interface != "fixture1" {
		t.Fatal("platform result was cached", second, err)
	}
	if err := os.WriteFile(component, append(script, []byte("# changed\n")...), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := n.IOSPreparation.Snapshot(context.Background()); err == nil || err.Error() != "IOS_PREPARATION_COMPONENT_CHANGED" {
		t.Fatal("snapshot bypassed the component pin", err)
	}
	log, err := os.ReadFile(calls)
	if err != nil || string(log) != "read\nread\n" {
		t.Fatal("unexpected command execution", string(log), err)
	}
	entries, err := os.ReadDir(lease)
	if err != nil || len(entries) != 0 {
		t.Fatal("snapshot created a journal or lock", entries, err)
	}
	var docsAfter, eventsAfter int
	if err := n.DB.DB.QueryRow("SELECT count(*) FROM docs").Scan(&docsAfter); err != nil {
		t.Fatal(err)
	}
	if err := n.DB.DB.QueryRow("SELECT count(*) FROM events").Scan(&eventsAfter); err != nil {
		t.Fatal(err)
	}
	if docsBefore != docsAfter || eventsBefore != eventsAfter {
		t.Fatal("snapshot claimed or published state", docsBefore, docsAfter, eventsBefore, eventsAfter)
	}
}
