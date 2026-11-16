package store

import (
	"context"
	"database/sql"
	"dev.vilox/engine/internal/contracts"
	"encoding/hex"
	"errors"
	"strconv"
	"sync"
	"time"
)

var ErrEvidenceQuota = errors.New("EVIDENCE_QUOTA_REQUIRES_ATTENTION")

// All evidence facades over one Store share publication/deletion exclusion and
// in-memory leases. A second facade must not collect the first one's readers.
type EvidenceState struct {
	Gate                    sync.Mutex
	ArchiveGate             sync.Mutex
	Leases                  map[string]int
	Publisher               EvidencePublisher
	Closing                 bool
	PendingObjects          map[string]int
	PendingWorkspaceObjects map[string]map[string]*PendingEvidenceObject
	PendingWorkspaceBytes   map[string]int64
	ReadGate                sync.Mutex
	ReadBytes               int64
	WorkspaceReadBytes      map[string]int64
}

type EvidencePublisher interface {
	Close(context.Context) error
	Drained() bool
	StopAdmission()
}
type PendingEvidenceObject struct {
	Size     int64
	Refs     int
	Reserved bool
	Witness  string
}

func (s *Store) EvidenceState() *EvidenceState { return &s.evidence }

type EvidenceGuard struct {
	Workspace         string
	ReferenceRevision *int64
	QuotaBytes        *int64
	CollectObjects    []string
}

// BatchEvidence is called only while EvidenceState.Gate is held. It extends
// the ordinary document transaction with the exact retention/quota guard;
// neither object publication nor a closed-flow receipt can bypass that guard.
func (s *Store) BatchEvidence(ctx context.Context, docs []Doc, event, subject string, data any, guard EvidenceGuard) error {
	if guard.Workspace == "" {
		return errors.New("EVIDENCE_WORKSPACE_REQUIRED")
	}
	return s.batchEvents(ctx, docs, event, subject, data, nil, &guard)
}

func changesEvidence(docs []Doc) bool {
	for _, d := range docs {
		if d.Kind == "evidence" && !d.ReadOnly {
			return true
		}
	}
	return false
}

const evidenceIndexSchema = `
CREATE TABLE IF NOT EXISTS evidence_index(id TEXT PRIMARY KEY,workspace TEXT NOT NULL,hash TEXT NOT NULL,size INTEGER NOT NULL CHECK(typeof(size)='integer' AND size>=0),created_ns INTEGER,expires_ns INTEGER,FOREIGN KEY(hash,size) REFERENCES evidence_objects(hash,size));
CREATE INDEX IF NOT EXISTS evidence_expiry ON evidence_index(workspace,expires_ns,id);
CREATE INDEX IF NOT EXISTS evidence_created_age ON evidence_index(workspace,created_ns,id);
CREATE INDEX IF NOT EXISTS evidence_hash ON evidence_index(hash);
CREATE INDEX IF NOT EXISTS evidence_unconfirmed ON evidence_index(workspace) WHERE created_ns IS NULL OR expires_ns IS NULL;
CREATE TABLE IF NOT EXISTS evidence_object_refs(hash TEXT PRIMARY KEY,size INTEGER NOT NULL,refs INTEGER NOT NULL CHECK(refs>0));
CREATE TABLE IF NOT EXISTS evidence_workspace_objects(workspace TEXT NOT NULL,hash TEXT NOT NULL,size INTEGER NOT NULL,refs INTEGER NOT NULL CHECK(refs>0),PRIMARY KEY(workspace,hash));
CREATE TABLE IF NOT EXISTS evidence_workspace_usage(workspace TEXT PRIMARY KEY,bytes INTEGER NOT NULL CHECK(typeof(bytes)='integer' AND bytes>=0));
CREATE TABLE IF NOT EXISTS evidence_reference_revision(workspace TEXT PRIMARY KEY,revision INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS docs_observation_hold ON docs(workspace,json_extract(body,'$.origin.holdId'),id) WHERE kind='observation';
CREATE INDEX IF NOT EXISTS docs_evidence_after_input ON docs(workspace,json_extract(body,'$.afterInput'),created,id) WHERE kind='evidence';
CREATE TRIGGER IF NOT EXISTS recording_evidence_revision_insert AFTER INSERT ON docs WHEN NEW.kind='network_recording' AND NEW.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(NEW.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS recording_evidence_revision_update AFTER UPDATE ON docs WHEN NEW.kind='network_recording' AND NEW.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(NEW.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS recording_evidence_revision_delete AFTER DELETE ON docs WHEN OLD.kind='network_recording' AND OLD.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(OLD.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS host_capture_cursor_evidence_revision_insert AFTER INSERT ON docs WHEN NEW.kind='host_capture_source_cursor' AND NEW.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(NEW.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS host_capture_cursor_evidence_revision_update AFTER UPDATE ON docs WHEN NEW.kind='host_capture_source_cursor' AND NEW.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(NEW.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
 INSERT INTO evidence_reference_revision SELECT OLD.workspace,1 WHERE OLD.workspace!='' AND OLD.workspace!=NEW.workspace ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS host_capture_cursor_evidence_revision_delete AFTER DELETE ON docs WHEN OLD.kind='host_capture_source_cursor' AND OLD.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(OLD.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS decoder_context_evidence_revision_insert AFTER INSERT ON docs WHEN NEW.kind='network_decoder_context' AND NEW.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(NEW.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS decoder_context_evidence_revision_update AFTER UPDATE ON docs WHEN NEW.kind='network_decoder_context' AND NEW.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(NEW.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS decoder_context_evidence_revision_delete AFTER DELETE ON docs WHEN OLD.kind='network_decoder_context' AND OLD.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(OLD.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS evidence_index_insert AFTER INSERT ON evidence_index BEGIN
 SELECT CASE WHEN EXISTS(SELECT 1 FROM evidence_object_refs WHERE hash=NEW.hash AND size!=NEW.size) THEN RAISE(ABORT,'EVIDENCE_OBJECT_SIZE_CONFLICT') END;
 INSERT INTO evidence_workspace_usage(workspace,bytes) VALUES(NEW.workspace,CASE WHEN EXISTS(SELECT 1 FROM evidence_workspace_objects WHERE workspace=NEW.workspace AND hash=NEW.hash) THEN 0 ELSE NEW.size END) ON CONFLICT(workspace) DO UPDATE SET bytes=bytes+excluded.bytes;
 INSERT INTO evidence_workspace_objects(workspace,hash,size,refs) VALUES(NEW.workspace,NEW.hash,NEW.size,1) ON CONFLICT(workspace,hash) DO UPDATE SET refs=refs+1;
 INSERT INTO evidence_object_refs(hash,size,refs) VALUES(NEW.hash,NEW.size,1) ON CONFLICT(hash) DO UPDATE SET refs=refs+1;
END;
CREATE TRIGGER IF NOT EXISTS evidence_index_delete AFTER DELETE ON evidence_index BEGIN
 UPDATE evidence_workspace_usage SET bytes=bytes-CASE WHEN (SELECT refs FROM evidence_workspace_objects WHERE workspace=OLD.workspace AND hash=OLD.hash)=1 THEN OLD.size ELSE 0 END WHERE workspace=OLD.workspace;
 DELETE FROM evidence_workspace_objects WHERE workspace=OLD.workspace AND hash=OLD.hash AND refs=1;
 UPDATE evidence_workspace_objects SET refs=refs-1 WHERE workspace=OLD.workspace AND hash=OLD.hash;
 DELETE FROM evidence_object_refs WHERE hash=OLD.hash AND refs=1;
 UPDATE evidence_object_refs SET refs=refs-1 WHERE hash=OLD.hash;
END;
CREATE TRIGGER IF NOT EXISTS evidence_doc_delete AFTER DELETE ON docs WHEN OLD.kind='evidence' BEGIN DELETE FROM evidence_index WHERE id=OLD.id; END;
-- Separate trigger names install this new root on existing databases too.
CREATE TRIGGER IF NOT EXISTS capture_source_evidence_insert AFTER INSERT ON docs WHEN NEW.kind IN ('android_capture','network_session') AND NEW.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(NEW.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS capture_source_evidence_update AFTER UPDATE ON docs WHEN NEW.kind IN ('android_capture','network_session') AND NEW.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(NEW.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
 INSERT INTO evidence_reference_revision SELECT OLD.workspace,1 WHERE OLD.workspace!='' AND OLD.workspace!=NEW.workspace ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS capture_source_evidence_delete AFTER DELETE ON docs WHEN OLD.kind IN ('android_capture','network_session') AND OLD.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(OLD.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
-- The current iOS source journal owns its independent retirement proofs.
CREATE TRIGGER IF NOT EXISTS ios_packet_source_evidence_insert AFTER INSERT ON docs WHEN NEW.kind='ios_packet_capture' AND NEW.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(NEW.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS ios_packet_source_evidence_update AFTER UPDATE ON docs WHEN NEW.kind='ios_packet_capture' AND NEW.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(NEW.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
 INSERT INTO evidence_reference_revision SELECT OLD.workspace,1 WHERE OLD.workspace!='' AND OLD.workspace!=NEW.workspace ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS ios_packet_source_evidence_delete AFTER DELETE ON docs WHEN OLD.kind='ios_packet_capture' AND OLD.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(OLD.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS harmony_source_evidence_insert AFTER INSERT ON docs WHEN NEW.kind='harmony_capture' AND NEW.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(NEW.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS harmony_source_evidence_update AFTER UPDATE ON docs WHEN NEW.kind='harmony_capture' AND NEW.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(NEW.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
 INSERT INTO evidence_reference_revision SELECT OLD.workspace,1 WHERE OLD.workspace!='' AND OLD.workspace!=NEW.workspace ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS harmony_source_evidence_delete AFTER DELETE ON docs WHEN OLD.kind='harmony_capture' AND OLD.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(OLD.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS harmony_source_preparation_insert AFTER INSERT ON docs WHEN NEW.kind='preparation' BEGIN
 INSERT INTO evidence_reference_revision SELECT DISTINCT workspace,1 FROM docs WHERE kind='harmony_capture' AND workspace!='' AND json_extract(body,'$.sourceRetirement.input.preparationId')=NEW.id ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS harmony_source_preparation_update AFTER UPDATE ON docs WHEN NEW.kind='preparation' BEGIN
 INSERT INTO evidence_reference_revision SELECT DISTINCT workspace,1 FROM docs WHERE kind='harmony_capture' AND workspace!='' AND json_extract(body,'$.sourceRetirement.input.preparationId') IN (NEW.id,OLD.id) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS harmony_source_preparation_delete AFTER DELETE ON docs WHEN OLD.kind='preparation' BEGIN
 INSERT INTO evidence_reference_revision SELECT DISTINCT workspace,1 FROM docs WHERE kind='harmony_capture' AND workspace!='' AND json_extract(body,'$.sourceRetirement.input.preparationId')=OLD.id ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS capture_source_preparation_insert AFTER INSERT ON docs WHEN NEW.kind='preparation' BEGIN
 INSERT INTO evidence_reference_revision SELECT DISTINCT workspace,1 FROM docs WHERE kind='android_capture' AND workspace!='' AND json_extract(body,'$.sourceRetirement.input.preparationId')=NEW.id ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS capture_source_preparation_update AFTER UPDATE ON docs WHEN NEW.kind='preparation' BEGIN
 INSERT INTO evidence_reference_revision SELECT DISTINCT workspace,1 FROM docs WHERE kind='android_capture' AND workspace!='' AND json_extract(body,'$.sourceRetirement.input.preparationId') IN (NEW.id,OLD.id) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS capture_source_preparation_delete AFTER DELETE ON docs WHEN OLD.kind='preparation' BEGIN
 INSERT INTO evidence_reference_revision SELECT DISTINCT workspace,1 FROM docs WHERE kind='android_capture' AND workspace!='' AND json_extract(body,'$.sourceRetirement.input.preparationId')=OLD.id ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS evidence_references_insert AFTER INSERT ON docs WHEN NEW.kind IN ('run','attempt','baseline','view_lease','manual_network_snapshot','observation','hold') AND NEW.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(NEW.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS evidence_references_update AFTER UPDATE ON docs WHEN NEW.kind IN ('run','attempt','baseline','view_lease','manual_network_snapshot','observation','hold') AND NEW.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(NEW.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS evidence_references_delete AFTER DELETE ON docs WHEN OLD.kind IN ('run','attempt','baseline','view_lease','manual_network_snapshot','observation','hold') AND OLD.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(OLD.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;`

// Projections persist with their documents. Every document write updates them
// in the same transaction; opening a Store must not drop and rebuild them.
func (s *Store) installEvidenceIndex(ctx context.Context) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, evidenceIndexSchema+actEvidenceRefsSchema+networkBindingSourcesSchema); err != nil {
		return err
	}
	return tx.Commit()
}

func evidenceTime(value string) (any, error) {
	if value == "" {
		return nil, nil
	} // Unknown metadata is indexed as unknown, never an invented expiry.
	t, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return nil, errors.New("EVIDENCE_TIME_INVALID")
	}
	n := t.UnixNano()
	if !time.Unix(0, n).Equal(t) {
		return nil, errors.New("EVIDENCE_TIME_OUTSIDE_INDEX_RANGE")
	}
	return n, nil
}
func writeEvidenceIndex(ctx context.Context, tx *sql.Tx, id, workspace string, raw []byte) error {
	var item contracts.EvidenceItem
	if contracts.DecodeJSON(raw, &item) != nil || item.EvidenceID != id || workspace == "" || item.WorkspaceID != workspace {
		return ErrConflict
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM evidence_index WHERE id=?", id); err != nil {
		return err
	}
	if item.Availability != "available" {
		if item.Availability != "expired" && item.Availability != "missing" {
			return errors.New("EVIDENCE_AVAILABILITY_INVALID")
		}
		return nil
	}
	size, err := strconv.ParseInt(item.Size, 10, 64)
	if err != nil || size < 0 || strconv.FormatInt(size, 10) != item.Size {
		return errors.New("EVIDENCE_SIZE_INVALID")
	}
	if len(item.Hash) != 64 {
		return errors.New("EVIDENCE_HASH_INVALID")
	}
	if _, err = hex.DecodeString(item.Hash); err != nil {
		return errors.New("EVIDENCE_HASH_INVALID")
	}
	created, err := evidenceTime(item.CreatedAt)
	if err != nil {
		return err
	}
	expires, err := evidenceTime(item.ExpiresAt)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO evidence_index(id,workspace,hash,size,created_ns,expires_ns) VALUES(?,?,?,?,?,?)", id, workspace, item.Hash, size, created, expires)
	return err
}

func (s *Store) EvidenceUsage(ctx context.Context, workspace string) (int64, error) {
	var usage int64
	err := s.reader(ctx).QueryRowContext(ctx, "SELECT coalesce((SELECT bytes FROM evidence_workspace_usage WHERE workspace=?),0)", workspace).Scan(&usage)
	return usage, err
}
func (s *Store) EvidenceAdditionalBytes(ctx context.Context, workspace, hash string, size int64) (int64, error) {
	var existing int64
	err := s.reader(ctx).QueryRowContext(ctx, "SELECT size FROM evidence_workspace_objects WHERE workspace=? AND hash=?", workspace, hash).Scan(&existing)
	if errors.Is(err, sql.ErrNoRows) {
		return size, nil
	}
	if err != nil {
		return 0, err
	}
	if existing != size {
		return 0, errors.New("EVIDENCE_OBJECT_SIZE_CONFLICT")
	}
	return 0, nil
}
func (s *Store) EvidenceObjectReferenced(ctx context.Context, hash string) (bool, error) {
	var count int
	err := s.reader(ctx).QueryRowContext(ctx, "SELECT count(*) FROM evidence_object_refs WHERE hash=?", hash).Scan(&count)
	return count != 0, err
}

// Build the in-memory reservation delta against the transaction's final index.
// Apply it only after commit, so a rollback cannot spend or release quota.
// The pending set is bounded by publication jobs, never historical evidence.
func (s *Store) pendingReservationUpdate(ctx context.Context, tx *sql.Tx) (func(), error) {
	type change struct {
		item     *PendingEvidenceObject
		reserved bool
	}
	changes := []change{}
	totals := map[string]int64{}
	for workspace, objects := range s.evidence.PendingWorkspaceObjects {
		for hash, item := range objects {
			var size int64
			err := tx.QueryRowContext(ctx, "SELECT size FROM evidence_workspace_objects WHERE workspace=? AND hash=?", workspace, hash).Scan(&size)
			reserved := errors.Is(err, sql.ErrNoRows)
			if err != nil && !reserved {
				return nil, err
			}
			if !reserved && size != item.Size {
				return nil, errors.New("EVIDENCE_OBJECT_SIZE_CONFLICT")
			}
			changes = append(changes, change{item, reserved})
			if reserved {
				totals[workspace] += item.Size
			}
		}
	}
	return func() {
		for _, entry := range changes {
			entry.item.Reserved = entry.reserved
		}
		for workspace := range s.evidence.PendingWorkspaceBytes {
			s.evidence.PendingWorkspaceBytes[workspace] = totals[workspace]
		}
	}, nil
}

func (s *Store) EvidenceExistingReference(ctx context.Context, workspace, hash string) (string, error) {
	var id string
	err := s.reader(ctx).QueryRowContext(ctx, "SELECT id FROM evidence_index WHERE workspace=? AND hash=? LIMIT 1", workspace, hash).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}
func (s *Store) EvidenceReferenceRevision(ctx context.Context, workspace string) (int64, error) {
	var revision int64
	err := s.reader(ctx).QueryRowContext(ctx, "SELECT coalesce((SELECT revision FROM evidence_reference_revision WHERE workspace=?),0)", workspace).Scan(&revision)
	return revision, err
}
func (s *Store) EvidenceRetentionConfirmed(ctx context.Context, workspace string) error {
	var count int
	err := s.reader(ctx).QueryRowContext(ctx, "SELECT count(*) FROM (SELECT 1 FROM evidence_index INDEXED BY evidence_unconfirmed WHERE workspace=? AND (created_ns IS NULL OR expires_ns IS NULL) LIMIT 1)", workspace).Scan(&count)
	if err != nil {
		return err
	}
	if count != 0 {
		return errors.New("EVIDENCE_RETENTION_UNCONFIRMED")
	}
	return nil
}

type EvidenceCandidate struct {
	Item     contracts.EvidenceItem
	Revision int64
	Order    int64
}

func (s *Store) EvidenceCandidates(ctx context.Context, workspace string, now time.Time, quota bool, afterOrder int64, afterID string, limit int) ([]EvidenceCandidate, error) {
	if limit < 1 || limit > 128 {
		return nil, errors.New("EVIDENCE_CANDIDATE_BUDGET")
	}
	column, predicate, index := "expires_ns", "i.expires_ns<=?", "evidence_expiry"
	args := []any{workspace, now.UnixNano()}
	if quota {
		column, predicate, index = "created_ns", "1=1", "evidence_created_age"
		args = []any{workspace}
	}
	query := "SELECT d.body,d.revision,i." + column + " FROM evidence_index i INDEXED BY " + index + " JOIN docs d ON d.kind='evidence' AND d.id=i.id WHERE i.workspace=? AND " + predicate
	if afterID != "" {
		query += " AND (i." + column + ">? OR (i." + column + "=? AND i.id>?))"
		args = append(args, afterOrder, afterOrder, afterID)
	}
	query += " ORDER BY i." + column + ",i.id LIMIT ?"
	args = append(args, limit)
	rows, err := s.reader(ctx).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EvidenceCandidate{}
	for rows.Next() {
		var candidate EvidenceCandidate
		var raw []byte
		if err = rows.Scan(&raw, &candidate.Revision, &candidate.Order); err != nil {
			return nil, err
		}
		if err = contracts.DecodeJSON(raw, &candidate.Item); err != nil {
			return nil, err
		}
		out = append(out, candidate)
	}
	return out, rows.Err()
}
