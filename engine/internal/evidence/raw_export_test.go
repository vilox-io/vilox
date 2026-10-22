package evidence

import (
	"archive/zip"
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"errors"
	"io"
	"testing"
	"time"
)

func rawExportFixture(t *testing.T) (*Store, map[string]any, []contracts.EvidenceItem) {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err = db.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{}, Privacy: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	ev, err := New(db, privacy.New(privacy.NewMemoryKeys()))
	if err != nil {
		t.Fatal(err)
	}
	items := []contracts.EvidenceItem{}
	for _, body := range []string{"raw-one", "raw-two"} {
		item, err := ev.Put(ctx, "w", "response_body", []byte(body), true, "unmasked")
		if err != nil {
			t.Fatal(err)
		}
		items = append(items, item)
	}
	return ev, map[string]any{"evidence": []string{items[0].EvidenceID, items[1].EvidenceID}}, items
}

func TestRawExportExactObjectsSingleUseAndAudit(t *testing.T) {
	ev, report, items := rawExportFixture(t)
	ctx := context.Background()
	if _, err := ev.ExportDownload(ctx, "w", "run", "actor", "full", report, ""); err == nil {
		t.Fatal("batch raw export without confirmation")
	}
	plan, err := ev.PlanRawExport(ctx, "w", "run", "actor", []string{items[0].EvidenceID}, report)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ev.ExportDownload(ctx, "w", "run", "another-actor", "full", report, plan.PlanID); err == nil {
		t.Fatal("another actor consumed confirmation")
	}
	if _, err = ev.ExportDownload(ctx, "w", "another-run", "actor", "full", report, plan.PlanID); err == nil {
		t.Fatal("another run consumed confirmation")
	}
	download, err := ev.ExportDownload(ctx, "w", "run", "actor", "full", report, plan.PlanID)
	if err != nil {
		t.Fatal(err)
	}
	data := archiveBytesTest(t, ev, ctx, "w", "actor", download)
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ev.CloseArchive(ctx, "w", "actor", download.ArchiveID) })
	found := false
	for _, file := range archive.File {
		if file.Name == "evidence/"+items[1].EvidenceID {
			t.Fatal("unapproved raw object exported")
		}
		if file.Name == "evidence/"+items[0].EvidenceID {
			r, err := file.Open()
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(r)
			r.Close()
			if err != nil || string(data) != "raw-one" {
				t.Fatal("approved original differs", string(data), err)
			}
			found = true
		}
	}
	if !found {
		t.Fatal("approved object missing")
	}
	if _, err = ev.ExportDownload(ctx, "w", "run", "actor", "full", report, plan.PlanID); err == nil {
		t.Fatal("one-time confirmation reused")
	}
	var stored RawExportPlan
	if _, err = ev.DB.Get(ctx, "raw_export_plan", plan.PlanID, &stored); err != nil || stored.State != "consumed" {
		t.Fatal(stored, err)
	}
	rows, err := ev.DB.List(ctx, "audit", "w")
	if err != nil || len(rows) == 0 {
		t.Fatal("export archive audit missing", err)
	}
}

func TestRawExportPlanRejectsScopeObjectChangePolicyAndExpiry(t *testing.T) {
	for _, mode := range []string{"not-referenced", "workspace", "changed-object", "policy", "expired"} {
		t.Run(mode, func(t *testing.T) {
			ev, report, items := rawExportFixture(t)
			ctx := context.Background()
			if mode == "not-referenced" {
				if _, err := ev.PlanRawExport(ctx, "w", "run", "actor", []string{items[0].EvidenceID}, map[string]any{}); err == nil {
					t.Fatal("foreign report object accepted")
				}
				return
			}
			if mode == "workspace" {
				item := items[0]
				item.WorkspaceID = "other"
				if err := ev.DB.Put(ctx, "evidence", item.EvidenceID, "other", item); !errors.Is(err, store.ErrConflict) {
					t.Fatal("evidence identity moved across workspace", err)
				}
				if _, err := ev.PlanRawExport(ctx, "other", "run", "actor", []string{item.EvidenceID}, report); err == nil {
					t.Fatal("cross-workspace object accepted")
				}
				return
			}
			plan, err := ev.PlanRawExport(ctx, "w", "run", "actor", []string{items[0].EvidenceID}, report)
			if err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "changed-object":
				item := items[0]
				item.Hash = items[1].Hash
				item.Size = items[1].Size
				err = ev.DB.Put(ctx, "evidence", item.EvidenceID, "w", item)
			case "policy":
				var w contracts.Workspace
				_, err = ev.DB.Get(ctx, "workspace", "w", &w)
				if err == nil {
					w.Privacy = map[string]any{"sensitiveHeaders": []any{"x-secret"}}
					err = ev.DB.Put(ctx, "workspace", "w", "w", w)
				}
			case "expired":
				plan.ExpiresAt = time.Now().Add(-time.Second).UTC().Format(time.RFC3339Nano)
				err = ev.DB.Put(ctx, "raw_export_plan", plan.PlanID, "w", plan)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err = ev.ExportDownload(ctx, "w", "run", "actor", "full", report, plan.PlanID); err == nil {
				t.Fatal("invalid confirmation accepted")
			}
		})
	}
}
