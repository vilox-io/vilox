package netplane

import (
	"dev.vilox/engine/internal/contracts"
	"errors"
)

func (n *Netplane) StudioHistorySessionRegistered(id string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.listeners[id] != nil
}

// The listener registry owns in-progress admission/retirement too. Hold its
// existing gate through canonical history deletion so a closing listener whose
// binding already retired cannot lose its Session before final reconciliation.
// The callback performs only the bounded Store transaction and run-owner check.
func (n *Netplane) WithInactiveHistorySessions(ids []string, remove func() error) error {
	if len(ids) == 0 {
		return remove()
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, id := range ids {
		if n.listeners[id] != nil {
			return errors.New("STUDIO_HISTORY_RESOURCE_ACTIVE")
		}
	}
	return remove()
}

// Snapshot only the live registry's authority. The invalid stored history body
// is neither read nor used to infer the listener's owner or current status.
func (n *Netplane) StudioHistorySessionBlocker(id string) *contracts.StudioHistoryBlocker {
	n.mu.Lock()
	defer n.mu.Unlock()
	listener := n.listeners[id]
	if listener == nil {
		return nil
	}
	item := &contracts.StudioHistoryBlocker{Kind: "session_registry", DocumentID: id, WorkspaceID: listener.workspaceID, DeviceID: listener.deviceID, MatchedOwnerID: id, CurrentStatus: "registered"}
	if listener.current != nil {
		item.OwnerScope = listener.current.Info.OwnerScope
		item.OwnerID = listener.current.Info.OwnerID
	}
	return item
}
