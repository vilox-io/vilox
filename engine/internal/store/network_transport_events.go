package store

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
)

const NetworkTransportChunkEvent = "network.transport_chunk_committed"
const NetworkTransportRetiredEvent = "network.transport_capture_retired"
const NetworkTCPHostRetiredEvent = "network.tcp_host_retired"
const NetworkTCPNativeRetiredEvent = "network.tcp_native_retired"

// The original binding owns these immutable byte-stream publications. This is
// storage provenance, not an HTTP Flow or an independent capture authority.
type NetworkTransportIdentity struct {
	WorkspaceID        string `json:"workspaceId"`
	SessionID          string `json:"sessionId"`
	BindingID          string `json:"bindingId"`
	DeviceID           string `json:"deviceId"`
	Generation         string `json:"generation"`
	OwnerScope         string `json:"ownerScope"`
	OwnerID            string `json:"ownerId"`
	AttemptID          string `json:"attemptId,omitempty"`
	TunnelID           string `json:"tunnelId"`
	NativeConnectionID string `json:"nativeConnectionId"`
}

func (i NetworkTransportIdentity) MatchesBinding(workspace string, b contracts.Binding) bool {
	return i.WorkspaceID == workspace && i.SessionID == b.SessionID && i.BindingID == b.BindingID &&
		i.DeviceID == b.DeviceID && i.Generation == b.Revision && i.OwnerScope == b.OwnerScope &&
		i.OwnerID == b.OwnerID && i.AttemptID == b.AttemptID
}

type NetworkTransportEvidenceRecord struct {
	NetworkTransportIdentity
	Kind                   string                         `json:"kind"`
	StreamLayer            string                         `json:"streamLayer,omitempty"`
	Direction              string                         `json:"direction,omitempty"`
	Sequence               int64                          `json:"sequence,omitempty"`
	Offset                 int64                          `json:"offset,omitempty"`
	Size                   int64                          `json:"size,omitempty"`
	PayloadHash            string                         `json:"payloadHash,omitempty"`
	MetadataHash           string                         `json:"metadataHash"`
	PreviousHash           string                         `json:"previousHash,omitempty"`
	EvidenceRefs           []string                       `json:"evidenceRefs"`
	ExpiresAt              string                         `json:"expiresAt"`
	RequestDomainExclusion *NetworkRequestDomainExclusion `json:"requestDomainExclusion,omitempty"`
	CaptureID              string                         `json:"captureId,omitempty"`
	CaptureGeneration      string                         `json:"captureGeneration,omitempty"`
	NativeEventSequence    string                         `json:"nativeEventSequence,omitempty"`
}

// This parser-owned statement concerns the original offset-zero client octet
// at the explicitly named stream layer. A TLS application proof must never be
// applied to original TCP bytes or mistaken for transport completeness.
type NetworkRequestDomainExclusion struct {
	Domain string `json:"domain"`
	Parser string `json:"parser"`
	Layer  string `json:"layer"`
}

type NetworkTransportEvidenceEvent struct {
	Sequence int64
	Record   NetworkTransportEvidenceRecord
}

func validTransportHash(value string) bool {
	return len(value) == 64 && strings.Trim(value, "0123456789abcdef") == ""
}

func (r NetworkTransportEvidenceRecord) valid(kind string) bool {
	i := r.NetworkTransportIdentity
	if i.WorkspaceID == "" || i.SessionID == "" || i.BindingID == "" || i.DeviceID == "" || i.Generation == "" ||
		i.OwnerID == "" || i.OwnerScope != "manual" && i.OwnerScope != "run" || i.TunnelID == "" && kind != NetworkTCPNativeRetiredEvent ||
		(len(i.NativeConnectionID) != 32 || strings.Trim(i.NativeConnectionID, "0123456789abcdef") != "") &&
			!(kind == NetworkTCPHostRetiredEvent && i.NativeConnectionID == "") ||
		!validTransportHash(r.MetadataHash) || r.StreamLayer != "" && r.StreamLayer != "tcp" && r.StreamLayer != "tls_application" {
		return false
	}
	if _, err := time.Parse(time.RFC3339Nano, r.ExpiresAt); err != nil {
		return false
	}
	for _, ref := range r.EvidenceRefs {
		if !strings.HasPrefix(ref, "ev_") {
			return false
		}
	}
	if proof := r.RequestDomainExclusion; proof != nil &&
		(kind != NetworkTransportChunkEvent || r.Direction != "device_to_upstream" || r.Sequence != 1 || r.Offset != 0 || proof.Domain == "" || proof.Parser == "" || proof.Layer != r.StreamLayer) {
		return false
	}
	if kind == NetworkTCPNativeRetiredEvent {
		sequence, err := strconv.ParseInt(r.NativeEventSequence, 10, 64)
		return err == nil && sequence > 0 && strconv.FormatInt(sequence, 10) == r.NativeEventSequence && r.Kind == "native_tcp_retirement" && r.StreamLayer == "tcp" && i.TunnelID == "" &&
			r.CaptureID != "" && r.CaptureGeneration != "" && r.NativeEventSequence != "" &&
			len(r.EvidenceRefs) == 1 && r.RequestDomainExclusion == nil && r.Direction == "" &&
			r.Sequence == 0 && r.Offset == 0 && r.Size == 0 && r.PayloadHash == "" && r.PreviousHash == ""
	}
	if r.CaptureID != "" || r.CaptureGeneration != "" || r.NativeEventSequence != "" {
		return false
	}
	if kind == NetworkTransportRetiredEvent {
		return r.Kind == "retirement" && len(r.EvidenceRefs) == 1
	}
	if kind == NetworkTCPHostRetiredEvent {
		return r.Kind == "tcp_host_retirement" && r.StreamLayer == "tcp" && len(r.EvidenceRefs) == 1 && r.RequestDomainExclusion == nil &&
			r.Direction == "" && r.Sequence == 0 && r.Offset == 0 && r.Size == 0 && r.PayloadHash == "" && r.PreviousHash == ""
	}
	return kind == NetworkTransportChunkEvent && r.Kind == "chunk" && len(r.EvidenceRefs) == 2 &&
		(r.Direction == "device_to_upstream" || r.Direction == "upstream_to_device") &&
		r.Sequence > 0 && r.Offset >= 0 && r.Size > 0 && r.Size <= contracts.NetworkStreamChunkBytes &&
		validTransportHash(r.PayloadHash) && (r.PreviousHash == "" || validTransportHash(r.PreviousHash))
}

// Immutable transport and handshake-proof publications affect the retention
// revision. The evidence index is installed before these triggers are created.
func (s *Store) installNetworkTransportEvidenceReferences(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `CREATE TRIGGER IF NOT EXISTS network_transport_evidence_references
 AFTER INSERT ON events WHEN NEW.kind IN ('network.transport_chunk_committed','network.transport_capture_retired') AND NEW.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(NEW.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
 END;
 CREATE TRIGGER IF NOT EXISTS network_tls_gap_evidence_references
 AFTER INSERT ON events WHEN NEW.kind='network.capture_gap' AND NEW.workspace!=''
 AND json_type(NEW.body,'$.tlsPreapplicationEvidenceRef')='text'
 AND json_extract(NEW.body,'$.tlsPreapplicationEvidenceRef')<>'' BEGIN
 INSERT INTO evidence_reference_revision VALUES(NEW.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
 END;
 CREATE TRIGGER IF NOT EXISTS network_native_gap_evidence_references
 AFTER INSERT ON events WHEN NEW.kind='network.capture_gap' AND NEW.workspace!=''
 AND json_type(NEW.body,'$.nativePreapplicationEvidenceRef')='text'
 AND json_extract(NEW.body,'$.nativePreapplicationEvidenceRef')<>'' BEGIN
 INSERT INTO evidence_reference_revision VALUES(NEW.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
 END;
 CREATE TRIGGER IF NOT EXISTS network_tcp_host_evidence_references
 AFTER INSERT ON events WHEN NEW.kind='network.tcp_host_retired' AND NEW.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(NEW.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
 END;
 CREATE TRIGGER IF NOT EXISTS network_tcp_native_evidence_references
 AFTER INSERT ON events WHEN NEW.kind='network.tcp_native_retired' AND NEW.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(NEW.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
 END;`)
	return err
}

// Seek only one binding through the existing event index. through freezes a
// committed prefix; it is not a claim that an active producer has retired.
func (s *Store) NetworkTransportEvidencePage(ctx context.Context, workspace, binding string, after, through int64, limit int) ([]NetworkTransportEvidenceEvent, int64, bool, error) {
	if workspace == "" || binding == "" || after < 0 || through < 0 || through != 0 && after > through || limit < 1 || limit > 100 {
		return nil, 0, false, errors.New("NETWORK_TRANSPORT_CURSOR_INVALID")
	}
	if through == 0 {
		if err := s.reader(ctx).QueryRowContext(ctx, `SELECT COALESCE(MAX(seq),0) FROM events INDEXED BY network_flow_events
 WHERE workspace=? AND kind IN ('network.transport_chunk_committed','network.transport_capture_retired','network.tcp_host_retired','network.tcp_native_retired') AND subject=?`, workspace, binding).Scan(&through); err != nil {
			return nil, 0, false, err
		}
	}
	rows, err := s.reader(ctx).QueryContext(ctx, `SELECT seq,kind,body FROM events INDEXED BY network_flow_events
 WHERE workspace=? AND kind IN ('network.transport_chunk_committed','network.transport_capture_retired','network.tcp_host_retired','network.tcp_native_retired') AND subject=? AND seq>? AND seq<=? ORDER BY seq LIMIT ?`, workspace, binding, after, through, limit+1)
	if err != nil {
		return nil, through, false, err
	}
	defer rows.Close()
	result := []NetworkTransportEvidenceEvent{}
	for rows.Next() {
		var event NetworkTransportEvidenceEvent
		var kind string
		var raw []byte
		if err := rows.Scan(&event.Sequence, &kind, &raw); err != nil {
			return nil, through, false, err
		}
		if len(result) == limit {
			return result, through, true, nil
		}
		if contracts.DecodeJSON(raw, &event.Record) != nil || !event.Record.valid(kind) || event.Record.WorkspaceID != workspace || event.Record.BindingID != binding {
			return nil, through, false, errors.New("NETWORK_TRANSPORT_REFERENCE_INVALID")
		}
		result = append(result, event)
	}
	return result, through, false, rows.Err()
}

// Exact native connection within one binding and committed knowledge prefix.
// Multiple host owners are conflicting, never a latest-row recovery policy.
func (s *Store) NetworkTCPHostReceipt(ctx context.Context, workspace, binding, connection string, through int64) (*NetworkTransportEvidenceRecord, error) {
	if len(connection) != 32 || strings.Trim(connection, "0123456789abcdef") != "" {
		return nil, errors.New("NETWORK_TRANSPORT_NATIVE_ID_INVALID")
	}
	rows, err := s.reader(ctx).QueryContext(ctx, `SELECT body FROM events INDEXED BY network_tcp_host_retirement_native
 WHERE workspace=? AND kind='network.tcp_host_retired' AND subject=? AND seq<=?
 AND json_extract(body,'$.nativeConnectionId')=? ORDER BY seq LIMIT 2`, workspace, binding, through, connection)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result *NetworkTransportEvidenceRecord
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var record NetworkTransportEvidenceRecord
		if result != nil || contracts.DecodeJSON(raw, &record) != nil || !record.valid(NetworkTCPHostRetiredEvent) ||
			record.WorkspaceID != workspace || record.BindingID != binding || record.NativeConnectionID != connection {
			return nil, errors.New("NETWORK_TRANSPORT_REFERENCE_INVALID")
		}
		result = &record
	}
	return result, rows.Err()
}

// Only a new journal import can publish this immutable original terminal fact.
// The host knowledge bound, capture owner and native ID all remain explicit.
func (s *Store) NetworkTCPNativeReceipt(ctx context.Context, workspace, binding, capture, connection string, through int64) (*NetworkTransportEvidenceRecord, error) {
	if workspace == "" || binding == "" || capture == "" || through <= 0 || len(connection) != 32 || strings.Trim(connection, "0123456789abcdef") != "" {
		return nil, errors.New("NETWORK_TRANSPORT_SOURCE_INVALID")
	}
	rows, err := s.reader(ctx).QueryContext(ctx, `SELECT body FROM events INDEXED BY network_flow_events
 WHERE workspace=? AND kind='network.tcp_native_retired' AND subject=? AND seq<=?
 AND json_extract(body,'$.captureId')=? AND json_extract(body,'$.nativeConnectionId')=? ORDER BY seq LIMIT 2`, workspace, binding, through, capture, connection)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result *NetworkTransportEvidenceRecord
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var record NetworkTransportEvidenceRecord
		if result != nil || contracts.DecodeJSON(raw, &record) != nil || !record.valid(NetworkTCPNativeRetiredEvent) ||
			record.WorkspaceID != workspace || record.BindingID != binding || record.CaptureID != capture || record.NativeConnectionID != connection {
			return nil, errors.New("NETWORK_TRANSPORT_REFERENCE_INVALID")
		}
		result = &record
	}
	return result, rows.Err()
}

// Ordinary CONNECT has a host-owned tunnel, not a fabricated native producer.
// Query that exact source within one binding; multiple receipts are conflicting.
func (s *Store) NetworkTCPHostTunnelReceipt(ctx context.Context, workspace, binding, tunnel string, through int64) (*NetworkTransportEvidenceRecord, error) {
	if workspace == "" || binding == "" || tunnel == "" || through <= 0 {
		return nil, errors.New("NETWORK_TRANSPORT_SOURCE_INVALID")
	}
	rows, err := s.reader(ctx).QueryContext(ctx, `SELECT body FROM events INDEXED BY network_flow_events
 WHERE workspace=? AND kind='network.tcp_host_retired' AND subject=? AND seq<=?
 AND json_extract(body,'$.tunnelId')=? ORDER BY seq LIMIT 2`, workspace, binding, through, tunnel)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result *NetworkTransportEvidenceRecord
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var record NetworkTransportEvidenceRecord
		if result != nil || contracts.DecodeJSON(raw, &record) != nil || !record.valid(NetworkTCPHostRetiredEvent) ||
			record.WorkspaceID != workspace || record.BindingID != binding || record.TunnelID != tunnel || record.NativeConnectionID != "" {
			return nil, errors.New("NETWORK_TRANSPORT_REFERENCE_INVALID")
		}
		result = &record
	}
	return result, rows.Err()
}

// The original client prefix of this native connection, not the most recent
// chunk of a reused socket. Multiple owners for one native ID are conflicting.
func (s *Store) NetworkTransportInitialChunk(ctx context.Context, workspace, binding, connection string, through int64) (*NetworkTransportEvidenceRecord, error) {
	rows, err := s.reader(ctx).QueryContext(ctx, `SELECT body FROM events INDEXED BY network_transport_initial_native
 WHERE workspace=? AND kind='network.transport_chunk_committed' AND subject=? AND seq<=?
 AND json_extract(body,'$.nativeConnectionId')=? AND json_extract(body,'$.direction')='device_to_upstream'
 AND json_extract(body,'$.sequence')=1 ORDER BY seq LIMIT 2`, workspace, binding, through, connection)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result *NetworkTransportEvidenceRecord
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var record NetworkTransportEvidenceRecord
		// Offset zero is omitted by the record's canonical JSON encoding.
		// Validate its typed value rather than requiring a present JSON member.
		if result != nil || contracts.DecodeJSON(raw, &record) != nil || !record.valid(NetworkTransportChunkEvent) || record.WorkspaceID != workspace || record.BindingID != binding || record.NativeConnectionID != connection || record.Offset != 0 || record.PreviousHash != "" {
			return nil, errors.New("NETWORK_TRANSPORT_REFERENCE_INVALID")
		}
		result = &record
	}
	return result, rows.Err()
}
