package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"strings"
	"testing"
)

// These paths must validate the complete saved object before projecting the
// smaller collection fields. None may erase corrupt metadata by decoding it
// into a narrower struct or replacing its embedded document revision.
func TestDraftReadersRejectCorruptSnapshotBeforeCollectionOrExport(t *testing.T) {
	mutations := map[string]func(map[string]any){
		"unknown-field": func(d map[string]any) { d["ignoredMetadata"] = true },
		"invalid-iteration": func(d map[string]any) {
			d["iteration"] = map[string]any{"state": "unchanged"}
		},
		"invalid-exploration-origin": func(d map[string]any) {
			d["explorationOrigin"] = map[string]any{"runId": "invented"}
		},
		"case-identity":      func(d map[string]any) { d["caseId"] = "another-case" },
		"workspace-identity": func(d map[string]any) { d["workspaceId"] = "another-workspace" },
		"embedded-revision":  func(d map[string]any) { d["revision"] = int64(99) },
	}
	for name, mutate := range mutations {
		for _, path := range []string{"try", "freeze-source", "freeze-typescript", "export", "list"} {
			t.Run(name+"/"+path, func(t *testing.T) {
				ctx := context.Background()
				o, caseID := verificationFixture(t)
				var draft map[string]any
				if _, err := o.Store.GetInWorkspace(ctx, "case_draft", caseID, "w", &draft); err != nil {
					t.Fatal(err)
				}
				if path == "freeze-typescript" {
					draft["sourceKind"], draft["source"] = "typescript", generatedUIFlow
				}
				// Put advances the actual test document to revision 2. Its payload
				// is otherwise valid before the intentional mutation below.
				draft["revision"] = int64(2)
				mutate(draft)
				if err := o.Store.Put(ctx, "case_draft", caseID, "w", draft); err != nil {
					t.Fatal(err)
				}
				o.Workers = nil // Bad metadata must be refused before Worker I/O.
				revision := int64(2)
				var err error
				switch path {
				case "try":
					_, err = o.TryDraft(ctx, "w", caseID, revision, []string{"android"}, nil, "")
				case "freeze-source", "freeze-typescript":
					collectionID := ""
					if path == "freeze-typescript" {
						collectionID = strings.Repeat("a", 64)
					}
					var version contracts.CaseVersion
					version, err = o.Freeze(ctx, "w", caseID, collectionID, &revision, "")
					if version.CaseID != "" {
						t.Fatal("rejected snapshot returned a frozen version", version)
					}
				case "export":
					var archive CaseExportArchive
					archive, err = o.ExportDraft(ctx, "w", caseID, revision)
					if archive.ArchiveBase64 != "" {
						t.Fatal("rejected snapshot returned a partial archive")
					}
				case "list":
					_, err = o.Drafts(ctx, "w")
				}
				want := "DRAFT_SNAPSHOT_INVALID"
				if name == "case-identity" || name == "workspace-identity" || name == "embedded-revision" {
					want = "DRAFT_SNAPSHOT_IDENTITY_MISMATCH"
				}
				if path == "list" && name == "case-identity" {
					want = store.ErrNotFound.Error()
				}
				if path == "list" && name == "embedded-revision" {
					want = store.ErrConflict.Error()
				}
				if err == nil || err.Error() != want {
					t.Fatal("corrupt full snapshot bypassed canonical validation", "want", want, "got", err)
				}
				for _, kind := range []string{"definition", "case_version", "run"} {
					rows, readErr := o.Store.List(ctx, kind, "w")
					if readErr != nil || len(rows) != 0 {
						t.Fatal("invalid snapshot published downstream state", kind, len(rows), readErr)
					}
				}
			})
		}
	}
}

func TestDraftReadersPreserveExactRevisionConflict(t *testing.T) {
	ctx := context.Background()
	o, caseID := verificationFixture(t)
	for _, read := range []func() error{
		func() error { _, _, _, e := o.readCollectionDraft(ctx, "w", caseID, 2); return e },
		func() error { _, e := o.ExportDraft(ctx, "w", caseID, 2); return e },
		func() error { r := int64(2); _, e := o.Freeze(ctx, "w", caseID, "", &r, ""); return e },
	} {
		if err := read(); err != store.ErrConflict {
			t.Fatal("stale caller lost the revision conflict", err)
		}
	}
}
