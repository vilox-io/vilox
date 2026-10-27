package store

import (
	"context"
	"errors"
)

var ErrProjectionSchemaMissing = errors.New("STATE_PROJECTION_SCHEMA_MISSING")

// An empty database can finish an interrupted initialization. Populated stores
// must already have their durable projections: all supported document writers
// maintain these tables transactionally. Missing tables are not silently
// recreated with empty counters or reconstructed by scanning history.
func (s *Store) verifyProjectionSchema(ctx context.Context) error {
	var populated bool
	if err := s.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM docs)").Scan(&populated); err != nil {
		return err
	}
	if !populated {
		return nil
	}
	var tables int
	if err := s.DB.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name IN
 ('evidence_index','evidence_object_refs','evidence_workspace_objects','evidence_workspace_usage','evidence_reference_revision','input_generation','network_index','studio_collection_revision')`).Scan(&tables); err != nil {
		return err
	}
	if tables != 8 {
		return ErrProjectionSchemaMissing
	}
	return nil
}
