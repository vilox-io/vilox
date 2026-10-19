package api

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/orchestrator"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Server struct {
	Media        *authority.Media
	Store        *store.Store
	Auth         *authz.Auth
	Authority    *authority.Authority
	Orchestrator *orchestrator.Orchestrator
	Net          *netplane.Netplane
	Evidence     *evidence.Store
	Privacy      *privacy.Privacy
	Model        *model.Gateway
	TestMode     bool
	Socket       string
	server       *http.Server
	mutation     sync.Mutex
}

// Serve reports readiness only after the private socket and HTTP handler exist.
// A failed notification closes the listener instead of announcing a usable host.
func (s *Server) Serve(ctx context.Context, ready func() error) error {
	if err := os.MkdirAll(filepath.Dir(s.Socket), 0700); err != nil {
		return err
	}
	if info, err := os.Lstat(s.Socket); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return errors.New("configured socket path is not a socket")
		}
		probe, e := net.DialTimeout("unix", s.Socket, 300*time.Millisecond)
		if e == nil {
			probe.Close()
			return errors.New("configured socket already serves a host")
		}
		if e = os.Remove(s.Socket); e != nil {
			return e
		}
	}
	listener, e := net.Listen("unix", s.Socket)
	if e != nil {
		return e
	}
	defer listener.Close()
	if e = os.Chmod(s.Socket, 0600); e != nil {
		return e
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /rpc", s.rpc)
	mux.HandleFunc("GET /events", s.events)
	s.server = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 1 << 16}
	if ready != nil {
		if e = ready(); e != nil {
			return e
		}
	}
	go func() {
		<-ctx.Done()
		stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		s.server.Shutdown(stop)
	}()
	e = s.server.Serve(listener)
	if errors.Is(e, http.ErrServerClosed) {
		return nil
	}
	return e
}
func (s *Server) rpc(w http.ResponseWriter, r *http.Request) {
	principal, e := s.Auth.Authenticate(r.Context(), r.Header.Get("Authorization"))
	if e != nil {
		s.write(w, nil, e, 401)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<20)
	body, e := io.ReadAll(r.Body)
	if e != nil {
		s.write(w, nil, errors.New("REQUEST_TOO_LARGE"), 413)
		return
	}
	var request contracts.APIRequest
	if e = json.Unmarshal(body, &request); e != nil {
		s.write(w, nil, errors.New("INVALID_JSON"), 400)
		return
	}
	if e = contracts.Validate("APIRequest", request); e != nil {
		s.write(w, nil, errors.New("INVALID_REQUEST"), 400)
		return
	}
	if e = contracts.Validate("method:"+request.Method, request.Params); e != nil {
		s.write(w, nil, errors.New("INVALID_METHOD_PARAMETERS"), 400)
		return
	}
	if principal.Kind == "mcp-bootstrap" && request.Method != "auth.delegateMcp" && request.Method != "studio.status" && request.Method != "workspace.list" {
		s.write(w, nil, errors.New("MCP_PROJECT_DELEGATION_REQUIRED"), 403)
		return
	}
	if principal.Kind == "mcp" && request.WorkspaceID == "" && request.Method != "studio.status" && request.Method != "workspace.list" {
		s.write(w, nil, errors.New("WORKSPACE_REQUIRED"), 403)
		return
	}
	global := map[string]bool{"studio.status": true, "studio.snapshot": true, "workspace.list": true, "workspace.create": true, "device.list": true, "device.readiness": true, "device.diagnostics": true}
	if request.WorkspaceID == "" && !global[request.Method] {
		s.write(w, nil, errors.New("WORKSPACE_REQUIRED"), 400)
		return
	}
	info, ok := contracts.Methods[request.Method]
	if !ok {
		s.write(w, nil, errors.New("UNKNOWN_METHOD"), 404)
		return
	}
	humanRequired := info.Human
	if principal.Kind == "mcp" && request.Method == "case.freeze" {
		var project contracts.Workspace
		if _, err := s.Store.Get(r.Context(), "workspace", request.WorkspaceID, &project); err == nil {
			mcp, _ := project.Policy["mcp"].(map[string]any)
			if mcp["freeze"] == true {
				humanRequired = false
			}
		}
	}
	if e = principal.Require(info.Scope, request.WorkspaceID, humanRequired); e != nil {
		s.write(w, nil, e, 403)
		return
	}
	if principal.Kind == "mcp" && request.WorkspaceID != "" {
		var ws contracts.Workspace
		if request.WorkspaceID == "" {
			s.write(w, nil, errors.New("WORKSPACE_REQUIRED"), 400)
			return
		}
		if _, err := s.Store.Get(r.Context(), "workspace", request.WorkspaceID, &ws); err != nil {
			s.write(w, nil, err, 403)
			return
		}
		mcp, _ := ws.Policy["mcp"].(map[string]any)
		if mcp["view"] == false {
			s.write(w, nil, errors.New("MCP_PROJECT_VIEW_DENIED"), 403)
			return
		}
		allowed := info.Scope == "view" || request.Method == "verification.submit" && mcp["run"] == true || request.Method == "case.freeze" && mcp["freeze"] == true
		if !allowed {
			s.write(w, nil, errors.New("MCP_ACTION_POLICY_DENIED"), 403)
			return
		}
		if request.Method == "case.save" || request.Method == "case.collect" || request.Method == "case.planDraft" || request.Method == "case.tryDraft" {
			s.write(w, nil, errors.New("MCP_USE_VERIFICATION_SUBMIT"), 403)
			return
		}
	}
	if request.WorkspaceID != "" {
		var ws contracts.Workspace
		if _, e = s.Store.Get(r.Context(), "workspace", request.WorkspaceID, &ws); e != nil {
			s.write(w, nil, e, 404)
			return
		}
	}
	if info.Mutates {
		payload, _ := json.Marshal(request.Params)
		digest, digestErr := s.payloadDigest(request.WorkspaceID, payload)
		if digestErr != nil {
			s.write(w, nil, errors.New("REQUEST_KEY_UNAVAILABLE"), 503)
			return
		}
		cached, fresh, err := s.Store.BeginRequest(r.Context(), principal.ID, request.WorkspaceID, request.Method, request.RequestID, digest)
		if err != nil {
			status := 409
			if err.Error() == "REQUEST_EXPIRED" {
				status = 410
			}
			s.write(w, nil, err, status)
			return
		}
		if !fresh {
			w.Header().Set("Content-Type", "application/json")
			decoded, err := s.openResult(principal, request, cached)
			if err != nil {
				s.write(w, nil, errors.New("CACHED_RESULT_UNAVAILABLE"), 503)
				return
			}
			w.Write(decoded)
			return
		}
	}
	result, e := s.dispatch(r.Context(), principal, request)
	response := s.response(result, e)
	if info.Mutates {
		sealed, sealErr := s.sealResult(principal, request, response)
		if sealErr != nil {
			s.write(w, nil, errors.New("MUTATION_RESULT_KEY_UNAVAILABLE"), 503)
			return
		}
		if err := s.Store.FinishRequest(context.Background(), principal.ID, request.WorkspaceID, request.Method, request.RequestID, sealed); err != nil {
			s.write(w, nil, errors.New("MUTATION_RESULT_NOT_DURABLE"), 503)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}
func (s *Server) response(result any, e error) contracts.APIResponse {
	seq, _ := s.Store.Seq(context.Background())
	if e == nil {
		if snapshot, ok := result.(map[string]any); ok {
			if cursor, ok := snapshot["asOf"].(string); ok {
				seq = cursor
			}
		}
		return contracts.APIResponse{Result: result, AsOf: seq}
	}
	code := e.Error()
	if len(code) > 80 || strings.ContainsAny(code, " \n\r/") {
		code = "OPERATION_FAILED"
	}
	data := any(nil)
	var verificationErr *orchestrator.VerificationError
	if errors.As(e, &verificationErr) {
		data = map[string]any{"verificationId": verificationErr.VerificationID, "state": verificationErr.State}
	}
	var editErr *netplane.EditError
	if errors.As(e, &editErr) {
		data = map[string]any{"session": editErr.Session, "state": "applied_unbound"}
	}
	var a *authority.Error
	if errors.As(e, &a) {
		code = a.Code
		data = map[string]any{"inputId": a.InputID, "settlement": a.Settlement, "notAdmitted": a.NotAdmitted}
	}
	if errors.Is(e, store.ErrNotFound) {
		code = "NOT_FOUND"
	}
	if errors.Is(e, store.ErrConflict) {
		code = "REVISION_CONFLICT"
	}
	return contracts.APIResponse{Error: contracts.APIError{Code: code, Message: publicMessage(code), Data: data}, AsOf: seq}
}
func publicMessage(code string) string {
	messages := map[string]string{"DYNAMIC_ASSET_REQUIRES_EXPLICIT_CONFIG_ASSETS": "动态资产引用需要在 vilox.config.ts 的 assets 数组中显式列出完整文件集合。", "INVALID_EXPLICIT_ASSET_CLOSURE": "assets 必须是工作区内文件路径组成的数组。", "INPUT_UNCERTAIN": "操作可能已发送，后续输入已阻断，请核对设备日志。", "INPUT_FENCED": "设备已隔离，未准入本次输入。", "MANUAL_NETWORK_BUSY": "手工网络会话占用中。", "CAPABILITY_UNVERIFIED": "原生能力尚未通过设备验证。", "NOT_FOUND": "对象不存在。", "FORBIDDEN": "没有此操作的权限。"}
	if m := messages[code]; m != "" {
		return m
	}
	return code
}
func (s *Server) write(w http.ResponseWriter, result any, e error, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(s.response(result, e))
}
func str(p map[string]any, k string) string            { v, _ := p[k].(string); return v }
func boolean(p map[string]any, k string) bool          { v, _ := p[k].(bool); return v }
func object(p map[string]any, k string) map[string]any { v, _ := p[k].(map[string]any); return v }
func stringsParam(p map[string]any, k string) []string {
	out := []string{}
	v, _ := p[k].([]any)
	for _, x := range v {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
func decodeParams[T any](p any) (T, error) {
	var t T
	b, e := json.Marshal(p)
	if e != nil {
		return t, e
	}
	e = json.Unmarshal(b, &t)
	return t, e
}
func (s *Server) dispatch(ctx context.Context, p authz.Principal, r contracts.APIRequest) (any, error) {
	x := r.Params
	ws := r.WorkspaceID
	switch r.Method {
	case "request.status":
		status, err := s.Store.RequestStatus(ctx, p.ID, ws, str(x, "method"), str(x, "requestId"))
		if err != nil {
			return nil, err
		}
		record := status.(map[string]any)
		if record["result"] != nil {
			encoded, _ := json.Marshal(record["result"])
			clear, err := s.openResult(p, contracts.APIRequest{Method: str(x, "method"), WorkspaceID: ws, RequestID: str(x, "requestId")}, encoded)
			if err != nil {
				return nil, err
			}
			var value any
			if err = json.Unmarshal(clear, &value); err != nil {
				return nil, err
			}
			record["result"] = value
		}
		return record, nil
	case "auth.delegateMcp":
		return s.Auth.DelegateMCP(ctx, p, ws)
	case "studio.status":
		state := "ready"
		if s.Store.DispatchError() != nil {
			state = "durability_unavailable"
		}
		return map[string]any{"protocolVersion": contracts.ProtocolVersion, "schemaHash": contracts.SchemaHash, "testMode": s.TestMode, "state": state, "workspaceAuthority": "studio", "lanControl": false}, nil
	case "studio.snapshot":
		return s.snapshot(ctx, p, ws)
	case "workspace.list":
		return s.allowedWorkspaces(ctx, p)
	case "workspace.create":
		root, e := filepath.EvalSymlinks(str(x, "root"))
		if e != nil {
			return nil, e
		}
		info, e := os.Stat(root)
		if e != nil || !info.IsDir() {
			return nil, errors.New("WORKSPACE_ROOT_REQUIRED")
		}
		apps, e := decodeParams[map[string]string](x["apps"])
		if e != nil {
			return nil, e
		}
		w := contracts.Workspace{WorkspaceID: store.ID("workspace"), Name: str(x, "name"), Root: root, Apps: apps, AllowedApps: map[string][]string{}, BackendOrigins: stringsParam(x, "backendOrigins"), Policy: map[string]any{"flaky": "strict", "unattendedBorrowManualNet": false, "mcp": map[string]any{"view": true, "run": false, "freeze": false}, "secretRefs": []string{}, "backendSecretFields": []string{}, "modelEgress": "masked-only"}, Privacy: map[string]any{"rawRetentionDays": 7, "redactedRetentionDays": 90, "maxBytes": "21474836480"}, CreatedAt: store.Now()}
		if err := privacy.ValidateWorkspace(w); err != nil {
			return nil, err
		}
		return w, s.Store.Put(ctx, "workspace", w.WorkspaceID, w.WorkspaceID, w)
	case "workspace.update":
		s.mutation.Lock()
		defer s.mutation.Unlock()
		w, e := s.Orchestrator.Workspace(ctx, ws)
		if e != nil {
			return nil, e
		}
		if x["name"] != nil {
			w.Name = str(x, "name")
		}
		if x["apps"] != nil {
			w.Apps, e = decodeParams[map[string]string](x["apps"])
			if e != nil {
				return nil, e
			}
		}
		if x["allowedApps"] != nil {
			w.AllowedApps, e = decodeParams[map[string][]string](x["allowedApps"])
			if e != nil {
				return nil, e
			}
		}
		if x["devices"] != nil {
			w.Devices, e = decodeParams[map[string]string](x["devices"])
			if e != nil {
				return nil, e
			}
		}
		if x["backendOrigins"] != nil {
			w.BackendOrigins = stringsParam(x, "backendOrigins")
		}
		if err := privacy.ValidateWorkspace(w); err != nil {
			return nil, err
		}
		return w, s.Store.Put(ctx, "workspace", ws, ws, w)
	case "media.open":
		return s.Media.Open(ctx, p.ID, ws, str(x, "deviceId"), str(x, "mode"))
	case "media.close":
		return map[string]any{"closed": true}, s.Media.Stop(p.ID, ws, str(x, "sessionId"))
	case "device.list":
		return s.Authority.List(ctx, boolean(x, "refresh"))
	case "device.readiness", "device.diagnostics":
		d, e := s.Authority.Device(ctx, str(x, "deviceId"))
		return d, e
	case "device.connectWireless":
		return s.Authority.ConnectWireless(ctx, ws, str(x, "deviceId"), providers.WirelessRequest{Address: str(x, "address"), PairAddress: str(x, "pairAddress"), PairCode: str(x, "pairCode")})
	case "device.reattach":
		return s.Authority.Reattach(ctx, ws, str(x, "deviceId"))
	case "device.preparations":
		return s.Authority.Preparations(ctx, ws, str(x, "deviceId"))
	case "device.closePreparationResources":
		return s.Authority.ClosePreparationResources(ctx, ws, str(x, "preparationId"))
	case "device.prepare":
		return s.Authority.Prepare(ctx, str(x, "deviceId"), providers.Preparation{WorkspaceID: ws, Artifact: str(x, "artifact"), TestArtifact: str(x, "testArtifact"), TeamID: str(x, "teamId"), Transport: str(x, "transport"), Endpoint: str(x, "endpoint"), CARef: str(x, "caRef"), ServerName: str(x, "serverName")})
	case "device.alias":
		return s.Authority.SetAlias(ctx, str(x, "deviceId"), str(x, "alias"))
	case "manual.open":
		return s.Authority.Acquire(ctx, ws, str(x, "deviceId"), p.ID, "manual")
	case "manual.renew":
		return map[string]any{"renewed": true}, s.Authority.Renew(ctx, ws, str(x, "holdId"), p.ID)
	case "manual.close":
		h, e := s.Authority.Hold(ctx, str(x, "holdId"), ws)
		if e != nil {
			return nil, e
		}
		if h.PrincipalID != p.ID {
			return nil, errors.New("FORBIDDEN")
		}
		return map[string]any{"closed": true}, s.Authority.Release(ctx, ws, h.HoldID)
	case "manual.stop":
		device := str(x, "deviceId")
		return map[string]any{"requested": true, "nativeStopped": false}, s.Authority.StopManual(ctx, ws, device, str(x, "holdId"), p.ID)
	case "manual.observe", "manual.input":
		hold := str(x, "holdId")
		h, e := s.Authority.Hold(ctx, hold, ws)
		if e != nil {
			return nil, e
		}
		if h.PrincipalID != p.ID {
			return nil, errors.New("FORBIDDEN")
		}
		if r.Method == "manual.observe" {
			return s.Authority.Observe(ctx, ws, hold)
		}
		return s.manualInput(ctx, p, ws, h, x)
	case "input.reconcile":
		device := str(x, "deviceId")
		d, e := s.Authority.Device(ctx, device)
		if e != nil {
			return nil, e
		}
		if d.HoldID != "" {
			hold, holdErr := s.Authority.Hold(ctx, d.HoldID, ws)
			if holdErr != nil {
				return nil, holdErr
			}
			if hold.OwnerKind == "run" {
				if _, e = s.Orchestrator.CancelDevice(ctx, ws, hold.OwnerID, device); e != nil {
					return nil, e
				}
			}
			if _, e = s.Authority.Hold(ctx, d.HoldID, ws); e != nil {
				return nil, e
			}
		}
		if d.Platform != "fake" {
			if _, err := s.Authority.Reattach(ctx, ws, device); err != nil {
				return nil, err
			}
		}
		if e = s.Authority.Stop(ctx, ws, device); e != nil {
			return nil, e
		}
		return map[string]any{"reconciled": true}, s.Authority.Reconcile(ctx, ws, device)
	case "input.status":
		rows, err := s.Store.List(ctx, "input", ws)
		if err != nil {
			return nil, err
		}
		for _, raw := range rows {
			var input contracts.NativeInput
			if err = json.Unmarshal(raw, &input); err != nil {
				return nil, err
			}
			if input.InputID == str(x, "inputId") {
				return input, nil
			}
		}
		return nil, store.ErrNotFound
	case "input.recoverBoot":
		return s.Authority.RecoverBoot(ctx, ws, str(x, "deviceId"), providers.Preparation{Artifact: str(x, "artifact"), TestArtifact: str(x, "testArtifact"), Endpoint: str(x, "endpoint"), TeamID: str(x, "teamId"), WorkspaceID: ws})
	case "input.attest":
		return s.Authority.Attest(ctx, ws, str(x, "deviceId"), p.ID, str(x, "note"), stringsParam(x, "choices"))
	case "case.tryDraft":
		return s.Orchestrator.TryDraft(ctx, ws, str(x, "caseId"), stringsParam(x, "deviceIds"))
	case "case.planDraft":
		return s.Orchestrator.PlanDraft(ctx, ws, str(x, "goal"), s.Model)
	case "case.list":
		drafts, e := s.Store.List(ctx, "case_draft", ws)
		if e != nil {
			return nil, e
		}
		versions, e := s.Store.List(ctx, "case_version", ws)
		return map[string]any{"drafts": drafts, "versions": versions}, e
	case "case.save":
		inputs, e := decodeParams[map[string]string](x["inputs"])
		if e != nil {
			return nil, e
		}
		return s.Orchestrator.SaveDraft(ctx, ws, str(x, "caseId"), str(x, "title"), str(x, "source"), str(x, "sourceKind"), inputs)
	case "case.collect":
		return s.Orchestrator.Collect(ctx, ws, stringsParam(x, "entryPoints"), object(x, "config"), "", nil)
	case "case.freeze":
		return s.Orchestrator.Freeze(ctx, ws, str(x, "caseId"), str(x, "collectionId"))
	case "verification.submit":
		execute := true
		if _, exists := x["execute"]; exists {
			execute = boolean(x, "execute")
		}
		borrow := boolean(x, "borrowManualNetwork")
		if borrow && p.Kind != "desktop" && p.Kind != "cli" {
			w, err := s.Orchestrator.Workspace(ctx, ws)
			if err != nil {
				return nil, err
			}
			if w.Policy["unattendedBorrowManualNet"] != true {
				return nil, errors.New("NETWORK_BORROW_POLICY_DENIED")
			}
		}
		return s.Orchestrator.SubmitVerification(ctx, ws, str(x, "goal"), object(x, "expected"), str(x, "caseId"), str(x, "definitionHash"), stringsParam(x, "deviceIds"), object(x, "budget"), str(x, "userPath"), object(x, "mock"), stringsParam(x, "sourceRefs"), stringsParam(x, "knowledgeRoots"), execute, borrow, boolean(x, "allowFlaky"), s.Model)
	case "verification.status":
		return s.Orchestrator.VerificationStatus(ctx, ws, str(x, "verificationId"))
	case "verification.report":
		return s.Orchestrator.VerificationReport(ctx, ws, str(x, "verificationId"))
	case "case.exportTS":
		var draft struct {
			WorkspaceID, Source string
			Inputs              map[string]string
		}
		if _, e := s.Store.Get(ctx, "case_draft", str(x, "caseId"), &draft); e != nil {
			return nil, e
		}
		if draft.WorkspaceID != ws {
			return nil, errors.New("FORBIDDEN")
		}
		exported, e := s.Orchestrator.Workers.ExportFlow(ctx, draft.Source, draft.Inputs)
		return map[string]any{"source": exported, "flow": draft.Source}, e
	case "run.start":
		borrow := boolean(x, "borrowManualNetwork")
		if borrow && p.Kind != "desktop" && p.Kind != "cli" {
			w, e := s.Orchestrator.Workspace(ctx, ws)
			if e != nil {
				return nil, e
			}
			if w.Policy["unattendedBorrowManualNet"] != true {
				return nil, errors.New("NETWORK_BORROW_POLICY_DENIED")
			}
		}
		kind := str(x, "kind")
		if kind == "" {
			kind = "regression"
		}
		return s.Orchestrator.Start(ctx, ws, str(x, "definitionHash"), stringsParam(x, "deviceIds"), kind, boolean(x, "allowFlaky"), borrow)
	case "run.list":
		return s.Store.List(ctx, "run", ws)
	case "run.details":
		return s.Orchestrator.Details(ctx, ws, str(x, "runId"))
	case "run.status":
		return s.Orchestrator.Status(ctx, ws, str(x, "runId"))
	case "run.cancelDevice":
		return s.Orchestrator.CancelDevice(ctx, ws, str(x, "runId"), str(x, "deviceId"))
	case "run.cancel":
		return s.Orchestrator.Cancel(ctx, ws, str(x, "runId"))
	case "attempt.op":
		return s.Orchestrator.Op(ctx, p, ws, str(x, "attemptId"), str(x, "operation"), object(x, "params"))
	case "report.open":
		report, err := s.Orchestrator.Report(ctx, ws, str(x, "runId"))
		if err != nil {
			return nil, err
		}
		return s.Evidence.OpenView(ctx, ws, p.ID, str(x, "runId"), report)
	case "report.renew", "report.close":
		return s.Evidence.RenewView(ctx, ws, p.ID, str(x, "leaseId"), r.Method == "report.close")
	case "report.get":
		return s.Orchestrator.Report(ctx, ws, str(x, "runId"))
	case "report.rawExportPlan":
		if e := p.Require("evidence.raw", ws, true); e != nil {
			return nil, e
		}
		report, e := s.Orchestrator.Report(ctx, ws, str(x, "runId"))
		if e != nil {
			return nil, e
		}
		return s.Evidence.PlanRawExport(ctx, ws, str(x, "runId"), p.ID, stringsParam(x, "evidenceIds"), report)
	case "report.export":
		if str(x, "profile") == "full" {
			if e := p.Require("evidence.raw", ws, true); e != nil {
				return nil, e
			}
			if str(x, "rawExportPlanId") == "" {
				return nil, errors.New("RAW_EXPORT_CONFIRMATION_REQUIRED")
			}
		}
		report, e := s.Orchestrator.Report(ctx, ws, str(x, "runId"))
		if e != nil {
			return nil, e
		}
		path, e := s.Evidence.Export(ctx, ws, str(x, "runId"), p.ID, str(x, "profile"), report, str(x, "rawExportPlanId"))
		return map[string]any{"path": path}, e
	case "report.brief":
		path, e := s.Orchestrator.Brief(ctx, ws, str(x, "runId"), str(x, "attemptId"))
		return map[string]any{"path": path}, e
	case "evidence.read":
		raw := boolean(x, "raw")
		if raw && !p.Has("evidence.raw", ws) {
			return nil, errors.New("RAW_SCOPE_REQUIRED")
		}
		b, item, e := s.Evidence.Read(ctx, str(x, "evidenceId"), ws, p.ID, raw)
		if e != nil {
			return nil, e
		}
		return map[string]any{"item": item, "base64": base64.StdEncoding.EncodeToString(b)}, nil
	case "network.status":
		return s.Net.Sessions(ctx, ws)
	case "network.flows":
		return s.Net.Flows(ctx, ws, str(x, "bindingId"))
	case "network.open":
		rules, e := decodeParams[[]netplane.Rule](x["rules"])
		if e != nil {
			return nil, e
		}
		return s.Net.Open(ctx, netplane.Session{WorkspaceID: ws, DeviceID: str(x, "deviceId"), Address: str(x, "listenAddress"), SourceAddress: str(x, "sourceAddress"), Rules: rules, ProxyAuth: boolean(x, "proxyAuth")})
	case "network.edit":
		rules, e := decodeParams[[]netplane.Rule](x["rules"])
		if e != nil {
			return nil, e
		}
		return s.Net.Edit(ctx, ws, str(x, "sessionId"), str(x, "expectedGeneration"), rules)
	case "network.apply":
		rules, e := decodeParams[[]netplane.Rule](x["rules"])
		if e != nil {
			return nil, e
		}
		generations, e := decodeParams[map[string]string](x["expectedGenerations"])
		if e != nil {
			return nil, e
		}
		return s.Net.Apply(ctx, ws, stringsParam(x, "sessionIds"), generations, rules)
	case "network.close":
		return map[string]any{"closed": true}, s.Net.CloseSession(ctx, ws, str(x, "sessionId"))
	case "network.resume":
		return s.Net.Resume(ctx, ws, str(x, "sessionId"), str(x, "expectedGeneration"), s.networkClear(ctx, ws, str(x, "sessionId")))
	case "network.ca":
		ca, e := netplane.LoadCA(s.Privacy.Keys, ws)
		if e != nil {
			return nil, e
		}
		return map[string]any{"pem": string(ca.PEM), "hash": privacy.Hash(ca.PEM), "trustNotVerified": true}, nil
	case "network.snapshot":
		return s.Net.CaptureSnapshot(ctx, ws, str(x, "sessionId"))
	case "network.snapshots":
		return s.Net.Snapshots(ctx, ws, str(x, "sessionId"))
	case "policy.get":
		w, e := s.Orchestrator.Workspace(ctx, ws)
		return map[string]any{"policy": w.Policy, "privacy": w.Privacy}, e
	case "policy.update":
		s.mutation.Lock()
		defer s.mutation.Unlock()
		w, e := s.Orchestrator.Workspace(ctx, ws)
		if e != nil {
			return nil, e
		}
		if x["policy"] != nil {
			w.Policy = object(x, "policy")
		}
		if x["privacy"] != nil {
			w.Privacy = object(x, "privacy")
		}
		if w.Policy["manualMaintenance"] == true {
			return nil, errors.New("UNSUPPORTED_INPUT_OVERRIDE")
		}
		if err := privacy.ValidateWorkspace(w); err != nil {
			return nil, err
		}
		return w, s.Store.Put(ctx, "workspace", ws, ws, w)
	case "baseline.accept":
		item := str(x, "evidenceId")
		b, metadata, e := s.Evidence.Read(ctx, item, ws, p.ID, false)
		if e != nil {
			return nil, e
		}
		if metadata.Mask != "masked" || metadata.Kind != "screenshot" {
			return nil, errors.New("MASKED_SCREENSHOT_REQUIRED")
		}
		record := map[string]any{"baselineId": store.ID("baseline"), "workspaceId": ws, "name": str(x, "name"), "evidenceId": item, "hash": privacy.Hash(b), "acceptedBy": p.ID, "acceptedAt": store.Now()}
		return record, s.Store.Put(ctx, "baseline", ws+":"+str(x, "name"), ws, record)
	case "model.configure":
		return s.Model.Configure(ctx, ws, x)
	case "explore.start":
		return s.Orchestrator.Explore(ctx, ws, stringsParam(x, "deviceIds"), str(x, "goal"), object(x, "budget"), s.Model)
	case "model.review":
		return s.Orchestrator.ModelReview(ctx, ws, str(x, "attemptId"), str(x, "obligationId"), stringsParam(x, "evidenceRefs"), s.Model)
	default:
		return nil, fmt.Errorf("UNKNOWN_METHOD")
	}
}
func (s *Server) networkClear(ctx context.Context, workspace, sessionID string) bool {
	sessions, e := s.Net.Sessions(ctx, workspace)
	if e != nil {
		return false
	}
	for _, session := range sessions {
		if session.SessionID != sessionID {
			continue
		}
		if session.BorrowedBy == "" {
			return true
		}
		run, err := s.Orchestrator.Status(ctx, workspace, session.BorrowedBy)
		if err != nil || run.SealedAt == "" {
			return false
		}
		clear, e := s.Authority.ClosuresClearDevice(ctx, session.BorrowedBy, session.DeviceID)
		if e != nil || !clear {
			return false
		}
		inputs, e := s.Authority.Inputs(ctx, session.BorrowedBy)
		if e != nil {
			return false
		}
		for _, i := range inputs {
			if i.DeviceID == session.DeviceID && (i.Settlement == "unknown_maybe_dispatched" || i.Settlement == "unknown_in_flight") {
				return false
			}
		}
		return true
	}
	return false
}
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	workspace := r.URL.Query().Get("workspace")
	permitted := func() bool {
		principal, err := s.Auth.Authenticate(r.Context(), r.Header.Get("Authorization"))
		if err != nil || principal.Kind == "mcp-bootstrap" || !principal.Has("view", workspace) || workspace == "" && !contains(principal.Workspaces, "*") {
			return false
		}
		if principal.Kind == "mcp" {
			if workspace == "" {
				return false
			}
			var project contracts.Workspace
			if _, err = s.Store.Get(r.Context(), "workspace", workspace, &project); err != nil {
				return false
			}
			policy, _ := project.Policy["mcp"].(map[string]any)
			return policy["view"] != false
		}
		return true
	}
	if !permitted() {
		http.Error(w, "forbidden", 403)
		return
	}

	after, e := strconv.ParseInt(r.Header.Get("Last-Event-ID"), 10, 64)
	if e != nil {
		after, _ = strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	}
	if after < 0 {
		http.Error(w, "invalid event sequence", 400)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	f, ok := w.(http.Flusher)
	if !ok {
		return
	}
	for {
		wake := s.Store.Wake()
		if !permitted() {
			return
		}
		events, e := s.Store.Events(r.Context(), after, workspace, 100)
		if e != nil {
			return
		}
		for _, event := range events {
			if !permitted() {
				return
			}
			if event.WorkspaceID != "" {
				encoded, err := json.Marshal(event.Data)
				if err != nil {
					return
				}
				if string(encoded) != "{}" && string(encoded) != "null" && string(encoded) != "[]" {
					pc, err := s.Evidence.PrivacyContext(r.Context(), event.WorkspaceID)
					if err != nil {
						return
					}
					event.Data = pc.RedactValue(event.Data)
				}
			}
			b, _ := json.Marshal(event)
			fmt.Fprintf(w, "id: %s\ndata: %s\n\n", event.Seq, b)
			after, _ = strconv.ParseInt(event.Seq, 10, 64)
		}
		if len(events) == 100 {
			f.Flush()
			continue
		}
		fmt.Fprint(w, ": keepalive\n\n")
		f.Flush()
		select {
		case <-r.Context().Done():
			return
		case <-wake:
		case <-time.After(10 * time.Second):
		}
	}
}

// Manual input gets the same App scope and persisted authority path as workers.
func (s *Server) manualInput(ctx context.Context, p authz.Principal, ws string, h contracts.Hold, x map[string]any) (any, error) {
	w, e := s.Orchestrator.Workspace(ctx, ws)
	if e != nil {
		return nil, e
	}
	d, e := s.Authority.Device(ctx, h.DeviceID)
	if e != nil {
		return nil, e
	}
	params := object(x, "params")
	if params == nil {
		params = map[string]any{}
	}
	target := w.Apps[d.Platform]
	if target == "" {
		return nil, errors.New("WORKSPACE_APP_NOT_DECLARED")
	}
	params["app"] = target
	op := str(x, "operation")
	obsID := str(x, "observationId")
	if op != "launch" && op != "terminate" {
		var obs contracts.Observation
		if _, e = s.Store.Get(ctx, "observation", obsID, &obs); e != nil {
			return nil, e
		}
		if obs.AppContext != target && !contains(w.AllowedApps[d.Platform], obs.AppContext) {
			return nil, errors.New("APP_CONTEXT_OUT_OF_SCOPE")
		}
	}
	if v, ok := params["text"].(map[string]any); ok {
		ref := str(v, "$secret")
		refs, _ := w.Policy["secretRefs"].([]any)
		allowed := false
		for _, r := range refs {
			if r == ref {
				allowed = true
			}
		}
		if !allowed {
			return nil, errors.New("SECRET_REF_NOT_ALLOWED")
		}
	}
	result, e := s.Authority.Input(ctx, ws, h.HoldID, "", str(x, "inputId"), op, params, obsID)
	if e != nil {
		var unknown *authority.Error
		if errors.As(e, &unknown) && unknown.Code == "INPUT_UNCERTAIN" {
			stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			s.Authority.Stop(stop, ws, d.DeviceID)
			cancel()
		}
	}
	return result, e
}
func contains(ss []string, s string) bool {
	for _, v := range ss {
		if s == v {
			return true
		}
	}
	return false
}
