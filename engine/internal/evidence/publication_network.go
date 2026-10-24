package evidence

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// PutNetworkFlowStartPinned publishes the original exchange, initial Flow and
// optional Mock allocation through the same bounded publisher as other evidence.
// exchange is already capture-budgeted; a nil exchange preserves an explicit
// capture gap in Flow without inventing unavailable evidence.
func (s *Store) PutNetworkFlowStartPinned(ctx context.Context, workspace string, start store.InitialNetworkFlow, exchange []byte) (contracts.Flow, func(), error) {
	revision, err := s.workspaceRevision(ctx, workspace)
	if err != nil {
		return contracts.Flow{}, nil, err
	}
	writes := []publicationWrite{}
	if len(exchange) > 0 {
		writes = append(writes, publicationWrite{StageWrite: StageWrite{Kind: "network_exchange", Body: exchange}})
	}
	job, err := s.publisher.submit(ctx, s, workspace, writes, revision, true, nil, &start)
	if err != nil {
		return contracts.Flow{}, nil, err
	}
	return *job.resultFlow, job.release, nil
}
