package netplane

import (
	"context"
	"errors"
	"strconv"

	"dev.vilox/engine/internal/contracts"
)

// TransportEvidenceRefs returns the evidence actually published for this exact
// attempt. A failed cleanup can still hand off its observed partial bytes.
func (n *Netplane) TransportEvidenceRefs(ctx context.Context, workspace, bindingID, sessionID, device, run, attempt string) ([]string, error) {
	refs := []string{}
	_, _, err := n.DB.Snapshot(ctx, func(read context.Context) (any, error) {
		var binding contracts.Binding
		if _, err := n.DB.GetInWorkspace(read, "binding", bindingID, workspace, &binding); err != nil {
			return nil, err
		}
		if binding.OwnerScope != "run" {
			return nil, errors.New("NETWORK_TRANSPORT_OWNER_CHANGED: opaque_capture.TransportEvidenceRefs.1")
		}
		seen := map[string]bool{}
		sequences := map[string]int64{}
		offsets := map[string]int64{}
		hashes := map[string]string{}
		identities := map[string]string{}
		layers := map[string]string{}
		retired := map[string]bool{}
		var after, through int64
		for {
			page, high, more, err := n.DB.NetworkTransportEvidencePage(read, workspace, bindingID, after, through, 100)
			if err != nil {
				return nil, err
			}
			through = high
			for _, event := range page {
				r := event.Record
				if !r.MatchesBinding(workspace, binding) {
					return nil, errors.New("NETWORK_TRANSPORT_OWNER_CHANGED: opaque_capture.TransportEvidenceRefs.2")
				}
				if r.Kind == "native_tcp_retirement" {
					for _, ref := range r.EvidenceRefs {
						var item contracts.EvidenceItem
						if _, err := n.DB.GetInWorkspace(read, "evidence", ref, workspace, &item); err != nil {
							return nil, err
						}
						if !seen[ref] {
							refs = append(refs, ref)
							seen[ref] = true
						}
					}
					after = event.Sequence
					continue
				}
				if r.Kind == "tcp_host_retirement" {
					for _, ref := range r.EvidenceRefs {
						var item contracts.EvidenceItem
						if _, err := n.DB.GetInWorkspace(read, "evidence", ref, workspace, &item); err != nil {
							return nil, err
						}
						if !seen[ref] {
							refs = append(refs, ref)
							seen[ref] = true
						}
					}
					after = event.Sequence
					continue
				}
				if previous, ok := identities[r.TunnelID]; ok && (previous != r.NativeConnectionID || layers[r.TunnelID] != r.StreamLayer) || retired[r.TunnelID] {
					return nil, errors.New("NETWORK_TRANSPORT_IDENTITY_CHANGED")
				}
				identities[r.TunnelID] = r.NativeConnectionID
				layers[r.TunnelID] = r.StreamLayer
				if r.Kind == "chunk" {
					key := r.TunnelID + ":" + r.Direction
					if r.Sequence != sequences[key]+1 || r.Offset != offsets[key] || r.PreviousHash != hashes[key] {
						return nil, errors.New("NETWORK_TRANSPORT_SEQUENCE_GAP")
					}
					sequences[key], offsets[key], hashes[key] = r.Sequence, r.Offset+r.Size, r.MetadataHash
				} else {
					retired[r.TunnelID] = true
				}
				for index, ref := range r.EvidenceRefs {
					var item contracts.EvidenceItem
					if _, err := n.DB.GetInWorkspace(read, "evidence", ref, workspace, &item); err != nil {
						return nil, err
					}
					hash, kind := r.MetadataHash, "network_transport_retirement"
					if r.Kind == "chunk" {
						kind = "network_transport_chunk"
						if index == 0 {
							hash, kind = r.PayloadHash, "network_transport_bytes"
							if item.Size != strconv.FormatInt(r.Size, 10) {
								return nil, errors.New("NETWORK_TRANSPORT_REFERENCE_INVALID")
							}
						}
					}
					if item.EvidenceID != ref || item.WorkspaceID != workspace || item.Hash != hash || item.Kind != kind {
						return nil, errors.New("NETWORK_TRANSPORT_REFERENCE_INVALID")
					}
					if !seen[ref] {
						refs = append(refs, ref)
						seen[ref] = true
					}
				}
				after = event.Sequence
			}
			if !more {
				return nil, nil
			}
		}
	})
	return refs, err
}
