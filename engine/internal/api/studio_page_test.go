package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func TestStudioPagesExposeStableScopedCursorAndRejectChangedCollection(t *testing.T) {
	s, token := testAPI(t)
	ctx := context.Background()
	for _, workspace := range []string{"w", "other"} {
		if err := s.Store.Put(ctx, "workspace", workspace, workspace, contracts.Workspace{WorkspaceID: workspace}); err != nil {
			t.Fatal(err)
		}
	}
	docs := []store.Doc{}
	for i := 0; i < 120; i++ {
		id := fmt.Sprintf("%03d", i)
		docs = append(docs, store.Doc{Kind: "run", ID: id, Workspace: "w", Value: map[string]any{"runId": id, "source": strings.Repeat("x", 64)}})
	}
	if err := s.Store.Batch(ctx, docs, "seed", "", nil); err != nil {
		t.Fatal(err)
	}
	_, first := request(t, s, token, "studio.snapshot", "w", "", map[string]any{"collections": []string{"runs"}})
	if first.Error.Code != "" {
		t.Fatal(first.Error)
	}
	snapshot := first.Result.(map[string]any)
	page := snapshot["pages"].(map[string]any)["runs"].(map[string]any)
	if len(page["items"].([]any)) != 50 || page["asOf"] != snapshot["asOf"] || first.AsOf != snapshot["asOf"] {
		t.Fatal(page)
	}
	cursor := page["nextCursor"].(string)
	revision := page["revision"].(string)
	_, same := request(t, s, token, "studio.snapshot", "w", "", map[string]any{"collections": []string{"runs"}, "knownRevisions": map[string]string{"runs": revision}})
	current := same.Result.(map[string]any)["pages"].(map[string]any)["runs"].(map[string]any)
	if current["unchanged"] != true || current["items"] != nil {
		t.Fatal(current)
	}
	for _, invalid := range []struct{ ws, col, cursor string }{{"other", "runs", cursor}, {"w", "drafts", cursor}, {"w", "runs", "not-base64"}} {
		_, response := request(t, s, token, "studio.page", invalid.ws, "", map[string]any{"collection": invalid.col, "cursor": invalid.cursor})
		if response.Error.Code != "STUDIO_PAGE_CURSOR_INVALID" {
			t.Fatal(response.Error)
		}
	}
	_, next := request(t, s, token, "studio.page", "w", "", map[string]any{"collection": "runs", "cursor": cursor, "limit": 100})
	if next.Error.Code != "" {
		t.Fatal(next.Error)
	}
	second := next.Result.(map[string]any)
	if len(second["items"].([]any)) != 70 || second["nextCursor"] != nil || second["revision"] != revision {
		t.Fatal(second)
	}
	seen := map[string]bool{}
	for _, p := range []map[string]any{page, second} {
		for _, raw := range p["items"].([]any) {
			id := raw.(map[string]any)["runId"].(string)
			if seen[id] {
				t.Fatal("duplicate", id)
			}
			seen[id] = true
		}
	}
	if err := s.Store.Put(ctx, "case_draft", "unrelated", "w", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	_, next = request(t, s, token, "studio.page", "w", "", map[string]any{"collection": "runs", "cursor": cursor})
	if next.Error.Code != "" {
		t.Fatal(next.Error)
	}
	if err := s.Store.Put(ctx, "run", "new", "w", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	_, stale := request(t, s, token, "studio.page", "w", "", map[string]any{"collection": "runs", "cursor": cursor})
	if stale.Error.Code != "STUDIO_PAGE_STALE" {
		t.Fatal(stale.Error)
	}
	for _, params := range []map[string]any{{"view": "full"}, {"limit": 101}, {"knownRevisions": map[string]string{"runs": "0001"}}} {
		_, response := request(t, s, token, "studio.snapshot", "w", "", params)
		if response.Error.Code != "INVALID_METHOD_PARAMETERS" {
			t.Fatal(params, response.Error)
		}
	}
}
func TestStudioSnapshotIgnoresHistoricalOwnerPayloadsButChecksCurrentReferences(t *testing.T) {
	s, token := testAPI(t)
	ctx := context.Background()
	p, err := s.Auth.Authenticate(ctx, "Bearer "+token)
	if err != nil {
		t.Fatal(err)
	}
	docs := []store.Doc{
		{Kind: "preparation", ID: "old", Workspace: "w", Value: map[string]any{"steps": "broken"}},
		{Kind: "hold", ID: "old", Workspace: "w", Value: map[string]any{"state": 100}},
		{Kind: "preparation", ID: "current", Workspace: "w", Value: contracts.PreparationRecord{PreparationID: "current", DeviceID: "d", WorkspaceID: "w", State: "preparing"}},
		{Kind: "device", ID: "d", Value: contracts.Device{DeviceID: "d", PreparationID: "current"}},
	}
	if err = s.Store.Batch(ctx, docs, "seed", "", nil); err != nil {
		t.Fatal(err)
	}
	value, err := s.snapshot(ctx, p, "w", studioSnapshotRequest{Collections: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	if len(value.(map[string]any)["preparations"].([]contracts.PreparationSummary)) != 1 {
		t.Fatal(value)
	}
	if err = s.Store.Put(ctx, "device", "d", "", contracts.Device{DeviceID: "d", PreparationID: "old"}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.snapshot(ctx, p, "w", studioSnapshotRequest{Collections: []string{}}); err == nil {
		t.Fatal("current invalid preparation ignored")
	}
}
func TestStudioActualResponseSizeStaysBoundedAt1001000And10000(t *testing.T) {
	for _, count := range []int{100, 1000, 10000} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			s, token := testAPI(t)
			ctx := context.Background()
			if err := s.Store.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w"}); err != nil {
				t.Fatal(err)
			}
			docs := make([]store.Doc, count)
			for i := range docs {
				id := fmt.Sprintf("r-%06d", i)
				docs[i] = store.Doc{Kind: "run", ID: id, Workspace: "w", Value: map[string]any{"runId": id, "source": strings.Repeat("x", 256)}}
			}
			if err := s.Store.Batch(ctx, docs, "seed", "", nil); err != nil {
				t.Fatal(err)
			}
			started := time.Now()
			_, response := request(t, s, token, "studio.snapshot", "w", "", map[string]any{"collections": []string{"runs"}})
			elapsed := time.Since(started)
			if response.Error.Code != "" {
				t.Fatal(response.Error)
			}
			encoded, err := json.Marshal(response)
			if err != nil {
				t.Fatal(err)
			}
			page := response.Result.(map[string]any)["pages"].(map[string]any)["runs"].(map[string]any)
			if len(page["items"].([]any)) != 50 || len(encoded) > 32<<10 {
				t.Fatal("unbounded response", len(encoded))
			}
			t.Logf("history=%d actual-rpc-bytes=%d roundtrip=%s", count, len(encoded), elapsed)
		})
	}
}
func TestCaseGetReadsOnlyExactCurrentDraftAndScope(t *testing.T) {
	s, token := testAPI(t)
	ctx := context.Background()
	for _, ws := range []string{"w", "other"} {
		if err := s.Store.Put(ctx, "workspace", ws, ws, contracts.Workspace{WorkspaceID: ws}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Store.Put(ctx, "case_draft", "target", "w", map[string]any{"caseId": "target", "workspaceId": "w", "revision": 1, "source": "unchanged"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.Put(ctx, "case_draft", "irrelevant", "w", map[string]any{"revision": "broken"}); err != nil {
		t.Fatal(err)
	}
	_, response := request(t, s, token, "case.get", "w", "", map[string]any{"caseId": "target"})
	if response.Error.Code != "" {
		t.Fatal(response.Error)
	}
	if response.Result.(map[string]any)["source"] != "unchanged" {
		t.Fatal(response)
	}
	_, response = request(t, s, token, "case.get", "other", "", map[string]any{"caseId": "target"})
	if response.Error.Code != "NOT_FOUND" {
		t.Fatal(response.Error)
	}
}

func TestStudioPageAndSnapshotHaveSeparateEncodedBudgets(t *testing.T) {
	s, token := testAPI(t)
	ctx := context.Background()
	if err := s.Store.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w"}); err != nil {
		t.Fatal(err)
	}
	// The complete snapshot can exceed one page's budget. Each collection
	// remains independently bounded, including actual JSON/RPC encoding.
	payload := strings.Repeat("x", 2<<20)
	for collection, kind := range studioCollections {
		for i := 0; i < 2; i++ {
			id := fmt.Sprintf("%s-%d", collection, i)
			var value any = map[string]any{"id": id, "source": payload}
			if collection == "sessions" {
				value = contracts.NetworkSession{SessionID: id, WorkspaceID: "w", SourceAddress: payload, Rules: []contracts.NetworkRule{}}
			}
			if err := s.Store.Put(ctx, kind, id, "w", value); err != nil {
				t.Fatal(err)
			}
		}
	}
	_, response := request(t, s, token, "studio.snapshot", "w", "", map[string]any{})
	if response.Error.Code != "" {
		t.Fatal(response.Error)
	}
	for collection, page := range response.Result.(map[string]any)["pages"].(map[string]any) {
		encoded, err := json.Marshal(page)
		if err != nil || len(encoded) > studioPageBytes || len(page.(map[string]any)["items"].([]any)) != 2 {
			t.Fatal(collection, len(encoded), err)
		}
	}
	encoded, err := json.Marshal(response)
	if err != nil || len(encoded) <= studioPageBytes || len(encoded) > 5*studioPageBytes {
		t.Fatal("snapshot budget differs from single-page budget", len(encoded), err)
	}
	t.Logf("four-page actual-rpc-bytes=%d; page-budget=%d; snapshot-budget=%d", len(encoded), studioPageBytes, 5*studioPageBytes)
	if err = s.Store.Put(ctx, "run", "oversized", "w", map[string]any{"source": strings.Repeat("x", studioPageBytes)}); err != nil {
		t.Fatal(err)
	}
	_, response = request(t, s, token, "studio.snapshot", "w", "", map[string]any{"collections": []string{"runs"}})
	if response.Error.Code != "STUDIO_PAGE_ITEM_TOO_LARGE" {
		t.Fatal("oversized item must produce an actionable error", response.Error)
	}
}

func TestStudioSnapshotRejectsOversizedLiveFactsWithoutTruncation(t *testing.T) {
	s, token := testAPI(t)
	ctx := context.Background()
	if err := s.Store.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Name: strings.Repeat("x", 8<<20)}); err != nil {
		t.Fatal(err)
	}
	_, response := request(t, s, token, "studio.snapshot", "w", "", map[string]any{"collections": []string{}})
	if response.Error.Code != "STUDIO_SNAPSHOT_LIVE_TOO_LARGE" || response.Result != nil {
		t.Fatal(response.Error)
	}
}

func TestStudioCurrentReferencesDoNotDecodeAnotherWorkspace(t *testing.T) {
	s, token := testAPI(t)
	ctx := context.Background()
	p, err := s.Auth.Authenticate(ctx, "Bearer "+token)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Store.Batch(ctx, []store.Doc{
		{Kind: "hold", ID: "foreign-hold", Workspace: "other", Value: map[string]any{"state": 12}},
		{Kind: "preparation", ID: "foreign-prep", Workspace: "other", Value: map[string]any{"steps": "broken"}},
		{Kind: "device", ID: "d", Value: contracts.Device{DeviceID: "d", HoldID: "foreign-hold", PreparationID: "foreign-prep"}},
	}, "seed", "", nil); err != nil {
		t.Fatal(err)
	}
	value, err := s.snapshot(ctx, p, "w", studioSnapshotRequest{Collections: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	result := value.(map[string]any)
	if len(result["manualHolds"].([]contracts.Hold)) != 0 || len(result["preparations"].([]contracts.PreparationSummary)) != 0 {
		t.Fatal("another workspace's owners were exposed", result)
	}
}

func TestStudioCurrentReferencesRejectCrossDeviceAliases(t *testing.T) {
	for _, kind := range []string{"hold", "preparation"} {
		t.Run(kind, func(t *testing.T) {
			s, token := testAPI(t)
			ctx := context.Background()
			p, err := s.Auth.Authenticate(ctx, "Bearer "+token)
			if err != nil {
				t.Fatal(err)
			}
			doc := store.Doc{Kind: kind, ID: "shared", Workspace: "w"}
			if kind == "hold" {
				doc.Value = contracts.Hold{HoldID: "shared", WorkspaceID: "w", DeviceID: "a", OwnerKind: "manual", PrincipalID: p.ID, State: "active"}
			} else {
				doc.Value = contracts.PreparationRecord{PreparationID: "shared", WorkspaceID: "w", DeviceID: "a", State: "preparing"}
			}
			docs := []store.Doc{doc}
			for _, id := range []string{"a", "b"} {
				device := contracts.Device{DeviceID: id}
				if kind == "hold" {
					device.HoldID = "shared"
				} else {
					device.PreparationID = "shared"
				}
				docs = append(docs, store.Doc{Kind: "device", ID: id, Value: device})
			}
			if err = s.Store.Batch(ctx, docs, "seed", "", nil); err != nil {
				t.Fatal(err)
			}
			_, err = s.snapshot(ctx, p, "w", studioSnapshotRequest{Collections: []string{}})
			if err == nil || !strings.Contains(err.Error(), "SNAPSHOT_IDENTITY_MISMATCH") {
				t.Fatal("deduplication hid a different device's current reference", err)
			}
		})
	}
}
