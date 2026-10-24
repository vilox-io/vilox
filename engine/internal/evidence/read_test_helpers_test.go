package evidence

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"testing"
)

func readTest(t *testing.T, s *Store, ctx context.Context, id, workspace string) ([]byte, contracts.EvidenceItem, error) {
	t.Helper()
	data, item, release, err := s.ReadOwned(ctx, id, workspace)
	if release != nil {
		t.Cleanup(release)
	}
	return data, item, err
}
