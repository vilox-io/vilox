package netplane

import (
	"errors"
	"sort"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func (c *boundConn) registerLiveInputOwner(t *transparentIngress) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.liveInputOwners == nil {
		c.liveInputOwners = make(map[string]*transparentIngress)
	}
	c.liveInputOwners[t.id] = t
}

func (c *boundConn) unregisterLiveInputOwner(t *transparentIngress) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.liveInputOwners[t.id] == t {
		delete(c.liveInputOwners, t.id)
	}
}

type liveCaptureInputSource struct {
	Source store.NetworkBindingSource
	Owners []*transparentIngress
}

// Copy the original source associations and protocol-owner pointers under
// their existing locks. Never hold n.mu or c.mu while a TLS/parser owner is
// observed or awaited. An absent pointer is not a source-retirement proof.
func (n *Netplane) liveCaptureInputInventory(s Session, binding contracts.Binding) ([]liveCaptureInputSource, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	l := n.listeners[s.SessionID]
	if !listenerLive(l) || l.workspaceID != s.WorkspaceID || l.deviceID != s.DeviceID || l.closing || l.retiring ||
		!sameSessionControl(l.session, s) || binding.SessionID != s.SessionID || binding.DeviceID != s.DeviceID {
		return nil, errors.New("NETWORK_CHECKPOINT_LISTENER_OWNER_CHANGED")
	}
	result := []liveCaptureInputSource{}
	for c := range l.conns {
		if c.sourceGrant != sourceGrant(s, binding) {
			continue // another explicit attempt/endpoint, never a candidate substitute
		}
		row := c.sourceAssociation(binding)
		if c.capture == nil || row.CaptureID != s.Capture.Facts.HostCaptureID {
			return nil, errors.New("NETWORK_CHECKPOINT_SOURCE_OWNER_CHANGED")
		}
		entry := liveCaptureInputSource{Source: row}
		c.mu.Lock()
		for _, owner := range c.liveInputOwners {
			entry.Owners = append(entry.Owners, owner)
		}
		c.mu.Unlock()
		sort.Slice(entry.Owners, func(i, j int) bool { return entry.Owners[i].id < entry.Owners[j].id })
		result = append(result, entry)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Source.SourceID < result[j].Source.SourceID })
	return result, nil
}
