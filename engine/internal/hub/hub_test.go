package hub

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
)

type fixture struct {
	t            *testing.T
	h            *Hub
	server       *httptest.Server
	cfg          Config
	owner        *Client
	now          atomic.Int64
	caseIDs      map[string]string
	teamProjects map[string]string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	schema, err := filepath.Abs("../../../contracts/hub.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, caseIDs: map[string]string{}, teamProjects: map[string]string{}, cfg: Config{Root: t.TempDir(), OwnerID: "site-owner", OwnerToken: strings.Repeat("O", 40), Schema: schema, LeaseSeconds: 10, HeartbeatSeconds: 20, MaxArtifactBytes: 1 << 20}}
	f.now.Store(time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC).UnixMilli())
	f.open()
	t.Cleanup(func() { f.server.Close(); f.h.Close() })
	return f
}
func (f *fixture) open() {
	var err error
	f.h, err = Open(f.cfg)
	if err != nil {
		f.t.Fatal(err)
	}
	f.h.now = func() time.Time { return time.UnixMilli(f.now.Load()) }
	f.server = httptest.NewServer(f.h)
	f.owner = f.client(f.cfg.OwnerToken)
}
func (f *fixture) client(token string) *Client {
	f.t.Helper()
	c, err := NewClient(f.server.URL, token, f.cfg.Schema)
	if err != nil {
		f.t.Fatal(err)
	}
	return c
}
func call[T any](t *testing.T, c *Client, team, project, method, request string, p any) T {
	t.Helper()
	var out T
	err := c.Call(context.Background(), Request{Protocol: Protocol, RequestID: request, Method: method, TeamID: team, ProjectID: project, Params: encode(p)}, &out)
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	return out
}
func rejected(t *testing.T, c *Client, team, project, method, code string, p any) {
	t.Helper()
	err := c.Call(context.Background(), Request{Protocol: Protocol, RequestID: id("reject"), Method: method, TeamID: team, ProjectID: project, Params: encode(p)}, nil)
	var e *Error
	if !errors.As(err, &e) || e.Code != code {
		t.Fatalf("%s expected %s got %v", method, code, err)
	}
}
func (f *fixture) team() (string, string) {
	x := call[struct {
		ID string `json:"teamId"`
	}](f.t, f.owner, "", "", "teams.create", id("create"), map[string]any{"name": "Team"})
	y := call[struct {
		ID string `json:"projectId"`
	}](f.t, f.owner, x.ID, "", "projects.create", id("project"), map[string]any{"name": "Project"})
	v := call[Version](f.t, f.owner, x.ID, y.ID, "versions.publish", id("case"), map[string]any{"kind": "case", "name": "Reviewed fixture source", "source": "import {test} from '@vilox/test'; test('Hub', async c => { await c.app.launch(); });"})
	f.caseIDs[y.ID] = v.ID
	f.teamProjects[x.ID] = y.ID
	return x.ID, y.ID
}
func (f *fixture) agent(team, project, name, hardware string) *Client {
	token := strings.Repeat(name, 40)
	call[map[string]any](f.t, f.owner, team, "", "agents.register", id("register"), map[string]any{"agentId": name, "token": token, "name": name, "projects": []string{project}})
	c := f.client(token)
	f.heartbeat(c, team, hardware)
	return c
}
func (f *fixture) heartbeat(c *Client, team, hardware string) {
	project := f.teamProjects[team]
	call[map[string]any](f.t, c, team, "", "agents.heartbeat", id("heartbeat"), map[string]any{"devices": []Device{{HardwareID: hardware, DeviceID: "device_" + hardware, Platform: "android", Capabilities: []string{"act.tap"}}}, "deployments": []Deployment{{ProjectID: project, CaseVersionID: f.caseIDs[project], WorkspaceID: "workspace_" + digest([]byte(c.Token))[:12], DefinitionHash: digest([]byte(c.Token + project))}}})
}
func (f *fixture) submit(team, project string, priority int, hardware string) Task {
	p := map[string]any{"caseVersionId": f.caseIDs[project], "priority": priority, "capabilities": []string{"act.tap"}}
	if hardware != "" {
		p["hardwareId"] = hardware
	}
	return call[Task](f.t, f.owner, team, project, "tasks.submit", id("submit"), p)
}
func claim(t *testing.T, c *Client, team, project string) *Task {
	return call[struct {
		Task *Task `json:"task"`
	}](t, c, team, project, "tasks.claim", id("claim"), map[string]any{}).Task
}
func dispatch(t *testing.T, c *Client, team, project string, task *Task) Task {
	return call[Task](t, c, team, project, "tasks.dispatch", id("dispatch"), map[string]any{"taskId": task.ID, "leaseId": task.Lease.ID})
}

func TestHTTPDualTeamsPriorityCapabilitiesAndPrivateArtifacts(t *testing.T) {
	f := newFixture(t)
	team, project := f.team()
	other, otherProject := f.team()
	a := f.agent(team, project, "agentA", "hardwareA")
	b := f.agent(team, project, "agentB", "hardwareB")
	foreign := f.agent(other, otherProject, "agentC", "hardwareC")
	low := f.submit(team, project, 0, "")
	f.now.Add(1)
	high := f.submit(team, project, 20, "")
	first := claim(t, a, team, project)
	if first == nil || first.ID != high.ID || first.Lease.DeviceID != "device_hardwareA" {
		t.Fatalf("priority or live device binding lost: %+v", first)
	}
	second := claim(t, b, team, project)
	if second == nil || second.ID != low.ID {
		t.Fatalf("second agent did not own the remaining task: %+v", second)
	}
	if first.Lease.WorkspaceID == second.Lease.WorkspaceID || first.Lease.DefinitionHash == second.Lease.DefinitionHash {
		t.Fatal("machine-local frozen definitions were incorrectly assumed global")
	}
	if claim(t, foreign, other, otherProject) != nil {
		t.Fatal("cross-team task leaked")
	}
	rejected(t, foreign, team, project, "tasks.get", "HUB_FORBIDDEN", map[string]any{"taskId": first.ID})
	rejected(t, b, team, project, "tasks.complete", "HUB_LEASE_OWNER_MISMATCH", map[string]any{"taskId": first.ID, "leaseId": first.Lease.ID, "outcome": "rejected", "result": map[string]any{}})
	active := dispatch(t, a, team, project, first)
	artifact := call[Artifact](t, a, team, project, "artifacts.put", "artifact-original", map[string]any{"taskId": active.ID, "leaseId": active.Lease.ID, "name": "trace.json", "contentType": "application/json", "body": base64.StdEncoding.EncodeToString([]byte("private 雪 evidence"))})
	read := call[Artifact](t, f.owner, team, project, "artifacts.get", id("get"), map[string]any{"artifactId": artifact.ID})
	decoded, _ := base64.StdEncoding.DecodeString(read.Body)
	if string(decoded) != "private 雪 evidence" || read.SHA256 != digest(decoded) {
		t.Fatal(read)
	}
	rejected(t, f.owner, other, otherProject, "artifacts.get", "HUB_NOT_FOUND", map[string]any{"artifactId": artifact.ID})
	readerToken := strings.Repeat("R", 40)
	call[Member](t, f.owner, team, "", "members.put", id("member"), map[string]any{"principalId": "reader", "token": readerToken, "role": "viewer", "projects": []string{project}})
	reader := f.client(readerToken)
	call[Artifact](t, reader, team, project, "artifacts.get", id("read"), map[string]any{"artifactId": artifact.ID})
	rejected(t, reader, team, project, "tasks.submit", "HUB_FORBIDDEN", map[string]any{"caseVersionId": f.caseIDs[project], "priority": 0, "capabilities": []string{}})
	call[map[string]any](t, f.owner, team, "", "members.remove", id("remove"), map[string]any{"principalId": "reader"})
	rejected(t, reader, team, project, "artifacts.get", "HUB_FORBIDDEN", map[string]any{"artifactId": artifact.ID})
	if _, err := Open(f.cfg); err == nil {
		t.Fatal("second writer took the owned Hub root")
	}
}

func TestAtomicConcurrentClaimLeaseExpiryUnknownAndOriginalSettlement(t *testing.T) {
	f := newFixture(t)
	team, project := f.team()
	a := f.agent(team, project, "agentA", "hardwareA")
	b := f.agent(team, project, "agentB", "hardwareB")
	first := f.submit(team, project, 100, "hardwareA")
	f.submit(team, project, 1, "hardwareA")
	if claim(t, b, team, project) != nil {
		t.Fatal("explicit hardware was substituted")
	}
	var wg sync.WaitGroup
	results := make(chan *Task, 8)
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var out struct {
				Task *Task `json:"task"`
			}
			err := a.Call(context.Background(), Request{Protocol: Protocol, RequestID: id("concurrent"), Method: "tasks.claim", TeamID: team, ProjectID: project, Params: encode(map[string]any{})}, &out)
			errs <- err
			results <- out.Task
		}()
	}
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var leased *Task
	count := 0
	for result := range results {
		if result != nil {
			count++
			leased = result
		}
	}
	if count != 1 || leased.ID != first.ID {
		t.Fatalf("concurrent owners: %d %+v", count, leased)
	}
	running := dispatch(t, a, team, project, leased)
	bound := call[Task](t, a, team, project, "tasks.bind", id("bind"), map[string]any{"taskId": running.ID, "leaseId": running.Lease.ID, "engineRequestId": running.Lease.EngineRequestID, "runId": "original-run"})
	f.now.Add(2000)
	renewed := call[Task](t, a, team, project, "tasks.renew", "renew-original", map[string]any{"taskId": bound.ID, "leaseId": bound.Lease.ID})
	if renewed.Lease.ID != bound.Lease.ID || renewed.Lease.ExpiresAt <= bound.Lease.ExpiresAt {
		t.Fatal(renewed)
	}
	f.now.Add(11000)
	unknown := call[Task](t, f.owner, team, project, "tasks.get", id("expired"), map[string]any{"taskId": bound.ID})
	if unknown.State != "unknown" || unknown.Lease.ID != bound.Lease.ID {
		t.Fatal(unknown)
	}
	f.heartbeat(a, team, "hardwareA")
	if claim(t, a, team, project) != nil {
		t.Fatal("expired/unknown work freed its physical device or was replayed")
	}
	rejected(t, a, team, project, "tasks.renew", "HUB_TASK_STATE", map[string]any{"taskId": bound.ID, "leaseId": bound.Lease.ID})
	rejected(t, a, team, project, "tasks.complete", "HUB_ENGINE_RUN_MISMATCH", map[string]any{"taskId": bound.ID, "leaseId": bound.Lease.ID, "engineRequestId": bound.Lease.EngineRequestID, "runId": "replacement-run", "outcome": "completed", "result": map[string]any{}})
	rejected(t, a, team, project, "tasks.complete", "HUB_ENGINE_PROOF_REQUIRED", map[string]any{"taskId": bound.ID, "leaseId": bound.Lease.ID, "engineRequestId": bound.Lease.EngineRequestID, "runId": "original-run", "outcome": "completed", "result": map[string]any{"proof": "an arbitrary agent assertion is not an Engine result"}})
	proof := map[string]any{"runId": "original-run", "workspaceId": bound.Lease.WorkspaceID, "definitionHash": bound.Lease.DefinitionHash, "deviceIds": []string{bound.Lease.DeviceID}, "kind": "regression", "lifecycle": "finished", "attemptIds": []string{}, "createdAt": "2026-10-31T12:00:00Z", "sealedAt": "2026-10-31T12:00:01Z", "verdict": map[string]any{"headline": "fail", "exitCode": 1, "reasons": []string{"fixture failure"}, "flags": []string{}}, "cleanup": []contracts.ResourceClosure{{ResourceID: "fixture-hold:original-run", Kind: "device_hold", OwnerScope: "run", OwnerID: "original-run", DeviceID: bound.Lease.DeviceID, Critical: true, RequiredForVerdict: true, Status: "closed", ProofRef: "fixture-release:original-run"}}}
	finished := call[Task](t, a, team, project, "tasks.complete", "original-settlement", map[string]any{"taskId": bound.ID, "leaseId": bound.Lease.ID, "engineRequestId": bound.Lease.EngineRequestID, "runId": "original-run", "outcome": "failed", "result": map[string]any{"run": proof}})
	if finished.State != "finished" {
		t.Fatal(finished)
	}
	if next := claim(t, a, team, project); next == nil || next.ID == first.ID {
		t.Fatal("original settlement did not release the hardware for separate queued work")
	}
}

func TestHTTPIdempotencyRestartVersionLibraryAndOutbox(t *testing.T) {
	f := newFixture(t)
	team, project := f.team()
	params := map[string]any{"caseVersionId": f.caseIDs[project], "priority": 7, "capabilities": []string{}}
	original := call[Task](t, f.owner, team, project, "tasks.submit", "original-request", params)
	duplicate := call[Task](t, f.owner, team, project, "tasks.submit", "original-request", params)
	if !bytes.Equal(encode(original), encode(duplicate)) {
		t.Fatal("same original request changed")
	}
	params["priority"] = 8
	err := f.owner.Call(context.Background(), Request{Protocol: Protocol, RequestID: "original-request", Method: "tasks.submit", TeamID: team, ProjectID: project, Params: encode(params)}, nil)
	var e *Error
	if !errors.As(err, &e) || e.Code != "HUB_REQUEST_CONFLICT" {
		t.Fatal(err)
	}
	source := "export default [{when:{method:'POST',query:{scene:'cart'},body:{id:'雪'}},scenario:'checkout',reply:{status:200}}]"
	v := call[Version](t, f.owner, team, project, "versions.publish", "shared-mock", map[string]any{"kind": "mock", "name": "checkout", "source": source})
	if v.SHA256 != digest([]byte(source)) {
		t.Fatal(v)
	}
	call[Version](t, f.owner, team, project, "versions.publish", id("new-version"), map[string]any{"kind": "mock", "name": "checkout", "source": source + "\n"})
	f.server.Close()
	if err = f.h.Close(); err != nil {
		t.Fatal(err)
	}
	f.open()
	read := call[Version](t, f.owner, team, project, "versions.get", id("version"), map[string]any{"versionId": v.ID})
	if read.Source != source || read.ID != v.ID {
		t.Fatal("immutable source changed across restart", read)
	}
	stored := call[struct {
		Response Response `json:"response"`
	}](t, f.owner, team, project, "requests.get", id("receipt"), map[string]any{"requestId": "original-request"})
	if !bytes.Equal(stored.Response.Result, encode(original)) {
		t.Fatal("durable original receipt changed", string(stored.Response.Result))
	}
	events := call[struct {
		Events []Outbox `json:"events"`
	}](t, f.owner, team, project, "outbox.list", id("outbox"), map[string]any{}).Events
	if len(events) != 1 || events[0].Kind != "task.queued" {
		t.Fatal(events)
	}
	call[map[string]any](t, f.owner, team, project, "outbox.ack", "ack-original", map[string]any{"eventId": events[0].ID})
	day := call[struct {
		Total  int            `json:"total"`
		States map[string]int `json:"states"`
	}](t, f.owner, team, project, "reports.daily", id("daily"), map[string]any{"day": "2026-10-31"})
	if day.Total != 1 || day.States["queued"] != 1 {
		t.Fatal(day)
	}
}

func TestHTTPRejectsMalformedScopeUnknownFieldsAndMissingAuthentication(t *testing.T) {
	f := newFixture(t)
	team, project := f.team()
	request := Request{Protocol: Protocol, RequestID: "extra-field", Method: "tasks.submit", TeamID: team, ProjectID: project, Params: encode(map[string]any{"caseVersionId": f.caseIDs[project], "priority": 1, "capabilities": []string{}, "fallbackDevice": true})}
	err := f.owner.Call(context.Background(), request, nil)
	if err == nil {
		t.Fatal("client accepted a non-contract field")
	}
	for _, token := range []string{"", strings.Repeat("invalid", 5)} {
		req, _ := http.NewRequest("POST", f.server.URL+"/v1/rpc", bytes.NewReader(encode(request)))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != 401 {
			t.Fatal(response.StatusCode)
		}
	}
	badClient := f.client(strings.Repeat("X", 40))
	rejected(t, badClient, team, project, "tasks.list", "HUB_UNAUTHORIZED", map[string]any{})
	raw, _ := http.NewRequest(http.MethodPost, f.server.URL+"/v1/rpc", bytes.NewReader(encode(request)))
	raw.Header.Set("Authorization", "Bearer "+f.cfg.OwnerToken)
	response, err := http.DefaultClient.Do(raw)
	if err != nil {
		t.Fatal(err)
	}
	var invalid Response
	if err = json.NewDecoder(response.Body).Decode(&invalid); err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 400 || invalid.Error == nil || invalid.Error.Code != "HUB_INVALID_PARAMS" || invalid.Error.Effect != "not_applied" {
		t.Fatal("actual HTTP boundary accepted non-contract params", response.StatusCode, invalid)
	}
	if _, err = NewClient("http://192.0.2.1:8080", f.cfg.OwnerToken, f.cfg.Schema); err == nil {
		t.Fatal("remote plaintext credentials accepted")
	}
	rejected(t, f.owner, team, "", "tasks.list", "HUB_PROJECT_REQUIRED", map[string]any{})
}

func TestNoAssignmentWithoutAnExplicitDeployedCaseVersionOrFreshCapability(t *testing.T) {
	f := newFixture(t)
	team, project := f.team()
	a := f.agent(team, project, "agentA", "hardwareA")
	v := call[Version](t, f.owner, team, project, "versions.publish", id("new-case"), map[string]any{"kind": "case", "name": "new revision", "source": "import {test} from '@vilox/test'; test('new', async c => { await c.app.launch(); });"})
	task := call[Task](t, f.owner, team, project, "tasks.submit", id("submit"), map[string]any{"caseVersionId": v.ID, "priority": 100, "capabilities": []string{"act.tap"}})
	if claim(t, a, team, project) != nil {
		t.Fatal("machine without this reviewed frozen deployment was selected")
	}
	f.caseIDs[project] = v.ID
	f.heartbeat(a, team, "hardwareA")
	f.now.Add(21000)
	if claim(t, a, team, project) != nil {
		t.Fatal("stale machine capability was treated as current")
	}
	f.heartbeat(a, team, "hardwareA")
	claimed := claim(t, a, team, project)
	if claimed == nil || claimed.ID != task.ID {
		t.Fatal("explicit fresh deployment was not used", claimed)
	}
}

func TestRevocationAlsoBlocksCachedMutationAndOriginalReceiptReads(t *testing.T) {
	f := newFixture(t)
	team, project := f.team()
	token := strings.Repeat("E", 40)
	call[Member](t, f.owner, team, "", "members.put", id("member"), map[string]any{"principalId": "editor", "token": token, "role": "editor", "projects": []string{project}})
	c := f.client(token)
	p := map[string]any{"kind": "mock", "name": "private", "source": "export default 'private original';"}
	call[Version](t, c, team, project, "versions.publish", "secret-source-request", p)
	call[map[string]any](t, f.owner, team, "", "members.remove", id("revoke"), map[string]any{"principalId": "editor"})
	err := c.Call(context.Background(), Request{Protocol: Protocol, RequestID: "secret-source-request", Method: "versions.publish", TeamID: team, ProjectID: project, Params: encode(p)}, nil)
	var e *Error
	if !errors.As(err, &e) || e.Code != "HUB_FORBIDDEN" {
		t.Fatal("cached response bypassed current membership", err)
	}
	rejected(t, c, team, project, "requests.get", "HUB_FORBIDDEN", map[string]any{"requestId": "secret-source-request"})
	created := call[struct {
		ID string `json:"teamId"`
	}](t, f.owner, "", "", "teams.create", "unbound-team-create", map[string]any{"name": "original"})
	read := call[struct {
		Response Response `json:"response"`
	}](t, f.owner, "", "", "requests.get", id("lookup"), map[string]any{"requestId": "unbound-team-create"})
	if !strings.Contains(string(read.Response.Result), created.ID) {
		t.Fatal("lost team-create response cannot be read without knowing its new team ID")
	}
}

func TestProjectScopedInventoryIsNotTeamWideAndShowsExpiredOwnership(t *testing.T) {
	f := newFixture(t)
	team, project := f.team()
	other := call[struct {
		ID string `json:"projectId"`
	}](t, f.owner, team, "", "projects.create", id("project"), map[string]any{"name": "Private project"}).ID
	a := f.agent(team, project, "agentA", "hardwareA")
	call[map[string]any](t, f.owner, team, "", "agents.register", id("register"), map[string]any{"agentId": "private-agent", "token": strings.Repeat("B", 40), "name": "private machine", "projects": []string{other}})
	b := f.client(strings.Repeat("B", 40))
	call[map[string]any](t, b, team, "", "agents.heartbeat", id("heartbeat"), map[string]any{"devices": []Device{{HardwareID: "private-hardware", DeviceID: "private-device", Platform: "ios", Capabilities: []string{"act.tap"}}}, "deployments": []Deployment{}})
	token := strings.Repeat("V", 40)
	call[Member](t, f.owner, team, "", "members.put", id("member"), map[string]any{"principalId": "project-viewer", "token": token, "role": "viewer", "projects": []string{project}})
	viewer := f.client(token)
	f.submit(team, project, 0, "")
	claimed := claim(t, a, team, project)
	if claimed == nil {
		t.Fatal("expected original ownership")
	}
	f.now.Add(21000)
	read := call[struct {
		Devices []DeviceInventory `json:"devices"`
	}](t, viewer, team, project, "devices.list", id("inventory"), map[string]any{})
	if len(read.Devices) != 1 || read.Devices[0].Device.HardwareID != "hardwareA" || read.Devices[0].Fresh || !read.Devices[0].Busy {
		t.Fatal("private devices leaked, stale report looked fresh, or unknown lease freed hardware", read)
	}
	rejected(t, viewer, team, other, "devices.list", "HUB_FORBIDDEN", map[string]any{})
	rejected(t, viewer, team, "", "agents.list", "HUB_FORBIDDEN", map[string]any{})
	unknown := call[Task](t, f.owner, team, project, "tasks.get", id("task"), map[string]any{"taskId": claimed.ID})
	if unknown.State != "unknown" {
		t.Fatal(unknown)
	}
	readEvents := call[struct {
		Events []Outbox `json:"events"`
	}](t, f.owner, team, project, "outbox.list", id("events"), map[string]any{})
	found := false
	for _, e := range readEvents.Events {
		if e.Kind == "task.lease_expired" {
			found = e.Task != nil && e.Task.State == "unknown" && e.Task.Lease.ID == claimed.Lease.ID
		}
	}
	if !found {
		t.Fatal("expiry transition lost its original immutable lease snapshot")
	}
}

func TestCancelBeforeDispatchFreesOnlyProvenUnsentOwnership(t *testing.T) {
	for _, stage := range []string{"queued", "leased", "expired-before-dispatch"} {
		t.Run(stage, func(t *testing.T) {
			f := newFixture(t)
			team, project := f.team()
			a := f.agent(team, project, "agentA", "hardwareA")
			task := f.submit(team, project, 100, "")
			if stage != "queued" {
				task = *claim(t, a, team, project)
				if stage == "expired-before-dispatch" {
					f.now.Add(11000)
				}
			}
			cancelled := call[Task](t, f.owner, team, project, "tasks.cancel", "cancel-original", map[string]any{"taskId": task.ID})
			if cancelled.State != "finished" || cancelled.Outcome != "cancelled" || !cancelled.CancelRequested {
				t.Fatal(cancelled)
			}
			if task.Lease != nil {
				rejected(t, a, team, project, "tasks.dispatch", "HUB_TASK_STATE", map[string]any{"taskId": task.ID, "leaseId": task.Lease.ID})
			}
			f.submit(team, project, 1, "")
			f.heartbeat(a, team, "hardwareA")
			next := claim(t, a, team, project)
			if next == nil || next.ID == task.ID {
				t.Fatal("confirmed pre-dispatch cancellation did not free distinct work", next)
			}
		})
	}
}

func TestDomainErrorHasContractMetadataAndStableOriginalHTTPStatus(t *testing.T) {
	f := newFixture(t)
	team, project := f.team()
	a := f.agent(team, project, "agentA", "hardwareA")
	task := f.submit(team, project, 1, "")
	leased := claim(t, a, team, project)
	call[Task](t, f.owner, team, project, "tasks.cancel", id("cancel"), map[string]any{"taskId": task.ID})
	request := Request{Protocol: Protocol, RequestID: "dispatch-after-cancel", TeamID: team, ProjectID: project, Method: "tasks.dispatch", Params: encode(map[string]any{"taskId": task.ID, "leaseId": leased.Lease.ID})}
	var first []byte
	for i := 0; i < 2; i++ {
		r, _ := http.NewRequest(http.MethodPost, f.server.URL+"/v1/rpc", bytes.NewReader(encode(request)))
		r.Header.Set("Authorization", "Bearer "+a.Token)
		response, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		var wire Response
		if err = json.NewDecoder(response.Body).Decode(&wire); err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != 409 || wire.Error == nil || wire.Error.Code != "HUB_TASK_STATE" || wire.Error.Category != "precondition" || wire.Error.Effect != "not_applied" || wire.Error.Retryable {
			t.Fatal(response.StatusCode, wire)
		}
		if i == 0 {
			first = encode(wire)
		} else if !bytes.Equal(first, encode(wire)) {
			t.Fatal("stored domain rejection changed on repeated original request")
		}
	}
}
