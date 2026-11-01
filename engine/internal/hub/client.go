package hub

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	engineclient "dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
)

type Client struct {
	URL, Token string
	HTTP       *http.Client
	schemas    *validator
}

func NewClient(address, token, schema string) (*Client, error) {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" && u.Path != "/" {
		return nil, fail("HUB_URL_INVALID")
	}
	ip := net.ParseIP(u.Hostname())
	if u.Scheme != "https" && (u.Scheme != "http" || ip == nil || !ip.IsLoopback()) {
		return nil, fail("HUB_TLS_REQUIRED")
	}
	if len(token) < 32 {
		return nil, fail("HUB_CREDENTIAL_REQUIRED")
	}
	v, err := loadValidator(schema)
	if err != nil {
		return nil, err
	}
	return &Client{URL: strings.TrimSuffix(address, "/"), Token: token, HTTP: &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, schemas: v}, nil
}
func (c *Client) Call(ctx context.Context, r Request, out any) error {
	if r.Protocol == "" {
		r.Protocol = Protocol
	}
	m, ok := c.schemas.methods[r.Method]
	if !ok {
		return fail("HUB_METHOD_UNSUPPORTED")
	}
	if err := valid(c.schemas.request, encode(r)); err != nil {
		return err
	}
	if err := valid(m.params, r.Params); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL+"/v1/rpc", bytes.NewReader(encode(r)))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	response, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("Hub request %s result unconfirmed: %w", r.RequestID, err)
	}
	defer response.Body.Close()
	b, err := io.ReadAll(response.Body)
	if err != nil {
		return err
	}
	if err = valid(c.schemas.response, b); err != nil {
		return err
	}
	var result Response
	if err = json.Unmarshal(b, &result); err != nil {
		return err
	}
	if result.RequestID != r.RequestID && (result.RequestID != "" || result.Error == nil) {
		return fail("HUB_RESPONSE_ID_MISMATCH")
	}
	if result.Error != nil {
		return result.Error
	}
	if response.StatusCode != 200 {
		return fail("HUB_RESPONSE_INVALID")
	}
	if err = valid(m.result, result.Result); err != nil {
		return err
	}
	if out != nil {
		return json.Unmarshal(result.Result, out)
	}
	return nil
}

// EngineClient uses the existing authenticated operator UDS. Engine's public
// permission and device ownership admission remains authoritative.
type EngineClient struct {
	HTTP   *http.Client
	socket string
}

func NewEngineClient(socket string) (*EngineClient, error) {
	if !strings.HasPrefix(socket, "/") {
		return nil, fail("HUB_ENGINE_SOCKET_REQUIRED")
	}
	t := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	return &EngineClient{socket: socket, HTTP: &http.Client{Transport: t, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

type Engine interface {
	Call(context.Context, string, string, string, map[string]any) (json.RawMessage, error)
}

func readTyped[T any](raw []byte, definition string) (T, error) {
	var out T
	var value any
	if err := contracts.DecodeJSON(raw, &value); err != nil {
		return out, err
	}
	if err := contracts.Validate(definition, value); err != nil {
		return out, err
	}
	err := contracts.DecodeJSON(raw, &out)
	return out, err
}
func readDevices(raw []byte) ([]contracts.Device, error) {
	var values []json.RawMessage
	if err := json.Unmarshal(raw, &values); err != nil {
		return nil, err
	}
	if values == nil {
		return nil, fail("HUB_ENGINE_DEVICE_FACTS_REQUIRED")
	}
	out := make([]contracts.Device, 0, len(values))
	for _, raw := range values {
		d, err := readTyped[contracts.Device](raw, "Device")
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, nil
}
func readRun(raw []byte) (contracts.Run, error) {
	run, err := readTyped[contracts.Run](raw, "Run")
	if err != nil {
		return run, err
	}
	if run.Lifecycle == "sealed" {
		var fields map[string]json.RawMessage
		if err = json.Unmarshal(raw, &fields); err != nil {
			return run, err
		}
		if _, err = readTyped[contracts.Verdict](fields["verdict"], "Verdict"); err != nil {
			return run, err
		}
	}
	return run, nil
}

func originalRun(raw []byte) (contracts.Run, error) {
	status, err := readTyped[contracts.RequestStatus](raw, "RequestStatus")
	if err != nil {
		return contracts.Run{}, err
	}
	if status.Status != "complete" || status.Result == nil {
		return contracts.Run{}, fail("HUB_ENGINE_REQUEST_UNCONFIRMED")
	}
	reply, err := readTyped[contracts.APIResponse](encode(status.Result), "APIResponse")
	if err != nil {
		return contracts.Run{}, err
	}
	if reply.Error.Code != "" || reply.Result == nil {
		return contracts.Run{}, fail("HUB_ENGINE_REQUEST_UNCONFIRMED")
	}
	return readRun(encode(reply.Result))
}

func (c *EngineClient) Call(ctx context.Context, method, workspace, requestID string, params map[string]any) (json.RawMessage, error) {
	if !contains([]string{"device.list", "run.start", "run.status", "run.cancel", "request.status", "report.get", "report.export", "report.exportRead", "report.exportClose"}, method) {
		return nil, fail("HUB_ENGINE_METHOD_FORBIDDEN")
	}
	if err := contracts.Validate("method:"+method, params); err != nil {
		return nil, err
	}
	body := contracts.APIRequest{Method: method, WorkspaceID: workspace, RequestID: requestID, Params: params}
	req, err := http.NewRequestWithContext(ctx, "POST", "http://engine/rpc", bytes.NewReader(encode(body)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	transport := *c.HTTP
	if strings.HasPrefix(method, "report.") {
		// Use the existing public RPC lifetime for potentially large exports;
		// the inventory/run transport retains its previous 30-second budget.
		bounded, cancel := engineclient.WithRPCBudget(ctx, method)
		defer cancel()
		req = req.WithContext(bounded)
		transport.Timeout = 0
	}
	r, err := transport.Do(req)
	if err != nil {
		return nil, err
	}
	defer r.Body.Close()
	b, err := io.ReadAll(io.LimitReader(r.Body, contracts.RPCResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > contracts.RPCResponseBytes {
		return nil, fail("HUB_ENGINE_RESPONSE_BUDGET")
	}
	response, err := readTyped[contracts.APIResponse](b, "APIResponse")
	if err != nil {
		return nil, err
	}
	if response.Error.Code != "" {
		return nil, &engineOperationError{response.Error}
	}
	if r.StatusCode != 200 {
		return nil, fail("HUB_ENGINE_RESPONSE_INVALID")
	}
	// Preserve the validated public result bytes, including sealed report
	// payloads; decoding through interface{} would reorder and re-encode them.
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(b, &fields); err != nil {
		return nil, err
	}
	return fields["result"], nil
}

type AgentConfig struct {
	HubURL       string                    `json:"hubUrl"`
	TokenFile    string                    `json:"tokenFile"`
	Schema       string                    `json:"schema"`
	TeamID       string                    `json:"teamId"`
	EngineSocket string                    `json:"engineSocket"`
	Projects     map[string]ProjectBinding `json:"projects"`
	PollSeconds  int                       `json:"pollSeconds"`
}
type ProjectBinding struct {
	WorkspaceID string            `json:"workspaceId"`
	Definitions map[string]string `json:"definitions"`
}
type Agent struct {
	Hub    *Client
	Engine Engine
	Config AgentConfig
	// StateRoot is the explicit private directory held by the CLI producer lock.
	StateRoot   string
	Diagnostics []ArchiveDiagnostic
}

func (a *Agent) call(ctx context.Context, project, method, request string, p any, out any) error {
	return a.Hub.Call(ctx, Request{Protocol: Protocol, RequestID: request, Method: method, TeamID: a.Config.TeamID, ProjectID: project, Params: encode(p)}, out)
}

// Tick advances only original work and can be called after a process restart.
// A running dispatch checkpoint is always queried; it is never sent again.
func (a *Agent) Tick(ctx context.Context) error {
	a.Diagnostics = nil
	if a.Config.TeamID == "" || len(a.Config.Projects) == 0 {
		return fail("HUB_AGENT_SCOPE_REQUIRED")
	}
	if err := a.recoverArchiveClosures(ctx); err != nil {
		return err
	}
	b, err := a.Engine.Call(ctx, "device.list", "", id("inventory"), map[string]any{"refresh": true})
	if err != nil {
		return err
	}
	inventory, err := readDevices(b)
	if err != nil {
		return err
	}
	devices := []Device{}
	for _, d := range inventory {
		if d.Presence.Status != "present" || d.Control.Status != "connected" || d.Readiness["native"].Status != "ready" || d.Readiness["program"].Status != "ready" || d.Fenced || d.PlatformIdentityRef == "" || d.HoldID != "" || d.ActiveInputID != "" {
			continue
		}
		caps := []string{}
		for name, c := range d.Capabilities {
			if c.Status == "available" {
				caps = append(caps, name)
				if name == "act" && c.ActSupport != nil {
					for _, action := range c.ActSupport.Actions {
						caps = append(caps, "act."+action)
					}
				}
			}
		}
		sort.Strings(caps)
		devices = append(devices, Device{HardwareID: d.PlatformIdentityRef, DeviceID: d.DeviceID, Platform: d.Platform, Capabilities: caps})
	}
	projects := make([]string, 0, len(a.Config.Projects))
	deployments := []Deployment{}
	for p, binding := range a.Config.Projects {
		if p == "" || binding.WorkspaceID == "" {
			return fail("HUB_AGENT_SCOPE_REQUIRED")
		}
		for version, definition := range binding.Definitions {
			deployments = append(deployments, Deployment{ProjectID: p, CaseVersionID: version, WorkspaceID: binding.WorkspaceID, DefinitionHash: definition})
		}
		projects = append(projects, p)
	}
	sort.Slice(deployments, func(i, j int) bool {
		if deployments[i].ProjectID != deployments[j].ProjectID {
			return deployments[i].ProjectID < deployments[j].ProjectID
		}
		return deployments[i].CaseVersionID < deployments[j].CaseVersionID
	})
	if err = a.call(ctx, "", "agents.heartbeat", id("heartbeat"), map[string]any{"devices": devices, "deployments": deployments}, nil); err != nil {
		return err
	}
	sort.Strings(projects)
	for _, project := range projects {
		var owned struct {
			Tasks []Task `json:"tasks"`
		}
		if err = a.call(ctx, project, "tasks.owned", id("owned"), map[string]any{}, &owned); err != nil {
			return err
		}
		for _, task := range owned.Tasks {
			if err = a.advance(ctx, task, false); err != nil {
				return err
			}
		}
		var claim struct {
			Task *Task `json:"task"`
		}
		if err = a.call(ctx, project, "tasks.claim", id("claim"), map[string]any{}, &claim); err != nil {
			return err
		}
		if claim.Task != nil {
			if err = a.advance(ctx, *claim.Task, true); err != nil {
				return err
			}
		}
	}
	return nil
}
func (a *Agent) advance(ctx context.Context, t Task, fresh bool) error {
	if t.Lease == nil {
		return fail("HUB_LEASE_REQUIRED")
	}
	binding, exists := a.Config.Projects[t.ProjectID]
	workspace := binding.WorkspaceID
	if !exists || workspace == "" {
		return fail("HUB_AGENT_SCOPE_REQUIRED")
	}
	if t.Lease.WorkspaceID != workspace || binding.Definitions[t.CaseVersionID] != t.Lease.DefinitionHash {
		return fail("HUB_AGENT_BINDING_CHANGED")
	}
	if t.State == "leased" {
		// A leased task has no Engine request until this durable dispatch
		// checkpoint succeeds. Losing this reply never licenses a run.start.
		var dispatched Task
		if err := a.call(ctx, t.ProjectID, "tasks.dispatch", t.Lease.ID+"_dispatch", map[string]any{"taskId": t.ID, "leaseId": t.Lease.ID}, &dispatched); err != nil {
			return err
		}
		t = dispatched
		fresh = true
	}
	if t.Lease.EngineRequestID == "" {
		return nil
	} // Expired pre-dispatch ownership stays unknown.
	var run contracts.Run
	if t.Lease.RunID == "" {
		var b json.RawMessage
		var err error
		if fresh {
			b, err = a.Engine.Call(ctx, "run.start", workspace, t.Lease.EngineRequestID, map[string]any{"definitionHash": t.Lease.DefinitionHash, "deviceIds": []string{t.Lease.DeviceID}, "kind": "regression"})
		} else {
			var raw json.RawMessage
			raw, err = a.Engine.Call(ctx, "request.status", workspace, id("readback"), map[string]any{"method": "run.start", "requestId": t.Lease.EngineRequestID})
			if err == nil {
				run, err = originalRun(raw)
				if err == nil {
					b = encode(run)
				}
			}
		}
		if err != nil {
			return a.unknown(ctx, t, map[string]any{"stage": "run.start", "error": err.Error()})
		}
		if run, err = readRun(b); err != nil {
			return a.unknown(ctx, t, map[string]any{"stage": "run.receipt", "error": err.Error()})
		}
		if run.RunID == "" || run.WorkspaceID != workspace || run.DefinitionHash != t.Lease.DefinitionHash || len(run.DeviceIDs) != 1 || run.DeviceIDs[0] != t.Lease.DeviceID {
			return a.unknown(ctx, t, map[string]any{"stage": "run.receipt", "error": "HUB_ENGINE_RUN_MISMATCH"})
		}
		var bound Task
		if err = a.call(ctx, t.ProjectID, "tasks.bind", "bind_"+digest([]byte(t.Lease.ID+":"+run.RunID)), map[string]any{"taskId": t.ID, "leaseId": t.Lease.ID, "engineRequestId": t.Lease.EngineRequestID, "runId": run.RunID}, &bound); err != nil {
			return err
		}
		t = bound
	}
	if t.CancelRequested {
		freshCancel := false
		if t.Lease.CancelRequestID == "" {
			var checkpoint Task
			if err := a.call(ctx, t.ProjectID, "tasks.cancelDispatch", t.Lease.ID+"_cancel_dispatch", map[string]any{"taskId": t.ID, "leaseId": t.Lease.ID}, &checkpoint); err != nil {
				return err
			}
			t = checkpoint
			freshCancel = true
		}
		var raw json.RawMessage
		var cancelErr error
		if freshCancel {
			raw, cancelErr = a.Engine.Call(ctx, "run.cancel", workspace, t.Lease.CancelRequestID, map[string]any{"runId": t.Lease.RunID})
			if cancelErr == nil {
				var receipt contracts.Run
				receipt, cancelErr = readRun(raw)
				if cancelErr == nil && (receipt.RunID != t.Lease.RunID || receipt.WorkspaceID != workspace || receipt.DefinitionHash != t.Lease.DefinitionHash) {
					cancelErr = fail("HUB_ENGINE_RUN_MISMATCH")
				}
			}
		} else {
			raw, cancelErr = a.Engine.Call(ctx, "request.status", workspace, id("cancel_readback"), map[string]any{"method": "run.cancel", "requestId": t.Lease.CancelRequestID})
			if cancelErr == nil {
				var receipt contracts.Run
				receipt, cancelErr = originalRun(raw)
				if cancelErr == nil && (receipt.RunID != t.Lease.RunID || receipt.WorkspaceID != workspace || receipt.DefinitionHash != t.Lease.DefinitionHash) {
					cancelErr = fail("HUB_ENGINE_RUN_MISMATCH")
				}
			}
		}
		if cancelErr != nil {
			if err := a.unknown(ctx, t, map[string]any{"stage": "run.cancel", "error": cancelErr.Error()}); err != nil {
				return err
			}
			t.State = "unknown"
		}
	}
	b, err := a.Engine.Call(ctx, "run.status", workspace, id("status"), map[string]any{"runId": t.Lease.RunID})
	if err != nil {
		return err
	}
	if run, err = readRun(b); err != nil {
		return err
	}
	if run.RunID != t.Lease.RunID || run.WorkspaceID != workspace || run.DefinitionHash != t.Lease.DefinitionHash || len(run.DeviceIDs) != 1 || run.DeviceIDs[0] != t.Lease.DeviceID {
		return fail("HUB_ENGINE_RUN_MISMATCH")
	}
	if run.Lifecycle != "sealed" {
		if t.State == "running" {
			return a.call(ctx, t.ProjectID, "tasks.renew", id("renew"), map[string]any{"taskId": t.ID, "leaseId": t.Lease.ID}, nil)
		}
		return nil
	}
	for _, r := range run.Cleanup {
		if r.Status != "closed" {
			return a.unknown(ctx, t, map[string]any{"run": run, "stage": "cleanup"})
		}
	}
	b, err = a.Engine.Call(ctx, "device.list", "", id("release"), map[string]any{"refresh": true})
	if err != nil {
		return err
	}
	devices, err := readDevices(b)
	if err != nil {
		return err
	}
	released := false
	for _, d := range devices {
		if d.DeviceID == t.Lease.DeviceID && d.PlatformIdentityRef == t.Lease.HardwareID && !d.Fenced && d.ActiveInputID == "" && d.HoldID == "" {
			released = true
		}
	}
	if !released {
		return a.unknown(ctx, t, map[string]any{"run": run, "stage": "device_release"})
	}
	result := map[string]any{"run": run}
	report, reportErr := a.Engine.Call(ctx, "report.get", workspace, id("report"), map[string]any{"runId": run.RunID})
	if reportErr == nil {
		var decoded contracts.RunReport
		decoded, reportErr = readTyped[contracts.RunReport](report, "RunReport")
		if reportErr == nil && (decoded.WorkspaceID != workspace || decoded.Run.RunID != run.RunID || decoded.Run.WorkspaceID != workspace || decoded.Run.DefinitionHash != run.DefinitionHash || len(decoded.Run.DeviceIDs) != 1 || decoded.Run.DeviceIDs[0] != t.Lease.DeviceID) {
			reportErr = fail("HUB_ENGINE_RUN_MISMATCH")
		}
	}
	var archiveFatal error
	if reportErr == nil {
		var artifact Artifact
		reportErr = a.call(ctx, t.ProjectID, "artifacts.put", t.Lease.ID+"_report", map[string]any{"taskId": t.ID, "leaseId": t.Lease.ID, "name": "report.json", "contentType": "application/json", "body": base64.StdEncoding.EncodeToString(report)}, &artifact)
		if reportErr == nil {
			result["reportArtifactId"] = artifact.ID
			var trace Artifact
			trace, reportErr, archiveFatal = a.archiveReport(ctx, t, run)
			if trace.ID != "" {
				result["traceArtifactId"] = trace.ID
				result["traceSha256"] = trace.SHA256
			}
		}
	}
	if reportErr != nil {
		result["evidenceFailure"] = reportErr.Error()
	}
	outcome := "failed"
	if run.Verdict.ExitCode == 0 {
		outcome = "completed"
	}
	if err := a.call(ctx, t.ProjectID, "tasks.complete", t.Lease.ID+"_complete", map[string]any{"taskId": t.ID, "leaseId": t.Lease.ID, "engineRequestId": t.Lease.EngineRequestID, "runId": run.RunID, "outcome": outcome, "result": result}, nil); err != nil {
		return err
	}
	return archiveFatal
}
func (a *Agent) unknown(ctx context.Context, t Task, result any) error {
	p := map[string]any{"taskId": t.ID, "leaseId": t.Lease.ID, "outcome": "unknown", "result": result}
	if t.Lease.EngineRequestID != "" {
		p["engineRequestId"] = t.Lease.EngineRequestID
	}
	if t.Lease.RunID != "" {
		p["runId"] = t.Lease.RunID
	}
	err := a.call(ctx, t.ProjectID, "tasks.complete", id("unknown"), p, nil)
	return err
}

func IsLoopback(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
