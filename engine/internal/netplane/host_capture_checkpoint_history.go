package netplane

import (
	"encoding/json"
	"errors"
	"slices"
	"sort"

	"dev.vilox/engine/internal/proxyroute/iossimcapture"
)

// The preflight proves the immutable journal pages while the producer is
// running. A held checkpoint still verifies the exact original page prefix,
// the live roster and all events appended after that prefix.
type hostCheckpointHistoryPrefix struct {
	through, maxEpoch, maxOrdinal uint64
	refs                          []hostCaptureSourcePageRef
	active                        map[string]*hostCheckpointHistorySource
	seen                          map[string]bool
	charge                        int
}

type hostCheckpointHistorySource struct {
	events []iossimcapture.Event
	charge int
}

func hostCheckpointHistoryEventMatches(r hostCaptureReadOwner, event iossimcapture.Event, sequence uint64) bool {
	return event.Sequence == sequence &&
		event.Data["sessionID"] == r.SessionID && event.Data["captureID"] == r.ID &&
		event.Data["generation"] == r.Configuration.Generation && event.Data["journalID"] == r.SourceCursor.JournalID &&
		event.Data["registryID"] == r.Registry.RegistryID && event.Data["registryEpoch"] == r.Registry.RegistryEpoch &&
		event.Data["providerEpoch"] == r.Registry.ProviderEpoch && event.Data["buildIdentity"] == r.BuildIdentity &&
		event.Data["configurationHash"] == r.ConfigurationHash && event.Data["checkpointContract"] == iossimcapture.CheckpointContract
}

func (p *hostCaptureReceiptPages) releaseHistoryPrefix() {
	if p.historyPrefix != nil {
		p.pool.release(p.workspace, p.historyPrefix.charge)
		p.historyPrefix = nil
	}
}

// Retain only the event history a source that is still active can contribute
// to the checkpoint. The immutable references prove the discarded historical
// pages. The independent selected-source inventory still joins retired sources
// with their transport and publication evidence.
func (p *hostCaptureReceiptPages) preflightCheckpointHistory(r hostCaptureReadOwner, ref hostCaptureSourcePageRef, events []iossimcapture.Event) error {
	h := p.historyPrefix
	if h == nil {
		return nil
	}
	for _, event := range events {
		if !hostCheckpointHistoryEventMatches(r, event, h.through+1) {
			return errors.New("HOST_CAPTURE_CHECKPOINT_HISTORY_OWNER_CHANGED")
		}
		h.through++
		id, _ := event.Data["connectionID"].(string)
		source := h.active[id]
		switch event.Data["event"] {
		case "source_reserved":
			birth, err := hostRecordingBirth(event)
			if err != nil || source != nil || !nativeCaptureConnectionIDValid(id) {
				return errors.Join(errors.New("HOST_CAPTURE_CHECKPOINT_ADMISSION_ROSTER_CHANGED"), err)
			}
			if h.seen[id] || !acquireRecordingMemory(p.pool, p.workspace, len(id)+64, p) {
				p.releaseHistoryPrefix()
				return nil
			}
			h.seen[id] = true
			h.charge += len(id) + 64
			h.maxEpoch = max(h.maxEpoch, birth.epoch)
			h.maxOrdinal = max(h.maxOrdinal, birth.ordinal)
			source = &hostCheckpointHistorySource{}
			h.active[id] = source
		case "flow_closed", "source_not_captured":
			if source == nil {
				if h.seen[id] {
					continue
				}
				p.releaseHistoryPrefix()
				return nil
			}
			p.pool.release(p.workspace, source.charge)
			h.charge -= source.charge
			delete(h.active, id)
			continue
		case "client_read_issued", "client_read_observed", "ingress_connected",
			"client_payload_send_issued", "client_payload_send_completed", "client_payload_send_failed",
			"client_terminal_send_issued", "client_terminal_send_completed", "client_terminal_send_failed":
			if source == nil {
				if h.seen[id] {
					continue
				}
				// An event outside a known active source can still matter to the
				// full verifier. Do not summarize this prefix.
				p.releaseHistoryPrefix()
				return nil
			}
		default:
			continue
		}
		encoded, err := json.Marshal(event)
		if err != nil {
			return err
		}
		charge := len(encoded) + 128
		if !acquireRecordingMemory(p.pool, p.workspace, charge, p) {
			p.releaseHistoryPrefix()
			return nil
		}
		source.events = append(source.events, event)
		source.charge += charge
		h.charge += charge
	}
	if h.through != ref.Through {
		return errors.New("HOST_CAPTURE_CHECKPOINT_HISTORY_PAGE_CHANGED")
	}
	h.refs = append(h.refs, ref)
	return nil
}

func (h *hostCheckpointHistoryPrefix) replay(receipt *hostCaptureCheckpointReceipt, refs []hostCaptureSourcePageRef, observe func(iossimcapture.Event) error) (int, error) {
	if h == nil || len(h.refs) == 0 || h.through > receipt.HistoryThrough {
		return 0, nil
	}
	size := len(h.refs)
	if size > len(refs) || !slices.Equal(h.refs, refs[:size]) {
		return 0, errors.New("HOST_CAPTURE_CHECKPOINT_HISTORY_PAGE_CHANGED")
	}
	for _, source := range receipt.Sources {
		if h.seen[source.ConnectionID] && h.active[source.ConnectionID] == nil {
			// A roster identity that has already retired needs the original
			// records; no summary can assign those events to a new admission.
			return 0, nil
		}
	}
	if h.maxEpoch > receipt.CutEpoch || h.maxOrdinal >= receipt.MarkerOrdinal {
		return 0, errors.New("HOST_CAPTURE_CHECKPOINT_ADMISSION_ROSTER_CHANGED")
	}
	var events []iossimcapture.Event
	for _, source := range h.active {
		events = append(events, source.events...)
	}
	sort.Slice(events, func(i, j int) bool { return events[i].Sequence < events[j].Sequence })
	for _, event := range events {
		if err := observe(event); err != nil {
			return 0, err
		}
	}
	return size, nil
}
