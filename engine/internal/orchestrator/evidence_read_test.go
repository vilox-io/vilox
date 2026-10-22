package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/privacy"
	"testing"
)

func evidenceRead(t *testing.T, s *evidence.Store, ctx context.Context, id, workspace, actor string, raw bool) ([]byte, contracts.EvidenceItem, error) {
	t.Helper()
	data, item, release, err := s.ReadOwned(ctx, id, workspace, actor, raw)
	if release != nil {
		t.Cleanup(release)
	}
	return data, item, err
}
func evidenceReadModel(t *testing.T, s *evidence.Store, ctx context.Context, id, workspace string, expected *privacy.Context) ([]byte, contracts.EvidenceItem, error) {
	t.Helper()
	data, item, release, err := s.ReadModelOwned(ctx, id, workspace, expected)
	if release != nil {
		t.Cleanup(release)
	}
	return data, item, err
}
