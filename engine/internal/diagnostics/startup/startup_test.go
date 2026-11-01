package startup_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
)

// This diagnostic uses only its private test directory. It runs the production
// recovery methods with no devices, listeners or process-group identifiers, so
// no live Engine, inherited process, or remote input is touched. Histories are
// retired with proof; constant unproven worker sources must survive every pass.
// VILOX_STARTUP_HISTORY=13349 runs the observed directory-count comparison.
func TestStartupHistoryRecovery(t *testing.T) {
	counts := []int{0, 128}
	if value := os.Getenv("VILOX_STARTUP_HISTORY"); value != "" {
		count, err := strconv.Atoi(value)
		if err != nil || count < 128 {
			t.Fatalf("VILOX_STARTUP_HISTORY must be an integer >= 128: %q", value)
		}
		counts = []int{0, 1024, count}
	}
	for _, count := range counts {
		t.Run(strconv.Itoa(count), func(t *testing.T) {
			ctx := context.Background()
			root := t.TempDir()
			db := open(t, root)
			seed(t, db, root, count)
			expected, err := db.WorkerSourcesForRecovery(ctx)
			must(t, err)
			if len(expected) != 3 {
				t.Fatalf("lost unproven sources: %+v", expected)
			}
			before := snapshot(t, db)
			// Simulate the prior schema only inside this private fixture. Time
			// the real one-time Open migration separately from warm startup.
			_, err = db.DB.ExecContext(ctx, "DROP INDEX docs_recovery_worker")
			must(t, err)
			must(t, db.Close())
			started := time.Now()
			db = open(t, root)
			upgrade := time.Since(started).Microseconds()
			if got := snapshot(t, db); got != before {
				t.Fatal("index installation changed canonical documents/events")
			}
			must(t, db.Close())
			actual := measure(t, root, count, "production_worker_index", expected, before)
			actual.UpgradeOpenUS = upgrade
			t.Log(jsonLine(t, actual))
			if !strings.Contains(strings.Join(actual.WorkerPlan, " "), "docs_recovery_worker") {
				t.Fatalf("worker index not used: %v", actual.WorkerPlan)
			}
		})
	}
}

const workerPredicate = `kind='closure' AND json_extract(body,'$.kind') IN ('worker_process','worker_context')
 AND NOT (coalesce(json_extract(body,'$.status'),'') IN ('closed','superseded')
 AND coalesce(json_extract(body,'$.proofRef'),'')!='')`

type measurement struct {
	History        int                `json:"history"`
	Mode           string             `json:"mode"`
	Samples        int                `json:"samples"`
	DatabaseBytes  int64              `json:"databaseBytes"`
	HistoricalDirs int                `json:"historicalDirs"`
	MedianUS       map[string]int64   `json:"medianUs"`
	SamplesUS      map[string][]int64 `json:"samplesUs"`
	WorkerPlan     []string           `json:"workerPlan"`
	UpgradeOpenUS  int64              `json:"upgradeOpenUs"`
}

func measure(t *testing.T, root string, history int, mode string, expected []store.WorkerRecoverySource, before string) measurement {
	t.Helper()
	m := measurement{History: history, Mode: mode, Samples: 5, HistoricalDirs: history, SamplesUS: map[string][]int64{}, MedianUS: map[string]int64{}}
	ctx := context.Background()
	for i := 0; i < m.Samples; i++ {
		started := time.Now()
		db := open(t, root)
		m.SamplesUS["store.Open"] = append(m.SamplesUS["store.Open"], time.Since(started).Microseconds())
		timed := func(name string, f func() error) {
			started := time.Now()
			must(t, f())
			m.SamplesUS[name] = append(m.SamplesUS[name], time.Since(started).Microseconds())
		}
		timed("authority.Recover", func() error { return authority.New(db, nil, nil).Recover(ctx) })
		timed("netplane.Recover", func() error { return netplane.New(db, nil).Recover(ctx) })
		timed("workersup.Recover", func() error { return (&workersup.Supervisor{Store: db}).Recover(ctx) })
		timed("WorkerSourcesForRecovery", func() error {
			actual, err := db.WorkerSourcesForRecovery(ctx)
			if err == nil && !reflect.DeepEqual(expected, actual) {
				t.Fatalf("worker recovery sources changed: expected %+v; actual %+v", expected, actual)
			}
			return err
		})
		timed("RunsForRecovery", func() error {
			runs, err := db.RunsForRecovery(ctx)
			if err == nil && len(runs) != 0 {
				t.Fatalf("invented recovery run: %s", runs)
			}
			return err
		})
		if got := snapshot(t, db); got != before {
			t.Fatal("recovery rewrote retired history or unproven original sources")
		}
		if i == 0 {
			rows, err := db.DB.QueryContext(ctx, "EXPLAIN QUERY PLAN SELECT workspace,body,revision FROM docs WHERE "+workerPredicate+" ORDER BY created,id")
			must(t, err)
			for rows.Next() {
				var id, parent, unused int
				var detail string
				must(t, rows.Scan(&id, &parent, &unused, &detail))
				m.WorkerPlan = append(m.WorkerPlan, detail)
			}
			must(t, rows.Err())
			must(t, rows.Close())
			must(t, db.DB.QueryRowContext(ctx, "SELECT page_count*page_size FROM pragma_page_count(),pragma_page_size()").Scan(&m.DatabaseBytes))
		}
		must(t, db.Close())
	}
	for name, samples := range m.SamplesUS {
		ordered := append([]int64(nil), samples...)
		sort.Slice(ordered, func(i, j int) bool { return ordered[i] < ordered[j] })
		m.MedianUS[name] = ordered[len(ordered)/2]
	}
	return m
}

func seed(t *testing.T, db *store.Store, root string, count int) {
	t.Helper()
	docs := []store.Doc{}
	for i := 0; i < count; i++ {
		id := fmt.Sprintf("history-%06d", i)
		must(t, os.MkdirAll(filepath.Join(root, "attempt-workers", id), 0700))
		status := "closed"
		if i%2 == 1 {
			status = "superseded"
		}
		closure := contracts.ResourceClosure{ResourceID: id, Kind: "worker_process", OwnerScope: "attempt", OwnerID: id, Critical: true, Status: status, ProofRef: "fixture-retired:" + id, Metadata: map[string]any{"originalLog": strings.Repeat("h", 2048)}}
		docs = append(docs, store.Doc{Kind: "closure", ID: id, Workspace: "workspace-history", Value: closure})
		flow := contracts.Flow{FlowID: id, BindingID: "retired-binding", Method: "GET", URL: "https://fixture.invalid/" + id, SourceLevel: "app_proxy", At: store.Now(), Lifecycle: "closed", ResponseHeaders: map[string]string{"x-fixture-padding": strings.Repeat("f", 2048)}}
		docs = append(docs, store.Doc{Kind: "flow", ID: id, Workspace: "workspace-history", Value: flow})
		if len(docs) == 1000 {
			must(t, db.Batch(context.Background(), docs, "fixture.seeded", "startup", nil))
			docs = nil
		}
	}
	for i, status := range []string{"closed", "superseded", "unresolved"} {
		id := "original-unproven-" + status
		closure := contracts.ResourceClosure{ResourceID: id, Kind: "worker_context", OwnerScope: "attempt", OwnerID: id, Critical: true, Status: status, Metadata: map[string]any{"reason": "original process group is unknown"}}
		docs = append(docs, store.Doc{Kind: "closure", ID: id, Workspace: fmt.Sprintf("workspace-original-%d", i), Value: closure})
	}
	must(t, db.Batch(context.Background(), docs, "fixture.seeded", "startup", nil))
}

func snapshot(t *testing.T, db *store.Store) string {
	t.Helper()
	var documents, revisions, events int64
	must(t, db.DB.QueryRow("SELECT count(*),coalesce(sum(revision),0) FROM docs").Scan(&documents, &revisions))
	must(t, db.DB.QueryRow("SELECT count(*) FROM events").Scan(&events))
	return fmt.Sprintf("%d/%d/%d", documents, revisions, events)
}

func open(t *testing.T, root string) *store.Store {
	t.Helper()
	db, err := store.Open(root)
	must(t, err)
	return db
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func jsonLine(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	must(t, err)
	return string(raw)
}
