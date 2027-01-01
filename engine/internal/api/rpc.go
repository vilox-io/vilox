package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/orchestrator"
)

type webRequestKey struct{}
type mockSelectionKey struct{}

func webRequest(ctx context.Context) bool {
	return ctx.Value(webRequestKey{}) == true
}

func (s *Server) rpc(w http.ResponseWriter, r *http.Request) {
	principal, e := s.authenticate(r)
	if e != nil {
		s.write(w, nil, e, 401)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, contracts.RPCRequestBytes)
	body, e := io.ReadAll(r.Body)
	if e != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(e, &tooLarge) {
			s.write(w, nil, errors.New("REQUEST_TOO_LARGE"), 413)
			return
		}
		s.write(w, nil, errors.New("REQUEST_BODY_UNAVAILABLE"), 400)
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
	if info.Lifetime == "stream" {
		s.write(w, nil, errors.New("METHOD_NOT_RPC"), 400)
		return
	}
	if request.WorkspaceID == "" && info.Workspace == "required" {
		s.write(w, nil, errors.New("WORKSPACE_REQUIRED"), 400)
		return
	}
	if e = principal.Require(info.Scope, request.WorkspaceID, info.Human); e != nil {
		s.write(w, nil, e, 403)
		return
	}
	if principal.Kind == "mcp" && info.MCP == "" {
		s.write(w, nil, errors.New("FORBIDDEN: method is not available through MCP"), 403)
		return
	}
	if request.WorkspaceID != "" {
		var ws contracts.Workspace
		if _, e = s.Store.Get(r.Context(), "workspace", request.WorkspaceID, &ws); e != nil {
			s.write(w, nil, e, 404)
			return
		}
	}
	// Lifecycle commands serialize their own state. Status stays available while
	// domain services drain, without admitting another domain operation.
	if s.Runtime != nil && !runtimeMethod(request.Method) {
		finish, err := s.Runtime.Begin(allowedWhileClosing(request.Method))
		if err != nil {
			s.write(w, nil, err, 409)
			return
		}
		defer finish()
		if s.blocksHandover(request.Method) {
			s.write(w, nil, orchestrator.ErrHandover, 409)
			return
		}
	}
	ctx := r.Context()
	if r.Header.Get("X-Vilox-Client") == "web" {
		ctx = context.WithValue(ctx, webRequestKey{}, true)
		if principal.IsOperator() && request.Method == "mock.select" {
			if values := r.Header.Values("X-Vilox-Mock-Selection"); len(values) != 0 {
				if len(values) != 1 || len(values[0]) != 64 {
					s.write(w, nil, errors.New("INVALID_METHOD_PARAMETERS"), 400)
					return
				}
				ctx = context.WithValue(ctx, mockSelectionKey{}, values[0])
			}
		}
	}
	// The first Studio snapshot and its event stream can overlap. Read
	// the cursor before the workspace list so a concurrent update is
	// observed by at least one of them.
	var cursor string
	if request.Method == "workspace.list" {
		cursor, e = s.Store.Seq(ctx)
		if e != nil {
			s.write(w, nil, e, http.StatusInternalServerError)
			return
		}
	}
	result, e := s.dispatch(ctx, principal, request)
	if owned, ok := result.(ownedResponse); ok {
		defer owned.release()
		result = owned.value
	}
	response := s.response(result, e, cursor)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}
