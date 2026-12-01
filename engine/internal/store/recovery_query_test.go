package store

import (
	"context"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

// An index created by an earlier build keeps its old partial predicate because
// CREATE INDEX IF NOT EXISTS does not replace it. The recovery query must not
// require that stale index definition to satisfy its current predicate.
func TestWorkerSourcesForRecoveryIgnoresStaleIndexDefinition(t *testing.T) {
	ctx := context.Background()
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	legacyPredicate := `kind='closure' AND json_extract(body,'$.kind') IN ('worker_process','worker_context')
 AND NOT (coalesce(json_extract(body,'$.status'),'') IN ('closed','superseded')
 AND coalesce(json_extract(body,'$.proofRef'),'')!='')`
	for _, statement := range []string{
		`DROP INDEX IF EXISTS docs_recovery_worker`,
		`CREATE INDEX docs_recovery_worker ON docs(kind,created,id) WHERE ` + legacyPredicate,
	} {
		if _, err = db.DB.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	closure := contracts.ResourceClosure{ResourceID: "worker_pending", Kind: "worker_process", OwnerScope: "studio", OwnerID: "worker_pending", Status: "pending"}
	if err = db.Put(ctx, "closure", closure.ResourceID, "workspace_recovery", closure); err != nil {
		t.Fatal(err)
	}
	sources, err := db.WorkerSourcesForRecovery(ctx)
	if err != nil {
		t.Fatalf("worker recovery query: %v", err)
	}
	if len(sources) != 1 || sources[0].Closure.ResourceID != closure.ResourceID || sources[0].Workspace != "workspace_recovery" {
		t.Fatalf("worker recovery sources = %#v", sources)
	}
}
