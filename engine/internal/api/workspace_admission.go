package api

import (
	"errors"
	"sync"

	"dev.vilox/engine/internal/contracts"
)

// Receipts outlive their RPC and process. This gate represents only current
// handlers, while the resource ledger retains external execution ownership.
func (s *Server) beginWorkspaceAdmission(request contracts.APIRequest, mutates bool) (func(), error) {
	if request.WorkspaceID == "" || !mutates && !workspaceActivity(request, false) {
		return nil, nil
	}
	value, _ := s.workspaceAdmission.LoadOrStore(request.WorkspaceID, &sync.RWMutex{})
	gate := value.(*sync.RWMutex)
	if request.Method == "workspace.retire" {
		if !gate.TryLock() {
			return nil, errors.New("WORKSPACE_BUSY")
		}
		return gate.Unlock, nil
	}
	gate.RLock()
	return gate.RUnlock, nil
}
