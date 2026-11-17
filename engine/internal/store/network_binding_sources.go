package store

import (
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
	return workspace != "" && binding != "" && session != "" && device != "" && rules != "" &&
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

func (s *Store) NetworkBindingSources(ctx context.Context, workspace, binding string) ([]NetworkBindingSource, error) {
	return s.networkBindingSources(ctx, workspace, "bindingId", binding, "docs_network_binding_source_binding")
}
func (s *Store) NetworkSourceBindings(ctx context.Context, workspace, source string) ([]NetworkBindingSource, error) {
	return s.networkBindingSources(ctx, workspace, "sourceId", source, "docs_network_binding_source_source")
}
func (s *Store) NetworkCaptureBindings(ctx context.Context, workspace, capture string) ([]NetworkBindingSource, error) {
	return s.networkBindingSources(ctx, workspace, "captureId", capture, "docs_network_binding_source_capture")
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
	rows, err := s.reader(ctx).QueryContext(ctx, `SELECT id,body FROM docs INDEXED BY `+index+`
 WHERE kind='network_binding_source' AND workspace=? AND json_extract(body,'$.`+field+`')=?
 ORDER BY json_extract(body,'$.state'),id`, workspace, value)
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
		var source NetworkBindingSource
		if err := contracts.DecodeJSON(raw, &source); err != nil {
			return nil, err
		}
		if !source.valid() || source.WorkspaceID != workspace || id != NetworkBindingSourceID(workspace, source.BindingID, source.SourceID) {
			return nil, errors.New("NETWORK_BINDING_SOURCE_INVALID")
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
	if source.FlowID != flowID || source.WorkspaceID != workspace || !validNetworkSourceOwner(source.WorkspaceID, source.BindingID, source.SessionID, source.DeviceID, source.RulesGeneration, source.OwnerScope, source.OwnerID, source.AttemptID, source.SourceID, source.SourceBindingID, source.SourceRulesGeneration, source.GrantHash) || !source.SourceKind.valid() {
		return source, errors.New("NETWORK_FLOW_SOURCE_INVALID")
	}
	return source, nil
}
