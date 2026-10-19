package evidence

import (
	"context"
	"crypto/sha256"
	"dev.vilox/engine/internal/contracts"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
)

// Verify checks stored bytes without exposing or decrypting raw content.
func (s *Store) Verify(ctx context.Context, id, workspace string) (contracts.EvidenceItem, error) {
	release := s.Lease(id)
	defer release()
	var item contracts.EvidenceItem
	if _, err := s.DB.Get(ctx, "evidence", id, &item); err != nil {
		return item, err
	}
	if item.WorkspaceID != workspace {
		return item, errors.New("EVIDENCE_SCOPE_MISMATCH")
	}
	if item.Availability != "available" {
		return item, errors.New("EVIDENCE_UNAVAILABLE")
	}
	size, err := strconv.ParseInt(item.Size, 10, 64)
	if err != nil || size < 0 || len(item.Hash) != 64 {
		return item, errors.New("EVIDENCE_INDEX_INVALID")
	}
	if _, err = hex.DecodeString(item.Hash); err != nil {
		return item, errors.New("EVIDENCE_INDEX_INVALID")
	}
	file, err := os.Open(filepath.Join(s.DB.Root, "objects", item.Hash[:2], item.Hash))
	if err != nil {
		if os.IsNotExist(err) {
			item.Availability = "missing"
		}
		return item, errors.New("EVIDENCE_OBJECT_UNAVAILABLE")
	}
	defer file.Close()
	hash := sha256.New()
	count, err := io.Copy(hash, io.LimitReader(file, size+1))
	if err != nil || count != size || hex.EncodeToString(hash.Sum(nil)) != item.Hash {
		return item, errors.New("EVIDENCE_OBJECT_INTEGRITY_FAILED")
	}
	return item, nil
}
