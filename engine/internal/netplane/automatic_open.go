package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
)

// BeginAutomaticOpen durably owns preparation before device effects. No guessed
// endpoint, listener or active binding exists until actual interface selection.
func (n *Netplane) BeginAutomaticOpen(ctx context.Context, s Session) (Session, error) {
	if s.WorkspaceID == "" || s.DeviceID == "" || s.Owner.Kind != "manual" || s.Owner.PrincipalID == "" || s.SessionID != "" || s.Address != "" || s.SourceAddress != "" {
		return s, errors.New("NETWORK_AUTOMATIC_OPEN_INTENT_INVALID")
	}
	if err := ValidateRules(ctx, s.Rules); err != nil {
		return s, err
	}
	if s.Rules == nil {
		s.Rules = []Rule{}
	}
	s.SessionID = store.ID("net")
	s.Generation = "1"
	s.State = "opening"
	if err := contracts.Validate("NetworkSession", s); err != nil {
		return s, err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.shuttingDown {
		return s, errors.New("NETWORK_STOPPING")
	}
	err := n.DB.Batch(ctx, []store.Doc{{Kind: "network_session", ID: s.SessionID, Workspace: s.WorkspaceID, Value: s, CreateOnly: true}}, "network.automatic_open_planned", s.SessionID, nil)
	return s, err
}

// CompleteAutomaticOpen consumes only the original current intent. The normal
// open implementation binds a real socket and publishes active in its CAS.
func (n *Netplane) CompleteAutomaticOpen(ctx context.Context, expected Session, address, source string) (Session, error) {
	var current Session
	revision, err := n.DB.GetInWorkspace(ctx, "network_session", expected.SessionID, expected.WorkspaceID, &current)
	if err != nil {
		return current, err
	}
	if !sameSession(current, expected) || current.State != "opening" || current.Address != "" || current.SourceAddress != "" {
		return current, errors.New("NETWORK_AUTOMATIC_OPEN_INTENT_CHANGED")
	}
	current.Address, current.SourceAddress = address, source
	return n.open(ctx, current, &revision)
}
