package hub

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/store"
)

// This HTTP peer is explicitly an isolated Engine protocol fixture. Hub itself
// uses real HTTP, schema validation, SQL transactions and durable receipts.
type enginePeer struct {
	mu                                                                            sync.Mutex
	device                                                                        contracts.Device
	run                                                                           contracts.Run
	requestStore                                                                  *store.Store
	starts                                                                        int
	requestID                                                                     string
	drop                                                                          bool
	reject                                                                        bool
	missingFenced                                                                 bool
	missingVerdict                                                                bool
	cancels                                                                       int
	dropCancel                                                                    bool
	report                                                                        json.RawMessage
	archiveStore                                                                  *evidence.Store
	exports, closes, reads                                                        int
	dropExport, dropClose, corruptChunk, foreignArchive, unknownExport, hideClose bool
	archiveData                                                                   []byte
	archiveQueries                                                                []contracts.APIRequest
	blockExport                                                                   chan struct{}
	stripExportReceipt                                                            bool
	exportResourceError                                                           bool
	foreignExportReceipt                                                          bool
}

func engineFixture(t *testing.T) (*enginePeer, *EngineClient) {
	t.Helper()
	p := &enginePeer{device: contracts.Device{DeviceID: "local-device", PlatformIdentityRef: "android:isolated-engine", Platform: "android", Epoch: "1", Kind: "simulator", Readiness: map[string]contracts.Readiness{"native": {Status: "ready", Basis: "isolated fixture"}, "program": {Status: "ready", Basis: "isolated fixture"}}, Control: contracts.DeviceControl{Status: "connected", CheckedAt: "2026-10-31T12:00:00Z", Basis: "isolated fixture"}, Capabilities: map[string]contracts.Capability{"tap": {Operation: "tap", Status: "available", Basis: "isolated protocol fixture", ProtocolVersion: "2.0.0", CertaintyMode: "native_rpc", ProbedAt: "2026-10-31T12:00:00Z"}}, Presence: contracts.DevicePresence{Status: "present", CheckedAt: "2026-10-31T12:00:00Z", Basis: "isolated protocol fixture", Carriers: []contracts.DeviceCarrier{}}}}
	ledger, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ledger.Close() })
	p.requestStore = ledger
	root, err := os.MkdirTemp("/tmp", "vilox-hub-engine-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	path := filepath.Join(root, "engine.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(p.serve)}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })
	client, err := NewEngineClient(path)
	if err != nil {
		t.Fatal(err)
	}
	return p, client
}
func (p *enginePeer) serve(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var q contracts.APIRequest
	if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
		http.Error(w, "invalid", 400)
		return
	}
	if err := contracts.Validate("method:"+q.Method, q.Params); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	info := contracts.Methods[q.Method]
	if info.Mutates {
		payload, _ := json.Marshal(q.Params)
		cached, fresh, err := p.requestStore.BeginRequest(r.Context(), "hub-agent", q.WorkspaceID, q.Method, q.RequestID, digest(payload))
		if err != nil {
			w.WriteHeader(http.StatusConflict)
			json.NewEncoder(w).Encode(contracts.APIResponse{Error: contracts.APIError{Code: err.Error(), Message: err.Error()}})
			return
		}
		if !fresh {
			w.Write(cached)
			return
		}
	}
	finished := false
	commit := func(response contracts.APIResponse) error {
		if !info.Mutates || finished {
			return nil
		}
		err := p.requestStore.FinishRequest(context.Background(), "hub-agent", q.WorkspaceID, q.Method, q.RequestID, response)
		if err == nil {
			finished = true
		}
		return err
	}
	respond := func(response contracts.APIResponse) {
		if err := commit(response); err != nil {
			response = contracts.APIResponse{Error: contracts.APIError{Code: "MUTATION_RESULT_NOT_DURABLE", Message: err.Error()}}
		}
		json.NewEncoder(w).Encode(response)
	}
	var result any
	switch q.Method {
	case "device.list":
		if p.missingFenced {
			var d map[string]any
			_ = json.Unmarshal(encode(p.device), &d)
			delete(d, "fenced")
			result = []any{d}
		} else {
			result = []contracts.Device{p.device}
		}
	case "run.start":
		p.starts++
		p.requestID = q.RequestID
		if p.reject {
			respond(contracts.APIResponse{Error: contracts.APIError{Code: "LOCAL_AUTHORITY_CONFLICT", Message: "fixture models final local resource refusal"}})
			return
		}
		runID := "original-run"
		if p.starts > 1 {
			runID = fmt.Sprintf("original-run-%d", p.starts)
		}
		p.run = contracts.Run{RunID: runID, WorkspaceID: q.WorkspaceID, DefinitionHash: q.Params["definitionHash"].(string), DeviceIDs: []string{q.Params["deviceIds"].([]any)[0].(string)}, Kind: "regression", Lifecycle: "running", AttemptIDs: []string{}, CreatedAt: "2026-10-31T12:00:00Z"}
		if p.drop {
			if err := commit(contracts.APIResponse{Result: p.run}); err != nil {
				panic(err)
			}
			p.drop = false
			c, _, _ := w.(http.Hijacker).Hijack()
			c.Close()
			return
		}
		result = p.run
	case "request.status":
		if q.Params["method"] == "report.export" || q.Params["method"] == "report.exportClose" {
			p.archiveQueries = append(p.archiveQueries, q)
			if p.unknownExport || p.hideClose && q.Params["method"] == "report.exportClose" {
				respond(contracts.APIResponse{Error: contracts.APIError{Code: "NOT_FOUND", Message: "fixture masks original readback"}})
				return
			}
		}
		var err error
		result, err = p.requestStore.RequestStatus(r.Context(), "hub-agent", q.WorkspaceID, q.Params["method"].(string), q.Params["requestId"].(string))
		if err != nil {
			respond(contracts.APIResponse{Error: contracts.APIError{Code: err.Error(), Message: err.Error()}})
			return
		}
	case "run.cancel":
		p.cancels++
		p.run.Lifecycle = "cancelling"
		if p.dropCancel {
			if err := commit(contracts.APIResponse{Result: p.run}); err != nil {
				panic(err)
			}
			p.dropCancel = false
			c, _, _ := w.(http.Hijacker).Hijack()
			c.Close()
			return
		}
		result = p.run
	case "run.status":
		if p.missingVerdict {
			var run map[string]any
			_ = json.Unmarshal(encode(p.run), &run)
			delete(run, "verdict")
			result = run
		} else {
			result = p.run
		}
	case "report.export":
		p.exports++
		if p.archiveStore == nil {
			respond(contracts.APIResponse{Error: contracts.APIError{Code: "REPORT_NOT_AVAILABLE", Message: "no export fixture"}})
			return
		}
		archive, err := p.archiveStore.ExportDownload(r.Context(), q.WorkspaceID, q.Params["runId"].(string), "hub-agent", p.report)
		if err != nil {
			apiErr := contracts.APIError{Code: err.Error(), Message: err.Error()}
			var exportErr *evidence.ExportFailure
			if !p.stripExportReceipt && errors.As(err, &exportErr) {
				apiErr.Data = map[string]any{"reportExport": exportErr.Receipt}
			}
			respond(contracts.APIResponse{Error: apiErr})
			return
		}
		if p.exportResourceError {
			receipt := contracts.ExportFailureReceipt{ArchiveID: archive.ArchiveID, RunID: archive.RunID, Retired: false}
			if p.foreignExportReceipt {
				receipt.RunID = "another-run"
			}
			response := contracts.APIResponse{Error: contracts.APIError{Code: "MUTATION_RESULT_NOT_DURABLE", Message: "fixture models a ready export whose public success was not deliverable", Data: map[string]any{"reportExport": receipt}}}
			if p.dropExport {
				if err := commit(response); err != nil {
					panic(err)
				}
				p.dropExport = false
				c, _, _ := w.(http.Hijacker).Hijack()
				c.Close()
				return
			}
			respond(response)
			return
		}
		p.archiveData = nil
		for offset := int64(0); offset < archive.ByteLength; {
			chunk, data, release, err := p.archiveStore.ReadArchiveBytes(r.Context(), q.WorkspaceID, "hub-agent", archive.ArchiveID, offset)
			if err != nil {
				panic(err)
			}
			p.archiveData = append(p.archiveData, data...)
			release()
			offset += int64(len(data))
			if chunk.Eof {
				break
			}
		}
		if p.blockExport != nil {
			if err := commit(contracts.APIResponse{Result: archive}); err != nil {
				panic(err)
			}
			close(p.blockExport)
			<-r.Context().Done()
			return
		}
		if p.foreignArchive {
			archive.RunID = "another-run"
		}
		if p.dropExport {
			if err := commit(contracts.APIResponse{Result: archive}); err != nil {
				panic(err)
			}
			p.dropExport = false
			c, _, _ := w.(http.Hijacker).Hijack()
			c.Close()
			return
		}
		result = archive
	case "report.exportRead":
		p.reads++
		offset, _ := contracts.JSONInteger(q.Params["offset"])
		chunk, release, err := p.archiveStore.ReadArchive(r.Context(), q.WorkspaceID, "hub-agent", q.Params["archiveId"].(string), offset)
		if err != nil {
			respond(contracts.APIResponse{Error: contracts.APIError{Code: err.Error(), Message: err.Error()}})
			return
		}
		defer release()
		if p.corruptChunk {
			chunk.Base64 = base64.StdEncoding.EncodeToString([]byte("not the original ZIP"))
		}
		result = chunk
	case "report.exportClose":
		p.closes++
		err := p.archiveStore.CloseArchive(r.Context(), q.WorkspaceID, "hub-agent", q.Params["archiveId"].(string))
		if err != nil {
			respond(contracts.APIResponse{Error: contracts.APIError{Code: err.Error(), Message: err.Error()}})
			return
		}
		result = map[string]any{"closed": true}
		if p.dropClose {
			if err := commit(contracts.APIResponse{Result: result}); err != nil {
				panic(err)
			}
			p.dropClose = false
			c, _, _ := w.(http.Hijacker).Hijack()
			c.Close()
			return
		}
	case "report.get":
		if p.report != nil {
			result = p.report
			break
		}
		respond(contracts.APIResponse{Error: contracts.APIError{Code: "REPORT_NOT_AVAILABLE", Message: "this isolated fixture does not manufacture a production report"}})
		return
	default:
		http.Error(w, "forbidden method", 403)
		return
	}
	respond(contracts.APIResponse{Result: result})
}
func engineTask(t *testing.T, f *fixture, team, project string) Task {
	return call[Task](t, f.owner, team, project, "tasks.submit", id("submit"), map[string]any{"caseVersionId": f.caseIDs[project], "priority": 1, "capabilities": []string{"tap"}})
}
func pairAgent(t *testing.T, f *fixture, team, project string, engine Engine) *Agent {
	t.Helper()
	token := strings.Repeat("P", 40)
	call[map[string]any](t, f.owner, team, "", "agents.register", id("register"), map[string]any{"agentId": "paired-agent", "token": token, "name": "local machine", "projects": []string{project}})
	socket := ""
	if e, ok := engine.(*EngineClient); ok {
		socket = e.socket
	}
	return &Agent{Hub: f.client(token), Engine: engine, StateRoot: privateArchiveRoot(t), Config: AgentConfig{TeamID: team, EngineSocket: socket, Projects: map[string]ProjectBinding{project: {WorkspaceID: "local-workspace", Definitions: map[string]string{f.caseIDs[project]: strings.Repeat("d", 64)}}}}}
}

func sealPeerRun(peer *enginePeer, at string, verdict contracts.Verdict) {
	peer.run.Lifecycle, peer.run.SealedAt, peer.run.Verdict = "finished", at, verdict
	peer.run.Cleanup = []contracts.ResourceClosure{{ResourceID: "fixture-hold:" + peer.run.RunID, Kind: "device_hold", OwnerScope: "run", OwnerID: peer.run.RunID, DeviceID: peer.device.DeviceID, Critical: true, RequiredForVerdict: true, Status: "closed", ProofRef: "fixture-release:" + peer.run.RunID}}
}

func TestPairedAgentOriginalEngineRPCReadbackAfterDisconnectNeverStartsTwice(t *testing.T) {
	f := newFixture(t)
	team, project := f.team()
	peer, engine := engineFixture(t)
	peer.drop = true
	a := pairAgent(t, f, team, project, engine)
	submitted := engineTask(t, f, team, project)
	if err := a.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	unknown := call[Task](t, f.owner, team, project, "tasks.get", id("read"), map[string]any{"taskId": submitted.ID})
	if unknown.State != "unknown" || unknown.Lease.EngineRequestID == "" {
		t.Fatal(unknown)
	}
	peer.mu.Lock()
	if peer.starts != 1 || peer.requestID != unknown.Lease.EngineRequestID {
		t.Fatal(peer.starts, peer.requestID, unknown)
	}
	peer.mu.Unlock()
	// New client state after a crash: ownership and the request checkpoint are
	// obtained from Hub, then read from the original Engine request journal.
	a = &Agent{Hub: a.Hub, Engine: engine, Config: a.Config, StateRoot: a.StateRoot}
	if err := a.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	bound := call[Task](t, f.owner, team, project, "tasks.get", id("bound"), map[string]any{"taskId": submitted.ID})
	if bound.State != "unknown" || bound.Lease.RunID != "original-run" {
		t.Fatal(bound)
	}
	peer.mu.Lock()
	sealPeerRun(peer, time.Now().UTC().Format(time.RFC3339Nano), contracts.Verdict{Headline: "pass", ExitCode: 0, Reasons: []string{}, Flags: []string{}})
	peer.mu.Unlock()
	if err := a.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	finished := call[Task](t, f.owner, team, project, "tasks.get", id("finished"), map[string]any{"taskId": submitted.ID})
	if finished.State != "finished" || finished.Outcome != "completed" || !strings.Contains(string(finished.Result), "evidenceFailure") {
		t.Fatal(finished, string(finished.Result))
	}
	peer.mu.Lock()
	defer peer.mu.Unlock()
	if peer.starts != 1 {
		t.Fatalf("restarted paired agent repeated run.start %d times", peer.starts)
	}
}

func TestHubSchedulingDoesNotOverrideLocalAuthorityOrMissingDeviceFacts(t *testing.T) {
	for _, mode := range []string{"local-refusal", "missing-fenced", "missing-verdict"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			team, project := f.team()
			peer, engine := engineFixture(t)
			a := pairAgent(t, f, team, project, engine)
			task := engineTask(t, f, team, project)
			if mode == "missing-fenced" {
				peer.missingFenced = true
				if err := a.Tick(context.Background()); err == nil {
					t.Fatal("missing required false fact admitted a device")
				}
				peer.mu.Lock()
				defer peer.mu.Unlock()
				if peer.starts != 0 {
					t.Fatal(peer.starts)
				}
				return
			}
			if mode == "local-refusal" {
				peer.reject = true
			}
			if err := a.Tick(context.Background()); err != nil {
				t.Fatal(err)
			}
			if mode == "local-refusal" {
				if err := a.Tick(context.Background()); err != nil {
					t.Fatal(err)
				}
				stored := call[Task](t, f.owner, team, project, "tasks.get", id("unknown"), map[string]any{"taskId": task.ID})
				if stored.State != "unknown" {
					t.Fatal(stored)
				}
			} else {
				peer.mu.Lock()
				peer.run.Lifecycle, peer.run.SealedAt = "finished", "2026-10-31T12:00:01Z"
				peer.missingVerdict = true
				peer.mu.Unlock()
				if err := a.Tick(context.Background()); err == nil {
					t.Fatal("sealed run without a verdict became a successful task")
				}
				stored := call[Task](t, f.owner, team, project, "tasks.get", id("not-finished"), map[string]any{"taskId": task.ID})
				if stored.State == "finished" {
					t.Fatal(stored)
				}
			}
			peer.mu.Lock()
			defer peer.mu.Unlock()
			if peer.starts != 1 {
				t.Fatal("local refusal or bad receipt was replayed", peer.starts)
			}
		})
	}
}

func TestPairedClientCannotUseAProviderOrNativeInputEndpoint(t *testing.T) {
	_, engine := engineFixture(t)
	for _, method := range []string{"device.native.action", "input.execute", "device.app.install", "native.act"} {
		if _, err := engine.Call(context.Background(), method, "ws", "request", map[string]any{}); err == nil {
			t.Fatalf("unapproved Engine method %s admitted", method)
		}
	}
}

func TestTwoPairedMachinesUseTheirOwnWorkspaceAndFrozenDefinition(t *testing.T) {
	f := newFixture(t)
	team, project := f.team()
	pa, ea := engineFixture(t)
	pb, eb := engineFixture(t)
	pa.device.DeviceID = "device-A"
	pa.device.PlatformIdentityRef = "android:machine-A"
	pb.device.DeviceID = "device-B"
	pb.device.PlatformIdentityRef = "android:machine-B"
	pair := func(name, token, workspace, hash string, engine Engine) *Agent {
		call[map[string]any](t, f.owner, team, "", "agents.register", id("register"), map[string]any{"agentId": name, "token": token, "name": name, "projects": []string{project}})
		socket := ""
		if e, ok := engine.(*EngineClient); ok {
			socket = e.socket
		}
		return &Agent{Hub: f.client(token), Engine: engine, StateRoot: privateArchiveRoot(t), Config: AgentConfig{TeamID: team, EngineSocket: socket, Projects: map[string]ProjectBinding{project: {WorkspaceID: workspace, Definitions: map[string]string{f.caseIDs[project]: hash}}}}}
	}
	a := pair("machine-A", strings.Repeat("A", 40), "workspace-A", strings.Repeat("a", 64), ea)
	b := pair("machine-B", strings.Repeat("B", 40), "workspace-B", strings.Repeat("b", 64), eb)
	first := call[Task](t, f.owner, team, project, "tasks.submit", id("task-A"), map[string]any{"caseVersionId": f.caseIDs[project], "priority": 100, "hardwareId": "android:machine-A", "capabilities": []string{"tap"}})
	second := engineTask(t, f, team, project)
	if err := a.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := b.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	ta := call[Task](t, f.owner, team, project, "tasks.get", id("get-A"), map[string]any{"taskId": first.ID})
	tb := call[Task](t, f.owner, team, project, "tasks.get", id("get-B"), map[string]any{"taskId": second.ID})
	if ta.Lease.WorkspaceID != "workspace-A" || tb.Lease.WorkspaceID != "workspace-B" || ta.Lease.DefinitionHash == tb.Lease.DefinitionHash {
		t.Fatal(ta, tb)
	}
	for _, p := range []*enginePeer{pa, pb} {
		p.mu.Lock()
		sealPeerRun(p, "2026-10-31T12:00:01Z", contracts.Verdict{Headline: "pass", ExitCode: 0, Reasons: []string{}, Flags: []string{}})
		if p == pb {
			p.run.Lifecycle = "host_interrupted"
			p.run.Verdict.Headline = "fail"
			p.run.Verdict.ExitCode = 1
		}
		p.mu.Unlock()
	}
	var wg sync.WaitGroup
	failures := make(chan error, 2)
	for _, agent := range []*Agent{a, b} {
		wg.Add(1)
		go func() { defer wg.Done(); failures <- agent.Tick(context.Background()) }()
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	day := call[struct {
		Outcomes map[string]int `json:"outcomes"`
	}](t, f.owner, team, project, "reports.daily", id("daily"), map[string]any{"day": "2026-10-31"})
	if day.Outcomes["completed"] != 1 || day.Outcomes["failed"] != 1 {
		t.Fatal(day)
	}
	for _, p := range []*enginePeer{pa, pb} {
		p.mu.Lock()
		starts := p.starts
		p.mu.Unlock()
		if starts != 1 {
			t.Fatal(starts)
		}
	}
}

func TestDispatchedCancellationUsesOriginalEngineRequestAndWaitsForCleanup(t *testing.T) {
	f := newFixture(t)
	team, project := f.team()
	peer, engine := engineFixture(t)
	a := pairAgent(t, f, team, project, engine)
	task := engineTask(t, f, team, project)
	if err := a.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	requested := call[Task](t, f.owner, team, project, "tasks.cancel", "cancel-request", map[string]any{"taskId": task.ID})
	if requested.State != "running" || !requested.CancelRequested {
		t.Fatal("cancellation was reported finished before local cleanup", requested)
	}
	peer.mu.Lock()
	peer.dropCancel = true
	peer.mu.Unlock()
	if err := a.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	unknown := call[Task](t, f.owner, team, project, "tasks.get", id("unknown"), map[string]any{"taskId": task.ID})
	if unknown.State != "unknown" || unknown.Lease.CancelRequestID == "" {
		t.Fatal(unknown)
	}
	a = &Agent{Hub: a.Hub, Engine: engine, Config: a.Config, StateRoot: a.StateRoot}
	if err := a.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	peer.mu.Lock()
	if peer.cancels != 1 || peer.starts != 1 {
		t.Fatal("cancel or execution was replayed", peer.cancels, peer.starts)
	}
	// The original cancellation is still unsealed; current device state cannot
	// stand in for the original owner's terminal closure.
	peer.device.Fenced = true
	peer.mu.Unlock()
	if err := a.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	stillOwned := call[Task](t, f.owner, team, project, "tasks.get", id("owned"), map[string]any{"taskId": task.ID})
	if stillOwned.State != "unknown" {
		t.Fatal("unsealed cancellation released resource ownership", stillOwned)
	}
	peer.mu.Lock()
	sealPeerRun(peer, "2026-10-31T12:00:01Z", contracts.Verdict{Headline: "incomplete", ExitCode: 3, Reasons: []string{"cancelled"}, Flags: []string{}})
	// A later local owner/fence must not prevent archiving this released Run.
	peer.device.HoldID, peer.device.ActiveInputID = "later-local-hold", "later-local-input"
	peer.mu.Unlock()
	if err := a.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	finished := call[Task](t, f.owner, team, project, "tasks.get", id("finished"), map[string]any{"taskId": task.ID})
	if finished.State != "finished" || finished.Outcome != "failed" || !finished.CancelRequested || finished.Lease.RunID != requested.Lease.RunID {
		t.Fatal("original cancellation replaced the real Run verdict/identity", finished)
	}
	peer.mu.Lock()
	defer peer.mu.Unlock()
	if peer.cancels != 1 || peer.starts != 1 {
		t.Fatal(peer.cancels, peer.starts)
	}
}

func TestReportArchivePreservesBytesAndRefusesAnotherRunIdentity(t *testing.T) {
	for _, mismatch := range []bool{false, true} {
		t.Run(fmt.Sprintf("mismatch-%v", mismatch), func(t *testing.T) {
			f := newFixture(t)
			team, project := f.team()
			peer, engine := engineFixture(t)
			a := pairAgent(t, f, team, project, engine)
			task := engineTask(t, f, team, project)
			if err := a.Tick(context.Background()); err != nil {
				t.Fatal(err)
			}
			peer.mu.Lock()
			sealPeerRun(peer, "2026-10-31T12:00:01Z", contracts.Verdict{Headline: "pass", ExitCode: 0, Reasons: []string{}, Flags: []string{}})
			run := peer.run
			if mismatch {
				run.RunID = "another-run"
			}
			report := encode(map[string]any{"version": "isolated-protocol-fixture", "workspaceId": run.WorkspaceID, "run": run, "attempts": []any{}, "sealedAt": run.SealedAt, "manifestHash": "fixture-not-production-proof", "sealedPayloadBase64": "Zml4dHVyZQ==", "nativeScope": map[string]any{"runId": run.RunID, "workspaceId": run.WorkspaceID, "holds": []any{}}, "nativeInputs": []any{}, "nativeInputOrigins": []any{}, "retryLinks": []any{}})
			peer.report = report
			peer.mu.Unlock()
			if !mismatch {
				configureArchivePeer(t, peer, false)
				peer.mu.Lock()
				report = peer.report
				peer.mu.Unlock()
			}
			if err := a.Tick(context.Background()); err != nil {
				t.Fatal(err)
			}
			finished := call[Task](t, f.owner, team, project, "tasks.get", id("result"), map[string]any{"taskId": task.ID})
			if finished.State != "finished" || finished.Outcome != "completed" {
				t.Fatal("evidence changed the confirmed Run outcome", finished)
			}
			var result struct {
				ReportArtifactID string `json:"reportArtifactId"`
				EvidenceFailure  string `json:"evidenceFailure"`
			}
			if err := json.Unmarshal(finished.Result, &result); err != nil {
				t.Fatal(err)
			}
			if mismatch {
				if result.ReportArtifactID != "" || result.EvidenceFailure != "HUB_ENGINE_RUN_MISMATCH" {
					t.Fatal("wrong report identity attached to original task", result)
				}
				return
			}
			if result.ReportArtifactID == "" || result.EvidenceFailure != "" {
				t.Fatal(result)
			}
			artifact := call[Artifact](t, f.owner, team, project, "artifacts.get", id("artifact"), map[string]any{"artifactId": result.ReportArtifactID})
			bytes, err := base64.StdEncoding.DecodeString(artifact.Body)
			if err != nil || string(bytes) != string(report) || artifact.SHA256 != digest(report) {
				t.Fatal("paired archive changed original report bytes or hash", artifact, err)
			}
		})
	}
}
