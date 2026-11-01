package hub

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/store"
)

func privateArchiveRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	return root
}
func configureArchivePeer(t *testing.T, peer *enginePeer, failed bool) (contracts.EvidenceItem, []byte) {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err = db.Put(t.Context(), "workspace", "local-workspace", "local-workspace", contracts.Workspace{WorkspaceID: "local-workspace"}); err != nil {
		t.Fatal(err)
	}
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	body := make([]byte, (600<<10)+37)
	if _, err = rand.Read(body); err != nil {
		t.Fatal(err)
	}
	copy(body, []byte("original binary evidence \x00\xff 雪"))
	item, err := ev.Put(t.Context(), "local-workspace", "response_body", body)
	if err != nil {
		t.Fatal(err)
	}
	peer.mu.Lock()
	defer peer.mu.Unlock()
	peer.archiveStore = ev
	peer.run.Lifecycle, peer.run.SealedAt = "sealed", "2026-10-31T12:00:01Z"
	peer.run.Cleanup = []contracts.ResourceClosure{}
	peer.run.Verdict = contracts.Verdict{Headline: "pass", ExitCode: 0, Reasons: []string{}, Flags: []string{}}
	if failed {
		peer.run.Verdict.Headline, peer.run.Verdict.ExitCode = "fail", 1
	}
	sealed := encode(map[string]any{"run": peer.run, "evidence": []string{item.EvidenceID}})
	peer.report = encode(contracts.RunReport{Version: "fixture-real-engine-zip", WorkspaceID: peer.run.WorkspaceID, Run: peer.run, Attempts: []contracts.Attempt{}, SealedAt: peer.run.SealedAt, ManifestHash: digest(sealed), SealedPayloadBase64: base64.StdEncoding.EncodeToString(sealed), NativeScope: contracts.RunNativeScope{RunID: peer.run.RunID, WorkspaceID: peer.run.WorkspaceID, Holds: []map[string]any{}}, NativeInputs: []contracts.NativeInput{}, NativeInputOrigins: []contracts.NativeInputOrigin{}, RetryLinks: []contracts.NativeRetryLink{}, EvidenceManifest: []contracts.EvidenceItem{item}})
	return item, body
}

type archiveTaskResult struct {
	Run              contracts.Run `json:"run"`
	ReportArtifactID string        `json:"reportArtifactId"`
	TraceArtifactID  string        `json:"traceArtifactId"`
	TraceSHA256      string        `json:"traceSha256"`
	EvidenceFailure  string        `json:"evidenceFailure"`
}

func readArchiveTask(t *testing.T, f *fixture, team, project, taskID string) (Task, archiveTaskResult) {
	t.Helper()
	task := call[Task](t, f.owner, team, project, "tasks.get", id("read-archival"), map[string]any{"taskId": taskID})
	var result archiveTaskResult
	if err := json.Unmarshal(task.Result, &result); err != nil {
		t.Fatal(err)
	}
	return task, result
}
func archiveZIPFiles(t *testing.T, body []byte) map[string][]byte {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatal("not a real ZIP", err)
	}
	files := map[string][]byte{}
	for _, file := range z.File {
		r, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		files[file.Name] = b
	}
	return files
}
func assertArchiveClosed(t *testing.T, a *Agent, task Task, peer *enginePeer) archiveJournal {
	t.Helper()
	dir, err := a.archiveDirectory()
	if err != nil {
		t.Fatal(err)
	}
	j, err := readArchiveJournal(filepath.Join(dir, archiveJournalName(a.archiveScope(task))))
	if err != nil {
		t.Fatal(err)
	}
	if !j.Closed || !j.CloseAttempted || j.Archive == nil || j.Scope.Run != task.Lease.RunID || j.Scope.Lease != task.Lease.ID {
		t.Fatal("archive resource not durably closed", j)
	}
	rows, err := peer.archiveStore.DB.List(t.Context(), "report_archive", task.Lease.WorkspaceID)
	if err != nil || len(rows) != 0 {
		t.Fatal("temporary export leaked", len(rows), err)
	}
	return j
}

func requireArchiveDiagnostic(t *testing.T, a *Agent, stage string) {
	t.Helper()
	for _, diagnostic := range a.Diagnostics {
		if diagnostic.Stage == stage && diagnostic.TaskID != "" && diagnostic.LeaseID != "" && diagnostic.RunID != "" && validArchiveRequestID(diagnostic.RequestID) && diagnostic.Code != "" {
			return
		}
	}
	t.Fatal("durable unresolved archive was hidden", stage, a.Diagnostics)
}

func TestAgentUnresolvedArchiveDoesNotStopOtherDispatchOrRenewAndCorruptionRemainsFatal(t *testing.T) {
	f := newFixture(t)
	team, project := f.team()
	peer, engine := engineFixture(t)
	a := pairAgent(t, f, team, project, engine)
	task := engineTask(t, f, team, project)
	if err := a.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	configureArchivePeer(t, peer, false)
	peer.dropClose, peer.hideClose = true, true
	if err := a.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	requireArchiveDiagnostic(t, a, "close")
	finished, result := readArchiveTask(t, f, team, project, task.ID)
	if finished.Outcome != "completed" || result.TraceArtifactID == "" || result.EvidenceFailure == "" {
		t.Fatal(finished, result)
	}
	dir, err := a.archiveDirectory()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, archiveJournalName(a.archiveScope(finished)))
	journal, err := readArchiveJournal(path)
	if err != nil || journal.Closed || !journal.CloseAttempted {
		t.Fatal("lost close was marked closed", journal, err)
	}
	second := engineTask(t, f, team, project)
	if err := a.Tick(t.Context()); err != nil {
		t.Fatal("old archive blocked new device task", err)
	}
	requireArchiveDiagnostic(t, a, "close")
	active := call[Task](t, f.owner, team, project, "tasks.get", id("second"), map[string]any{"taskId": second.ID})
	if active.State != "running" || active.Lease == nil || active.Lease.RunID != "original-run-2" || peer.starts != 2 {
		t.Fatal("free device not scheduled", active, peer.starts)
	}
	f.now.Add(1000)
	if err := a.Tick(t.Context()); err != nil {
		t.Fatal("old archive blocked lease renewal", err)
	}
	requireArchiveDiagnostic(t, a, "close")
	renewed := call[Task](t, f.owner, team, project, "tasks.get", id("renewed"), map[string]any{"taskId": second.ID})
	if renewed.Lease.ExpiresAt <= active.Lease.ExpiresAt || peer.closes != 1 || peer.exports != 1 {
		t.Fatal("renewal stalled or archive replayed", renewed, peer.closes, peer.exports)
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.Tick(t.Context()); err == nil || err.Error() != "HUB_ARCHIVE_JOURNAL_INVALID" {
		t.Fatal("corrupt journal was swallowed as pending", err)
	}
}

func TestAgentKnownExportFailureIsNotResourceClosureProof(t *testing.T) {
	f := newFixture(t)
	team, project := f.team()
	peer, engine := engineFixture(t)
	a := pairAgent(t, f, team, project, engine)
	task := engineTask(t, f, team, project)
	if err := a.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	configureArchivePeer(t, peer, false)
	var report map[string]any
	if err := json.Unmarshal(peer.report, &report); err != nil {
		t.Fatal(err)
	}
	report["manifestHash"] = strings.Repeat("0", 64)
	peer.stripExportReceipt = true // An error without explicit cleanup proof remains unknown.
	peer.report = encode(report)
	if err := a.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	requireArchiveDiagnostic(t, a, "export")
	finished, result := readArchiveTask(t, f, team, project, task.ID)
	if finished.Outcome != "completed" || result.TraceArtifactID != "" || !strings.Contains(result.EvidenceFailure, "SEALED_REPORT_HASH_MISMATCH") {
		t.Fatal(finished, result)
	}
	dir, err := a.archiveDirectory()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, archiveJournalName(a.archiveScope(finished)))
	journal, err := readArchiveJournal(path)
	if err != nil || journal.Closed || journal.Archive != nil || journal.CloseAttempted || journal.ExportError != "SEALED_REPORT_HASH_MISMATCH" {
		t.Fatal("API error forged archive closure", journal, err)
	}
	a = &Agent{Hub: a.Hub, Engine: engine, Config: a.Config, StateRoot: a.StateRoot}
	if err := a.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	requireArchiveDiagnostic(t, a, "export")
	if peer.exports != 1 || peer.closes != 0 || len(peer.archiveQueries) != 1 || peer.archiveQueries[0].Params["requestId"] != journal.ExportRequestID {
		t.Fatal("known failed export replayed or invented descriptor", peer.exports, peer.closes, peer.archiveQueries)
	}
}

func TestAgentExplicitExportFailureReceiptRetiresOrClosesOnlyOriginalResource(t *testing.T) {
	for _, mode := range []string{"retired", "orphan-readback", "foreign-receipt"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			team, project := f.team()
			peer, engine := engineFixture(t)
			a := pairAgent(t, f, team, project, engine)
			task := engineTask(t, f, team, project)
			if err := a.Tick(t.Context()); err != nil {
				t.Fatal(err)
			}
			configureArchivePeer(t, peer, false)
			if mode == "retired" {
				var report map[string]any
				if err := json.Unmarshal(peer.report, &report); err != nil {
					t.Fatal(err)
				}
				report["manifestHash"] = strings.Repeat("0", 64)
				peer.report = encode(report)
			} else {
				peer.exportResourceError = true
				peer.dropExport = mode == "orphan-readback"
				peer.foreignExportReceipt = mode == "foreign-receipt"
			}
			if err := a.Tick(t.Context()); err != nil {
				t.Fatal(err)
			}
			finished, result := readArchiveTask(t, f, team, project, task.ID)
			if finished.Outcome != "completed" || result.TraceArtifactID != "" || result.EvidenceFailure == "" {
				t.Fatal("failure metadata was packaged as successful ZIP", finished, result)
			}
			dir, err := a.archiveDirectory()
			if err != nil {
				t.Fatal(err)
			}
			journal, err := readArchiveJournal(filepath.Join(dir, archiveJournalName(a.archiveScope(finished))))
			if err != nil {
				t.Fatal(err)
			}
			if journal.Archive != nil || peer.reads != 0 || peer.exports != 1 {
				t.Fatal("cleanup receipt used as ZIP descriptor", journal, peer.reads, peer.exports)
			}
			if mode == "foreign-receipt" {
				requireArchiveDiagnostic(t, a, "export")
				if journal.Closed || journal.ExportFailure != nil || journal.CloseAttempted || peer.closes != 0 {
					t.Fatal("foreign Run cleanup authority adopted", journal)
				}
				return
			}
			if !journal.Closed || journal.ExportFailure == nil || len(a.Diagnostics) != 0 {
				t.Fatal("explicit cleanup proof not preserved", journal, a.Diagnostics)
			}
			if mode == "retired" {
				if !journal.ExportFailure.Retired || journal.CloseAttempted || peer.closes != 0 {
					t.Fatal(journal)
				}
			} else {
				if journal.ExportFailure.Retired || !journal.CloseAttempted || peer.closes != 1 || len(peer.archiveQueries) != 1 || peer.archiveQueries[0].Params["requestId"] != journal.ExportRequestID {
					t.Fatal("orphan was not closed once through its observed original ID", journal, peer.closes, peer.archiveQueries)
				}
			}
			rows, err := peer.archiveStore.DB.List(t.Context(), "report_archive", finished.Lease.WorkspaceID)
			if err != nil || len(rows) != 0 {
				t.Fatal("original archive still retained", len(rows), err)
			}
		})
	}
}

func TestAgentSelfContainedTraceZIPActualBytesPrivateOwnershipAndIdempotency(t *testing.T) {
	f := newFixture(t)
	team, project := f.team()
	other, otherProject := f.team()
	peer, engine := engineFixture(t)
	a := pairAgent(t, f, team, project, engine)
	task := engineTask(t, f, team, project)
	if err := a.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	item, original := configureArchivePeer(t, peer, false)
	if err := a.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	finished, result := readArchiveTask(t, f, team, project, task.ID)
	if finished.State != "finished" || finished.Outcome != "completed" || result.Run.RunID != "original-run" || result.EvidenceFailure != "" || result.TraceArtifactID == "" || result.ReportArtifactID == "" {
		t.Fatal(finished, result)
	}
	artifact := call[Artifact](t, f.owner, team, project, "artifacts.get", id("zip"), map[string]any{"artifactId": result.TraceArtifactID})
	body, err := base64.StdEncoding.DecodeString(artifact.Body)
	if err != nil {
		t.Fatal(err)
	}
	peer.mu.Lock()
	exported := append([]byte{}, peer.archiveData...)
	exports, reads, closes := peer.exports, peer.reads, peer.closes
	peer.mu.Unlock()
	if !bytes.Equal(body, exported) || artifact.ContentType != "application/zip" || artifact.SHA256 != digest(body) || result.TraceSHA256 != digest(body) || int64(len(body)) != artifact.Size || exports != 1 || reads < 2 || closes != 1 {
		t.Fatal("ZIP was repackaged/truncated or operation replayed", artifact, exports, reads, closes)
	}
	files := archiveZIPFiles(t, body)
	if !bytes.Equal(files["evidence/"+item.EvidenceID], original) || len(files["index.html"]) == 0 || len(files["manifest.json"]) == 0 {
		t.Fatal("offline ZIP lost real evidence/offline viewer")
	}
	assertArchiveClosed(t, a, finished, peer)
	rejected(t, f.owner, other, otherProject, "artifacts.get", "HUB_NOT_FOUND", map[string]any{"artifactId": artifact.ID})
	readerToken := strings.Repeat("Z", 40)
	call[Member](t, f.owner, team, "", "members.put", id("reader"), map[string]any{"principalId": "zip-reader", "token": readerToken, "role": "viewer", "projects": []string{project}})
	call[Artifact](t, f.client(readerToken), team, project, "artifacts.get", id("readzip"), map[string]any{"artifactId": artifact.ID})
	call[map[string]any](t, f.owner, team, "", "members.remove", id("revoke"), map[string]any{"principalId": "zip-reader"})
	rejected(t, f.client(readerToken), team, project, "artifacts.get", "HUB_FORBIDDEN", map[string]any{"artifactId": artifact.ID})
	foreignAgent := f.agent(team, project, "F", "another-hardware")
	rejected(t, foreignAgent, team, project, "artifacts.put", "HUB_LEASE_OWNER_MISMATCH", map[string]any{"taskId": task.ID, "leaseId": finished.Lease.ID, "name": "trace.zip", "contentType": "application/zip", "body": base64.StdEncoding.EncodeToString(body)})
	// Same immutable bytes and original upload ID are one private object receipt.
	again := call[Artifact](t, a.Hub, team, project, "artifacts.put", finished.Lease.ID+"_trace", map[string]any{"taskId": task.ID, "leaseId": finished.Lease.ID, "name": "trace.zip", "contentType": "application/zip", "body": base64.StdEncoding.EncodeToString(body)})
	if again.ID != artifact.ID {
		t.Fatal("archive upload lost idempotency", again, artifact)
	}
	err = a.call(t.Context(), project, "artifacts.put", finished.Lease.ID+"_trace", map[string]any{"taskId": task.ID, "leaseId": finished.Lease.ID, "name": "trace.zip", "contentType": "application/zip", "body": base64.StdEncoding.EncodeToString([]byte("changed"))}, nil)
	var conflict *Error
	if !errors.As(err, &conflict) || conflict.Code != "HUB_REQUEST_CONFLICT" {
		t.Fatal("same upload ID accepted changed bytes", err)
	}
	// Real Hub restart and a new Agent share the original journal and run.
	f.server.Close()
	if err := f.h.Close(); err != nil {
		t.Fatal(err)
	}
	f.open()
	a = &Agent{Hub: f.client(a.Hub.Token), Engine: engine, Config: a.Config, StateRoot: a.StateRoot}
	if err := a.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	restored := call[Artifact](t, f.owner, team, project, "artifacts.get", id("restored"), map[string]any{"artifactId": artifact.ID})
	if restored.SHA256 != artifact.SHA256 {
		t.Fatal(restored)
	}
	if err := os.WriteFile(filepath.Join(f.cfg.Root, "objects", artifact.SHA256), []byte("tampered stored ZIP"), 0600); err != nil {
		t.Fatal(err)
	}
	rejected(t, f.owner, team, project, "artifacts.get", "HUB_ARTIFACT_CHANGED", map[string]any{"artifactId": artifact.ID})
	peer.mu.Lock()
	defer peer.mu.Unlock()
	if peer.starts != 1 || peer.exports != 1 || peer.closes != 1 {
		t.Fatal("restart replayed original work", peer.starts, peer.exports, peer.closes)
	}
	t.Logf("real Engine ZIP %d bytes, %d chunks, original binary %d bytes; Hub and Agent restarted, exact run/export/close each once", len(body), reads, len(original))
}

func TestAgentArchiveFailuresPreserveOriginalSealedOutcomeAndCloseExport(t *testing.T) {
	for _, mode := range []string{"chunk", "foreign-run", "hub-budget", "missing-state"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			team, project := f.team()
			peer, engine := engineFixture(t)
			a := pairAgent(t, f, team, project, engine)
			task := engineTask(t, f, team, project)
			if err := a.Tick(t.Context()); err != nil {
				t.Fatal(err)
			}
			configureArchivePeer(t, peer, true)
			switch mode {
			case "chunk":
				peer.corruptChunk = true
			case "foreign-run":
				peer.foreignArchive = true
			case "hub-budget":
				f.h.config.MaxArtifactBytes = 100 << 10
			case "missing-state":
				a.StateRoot = ""
			}
			if err := a.Tick(t.Context()); err != nil {
				t.Fatal(err)
			}
			finished, result := readArchiveTask(t, f, team, project, task.ID)
			if finished.State != "finished" || finished.Outcome != "failed" || result.Run.Verdict.ExitCode != 1 || result.EvidenceFailure == "" || result.TraceArtifactID != "" {
				t.Fatal("archive error replaced original business verdict", finished, result)
			}
			if mode != "missing-state" {
				assertArchiveClosed(t, a, finished, peer)
			} else if peer.exports != 0 {
				t.Fatal("export without durable intent")
			}
		})
	}
}

func TestAgentLostExportAndCloseRepliesReadOnlyOriginalIDs(t *testing.T) {
	f := newFixture(t)
	team, project := f.team()
	peer, engine := engineFixture(t)
	a := pairAgent(t, f, team, project, engine)
	task := engineTask(t, f, team, project)
	if err := a.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	configureArchivePeer(t, peer, false)
	peer.dropExport, peer.dropClose = true, true
	if err := a.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	finished, result := readArchiveTask(t, f, team, project, task.ID)
	j := assertArchiveClosed(t, a, finished, peer)
	if result.TraceArtifactID == "" || result.EvidenceFailure != "" || peer.exports != 1 || peer.closes != 1 || len(peer.archiveQueries) != 2 {
		t.Fatal(result, peer.exports, peer.closes, peer.archiveQueries)
	}
	if peer.archiveQueries[0].Params["method"] != "report.export" || peer.archiveQueries[0].Params["requestId"] != j.ExportRequestID || peer.archiveQueries[1].Params["method"] != "report.exportClose" || peer.archiveQueries[1].Params["requestId"] != j.CloseRequestID {
		t.Fatal("readback substituted an original ID", peer.archiveQueries)
	}
}

type archiveDropUpload struct {
	base    http.RoundTripper
	dropped bool
}

func (d *archiveDropUpload) RoundTrip(r *http.Request) (*http.Response, error) {
	reader, err := r.GetBody()
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(reader)
	reader.Close()
	if err != nil {
		return nil, err
	}
	response, err := d.base.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	var request Request
	if err = json.Unmarshal(raw, &request); err != nil {
		response.Body.Close()
		return nil, err
	}
	if !d.dropped && request.Method == "artifacts.put" && bytes.Contains(request.Params, []byte(`"trace.zip"`)) {
		d.dropped = true
		response.Body.Close()
		return nil, io.ErrUnexpectedEOF
	}
	return response, nil
}
func TestAgentLostTraceUploadReplyReadsOriginalPrivateReceipt(t *testing.T) {
	f := newFixture(t)
	team, project := f.team()
	peer, engine := engineFixture(t)
	a := pairAgent(t, f, team, project, engine)
	task := engineTask(t, f, team, project)
	if err := a.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	configureArchivePeer(t, peer, false)
	transport := &archiveDropUpload{base: http.DefaultTransport}
	a.Hub.HTTP.Transport = transport
	if err := a.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	finished, result := readArchiveTask(t, f, team, project, task.ID)
	if !transport.dropped || result.TraceArtifactID == "" || result.EvidenceFailure != "" || finished.Outcome != "completed" {
		t.Fatal("lost successful upload abandoned original receipt", finished, result)
	}
	j := assertArchiveClosed(t, a, finished, peer)
	if j.Artifact == nil || j.Artifact.ID != result.TraceArtifactID {
		t.Fatal(j)
	}
	var count int
	if err := f.h.db.QueryRow("SELECT COUNT(*) FROM artifacts WHERE json_extract(body,'$.name')='trace.zip'").Scan(&count); err != nil || count != 1 {
		t.Fatal("upload was duplicated", count, err)
	}
}

func TestAgentDurableIntentBeforeDispatchNeverReplaysNotFoundExport(t *testing.T) {
	f := newFixture(t)
	team, project := f.team()
	peer, engine := engineFixture(t)
	a := pairAgent(t, f, team, project, engine)
	task := engineTask(t, f, team, project)
	if err := a.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	configureArchivePeer(t, peer, false)
	bound := call[Task](t, f.owner, team, project, "tasks.get", id("bound"), map[string]any{"taskId": task.ID})
	// A crash after durable create but before send cannot be distinguished from
	// a dispatched request whose receipt is absent. Neither licenses a resend.
	var wg sync.WaitGroup
	wins := make(chan bool, 8)
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Go(func() { _, _, fresh, err := a.openArchiveJournal(bound); wins <- fresh; errs <- err })
	}
	wg.Wait()
	close(wins)
	close(errs)
	winners := 0
	for fresh := range wins {
		if fresh {
			winners++
		}
	}
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if winners != 1 {
		t.Fatal("durable create had multiple dispatch winners", winners)
	}
	changed := &Agent{Hub: a.Hub, Engine: engine, Config: a.Config, StateRoot: a.StateRoot}
	changed.Config.EngineSocket = "/another/operator.sock"
	if _, _, fresh, err := changed.openArchiveJournal(bound); err == nil || fresh {
		t.Fatal("changed Engine identity created another export intent", fresh, err)
	}
	if err := a.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	requireArchiveDiagnostic(t, a, "export")
	finished, result := readArchiveTask(t, f, team, project, task.ID)
	if finished.Outcome != "completed" || result.Run.Verdict.ExitCode != 0 || result.TraceArtifactID != "" || result.EvidenceFailure == "" {
		t.Fatal(finished, result)
	}
	a = &Agent{Hub: a.Hub, Engine: engine, Config: a.Config, StateRoot: a.StateRoot}
	if err := a.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	requireArchiveDiagnostic(t, a, "export")
	peer.mu.Lock()
	defer peer.mu.Unlock()
	if peer.starts != 1 || peer.exports != 0 || peer.closes != 0 || len(peer.archiveQueries) != 2 {
		t.Fatal("NOT_FOUND replayed run/export", peer.starts, peer.exports, peer.closes, peer.archiveQueries)
	}
	dir, err := a.archiveDirectory()
	if err != nil {
		t.Fatal(err)
	}
	intent, err := readArchiveJournal(filepath.Join(dir, archiveJournalName(a.archiveScope(bound))))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range peer.archiveQueries {
		if q.Params["method"] != "report.export" || q.Params["requestId"] != intent.ExportRequestID {
			t.Fatal("unknown export readback changed scope", q)
		}
	}
}

func TestAgentUnknownCloseRemainsDurableAfterBusinessCompletionAndRestart(t *testing.T) {
	f := newFixture(t)
	team, project := f.team()
	peer, engine := engineFixture(t)
	a := pairAgent(t, f, team, project, engine)
	task := engineTask(t, f, team, project)
	if err := a.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	configureArchivePeer(t, peer, false)
	peer.dropClose, peer.hideClose = true, true
	if err := a.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	requireArchiveDiagnostic(t, a, "close")
	finished, result := readArchiveTask(t, f, team, project, task.ID)
	if finished.Outcome != "completed" || result.Run.Verdict.ExitCode != 0 || result.TraceArtifactID == "" || !strings.Contains(result.EvidenceFailure, "HUB_ARCHIVE_CLOSURE_UNCONFIRMED") {
		t.Fatal(finished, result)
	}
	a = &Agent{Hub: a.Hub, Engine: engine, Config: a.Config, StateRoot: a.StateRoot}
	if err := a.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	requireArchiveDiagnostic(t, a, "close")
	if peer.closes != 1 {
		t.Fatal("unknown close replayed")
	}
	peer.hideClose = false
	if err := a.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	assertArchiveClosed(t, a, finished, peer)
	if peer.closes != 1 || peer.exports != 1 || peer.starts != 1 {
		t.Fatal("reconciliation replayed mutations")
	}
}

func TestHubArchiveAgentCrashHelper(t *testing.T) {
	path := os.Getenv("VILOX_HUB_ARCHIVE_CRASH_HELPER")
	if path == "" {
		return
	}
	var cfg struct {
		Config           AgentConfig
		Token, StateRoot string
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	h, err := NewClient(cfg.Config.HubURL, cfg.Token, cfg.Config.Schema)
	if err != nil {
		t.Fatal(err)
	}
	e, err := NewEngineClient(cfg.Config.EngineSocket)
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{Hub: h, Engine: e, Config: cfg.Config, StateRoot: cfg.StateRoot}
	if err = a.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestAgentActualProcessCrashResumesOriginalExportWithoutRunOrExportReplay(t *testing.T) {
	f := newFixture(t)
	team, project := f.team()
	peer, engine := engineFixture(t)
	a := pairAgent(t, f, team, project, engine)
	task := engineTask(t, f, team, project)
	if err := a.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	configureArchivePeer(t, peer, false)
	peer.blockExport = make(chan struct{})
	a.Config.HubURL, a.Config.Schema = f.server.URL, f.cfg.Schema
	cfg := struct {
		Config           AgentConfig
		Token, StateRoot string
	}{a.Config, a.Hub.Token, a.StateRoot}
	path := filepath.Join(t.TempDir(), "child.json")
	if err := os.WriteFile(path, encode(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestHubArchiveAgentCrashHelper$")
	cmd.Env = append(os.Environ(), "VILOX_HUB_ARCHIVE_CRASH_HELPER="+path)
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-peer.blockExport:
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatal("child did not durably export", output.String())
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	// The interrupted child has no descriptor/close receipt in its journal.
	a = &Agent{Hub: a.Hub, Engine: engine, Config: a.Config, StateRoot: a.StateRoot}
	if err := a.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	finished, result := readArchiveTask(t, f, team, project, task.ID)
	j := assertArchiveClosed(t, a, finished, peer)
	if finished.Outcome != "completed" || result.TraceArtifactID == "" || peer.starts != 1 || peer.exports != 1 || peer.closes != 1 || len(peer.archiveQueries) != 1 || peer.archiveQueries[0].Params["requestId"] != j.ExportRequestID {
		t.Fatal("crash recovery replayed or substituted original run", finished, result, peer.archiveQueries)
	}
}
