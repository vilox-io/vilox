package api

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/errs"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
)

func (s *Server) rpc(w http.ResponseWriter, r *http.Request) {
	principal, e := s.authenticate(r)
	if e != nil {
		s.write(w, nil, e, 401)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, contracts.RPCRequestBytes)
	body, e := io.ReadAll(r.Body)
	if e != nil {
		s.write(w, nil, errors.New("REQUEST_TOO_LARGE"), 413)
		return
	}
	var request contracts.APIRequest
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if e = decoder.Decode(&request); e != nil || decoder.Decode(new(any)) != io.EOF {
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
	info, ok := contracts.Methods[request.Method]
	if !ok {
		s.write(w, nil, errors.New("UNKNOWN_METHOD"), 404)
		return
	}
	if request.Method == "network.labCertificate" && !principal.IsOperator() {
		s.write(w, nil, errors.New("OPERATOR_SOCKET_REQUIRED"), 403)
		return
	}

	selfClose := request.Method == "auth.closeMcp"
	if selfClose && principal.Kind != "mcp" && principal.Kind != "mcp-device" {
		s.write(w, nil, errors.New("FORBIDDEN"), 403)
		return
	}
	finishMCP, err := s.Auth.BeginMCPRequest(r.Context(), principal, selfClose)
	if err != nil {
		s.write(w, nil, err, 403)
		return
	}
	defer finishMCP()
	if principal.Kind == "mcp-bootstrap" && request.Method != "auth.delegateMcp" && request.Method != "auth.delegateDevice" && request.Method != "studio.status" && request.Method != "workspace.list" {
		s.write(w, nil, errors.New("MCP_PROJECT_DELEGATION_REQUIRED"), 403)
		return
	}
	if (principal.Kind == "mcp" || principal.Kind == "program") && request.WorkspaceID == "" && request.Method != "studio.status" && request.Method != "workspace.list" && !selfClose {
		s.write(w, nil, errors.New("WORKSPACE_REQUIRED"), 403)
		return
	}
	if principal.Kind == "mcp-device" && (request.WorkspaceID != "" || !selfClose && !contracts.DeviceManagementMethod(request.Method)) {
		s.write(w, nil, errors.New("MCP_DEVICE_SCOPE_REQUIRED"), 403)
		return
	}
	if request.WorkspaceID == "" && info.Workspace == "required" {
		s.write(w, nil, errors.New("WORKSPACE_REQUIRED"), 400)
		return
	}
	humanRequired := info.Human
	if principal.Kind == "mcp" && request.WorkspaceID != "" && !selfClose {
		var ws contracts.Workspace
		if _, err := s.Store.Get(r.Context(), "workspace", request.WorkspaceID, &ws); err != nil {
			s.write(w, nil, err, 403)
			return
		}
		mcp, _ := ws.Policy["mcp"].(map[string]any)
		if mcp["view"] == false {
			s.write(w, nil, errors.New("MCP_PROJECT_VIEW_DENIED"), 403)
			return
		}
		if !authz.MCPAllowed(info, principal.Scopes, mcp) {
			s.write(w, nil, errors.New("MCP_ACTION_POLICY_DENIED"), 403)
			return
		}
		humanRequired = info.Human && info.MCPPolicy != "freeze"
	}
	if e = principal.Require(info.Scope, request.WorkspaceID, humanRequired); e != nil {
		s.write(w, nil, e, 403)
		return
	}
	if request.WorkspaceID != "" && !selfClose {
		var ws contracts.Workspace
		if _, e = s.Store.Get(r.Context(), "workspace", request.WorkspaceID, &ws); e != nil {
			s.write(w, nil, e, 404)
			return
		}
		if principal.Kind == "program" {
			policy, _ := ws.Policy["program"].(map[string]any)
			if !authz.ProgramAllowed(request.Method, info, principal.Scopes, policy) {
				s.write(w, nil, errors.New("PROGRAM_ACTION_POLICY_DENIED"), 403)
				return
			}
		}
	}
	// Lifecycle commands serialize their own state. Status stays available while
	// domain services drain, without admitting another domain operation.
	if s.Runtime != nil && !runtimeMethod(request.Method) {
		finish, err := s.Runtime.Begin(closureMethod(request.Method) || !info.Mutates)
		if err != nil {
			s.write(w, nil, err, 409)
			return
		}
		defer finish()
	}
	finishWorkspace, err := s.beginWorkspaceAdmission(request, info.Mutates)
	if err != nil {
		s.write(w, nil, err, 409)
		return
	}
	if finishWorkspace != nil {
		defer finishWorkspace()
	}
	if info.Mutates {
		fingerprint := request.Params
		if request.Method == "device.wireless.pair" {
			// The six-digit proof is ephemeral, including its enumerable hash.
			// Reusing this request ID with another code returns the original
			// addressed intent's result; it never dispatches pairing again.
			fingerprint = make(map[string]any, len(request.Params)-1)
			for key, value := range request.Params {
				if key != "pairCode" {
					fingerprint[key] = value
				}
			}
		}
		payload, _ := json.Marshal(fingerprint)
		digest := digest.Hash(payload)
		cached, fresh, err := s.Store.BeginWorkspaceRequest(r.Context(), principal.ID, request.WorkspaceID, request.Method, request.RequestID, digest, workspaceActivity(request, true))
		if err != nil {
			status := 409
			if errs.HasCode(err, "REQUEST_EXPIRED") {
				status = 410
			}
			s.write(w, nil, err, status)
			return
		}
		if !fresh {
			w.Header().Set("Content-Type", "application/json")
			w.Write(cached)
			return
		}
	}
	if !info.Mutates && request.WorkspaceID != "" && workspaceActivity(request, false) {
		if err := s.Store.RequireActiveWorkspace(r.Context(), request.WorkspaceID); err != nil {
			s.write(w, nil, err, 409)
			return
		}
	}
	result, e := s.dispatch(r.Context(), principal, request)
	if owned, ok := result.(ownedResponse); ok {
		defer owned.release()
		result = owned.value
	}
	response := s.response(result, e)
	if info.Mutates {
		encoded, encodeErr := json.Marshal(response)
		if encodeErr != nil {
			s.writeMutationFailure(w, response, "MUTATION_RESULT_ENCODING_FAILED")
			return
		}
		if err := s.Store.FinishRequest(context.Background(), principal.ID, request.WorkspaceID, request.Method, request.RequestID, json.RawMessage(encoded)); err != nil {
			s.writeMutationFailure(w, response, "MUTATION_RESULT_NOT_DURABLE")
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

// Historical derivations and settlement keep their original workspace scope.
// Every other mutation requires an active workspace, including metadata edits.
func workspaceActivity(request contracts.APIRequest, mutates bool) bool {
	if mutates {
		if closureMethod(request.Method) {
			return false
		}
		switch request.Method {
		case "report.export", "report.brief", "report.open", "report.renew", "report.close", "report.exportClose",
			"media.close", "input.reconcile", "device.app.reconcile", "device.app.recovery.execute", "device.app.sdk.reconcile",
			"auth.revokeProgram", "network.decoder.context.delete", "device.executorReplacement.get":
			return false
		}
		return true
	}
	switch request.Method {
	case "manual.observe", "manual.wait", "attempt.op", "network.ca", "device.app.list", "device.app.inspect":
		return true
	case "device.list":
		return boolean(request.Params, "refresh")
	}
	return false
}
