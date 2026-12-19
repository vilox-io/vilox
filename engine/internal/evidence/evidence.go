// Package evidence keeps transient image and tree bytes that the model needs
// during one attempt. Run reports never read this store: their screenshots and
// trees live in runs/<runId>/<caseId>/<deviceId>/.
//
// Two lanes share the store. Put writes transient runtime evidence: bytes live
// next to the state database under evidence/, indexed only in memory, and the
// directory is wiped when the owning process starts. PutDurable writes the
// observations an agent session records as references: bytes live in the state
// database as agent_evidence documents, owned by the session workspace, so a
// workspace removal deletes them with the session and no startup scan is ever
// needed. Durable IDs are content-addressed per workspace and kind because
// repeated reads of an unchanged screen must not duplicate storage.
package evidence

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/redact"
	"github.com/vilox-io/vilox/engine/internal/store"
)

const (
	modelEvidenceScreenshot      = "screenshot"
	modelEvidenceTree            = "tree"
	modelEvidenceNetworkFlow     = "network_flow"
	modelEvidenceBackendResponse = "backend_response"
	modelOmitted                 = "[omitted]"
	modelDepthLimit              = 32
)

var modelRedactionLimits = redact.Limits{MaxDepth: modelDepthLimit}

// durableKind is the state document kind for session-referenced observations.
// Startup runtime cleanup keeps exactly the documents owned by durable state,
// so this kind must stay in its keep list.
const durableKind = "agent_evidence"

// durableDoc is the persisted form of one session-referenced observation.
// Evidence rows are immutable and carry no version field: readers accept the
// exact shape written by the same product.
type durableDoc struct {
	Kind      string `json:"kind"`
	Hash      string `json:"hash"`
	Size      string `json:"size"`
	CreatedAt string `json:"createdAt"`
	Data      string `json:"data"`
}

type record struct {
	item      contracts.EvidenceItem
	workspace string
}

type Store struct {
	db    *store.Store
	root  string
	mu    sync.Mutex
	items map[string]record
}

func New(s *store.Store) (*Store, error) {
	root := filepath.Join(s.Root, "evidence")
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	// Evidence belongs to one Engine process. A previous process's files have
	// no in-memory index and can never be read again.
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(root, entry.Name())); err != nil {
			return nil, err
		}
	}
	return &Store{db: s, root: root, items: map[string]record{}}, nil
}

func (s *Store) Put(ctx context.Context, workspace, kind string, body []byte) (contracts.EvidenceItem, error) {
	if err := ctx.Err(); err != nil {
		return contracts.EvidenceItem{}, err
	}
	id := store.ID("ev")
	item := evidenceItem(id, workspace, kind, body, store.Now())
	if err := os.WriteFile(filepath.Join(s.root, id+".bin"), body, 0600); err != nil {
		return contracts.EvidenceItem{}, err
	}
	s.mu.Lock()
	s.items[id] = record{item: item, workspace: workspace}
	s.mu.Unlock()
	return item, nil
}

func evidenceItem(id, workspace, kind string, body []byte, createdAt string) contracts.EvidenceItem {
	sum := sha256.Sum256(body)
	return contracts.EvidenceItem{
		EvidenceID: id, WorkspaceID: workspace, Kind: kind,
		Hash: hex.EncodeToString(sum[:]), Size: strconv.Itoa(len(body)),
		CreatedAt: createdAt, Availability: "available",
	}
}

// durableID addresses one immutable observation inside one workspace. The
// workspace enters the digest because ownership is per workspace: identical
// screens in two workspaces never collapse into a row one of them cannot
// read, and deleting a workspace still removes exactly its own evidence.
func durableID(workspace, kind string, body []byte) string {
	prefix := append([]byte(workspace+"\x00"+kind+"\x00"), body...)
	sum := sha256.Sum256(prefix)
	return "ev_" + hex.EncodeToString(sum[:])
}

func writeDurable(ctx context.Context, db *store.Store, item contracts.EvidenceItem, body []byte) error {
	doc := durableDoc{
		Kind:      item.Kind,
		Hash:      item.Hash,
		Size:      item.Size,
		CreatedAt: item.CreatedAt,
		Data:      base64.StdEncoding.EncodeToString(body),
	}
	// An identical observation written twice converges on the same row. The
	// first write wins so createdAt stays the original capture time; bytes for
	// one content-addressed ID never differ, so a conflict needs no rewrite.
	err := db.Batch(ctx, []store.Doc{{Kind: durableKind, ID: item.EvidenceID, Workspace: item.WorkspaceID, Value: doc, CreateOnly: true}}, "", "", nil)
	if errors.Is(err, store.ErrConflict) {
		return nil
	}
	return err
}

// PutDurable persists one observation the agent session is about to record a
// reference for. Callers must only store compliant content: protected screens
// never reach this method and editable input values are cleared before the
// observation is preserved. Bytes are stored verbatim; reads return exactly
// what was written.
func (s *Store) PutDurable(ctx context.Context, workspace, kind string, body []byte) (contracts.EvidenceItem, error) {
	if err := ctx.Err(); err != nil {
		return contracts.EvidenceItem{}, err
	}
	item := evidenceItem(durableID(workspace, kind, body), workspace, kind, body, time.Now().UTC().Format(time.RFC3339Nano))
	if err := writeDurable(ctx, s.db, item, body); err != nil {
		return contracts.EvidenceItem{}, err
	}
	return item, nil
}

// Promote moves one transient item into durable storage under its
// content-addressed ID and returns the new reference. The transient copy is
// removed only after the durable write succeeds.
func (s *Store) Promote(ctx context.Context, id, workspace string) (contracts.EvidenceItem, error) {
	body, item, err := s.ReadOwned(ctx, id, workspace)
	if err != nil {
		return contracts.EvidenceItem{}, err
	}
	s.mu.Lock()
	_, transient := s.items[id]
	s.mu.Unlock()
	if !transient {
		return item, nil
	}
	promoted := evidenceItem(durableID(workspace, item.Kind, body), workspace, item.Kind, body, item.CreatedAt)
	if err := writeDurable(ctx, s.db, promoted, body); err != nil {
		return contracts.EvidenceItem{}, err
	}
	s.Delete(id)
	return promoted, nil
}

// readDurable loads one workspace-owned durable observation. ErrNotFound from
// the state store maps to the same EVIDENCE_NOT_FOUND callers see for a dead
// transient reference, while storage corruption surfaces as its own error
// rather than disguising itself as a missing reference.
func (s *Store) readDurable(ctx context.Context, id, workspace string) ([]byte, contracts.EvidenceItem, error) {
	var doc durableDoc
	if _, err := s.db.GetInWorkspace(ctx, durableKind, id, workspace, &doc); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, contracts.EvidenceItem{}, errors.New("EVIDENCE_NOT_FOUND")
		}
		return nil, contracts.EvidenceItem{}, err
	}
	body, err := base64.StdEncoding.DecodeString(doc.Data)
	if err != nil {
		return nil, contracts.EvidenceItem{}, err
	}
	item := contracts.EvidenceItem{
		EvidenceID: id, WorkspaceID: workspace, Kind: doc.Kind,
		Hash: doc.Hash, Size: doc.Size, CreatedAt: doc.CreatedAt,
		Availability: "available",
	}
	return body, item, nil
}

func (s *Store) ReadOwned(ctx context.Context, id, workspace string) ([]byte, contracts.EvidenceItem, error) {
	s.mu.Lock()
	value, ok := s.items[id]
	s.mu.Unlock()
	if !ok {
		return s.readDurable(ctx, id, workspace)
	}
	if value.workspace != workspace {
		return nil, contracts.EvidenceItem{}, errors.New("EVIDENCE_NOT_FOUND")
	}
	body, err := os.ReadFile(filepath.Join(s.root, id+".bin"))
	if err != nil {
		return nil, contracts.EvidenceItem{}, err
	}
	return body, value.item, nil
}

func (s *Store) ReadModelOwned(ctx context.Context, id, workspace string) ([]byte, contracts.EvidenceItem, error) {
	body, item, err := s.ReadOwned(ctx, id, workspace)
	if err != nil {
		return nil, contracts.EvidenceItem{}, err
	}
	sanitized, err := SanitizeModelPayload(item.Kind, body)
	if err != nil {
		return nil, contracts.EvidenceItem{}, err
	}
	return sanitized, item, nil
}

// Delete removes one transient item. Run reports keep their own copies under
// runs/<runId>/; this store only backs live model and attachment reads.
// Durable observations belong to their session workspace and are never
// deleted individually: removing them would orphan the session references
// that are the reason they exist. Workspace removal deletes the whole set.
func (s *Store) Delete(id string) {
	s.mu.Lock()
	delete(s.items, id)
	s.mu.Unlock()
	_ = os.Remove(filepath.Join(s.root, id+".bin"))
}

// SanitizeModelPayload enforces the evidence kinds and redaction boundary used
// whenever stored bytes enter a model prompt. Raw evidence remains untouched in
// the store so local reports keep their original hashes and diagnostic detail.
func SanitizeModelPayload(kind string, body []byte) ([]byte, error) {
	switch kind {
	case "request_body", "response_body":
		return nil, errors.New("MODEL_EVIDENCE_POLICY_DENIED")
	case modelEvidenceScreenshot:
		return append([]byte(nil), body...), nil
	case modelEvidenceTree, modelEvidenceNetworkFlow:
		return sanitizeStructuredEvidence(kind, body)
	case modelEvidenceBackendResponse:
		return sanitizeBackendResponse(body)
	default:
		return nil, errors.New("MODEL_EVIDENCE_KIND_DENIED")
	}
}

func sanitizeStructuredEvidence(kind string, body []byte) ([]byte, error) {
	value, err := decodeModelEvidenceJSON(body)
	if err != nil {
		return nil, errors.New("MODEL_EVIDENCE_INVALID")
	}
	switch value.(type) {
	case map[string]any, []any:
	default:
		return nil, errors.New("MODEL_EVIDENCE_INVALID")
	}
	encoded, err := json.Marshal(sanitizeEvidenceValue(value, kind, 0))
	if err != nil {
		return nil, errors.New("MODEL_EVIDENCE_INVALID")
	}
	return encoded, nil
}

func sanitizeBackendResponse(body []byte) ([]byte, error) {
	if len(bytes.TrimSpace(body)) == 0 {
		return []byte{}, nil
	}
	if value, err := decodeModelEvidenceJSON(body); err == nil {
		encoded, err := json.Marshal(sanitizeEvidenceValue(value, modelEvidenceBackendResponse, 0))
		if err != nil {
			return nil, errors.New("MODEL_EVIDENCE_INVALID")
		}
		return encoded, nil
	}
	return []byte(redact.RedactText(string(body))), nil
}

func decodeModelEvidenceJSON(body []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return nil, errors.New("trailing JSON value")
	}
	return value, nil
}

func modelField(fields map[string]any, normalized string) (any, bool) {
	for key, value := range fields {
		if redact.NormalizeKey(key) == normalized {
			return value, true
		}
	}
	return nil, false
}

func modelString(fields map[string]any, normalized string) string {
	value, _ := modelField(fields, normalized)
	text, _ := value.(string)
	return text
}

func modelBool(fields map[string]any, normalized string) bool {
	value, _ := modelField(fields, normalized)
	flag, _ := value.(bool)
	return flag
}

func isModelProtectedNode(fields map[string]any) bool {
	for _, marker := range []string{"protected", "sensitive", "secure"} {
		if modelBool(fields, marker) {
			return true
		}
	}
	protection := strings.ToLower(strings.TrimSpace(modelString(fields, "inputprotection")))
	if protection == "protected" {
		return true
	}
	if protection != "" && protection != "unknown" {
		return false
	}
	return modelBool(fields, "editable")
}

func protectedNodeContent(name string) bool {
	switch name {
	case "text", "label", "hint", "placeholder", "children", "value":
		return true
	}
	return false
}

func backendBodyField(name string) bool {
	switch name {
	case "body", "bodybase64", "rawbody", "requestbody", "requestbodybase64", "responsebody", "responsebodybase64":
		return true
	}
	return false
}

func networkBodyField(name string) bool {
	if strings.HasPrefix(name, "raw") || strings.HasSuffix(name, "raw") {
		return true
	}
	switch name {
	case "decoded", "encoded", "data":
		return true
	}
	for _, suffix := range []string{
		"body", "base64", "payload", "payloads", "content", "contents",
		"bodybytes", "bodydata", "bodyform", "bodyjson", "bodyparams", "bodytext", "bodyxml",
		"payloadbytes", "payloaddata", "contentbytes", "contentdata",
		"requestbytes", "responsebytes", "requestdata", "responsedata",
		"wire", "wirebytes",
	} {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

func networkHeaderField(name string) bool {
	return strings.HasSuffix(name, "header") || strings.HasSuffix(name, "headers")
}

func networkQueryField(name string) bool {
	if strings.HasSuffix(name, "query") || strings.HasSuffix(name, "querystring") ||
		strings.HasSuffix(name, "querystrings") || strings.HasSuffix(name, "queryparams") ||
		strings.HasSuffix(name, "queryparameters") || strings.HasSuffix(name, "params") {
		return true
	}
	switch name {
	case "query", "querystring", "querystrings", "queryparams", "queryparameters", "params":
		return true
	}
	return false
}

func networkContentField(name string) bool {
	if networkBodyField(name) || networkHeaderField(name) || networkQueryField(name) {
		return true
	}
	if strings.HasSuffix(name, "trailer") || strings.HasSuffix(name, "trailers") ||
		strings.HasSuffix(name, "cookie") || strings.HasSuffix(name, "cookies") ||
		strings.HasSuffix(name, "values") || strings.HasSuffix(name, "sections") ||
		strings.HasSuffix(name, "fields") {
		return true
	}
	switch name {
	case "trailer", "trailers", "cookie", "cookies", "setcookie", "setcookies",
		"values", "sections", "fields", "formdata":
		return true
	}
	return false
}

func isNetworkPresenceFlag(name string) bool {
	var trimmed string
	switch {
	case strings.HasPrefix(name, "has"):
		trimmed = strings.TrimPrefix(name, "has")
	case strings.HasPrefix(name, "is"):
		trimmed = strings.TrimPrefix(name, "is")
	default:
		return false
	}
	switch trimmed {
	case "body", "header", "headers", "trailer", "trailers", "query", "querystring",
		"queryparams", "queryparameters", "cookie", "cookies", "raw", "payload",
		"content", "data", "encoded", "decoded":
		return true
	}
	return false
}

func isNetworkDiagnosticValue(name string, value any) bool {
	switch value.(type) {
	case bool:
		if isNetworkPresenceFlag(name) {
			return true
		}
		switch name {
		case "requestbodybase64", "responsebodybase64":
			return true
		}
	case json.Number, float64, int, int64:
		for _, suffix := range []string{"bytes", "count", "length", "size"} {
			if strings.HasSuffix(name, suffix) {
				return true
			}
		}
	}
	return false
}

func sanitizeEvidenceValue(value any, kind string, depth int) any {
	if depth > modelDepthLimit {
		return redact.DepthTruncated
	}
	switch typed := value.(type) {
	case map[string]any:
		return sanitizeEvidenceMap(typed, kind, depth)
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, sanitizeEvidenceValue(item, kind, depth+1))
		}
		return out
	case string:
		return redact.RedactText(typed)
	default:
		return value
	}
}

func sanitizeEvidenceMap(fields map[string]any, kind string, depth int) map[string]any {
	protected := kind == modelEvidenceTree && isModelProtectedNode(fields)
	out := make(map[string]any, len(fields))
	for key, item := range fields {
		name := redact.NormalizeKey(key)
		if protected && protectedNodeContent(name) {
			continue
		}
		if kind == modelEvidenceBackendResponse && backendBodyField(name) {
			out[key] = modelOmitted
			continue
		}
		if kind == modelEvidenceNetworkFlow && networkContentField(name) && !isNetworkDiagnosticValue(name, item) {
			continue
		}
		if result, handled := redact.SanitizeFieldValue(key, item, modelRedactionLimits, depth+1); handled {
			out[key] = result
			continue
		}
		out[key] = sanitizeEvidenceValue(item, kind, depth+1)
	}
	if kind == modelEvidenceNetworkFlow {
		addNetworkDiagnostics(fields, out)
	}
	return out
}

func addNetworkDiagnostics(fields, out map[string]any) {
	var headerCount, queryCount, fieldCount, sectionCount int
	var headers, query, values, sections, body, hasBody bool
	for key, item := range fields {
		name := redact.NormalizeKey(key)
		if isNetworkDiagnosticValue(name, item) {
			continue
		}
		switch {
		case networkHeaderField(name):
			headers = true
			if count, ok := modelCount(item); ok {
				headerCount += count
			}
		case networkQueryField(name):
			query = true
			if count, ok := modelCount(item); ok {
				queryCount += count
			}
		case name == "values" || strings.HasSuffix(name, "values"):
			values = true
			if count, ok := modelCount(item); ok {
				fieldCount += count
			}
		case name == "sections" || strings.HasSuffix(name, "sections"):
			sections = true
			if count, ok := modelCount(item); ok {
				sectionCount += count
			}
		case networkBodyField(name):
			body = true
			if !isEmptyModelValue(item) {
				hasBody = true
			}
		}
	}
	if headers {
		if _, exists := modelField(out, "headercount"); !exists {
			out["headerCount"] = headerCount
		}
	}
	if query {
		if _, exists := modelField(out, "querycount"); !exists {
			out["queryCount"] = queryCount
		}
	}
	if values {
		if _, exists := modelField(out, "fieldcount"); !exists {
			out["fieldCount"] = fieldCount
		}
	}
	if sections {
		if _, exists := modelField(out, "sectioncount"); !exists {
			out["sectionCount"] = sectionCount
		}
	}
	if body {
		if _, exists := modelField(out, "hasbody"); !exists {
			out["hasBody"] = hasBody
		}
	}
	for _, name := range []string{"url", "urlpreview"} {
		raw, ok := modelField(fields, name)
		if !ok {
			continue
		}
		text, ok := raw.(string)
		if !ok {
			break
		}
		clean, host, path := redact.SanitizeURL(text, false)
		if _, exists := modelField(out, "url"); !exists {
			out["url"] = clean
		}
		if _, exists := modelField(out, "host"); !exists && host != "" {
			out["host"] = redact.RedactText(host)
		}
		if _, exists := modelField(out, "path"); !exists && path != "" {
			out["path"] = redact.RedactText(path)
		}
		break
	}
}

func modelCount(value any) (int, bool) {
	switch typed := value.(type) {
	case map[string]any:
		return len(typed), true
	case []any:
		return len(typed), true
	default:
		return 0, false
	}
}

func isEmptyModelValue(value any) bool {
	switch typed := value.(type) {
	case nil:
		return true
	case string:
		return typed == ""
	case map[string]any:
		return len(typed) == 0
	case []any:
		return len(typed) == 0
	default:
		return false
	}
}
