package evidence

import (
	"dev.vilox/engine/internal/contracts"
	"errors"
	"sync"
)

func (s *Store) reserveRead(workspace string, storedSize, copies int64) (func(), error) {
	if storedSize < 0 || copies < 1 || storedSize > (contracts.MaxWorkspaceEvidenceReadMemoryBytes-(64<<10))/copies {
		return nil, errors.New("EVIDENCE_READ_MEMORY_BUDGET")
	}
	needed := storedSize*copies + (64 << 10)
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
	var once sync.Once
	return func() {
		once.Do(func() {
			state.ReadGate.Lock()
			defer state.ReadGate.Unlock()
			state.ReadBytes -= needed
			state.WorkspaceReadBytes[workspace] -= needed
			if state.WorkspaceReadBytes[workspace] == 0 {
				delete(state.WorkspaceReadBytes, workspace)
			}
		})
	}, nil
}
