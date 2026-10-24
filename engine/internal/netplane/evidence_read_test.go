package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"testing"
)

func evidenceRead(t *testing.T, s *evidence.Store, ctx context.Context, id, workspace, actor string, raw bool) ([]byte, contracts.EvidenceItem, error) {
	t.Helper()
	data, item, release, err := s.ReadOwned(ctx, id, workspace)
	if release != nil {
		t.Cleanup(release)
	}
	return data, item, err
}
func evidenceReadModel(t *testing.T, s *evidence.Store, ctx context.Context, id, workspace string, expected any) ([]byte, contracts.EvidenceItem, error) {
	t.Helper()
	data, item, release, err := s.ReadModelOwned(ctx, id, workspace)
	if release != nil {
		t.Cleanup(release)
	}
	return data, item, err
}
