package evidence

import (
	"errors"

	"dev.vilox/engine/internal/contracts"
)

const evidenceReadOverhead = 64 << 10

type evidenceReadReservation struct {
	store     *Store
	workspace string
	bytes     int64
}

func (s *Store) reserveRead(workspace string, storedSize, copies int64) (func(), error) {
	reservation, err := s.reserveEvidenceRead(workspace, storedSize, copies)
	if err != nil {
		return nil, err
	}
	return reservation.release, nil
}

func (s *Store) reserveEvidenceRead(workspace string, storedSize, copies int64) (*evidenceReadReservation, error) {
	if storedSize < 0 || copies < 1 || storedSize > (contracts.MaxWorkspaceEvidenceReadMemoryBytes-evidenceReadOverhead)/copies {
		return nil, errors.New("EVIDENCE_READ_MEMORY_BUDGET")
	}
	needed := storedSize*copies + evidenceReadOverhead
	state := s.DB.EvidenceState()
	state.ReadGate.Lock()
	defer state.ReadGate.Unlock()
	if state.WorkspaceReadBytes == nil {
		state.WorkspaceReadBytes = map[string]int64{}
	}
	if needed > contracts.MaxEvidenceReadMemoryBytes-state.ReadBytes || needed > contracts.MaxWorkspaceEvidenceReadMemoryBytes-state.WorkspaceReadBytes[workspace] {
		return nil, errors.New("EVIDENCE_READ_MEMORY_BUDGET")
	}
	state.ReadBytes += needed
	state.WorkspaceReadBytes[workspace] += needed
	return &evidenceReadReservation{store: s, workspace: workspace, bytes: needed}, nil
}

func (r *evidenceReadReservation) shrink(keep int64) {
	state := r.store.DB.EvidenceState()
	state.ReadGate.Lock()
	defer state.ReadGate.Unlock()
	if keep >= r.bytes {
		return
	}
	released := r.bytes - keep
	r.bytes = keep
	state.ReadBytes -= released
	state.WorkspaceReadBytes[r.workspace] -= released
	if state.WorkspaceReadBytes[r.workspace] == 0 {
		delete(state.WorkspaceReadBytes, r.workspace)
	}
}

func (r *evidenceReadReservation) release() {
	r.shrink(0)
}
