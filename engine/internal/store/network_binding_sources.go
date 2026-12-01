package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"dev.vilox/engine/internal/contracts"
)

type NetworkSourceKind string

const (
	NetworkSourceIngress       NetworkSourceKind = "ingress"
	NetworkSourceAndroidNative NetworkSourceKind = "android_native"
	NetworkSourceHarmonyNative NetworkSourceKind = "harmony_native"
	NetworkSourceIOSPacket     NetworkSourceKind = "ios_packet"
	NetworkSourceHostCapture   NetworkSourceKind = "host_capture"
	NetworkSourceHostRoute     NetworkSourceKind = "host_route"
)

func (k NetworkSourceKind) valid() bool {
	switch k {
	case NetworkSourceIngress,
		NetworkSourceAndroidNative,
		NetworkSourceHarmonyNative,
		NetworkSourceIOSPacket,
		NetworkSourceHostCapture,
		NetworkSourceHostRoute:
		return true
	default:
		return false
	}
}

// NetworkBindingSource links one rules binding to its unchanged birth source.
// Only the producer's actual source join can change active to retired. Sealing
// or advancing a rules binding does not retire this association.
type NetworkBindingSource struct {
	WorkspaceID           string            `json:"workspaceId"`
	BindingID             string            `json:"bindingId"`
	SessionID             string            `json:"sessionId"`
	DeviceID              string            `json:"deviceId"`
	RulesGeneration       string            `json:"rulesGeneration"`
	OwnerScope            string            `json:"ownerScope"`
	OwnerID               string            `json:"ownerId"`
	AttemptID             string            `json:"attemptId"`
	SourceID              string            `json:"sourceId"`
	SourceBindingID       string            `json:"sourceBindingId"`
	SourceRulesGeneration string            `json:"sourceRulesGeneration"`
	SourceGeneration      string            `json:"sourceGeneration"`
	GrantHash             string            `json:"grantHash"`
	SourceKind            NetworkSourceKind `json:"sourceKind"`
	CaptureID             string            `json:"captureId"`
	TunnelID              string            `json:"tunnelId"`
	NativeConnectionID    string            `json:"nativeConnectionId"`
	State                 string            `json:"state"`
	RetiredAt             string            `json:"retiredAt"`
}

// NetworkFlowSource is immutable and is published with its Flow transaction.
// Its owner is the selected rules binding, not a rewritten transport receipt.
type NetworkFlowSource struct {
	HTTP2OriginEvidenceRef string                   `json:"http2OriginEvidenceRef"`
	FlowID                 string                   `json:"flowId"`
	WorkspaceID            string                   `json:"workspaceId"`
	BindingID              string                   `json:"bindingId"`
	SessionID              string                   `json:"sessionId"`
	DeviceID               string                   `json:"deviceId"`
	RulesGeneration        string                   `json:"rulesGeneration"`
	OwnerScope             string                   `json:"ownerScope"`
	OwnerID                string                   `json:"ownerId"`
	AttemptID              string                   `json:"attemptId"`
	SourceID               string                   `json:"sourceId"`
	SourceBindingID        string                   `json:"sourceBindingId"`
	SourceRulesGeneration  string                   `json:"sourceRulesGeneration"`
	SourceGeneration       string                   `json:"sourceGeneration"`
	GrantHash              string                   `json:"grantHash"`
	SourceKind             NetworkSourceKind        `json:"sourceKind"`
	CaptureID              string                   `json:"captureId"`
	TunnelID               string                   `json:"tunnelId"`
	NativeConnectionID     string                   `json:"nativeConnectionId"`
	Admission              *NetworkRequestAdmission `json:"admission,omitempty"`
}

func NetworkBindingSourceID(workspace, binding, source string) string {
	data, _ := json.Marshal([3]string{workspace, binding, source})
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

func validNetworkSourceOwner(workspace, binding, session, device, rules, scope, owner, attempt, source, sourceBinding, sourceRules, grant string) bool {
	// A host proxy opened without a device has a manual session-owned source.
	// Device-less sources are valid only for that existing host-proxy shape.
	hostProxy := scope == "manual" && owner == session
	return workspace != "" && binding != "" && session != "" && (device != "" || hostProxy) && rules != "" &&
		(scope == "manual" || scope == "run") && owner != "" && (scope != "run" || attempt != "") &&
		source != "" && sourceBinding != "" && sourceRules != "" && grant != ""
}
func (s NetworkBindingSource) valid() bool {
	if !validNetworkSourceOwner(s.WorkspaceID, s.BindingID, s.SessionID, s.DeviceID, s.RulesGeneration, s.OwnerScope, s.OwnerID, s.AttemptID, s.SourceID, s.SourceBindingID, s.SourceRulesGeneration, s.GrantHash) {
		return false
	}
	if !s.SourceKind.valid() {
		return false
	}
	if s.State == "active" {
		return s.RetiredAt == ""
	}
	if s.State != "retired" || s.RetiredAt == "" {
		return false
	}
	_, err := time.Parse(time.RFC3339Nano, s.RetiredAt)
	return err == nil
}

// Separate names install these indexes/roots on existing stores without
// replacing prior trigger definitions or projecting historical associations.
const networkBindingSourcesSchema = `
CREATE INDEX IF NOT EXISTS docs_network_binding_source_binding ON docs(workspace,json_extract(body,'$.bindingId'),json_extract(body,'$.state'),id) WHERE kind='network_binding_source';
CREATE INDEX IF NOT EXISTS docs_network_binding_source_source ON docs(workspace,json_extract(body,'$.sourceId'),json_extract(body,'$.state'),id) WHERE kind='network_binding_source';
CREATE INDEX IF NOT EXISTS docs_network_binding_source_capture ON docs(workspace,json_extract(body,'$.captureId'),json_extract(body,'$.state'),id) WHERE kind='network_binding_source';
CREATE INDEX IF NOT EXISTS docs_network_binding_source_state ON docs(workspace,json_extract(body,'$.state'),id) WHERE kind='network_binding_source';
CREATE INDEX IF NOT EXISTS docs_network_binding_source_native ON docs(workspace,json_extract(body,'$.nativeConnectionId')) WHERE kind='network_binding_source' AND json_extract(body,'$.nativeConnectionId')!='';
CREATE INDEX IF NOT EXISTS docs_network_binding_source_roots ON docs(workspace,json_extract(body,'$.bindingId')) WHERE kind='network_binding_source' AND json_extract(body,'$.sourceKind')!='ingress';
CREATE TRIGGER IF NOT EXISTS network_source_evidence_revision_insert AFTER INSERT ON docs WHEN NEW.kind IN ('network_binding_source','network_flow_source') AND NEW.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(NEW.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS network_source_evidence_revision_update AFTER UPDATE ON docs WHEN NEW.kind IN ('network_binding_source','network_flow_source') AND NEW.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(NEW.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
 INSERT INTO evidence_reference_revision SELECT OLD.workspace,1 WHERE OLD.workspace!='' AND OLD.workspace!=NEW.workspace ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS network_source_evidence_revision_delete AFTER DELETE ON docs WHEN OLD.kind IN ('network_binding_source','network_flow_source') AND OLD.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(OLD.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;`

// One synchronous recording boundary may retain verified row decodes. Every
// query still reads its complete current SQL result and compares the current
// raw bytes; membership, retirement and owner decisions are never cached.
type networkBindingSourceReadReuseKey struct{}

type verifiedNetworkBindingSourceRow struct {
	raw    []byte
	source NetworkBindingSource
	charge int
}

type NetworkBindingSourceReadReuseStats struct {
	Queries, Rows, DecodeHits, Decodes, ChangedRows, RetainedBytes int
	QueryNanos, DecodeNanos                                        int64
}

type NetworkBindingSourceReadReuse struct {
	workspace string
	acquire   func(int) bool
	release   func(int)
	rows      map[string]verifiedNetworkBindingSourceRow
	stats     NetworkBindingSourceReadReuseStats
}

func WithNetworkBindingSourceReadReuse(ctx context.Context, workspace string, acquire func(int) bool, release func(int)) (context.Context, *NetworkBindingSourceReadReuse) {
	reuse := &NetworkBindingSourceReadReuse{workspace: workspace, acquire: acquire, release: release, rows: map[string]verifiedNetworkBindingSourceRow{}}
	return context.WithValue(ctx, networkBindingSourceReadReuseKey{}, reuse), reuse
}

func (r *NetworkBindingSourceReadReuse) Stats() NetworkBindingSourceReadReuseStats { return r.stats }

func (r *NetworkBindingSourceReadReuse) Close() {
	r.release(r.stats.RetainedBytes)
	r.stats.RetainedBytes = 0
	r.rows = nil
}

func (r *NetworkBindingSourceReadReuse) decode(workspace, id string, raw []byte) (NetworkBindingSource, error) {
	if r != nil {
		r.stats.Rows++
		if original, ok := r.rows[id]; ok && bytes.Equal(original.raw, raw) {
			r.stats.DecodeHits++
			return original.source, nil
		}
	}
	started := time.Now()
	var source NetworkBindingSource
	err := contracts.DecodeJSON(raw, &source)
	if err == nil && (!source.valid() || source.WorkspaceID != workspace || id != NetworkBindingSourceID(workspace, source.BindingID, source.SourceID)) {
		err = errors.New("NETWORK_BINDING_SOURCE_INVALID")
	}
	if r != nil {
		r.stats.Decodes++
		r.stats.DecodeNanos += time.Since(started).Nanoseconds()
	}
	if err != nil {
		return source, err
	}
	if r != nil && r.rows != nil {
		// Retain the raw copy and decoded strings, plus the fixed row/map entry.
		// A decoded and validated row is still usable when reuse cannot retain it.
		charge := 2*len(raw) + 512
		if !r.acquire(charge) {
			return source, nil
		}
		old, existed := r.rows[id]
		r.rows[id] = verifiedNetworkBindingSourceRow{raw: bytes.Clone(raw), source: source, charge: charge}
		r.stats.RetainedBytes += charge
		if existed {
			r.stats.ChangedRows++
			r.release(old.charge)
			r.stats.RetainedBytes -= old.charge
		}
	}
	return source, nil
}

func (s *Store) NetworkBindingSources(ctx context.Context, workspace, binding string) ([]NetworkBindingSource, error) {
	return s.networkBindingSources(ctx, workspace, "bindingId", binding, "docs_network_binding_source_binding")
}
func (s *Store) NetworkSourceBindings(ctx context.Context, workspace, source string) ([]NetworkBindingSource, error) {
	return s.networkBindingSources(ctx, workspace, "sourceId", source, "docs_network_binding_source_source")
}

// The ingress owner publishes this event in the transaction that retires its
// binding associations, after the physical source and protocol work join.
func (s *Store) NetworkIngressRetiredSequence(ctx context.Context, workspace, source string) (int64, error) {
	var sequence int64
	err := s.reader(ctx).QueryRowContext(ctx, `SELECT COALESCE(MIN(seq),0) FROM events
 WHERE workspace=? AND kind='network.ingress_retired' AND subject=?`, workspace, source).Scan(&sequence)
	return sequence, err
}

func (s *Store) NetworkCaptureBindings(ctx context.Context, workspace, capture string) ([]NetworkBindingSource, error) {
	return s.networkBindingSources(ctx, workspace, "captureId", capture, "docs_network_binding_source_capture")
}

// Resolve only rows that can own this native connection. An explicitly linked
// capture can have admitted the transport under another rules binding.
func (s *Store) NetworkNativeTransportSources(ctx context.Context, workspace, binding, native string) ([]NetworkBindingSource, error) {
	if workspace == "" || binding == "" || native == "" {
		return nil, errors.New("NETWORK_SOURCE_QUERY_INVALID")
	}
	return s.readNetworkBindingSources(ctx, workspace, `SELECT source.id, source.body
 FROM docs AS source INDEXED BY docs_network_binding_source_native
 WHERE source.kind='network_binding_source' AND source.workspace=? AND json_extract(source.body,'$.nativeConnectionId')!=''
 AND json_extract(source.body,'$.nativeConnectionId')=? AND json_extract(source.body,'$.tunnelId')!=''
 AND (json_extract(source.body,'$.bindingId')=? OR (json_extract(source.body,'$.captureId')!='' AND EXISTS (
   SELECT 1 FROM docs AS link INDEXED BY docs_network_binding_source_binding
   WHERE link.kind='network_binding_source' AND link.workspace=source.workspace
   AND json_extract(link.body,'$.bindingId')=? AND json_extract(link.body,'$.captureId')=json_extract(source.body,'$.captureId')
 ))) ORDER BY json_extract(source.body,'$.state'),source.id`, workspace, native, binding, binding)
}

// Host-source classification needs the original roots and this exact ingress.
// Other ingress rows on the same attempt cannot classify this connection.
func (s *Store) NetworkNativeSourceAndRoots(ctx context.Context, workspace, binding, native string) ([]NetworkBindingSource, error) {
	if workspace == "" || binding == "" || native == "" {
		return nil, errors.New("NETWORK_SOURCE_QUERY_INVALID")
	}
	return s.readNetworkBindingSources(ctx, workspace, `SELECT id,body FROM docs INDEXED BY docs_network_binding_source_roots
 WHERE kind='network_binding_source' AND workspace=? AND json_extract(body,'$.bindingId')=? AND json_extract(body,'$.sourceKind')!='ingress'
 UNION ALL
 SELECT id,body FROM docs INDEXED BY docs_network_binding_source_native
 WHERE kind='network_binding_source' AND workspace=? AND json_extract(body,'$.nativeConnectionId')!=''
 AND json_extract(body,'$.nativeConnectionId')=? AND json_extract(body,'$.bindingId')=? AND json_extract(body,'$.sourceKind')='ingress'`,
		workspace, binding, workspace, native, binding)
}

// Retention reads only explicit active associations via the workspace/state
// index. Absence never creates a relationship or changes a source's state.
func (s *Store) ActiveNetworkBindingSources(ctx context.Context, workspace string) ([]NetworkBindingSource, error) {
	return s.networkBindingSources(ctx, workspace, "state", "active", "docs_network_binding_source_state")
}
func (s *Store) networkBindingSources(ctx context.Context, workspace, field, value, index string) ([]NetworkBindingSource, error) {
	if workspace == "" || value == "" {
		return nil, errors.New("NETWORK_SOURCE_QUERY_INVALID")
	}
	// field/index are fixed by the owning methods, never caller-supplied SQL.
	return s.readNetworkBindingSources(ctx, workspace, `SELECT id,body FROM docs INDEXED BY `+index+`
 WHERE kind='network_binding_source' AND workspace=? AND json_extract(body,'$.`+field+`')=?
 ORDER BY json_extract(body,'$.state'),id`, workspace, value)
}

func (s *Store) readNetworkBindingSources(ctx context.Context, workspace, query string, args ...any) ([]NetworkBindingSource, error) {
	reuse, _ := ctx.Value(networkBindingSourceReadReuseKey{}).(*NetworkBindingSourceReadReuse)
	if reuse != nil {
		if reuse.workspace != workspace {
			return nil, errors.New("NETWORK_BINDING_SOURCE_READ_OWNER_CHANGED")
		}
		reuse.stats.Queries++
		started := time.Now()
		// Inclusive query time contains SQL, scanning and any decode misses.
		defer func() { reuse.stats.QueryNanos += time.Since(started).Nanoseconds() }()
	}
	rows, err := s.reader(ctx).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []NetworkBindingSource{}
	for rows.Next() {
		var id string
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		source, err := reuse.decode(workspace, id, raw)
		if err != nil {
			return nil, err
		}
		result = append(result, source)
	}
	return result, rows.Err()
}

func (s *Store) GetNetworkFlowSource(ctx context.Context, workspace, flowID string) (NetworkFlowSource, error) {
	var source NetworkFlowSource
	if workspace == "" || flowID == "" {
		return source, errors.New("NETWORK_SOURCE_QUERY_INVALID")
	}
	_, err := s.GetInWorkspace(ctx, "network_flow_source", flowID, workspace, &source)
	if err != nil {
		return source, err
	}
	if source.FlowID != flowID || source.WorkspaceID != workspace || source.BindingID == "" || source.SessionID == "" || !source.SourceKind.valid() {
		return source, errors.New("NETWORK_FLOW_SOURCE_INVALID")
	}
	return source, nil
}
