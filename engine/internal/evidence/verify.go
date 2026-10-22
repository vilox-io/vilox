package evidence

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/hex"
	"errors"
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
	releaseMemory, err := s.reserveRead(workspace, size, 3)
	if err != nil {
		return item, err
	}
	defer releaseMemory()
	if err := s.DB.VerifyEvidenceObject(ctx, item.Hash, size); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			item.Availability = "missing"
		}
		return item, err
	}
	return item, nil
}
