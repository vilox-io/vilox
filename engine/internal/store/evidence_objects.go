package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
)

// EvidenceObject contains the exact already-masked or encrypted immutable
// bytes. Object identity is global; visibility and quota remain workspace
// scoped through evidence documents and their reference index.
type EvidenceObject struct {
	Hash string
	Data []byte
}

const evidenceObjectsSchema = `
CREATE TABLE evidence_objects(hash TEXT PRIMARY KEY NOT NULL,size INTEGER NOT NULL CHECK(typeof(size)='integer' AND size>=0),data BLOB NOT NULL CHECK(typeof(data)='blob' AND length(data)=size),UNIQUE(hash,size));
CREATE TRIGGER evidence_object_immutable BEFORE UPDATE ON evidence_objects BEGIN SELECT RAISE(ABORT,'EVIDENCE_OBJECT_IMMUTABLE'); END;`

func evidenceObjectHash(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func (s *Store) writeEvidenceObjects(ctx context.Context, tx *sql.Tx, objects []EvidenceObject) error {
	for _, object := range objects {
		if len(object.Hash) != 64 || evidenceObjectHash(object.Data) != object.Hash {
			return errors.New("EVIDENCE_OBJECT_IDENTITY_INVALID")
		}
		data := object.Data
		if data == nil {
			data = []byte{}
		}
		result, err := tx.ExecContext(ctx, "INSERT INTO evidence_objects(hash,size,data) VALUES(?,?,?) ON CONFLICT(hash) DO NOTHING", object.Hash, len(data), data)
		if err != nil {
			return err
		}
		inserted, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if inserted == 0 {
			// Do not silently trust an existing row's key or size. RawBytes
			// stays inside this statement lifetime, avoiding a second Scan
			// copy while fully checking a reused/shared object's contents.
			if err = verifyEvidenceObject(ctx, tx, object.Hash, int64(len(data)), data); err != nil {
				return err
			}
		}
	}
	return nil
}

func verifyEvidenceObject(ctx context.Context, source reader, hash string, expectedSize int64, expected []byte) error {
	if len(hash) != 64 || expectedSize < 0 {
		return errors.New("EVIDENCE_OBJECT_IDENTITY_INVALID")
	}
	rows, err := source.QueryContext(ctx, "SELECT size,data FROM evidence_objects WHERE hash=? AND size=?", hash, expectedSize)
	if err != nil {
		return err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return err
		}
		return ErrNotFound
	}
	var size int64
	var body sql.RawBytes
	if err := rows.Scan(&size, &body); err != nil {
		return err
	}
	if size != expectedSize || int64(len(body)) != expectedSize || evidenceObjectHash(body) != hash || expected != nil && !bytes.Equal(body, expected) {
		return errors.New("EVIDENCE_OBJECT_INTEGRITY_FAILED")
	}
	if rows.Next() {
		return errors.New("EVIDENCE_OBJECT_IDENTITY_AMBIGUOUS")
	}
	return rows.Err()
}

// ReadEvidenceObject requires its caller to reserve the known stored size and
// driver/Scan copies before invoking SQL. It returns owned bytes, never a
// borrowed driver buffer or any alternate filesystem representation.
func (s *Store) ReadEvidenceObject(ctx context.Context, hash string, expectedSize int64) ([]byte, error) {
	if len(hash) != 64 || expectedSize < 0 {
		return nil, errors.New("EVIDENCE_OBJECT_IDENTITY_INVALID")
	}
	var size int64
	var body []byte
	err := s.reader(ctx).QueryRowContext(ctx, "SELECT size,data FROM evidence_objects WHERE hash=? AND size=?", hash, expectedSize).Scan(&size, &body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if size != expectedSize || int64(len(body)) != expectedSize || evidenceObjectHash(body) != hash {
		return nil, errors.New("EVIDENCE_OBJECT_INTEGRITY_FAILED")
	}
	return body, nil
}

func (s *Store) VerifyEvidenceObject(ctx context.Context, hash string, expectedSize int64) error {
	return verifyEvidenceObject(ctx, s.reader(ctx), hash, expectedSize, nil)
}

func (s *Store) collectEvidenceObjects(ctx context.Context, tx *sql.Tx, hashes []string) error {
	for _, hash := range hashes {
		if s.evidence.PendingObjects[hash] != 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM evidence_objects WHERE hash=? AND NOT EXISTS(SELECT 1 FROM evidence_object_refs WHERE hash=?)", hash, hash); err != nil {
			return err
		}
	}
	return nil
}

// DeleteUnreferencedEvidenceObject runs under EvidenceState.Gate after the last
// pending producer settles. Referenced or still-pending objects cannot be
// deleted by a failed neighbor's cleanup.
func (s *Store) DeleteUnreferencedEvidenceObject(ctx context.Context, hash string) (result error) {
	defer func() { s.recordWriteError(result) }()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = s.collectEvidenceObjects(ctx, tx, []string{hash}); err != nil {
		return err
	}
	return tx.Commit()
}
