package startup_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/store"
)

// Optional baseline executable is compiled from the previous recovery.go via a
// Go overlay. Both executables consume exactly this parent's private database;
// only paused-session revisions/events may advance. Neither starts a listener.
func TestStartupNetworkHistoryComparison(t *testing.T) {
	bindings, sessions := 32, 3
	if raw := os.Getenv("VILOX_STARTUP_NETWORK_HISTORY"); raw != "" {
		var err error
		bindings, err = strconv.Atoi(raw)
		must(t, err)
		if bindings < 1 {
			t.Fatal("network history must be positive")
		}
		sessions = 53
	}
	root := t.TempDir()
	nonce := store.ID("private-startup-fixture")
	must(t, os.WriteFile(filepath.Join(root, "diagnostic-owner"), []byte(nonce), 0600))
	db := open(t, root)
	docs := []store.Doc{}
	for i := range sessions {
		id := fmt.Sprintf("paused-session-%03d", i)
		docs = append(docs, store.Doc{Kind: "network_session", ID: id, Workspace: "original-network-workspace", Value: contracts.NetworkSession{SessionID: id, WorkspaceID: "original-network-workspace", State: "paused", Generation: "original-generation"}})
	}
	for i := range bindings {
		id := fmt.Sprintf("sealed-binding-%06d", i)
		b := contracts.Binding{BindingID: id, SessionID: fmt.Sprintf("paused-session-%03d", i%sessions), State: "sealed", ClosedAt: store.Now(), ScopeHash: "original", Revision: "original"}
		docs = append(docs, store.Doc{Kind: "binding", ID: id, Workspace: "original-network-workspace", Value: b})
	}
	must(t, db.Batch(context.Background(), docs, "fixture.seeded", "network", nil))
	for _, index := range []string{"docs_recovery_open_flow", "docs_recovery_binding"} {
		_, err := db.DB.Exec("DROP INDEX " + index)
		must(t, err)
	}
	must(t, db.Close())
	// Upgrade only the private fixture; report the actual Open installation cost.
	started := time.Now()
	db = open(t, root)
	t.Logf("network indexes upgrade Open us=%d", time.Since(started).Microseconds())
	must(t, db.Close())
	current, err := os.Executable()
	must(t, err)
	programs := []struct{ label, path string }{{"production", current}}
	if baseline := os.Getenv("VILOX_STARTUP_BASELINE_BINARY"); baseline != "" {
		programs = append([]struct{ label, path string }{{"baseline", baseline}}, programs...)
	}
	for _, program := range programs {
		command := exec.Command(program.path, "-test.run=^TestStartupNetworkHistoryChild$", "-test.v")
		command.Env = append(os.Environ(), "VILOX_PRIVATE_STARTUP_ROOT="+root, "VILOX_PRIVATE_STARTUP_NONCE="+nonce, "VILOX_PRIVATE_STARTUP_SESSIONS="+strconv.Itoa(sessions))
		output, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", program.label, err, output)
		}
		t.Logf("%s sessions=%d history=%d\n%s", program.label, sessions, bindings, output)
	}
}

func TestStartupNetworkHistoryChild(t *testing.T) {
	root, nonce := os.Getenv("VILOX_PRIVATE_STARTUP_ROOT"), os.Getenv("VILOX_PRIVATE_STARTUP_NONCE")
	if root == "" {
		t.Skip("private fixture child only")
	}
	owner, err := os.ReadFile(filepath.Join(root, "diagnostic-owner"))
	must(t, err)
	if nonce == "" || string(owner) != nonce {
		t.Fatal("not an owned diagnostic fixture")
	}
	sessions, err := strconv.Atoi(os.Getenv("VILOX_PRIVATE_STARTUP_SESSIONS"))
	must(t, err)
	db := open(t, root)
	defer db.Close()
	before := immutableNetworkHistory(t, db)
	var initialEvents int
	must(t, db.DB.QueryRow("SELECT count(*) FROM events").Scan(&initialEvents))
	initialRevisions := map[string]int64{}
	for i := range sessions {
		id := fmt.Sprintf("paused-session-%03d", i)
		var original contracts.NetworkSession
		revision, err := db.GetInWorkspace(context.Background(), "network_session", id, "original-network-workspace", &original)
		must(t, err)
		initialRevisions[id] = revision
	}
	timings := []int64{}
	for range 5 {
		n := netplane.New(db, nil)
		started := time.Now()
		must(t, n.Recover(context.Background()))
		timings = append(timings, time.Since(started).Microseconds())
		must(t, n.Close())
	}
	if got := immutableNetworkHistory(t, db); got != before {
		t.Fatal("network recovery changed retired flow/binding history")
	}
	var events int
	must(t, db.DB.QueryRow("SELECT count(*) FROM events").Scan(&events))
	if events-initialEvents != sessions*5 {
		t.Fatalf("paused session recovery obligations changed: event delta=%d expected=%d", events-initialEvents, sessions*5)
	}
	rows, err := db.List(context.Background(), "network_session", "original-network-workspace")
	must(t, err)
	if len(rows) != sessions {
		t.Fatal("original session lost")
	}
	for _, raw := range rows {
		var s contracts.NetworkSession
		must(t, json.Unmarshal(raw, &s))
		if s.State != "paused" || s.WorkspaceID != "original-network-workspace" || s.Generation != "original-generation" {
			t.Fatal("original paused source changed")
		}
		var actual contracts.NetworkSession
		revision, err := db.GetInWorkspace(context.Background(), "network_session", s.SessionID, s.WorkspaceID, &actual)
		must(t, err)
		if revision != initialRevisions[s.SessionID]+5 {
			t.Fatal("original session revision progression changed", s.SessionID, revision)
		}
	}
	eventsByOwner := map[string]int{}
	eventRows, err := db.DB.Query("SELECT kind,subject,workspace,body FROM events WHERE seq>? ORDER BY seq", initialEvents)
	must(t, err)
	for eventRows.Next() {
		var kind, subject, workspace string
		var raw []byte
		must(t, eventRows.Scan(&kind, &subject, &workspace, &raw))
		var payload map[string]any
		must(t, json.Unmarshal(raw, &payload))
		if kind != "network.host_interrupted" || workspace != "original-network-workspace" || payload["captureMayBeIncomplete"] != true || payload["manualResumeRequired"] != true {
			t.Fatal("original recovery event facts changed", kind, workspace, payload)
		}
		eventsByOwner[subject]++
	}
	must(t, eventRows.Err())
	must(t, eventRows.Close())
	if len(eventsByOwner) != sessions {
		t.Fatal("original recovery event owner changed", eventsByOwner)
	}
	for owner, count := range eventsByOwner {
		if _, exists := initialRevisions[owner]; !exists || count != 5 {
			t.Fatal("original recovery event count changed", owner, count)
		}
	}
	ordered := append([]int64(nil), timings...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i] < ordered[j] })
	t.Log(jsonLine(t, map[string]any{"samplesUs": timings, "medianUs": ordered[len(ordered)/2], "retiredHistorySHA256": before, "sessionEvents": events - initialEvents}))
}

func immutableNetworkHistory(t *testing.T, db *store.Store) string {
	t.Helper()
	rows, err := db.DB.Query("SELECT kind,id,workspace,body,revision FROM docs WHERE kind!='network_session' ORDER BY kind,id")
	must(t, err)
	defer rows.Close()
	hash := sha256.New()
	for rows.Next() {
		var kind, id, workspace string
		var raw []byte
		var revision int64
		must(t, rows.Scan(&kind, &id, &workspace, &raw, &revision))
		fmt.Fprintf(hash, "%q/%q/%q/%q/%d\n", kind, id, workspace, raw, revision)
	}
	must(t, rows.Err())
	return hex.EncodeToString(hash.Sum(nil))
}
