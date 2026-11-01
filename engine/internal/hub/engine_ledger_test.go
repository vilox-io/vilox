package hub

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	engineclient "dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
)

func TestAgentFourMutationsCrossActualEngineRequestLedger(t *testing.T) {
	f := newFixture(t)
	team, project := f.team()
	peer, engine := engineFixture(t)
	a := pairAgent(t, f, team, project, engine)
	task := engineTask(t, f, team, project)
	before := time.Now().UnixMilli()
	if err := a.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	active := call[Task](t, f.owner, team, project, "tasks.get", id("active"), map[string]any{"taskId": task.ID})
	// Hub's scheduling clock is fixed by the fixture. Engine IDs still use the
	// real wall clock enforced by Store.BeginRequest, never that fixture clock.
	dispatchAgain := call[Task](t, a.Hub, team, project, "tasks.dispatch", active.Lease.ID+"_dispatch", map[string]any{"taskId": task.ID, "leaseId": active.Lease.ID})
	if dispatchAgain.Lease.EngineRequestID != active.Lease.EngineRequestID {
		t.Fatal("dispatch changed original ID")
	}
	call[Task](t, f.owner, team, project, "tasks.cancel", id("cancel"), map[string]any{"taskId": task.ID})
	if err := a.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	active = call[Task](t, f.owner, team, project, "tasks.get", id("cancelled"), map[string]any{"taskId": task.ID})
	cancelAgain := call[Task](t, a.Hub, team, project, "tasks.cancelDispatch", active.Lease.ID+"_cancel_dispatch", map[string]any{"taskId": task.ID, "leaseId": active.Lease.ID})
	if cancelAgain.Lease.CancelRequestID != active.Lease.CancelRequestID {
		t.Fatal("cancel changed original ID")
	}
	configureArchivePeer(t, peer, false)
	if err := a.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	finished, result := readArchiveTask(t, f, team, project, task.ID)
	journal := assertArchiveClosed(t, a, finished, peer)
	if result.TraceArtifactID == "" || result.EvidenceFailure != "" {
		t.Fatal(result)
	}
	mutations := []struct {
		method, id string
		params     map[string]any
	}{
		{"run.start", finished.Lease.EngineRequestID, map[string]any{"definitionHash": finished.Lease.DefinitionHash, "deviceIds": []string{finished.Lease.DeviceID}, "kind": "regression"}},
		{"run.cancel", finished.Lease.CancelRequestID, map[string]any{"runId": finished.Lease.RunID}},
		{"report.export", journal.ExportRequestID, map[string]any{"runId": finished.Lease.RunID}},
		{"report.exportClose", journal.CloseRequestID, map[string]any{"archiveId": journal.Archive.ArchiveID}},
	}
	for _, mutation := range mutations {
		t.Run(mutation.method, func(t *testing.T) {
			parts := strings.SplitN(mutation.id, ":", 2)
			if len(parts) != 2 || len(parts[1]) < 16 {
				t.Fatal("invalid real Engine ID", mutation.id)
			}
			stamp, err := strconv.ParseInt(parts[0], 10, 64)
			if err != nil || stamp < before || stamp > time.Now().UnixMilli() {
				t.Fatal("not generated from actual wall clock", mutation.id, err)
			}
			var state string
			if err := peer.requestStore.DB.QueryRow("SELECT status FROM requests WHERE principal=? AND workspace=? AND method=? AND id=?", "hub-agent", finished.Lease.WorkspaceID, mutation.method, mutation.id).Scan(&state); err != nil || state != "complete" {
				t.Fatal("not durably finished by actual request ledger", state, err)
			}
			cached, err := engine.Call(t.Context(), mutation.method, finished.Lease.WorkspaceID, mutation.id, mutation.params)
			if err != nil || !json.Valid(cached) {
				t.Fatal("canonical completed ID did not use cached response", string(cached), err)
			}
			changed := map[string]any{}
			for key, value := range mutation.params {
				changed[key] = value
			}
			if mutation.method == "run.start" {
				changed["definitionHash"] = strings.Repeat("e", 64)
			} else if mutation.method == "report.exportClose" {
				changed["archiveId"] = "archive_another"
			} else {
				changed["runId"] = "another-run"
			}
			_, err = engine.Call(t.Context(), mutation.method, finished.Lease.WorkspaceID, mutation.id, changed)
			var apiErr *engineOperationError
			if !errors.As(err, &apiErr) || apiErr.Code != "IDEMPOTENCY_CONFLICT" {
				t.Fatal("changed payload escaped actual ledger", err)
			}
			for _, badID := range []string{"hub_" + strings.Repeat("a", 64), "hub_cancel_" + strings.Repeat("b", 64), "hub_export_" + strings.Repeat("c", 64), "hub_export_close_" + strings.Repeat("d", 64)} {
				_, err = engine.Call(t.Context(), mutation.method, finished.Lease.WorkspaceID, badID, mutation.params)
				if !errors.As(err, &apiErr) || apiErr.Code != "INVALID_REQUEST_ID" {
					t.Fatal("legacy malformed ID admitted", badID, err)
				}
			}
			pendingID := engineclient.RequestID()
			payload, _ := json.Marshal(mutation.params)
			if _, fresh, err := peer.requestStore.BeginRequest(t.Context(), "hub-agent", finished.Lease.WorkspaceID, mutation.method, pendingID, digest(payload)); err != nil || !fresh {
				t.Fatal(err, fresh)
			}
			_, err = engine.Call(t.Context(), mutation.method, finished.Lease.WorkspaceID, pendingID, mutation.params)
			if !errors.As(err, &apiErr) || apiErr.Code != "REQUEST_PENDING_RECONCILIATION" {
				t.Fatal("pending original intent was reexecuted", err)
			}
			raw, err := engine.Call(t.Context(), "request.status", finished.Lease.WorkspaceID, "", map[string]any{"method": mutation.method, "requestId": pendingID})
			if err != nil {
				t.Fatal(err)
			}
			status, err := readTyped[contracts.RequestStatus](raw, "RequestStatus")
			if err != nil || status.Status != "pending" || status.Result != nil {
				t.Fatal("pending original status replaced", status, err)
			}
		})
	}
	peer.mu.Lock()
	defer peer.mu.Unlock()
	if peer.starts != 1 || peer.cancels != 1 || peer.exports != 1 || peer.closes != 1 {
		t.Fatal("cache/conflict/pending caused side effect", peer.starts, peer.cancels, peer.exports, peer.closes)
	}
	t.Log("actual Store.BeginRequest/FinishRequest/RequestStatus gated all four mutations; live-clock IDs, completed cache, payload conflict, malformed rejection and pending no-replay verified")
}

func TestArchiveJournalRequiresRealIDShapeAndCompleteImmutableScope(t *testing.T) {
	f := newFixture(t)
	team, project := f.team()
	_, engine := engineFixture(t)
	a := pairAgent(t, f, team, project, engine)
	task := engineTask(t, f, team, project)
	if err := a.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	bound := call[Task](t, f.owner, team, project, "tasks.get", id("bound"), map[string]any{"taskId": task.ID})
	path, journal, fresh, err := a.openArchiveJournal(bound)
	if err != nil || !fresh {
		t.Fatal(fresh, err)
	}
	for _, mutate := range []func(*archiveJournal){
		func(j *archiveJournal) { j.ExportRequestID = "hub_export_" + strings.Repeat("a", 64) },
		func(j *archiveJournal) { j.CloseRequestID = "hub_export_close_" + strings.Repeat("b", 64) },
		func(j *archiveJournal) { j.ExportRequestID = "not-a-time:" + strings.Repeat("c", 20) },
		func(j *archiveJournal) { j.CloseRequestID = "123:short" },
		func(j *archiveJournal) { j.Scope.EngineSocket = "" },
		func(j *archiveJournal) { j.Scope.Workspace = "" },
	} {
		broken := journal
		mutate(&broken)
		if _, err := writeArchiveJournal(path, broken, false); err != nil {
			t.Fatal(err)
		}
		if _, err := readArchiveJournal(path); err == nil || err.Error() != "HUB_ARCHIVE_JOURNAL_INVALID" {
			t.Fatal("malformed/unbound journal accepted", err)
		}
	}
	old := journal
	old.ExportRequestID = strconv.FormatInt(time.Now().Add(-48*time.Hour).UnixMilli(), 10) + ":" + strings.Repeat("x", 20)
	if _, err := writeArchiveJournal(path, old, false); err != nil {
		t.Fatal(err)
	}
	restored, err := readArchiveJournal(path)
	if err != nil || restored.ExportRequestID != old.ExportRequestID || filepath.Base(path) != archiveJournalName(journal.Scope) {
		t.Fatal("old syntax-valid identity was refreshed instead of retained", restored, err)
	}
}
