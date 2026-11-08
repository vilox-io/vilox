package hub

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"

	jsonschema "github.com/santhosh-tekuri/jsonschema/v6"
)

type methodSchema struct {
	params, result *jsonschema.Schema
	mutates        bool
}
type validator struct {
	request, response *jsonschema.Schema
	methods           map[string]methodSchema
	errors            map[string]errorSpec
}
type errorSpec struct {
	HTTPStatus int    `json:"httpStatus"`
	Category   string `json:"category"`
	Effect     string `json:"effect"`
	Retryable  bool   `json:"retryable"`
	Message    string `json:"message"`
}
type closedLoader struct{}

func (closedLoader) Load(string) (any, error) { return nil, fail("HUB_EXTERNAL_SCHEMA_FORBIDDEN") }
func loadValidator(path string) (*validator, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if err = d.Decode(&doc); err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.UseLoader(closedLoader{})
	const base = "https://dev.vilox/hub.schema.json"
	if err = c.AddResource(base, doc); err != nil {
		return nil, err
	}
	v := &validator{methods: map[string]methodSchema{}}
	catalog, err := c.Compile(base + "#/$defs/ErrorCatalog")
	if err != nil {
		return nil, err
	}
	if err = catalog.Validate(doc["x-errors"]); err != nil {
		return nil, err
	}
	if err = json.Unmarshal(encode(doc["x-errors"]), &v.errors); err != nil || len(v.errors) == 0 || v.errors["HUB_INTERNAL"].HTTPStatus != 500 {
		return nil, fail("HUB_SCHEMA_INVALID")
	}
	if v.request, err = c.Compile(base + "#/$defs/Request"); err != nil {
		return nil, err
	}
	if v.response, err = c.Compile(base + "#/$defs/Response"); err != nil {
		return nil, err
	}
	methods, ok := doc["x-methods"].(map[string]any)
	if !ok {
		return nil, fail("HUB_SCHEMA_INVALID")
	}
	for name, raw := range methods {
		m, ok := raw.(map[string]any)
		if !ok {
			return nil, fail("HUB_SCHEMA_INVALID")
		}
		p, e := c.Compile(base + "#/x-methods/" + name + "/params")
		if e != nil {
			return nil, e
		}
		r, e := c.Compile(base + "#/x-methods/" + name + "/result")
		if e != nil {
			return nil, e
		}
		mutates, ok := m["mutates"].(bool)
		if !ok {
			return nil, fail("HUB_SCHEMA_INVALID")
		}
		v.methods[name] = methodSchema{p, r, mutates}
	}
	return v, nil
}
func valid(s *jsonschema.Schema, b []byte) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var x any
	if e := d.Decode(&x); e != nil {
		return e
	}
	if e := d.Decode(new(any)); e != io.EOF {
		return fail("HUB_INVALID_REQUEST")
	}
	return s.Validate(x)
}

func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path != "/v1/rpc" || r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if token == r.Header.Get("Authorization") || token == "" {
		h.writeError(w, "", fail("HUB_UNAUTHORIZED"))
		return
	}
	p, err := h.authenticate(r.Context(), token)
	if err != nil {
		h.writeError(w, "", err)
		return
	}
	limit := h.config.MaxArtifactBytes/3*4 + (2 << 20)
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		h.writeError(w, "", fail("HUB_REQUEST_TOO_LARGE"))
		return
	}
	var req Request
	if err = valid(h.schemas.request, b); err != nil {
		h.writeError(w, "", fail("HUB_INVALID_REQUEST"))
		return
	}
	if err = json.Unmarshal(b, &req); err != nil {
		h.writeError(w, "", fail("HUB_INVALID_REQUEST"))
		return
	}
	m, ok := h.schemas.methods[req.Method]
	if !ok {
		h.writeError(w, req.RequestID, fail("HUB_METHOD_UNSUPPORTED"))
		return
	}
	if err = valid(m.params, req.Params); err != nil {
		h.writeError(w, req.RequestID, fail("HUB_INVALID_PARAMS"))
		return
	}
	tx, err := h.db.BeginTx(r.Context(), nil)
	if err != nil {
		h.writeError(w, req.RequestID, err)
		return
	}
	defer tx.Rollback()
	if err = h.authorize(tx, p, req); err != nil {
		h.writeError(w, req.RequestID, err)
		return
	}
	if err = h.expire(tx, h.now().UnixMilli()); err != nil {
		h.writeError(w, req.RequestID, err)
		return
	}
	var normalized any
	d := json.NewDecoder(bytes.NewReader(encode(req)))
	d.UseNumber()
	_ = d.Decode(&normalized)
	hash := digest(encode(normalized))
	if m.mutates {
		var oldHash string
		var old []byte
		err = tx.QueryRow("SELECT hash,response FROM requests WHERE principal=? AND id=?", p.id, req.RequestID).Scan(&oldHash, &old)
		if err == nil {
			if oldHash != hash {
				h.writeError(w, req.RequestID, fail("HUB_REQUEST_CONFLICT"))
				return
			}
			if err = tx.Commit(); err != nil {
				h.writeError(w, req.RequestID, fail("HUB_RESULT_UNCONFIRMED"))
				return
			}
			var response Response
			if err = json.Unmarshal(old, &response); err != nil {
				h.writeError(w, req.RequestID, err)
				return
			}
			h.writeResponse(w, old, response.Error)
			return
		}
		if !errors.Is(err, sql.ErrNoRows) {
			h.writeError(w, req.RequestID, err)
			return
		}
	}
	if _, err = tx.Exec("SAVEPOINT operation"); err != nil {
		h.writeError(w, req.RequestID, err)
		return
	}
	result, operationErr := h.dispatch(tx, p, req)
	response := Response{Protocol: Protocol, RequestID: req.RequestID}
	if operationErr == nil {
		response.Result = encode(result)
		if err = valid(m.result, response.Result); err != nil {
			h.writeError(w, req.RequestID, fail("HUB_RESULT_SCHEMA_INVALID"))
			return
		}
	} else {
		if _, err = tx.Exec("ROLLBACK TO operation"); err != nil {
			h.writeError(w, req.RequestID, err)
			return
		}
		var e *Error
		if !errors.As(operationErr, &e) {
			h.writeError(w, req.RequestID, operationErr)
			return
		}
		response.Error, _ = h.publicError(e)
	}
	out := encode(response)
	if err = valid(h.schemas.response, out); err != nil {
		h.writeError(w, req.RequestID, fail("HUB_RESULT_SCHEMA_INVALID"))
		return
	}
	if m.mutates {
		if _, err = tx.Exec("INSERT INTO requests VALUES(?,?,?,?,?,?,?)", p.id, req.RequestID, req.Method, hash, req.TeamID, req.ProjectID, out); err != nil {
			h.writeError(w, req.RequestID, err)
			return
		}
	}
	if err = tx.Commit(); err != nil {
		h.writeError(w, req.RequestID, fail("HUB_RESULT_UNCONFIRMED"))
		return
	}
	h.writeResponse(w, out, response.Error)
}
func (h *Hub) publicError(err error) (*Error, int) {
	var e *Error
	if !errors.As(err, &e) {
		e = &Error{Code: "HUB_INTERNAL"}
	}
	spec, ok := h.schemas.errors[e.Code]
	if !ok {
		e = &Error{Code: "HUB_INTERNAL"}
		spec = h.schemas.errors[e.Code]
	}
	return &Error{Code: e.Code, Message: spec.Message, Category: spec.Category, Effect: spec.Effect, Retryable: spec.Retryable}, spec.HTTPStatus
}
func (h *Hub) writeResponse(w http.ResponseWriter, b []byte, e *Error) {
	if e != nil {
		_, status := h.publicError(e)
		w.WriteHeader(status)
	}
	w.Write(b)
}
func (h *Hub) writeError(w http.ResponseWriter, request string, err error) {
	e, _ := h.publicError(err)
	h.writeResponse(w, encode(Response{Protocol: Protocol, RequestID: request, Error: e}), e)
}

func (h *Hub) authorize(tx *sql.Tx, p principal, r Request) error {
	if r.Method == "requests.get" && p.kind == "owner" && r.TeamID == "" {
		return nil
	}
	if r.Method == "teams.create" {
		if p.kind != "owner" {
			return fail("HUB_FORBIDDEN")
		}
		return nil
	}
	if r.TeamID == "" {
		return fail("HUB_TEAM_REQUIRED")
	}
	var team string
	if err := tx.QueryRow("SELECT id FROM teams WHERE id=?", r.TeamID).Scan(&team); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fail("HUB_NOT_FOUND")
		}
		return err
	}
	teamOnly := strings.HasPrefix(r.Method, "members.") || strings.HasPrefix(r.Method, "projects.") || strings.HasPrefix(r.Method, "agents.") || r.Method == "requests.get"
	if !teamOnly {
		if r.ProjectID == "" {
			return fail("HUB_PROJECT_REQUIRED")
		}
		if err := projectExists(tx, r.TeamID, r.ProjectID); err != nil {
			return err
		}
	}
	agentOnly := r.Method == "agents.heartbeat" || r.Method == "tasks.claim" || r.Method == "tasks.owned" || r.Method == "tasks.dispatch" || r.Method == "tasks.cancelDispatch" || r.Method == "tasks.renew" || r.Method == "tasks.bind" || r.Method == "tasks.complete" || r.Method == "artifacts.put"
	if agentOnly {
		return agentAccess(tx, p, r.TeamID, r.ProjectID)
	}
	if p.kind == "agent" && (r.Method == "tasks.get" || r.Method == "requests.get" || r.Method == "versions.get" || r.Method == "artifacts.get") {
		return agentAccess(tx, p, r.TeamID, r.ProjectID)
	}
	admin := r.Method == "members.put" || r.Method == "members.remove" || r.Method == "members.list" || r.Method == "agents.register" || r.Method == "agents.list" || r.Method == "projects.create"
	return access(tx, p, r.TeamID, r.ProjectID, h.schemas.methods[r.Method].mutates, admin)
}
