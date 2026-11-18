package netplane

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/proxyroute/iossimcapture"
)

const hostRecordingPreCarrierContract = "mac_app_proxy_pre_carrier_terminal_v1"

// This is an original joined native lifecycle, never a host TCP/HTTP receipt.
// Its zero prefix cannot supply any parser, wire or publication authority.
type hostRecordingPreCarrierTerminal struct {
	Contract, Kind, FirstReadID, OpenErrorDomain     string
	OpenErrorCode                                    int64
	Selected, Open, ReadIssued, ReadObserved, Closed hostCaptureTCPEventRef
}

type hostRecordingPreCarrierLifecycle struct {
	closed                                              bool
	readIDs                                             map[string]bool
	birth                                               hostRecordingNativeBirth
	selected, open, issued, observed                    hostCaptureTCPEventRef
	openEvent, issueEvent, readEvent                    iossimcapture.Event
	issuedID                                            string
	issuedEpoch                                         uint64
	readCount, observationCount, sends                  int
	connected                                           bool
	pendingReadID                                       string
	pendingReadEpoch, observedBytes, observationOrdinal uint64
}

type hostRecordingPreCarrierHistory struct {
	sources   map[string]*hostRecordingPreCarrierLifecycle
	terminals map[string]*hostRecordingPreCarrierTerminal
}

// Called by the existing complete, identity-checked raw journal reader. It
// positively checks original open/read operations rather than interpreting a
// missing connected row or a localized error string as never-carried proof.
func (h *hostRecordingPreCarrierHistory) observe(event iossimcapture.Event, eventID string, item contracts.EvidenceItem) error {
	name, _ := event.Data["event"].(string)
	switch name {
	case "flow_selected", "flow_opened", "flow_open_failed", "client_read_issued", "client_read_observed", "client_payload_send_issued", "client_payload_send_completed", "client_payload_send_failed", "client_terminal_send_issued", "client_terminal_send_completed", "client_terminal_send_failed", "ingress_connected", "flow_closed":
	default:
		return nil
	}
	id, _ := event.Data["connectionID"].(string)
	if name == "flow_selected" {
		if h.sources == nil {
			h.sources = map[string]*hostRecordingPreCarrierLifecycle{}
			h.terminals = map[string]*hostRecordingPreCarrierTerminal{}
		}
		h.sources[id] = &hostRecordingPreCarrierLifecycle{readIDs: map[string]bool{}}
	}
	state := h.sources[id]
	if state == nil {
		return nil
	}
	if state.closed {
		return errors.New("HOST_RECORDING_NATIVE_OPERATION_AFTER_JOINED_TERMINAL")
	}
	birth, err := hostRecordingBirth(event)
	if err != nil {
		return err
	}
	if name == "flow_selected" {
		state.birth = birth
	} else if !state.birth.matches(birth) {
		return errors.New("HOST_RECORDING_NATIVE_PRE_CARRIER_BIRTH_CHANGED")
	}
	var ref hostCaptureTCPEventRef
	if name == "flow_selected" || name == "flow_opened" || name == "flow_open_failed" || name == "flow_closed" || name == "client_read_issued" && state.readCount == 0 || name == "client_read_observed" && state.observationCount == 0 {
		raw, err := event.MarshalJSON()
		if err != nil {
			return err
		}
		ref = hostCaptureTCPEventRef{Sequence: event.Sequence, EventID: eventID, EvidenceID: item.EvidenceID, SHA256: item.Hash, EventSHA256: digest.Hash(raw)}
	}
	switch name {
	case "flow_selected":
		state.selected = ref
	case "flow_opened", "flow_open_failed":
		if state.open.EventID != "" {
			return errors.New("HOST_RECORDING_NATIVE_OPEN_DUPLICATE")
		}
		state.open, state.openEvent = ref, event
	case "client_read_issued":
		readID, re := nativeCheckpointString(event, "readID")
		epoch, ee := nativeCheckpointUint(event, "issuedEpoch")
		offset, oe := nativeCheckpointUint(event, "issuedAfterOffset")
		if re != nil || ee != nil || oe != nil || readID == "" || epoch == 0 || state.pendingReadID != "" || state.readIDs[readID] || offset != state.observedBytes {
			return errors.New("HOST_RECORDING_NATIVE_ORIGINAL_READ_ISSUE_CHANGED")
		}
		state.readIDs[readID] = true
		state.pendingReadID, state.pendingReadEpoch = readID, epoch
		state.readCount++
		if state.readCount == 1 {
			state.issued, state.issueEvent = ref, event
			state.issuedID, err = nativeCheckpointString(event, "readID")
			if err != nil {
				return err
			}
			state.issuedEpoch, err = nativeCheckpointUint(event, "issuedEpoch")
			if err != nil {
				return err
			}
		}
	case "client_read_observed":
		id, ie := nativeCheckpointString(event, "readID")
		issued, ee := nativeCheckpointUint(event, "issuedEpoch")
		epoch, ep := nativeCheckpointUint(event, "observationEpoch")
		ordinal, oe := nativeCheckpointUint(event, "observationOrdinal")
		start, se := nativeCheckpointUint(event, "byteStart")
		end, be := nativeCheckpointUint(event, "byteEnd")
		if ie != nil || ee != nil || ep != nil || oe != nil || se != nil || be != nil || state.pendingReadID == "" || id != state.pendingReadID || issued != state.pendingReadEpoch || epoch < issued || ordinal <= state.birth.ordinal || ordinal <= state.observationOrdinal || start != state.observedBytes || end < start {
			return errors.New("HOST_RECORDING_NATIVE_ORIGINAL_READ_OBSERVATION_CHANGED")
		}
		state.pendingReadID, state.pendingReadEpoch = "", 0
		state.observedBytes, state.observationOrdinal = end, ordinal
		state.observationCount++
		if state.observationCount == 1 {
			state.observed, state.readEvent = ref, event
		}
	case "client_payload_send_issued", "client_payload_send_completed", "client_payload_send_failed", "client_terminal_send_issued", "client_terminal_send_completed", "client_terminal_send_failed":
		state.sends++
	case "ingress_connected":
		state.connected = true
	case "flow_closed":
		state.closed = true
		if event.Data["preCarrierTerminalContract"] != hostRecordingPreCarrierContract {
			return errors.New("HOST_RECORDING_NATIVE_PRE_CARRIER_CONTRACT_REQUIRED")
		}
		kind, err := nativeCheckpointString(event, "preCarrierTerminalKind")
		if err != nil {
			return err
		}
		if kind == "unresolved" {
			return nil
		}
		if kind != "eof_before_carrier" && kind != "open_failed_before_carrier" {
			return errors.New("HOST_RECORDING_NATIVE_PRE_CARRIER_KIND_INVALID")
		}
		invalid := errors.New("HOST_RECORDING_NATIVE_PRE_CARRIER_PROOF_INVALID")
		if state.connected || state.sends != 0 || state.selected.Sequence >= state.open.Sequence || state.open.Sequence >= event.Sequence || event.Data["callbacksJoined"] != true || event.Data["carrierCreated"] != false || event.Data["drainReason"] != nil || event.Data["clientTerminalSend"] != "not_started" {
			return invalid
		}
		for _, key := range []string{"clientReadBytes", "clientWrittenBytes", "clientSendCompletedBytes", "cancelledReadContinuations", "cancelledWriteContinuations", "clientReadErrorCode", "clientTerminalSendErrorCode"} {
			value, err := nativeCheckpointUint(event, key)
			if err != nil || value != 0 {
				return invalid
			}
		}
		for _, key := range []string{"clientObservedSha256", "clientSendCompletedSha256"} {
			if event.Data[key] != digest.Hash(nil) {
				return invalid
			}
		}
		for _, key := range []string{"clientReadErrorDomain", "clientTerminalSendErrorDomain"} {
			if event.Data[key] != "" {
				return invalid
			}
		}
		issued, e := nativeCheckpointUint(event, "clientReadIssuedCount")
		observed, oe := nativeCheckpointUint(event, "clientReadObservedCount")
		first, fe := nativeCheckpointString(event, "firstReadID")
		domain, de := nativeCheckpointString(event, "nativeOpenErrorDomain")
		code, ok := hostCaptureInt64(event.Data, "nativeOpenErrorCode")
		if e != nil || oe != nil || fe != nil || de != nil || !ok || issued != uint64(state.readCount) || observed != uint64(state.observationCount) {
			return invalid
		}
		if kind == "eof_before_carrier" {
			if state.openEvent.Data["event"] != "flow_opened" || event.Data["nativeOpenState"] != "opened" || domain != "" || code != 0 || event.Data["error"] != "" || event.Data["requestStreamTerminal"] != "eof" || issued != 1 || observed != 1 || first == "" || first != state.issuedID || state.issuedEpoch == 0 || state.open.Sequence >= state.issued.Sequence || state.issued.Sequence >= state.observed.Sequence || state.observed.Sequence >= event.Sequence || state.readEvent.Data["readID"] != first || state.readEvent.Data["nativeEOF"] != true || state.readEvent.Data["errorDomain"] != nil || state.readEvent.Data["errorCode"] != nil {
				return invalid
			}
			for _, key := range []string{"byteStart", "byteEnd"} {
				v, e := nativeCheckpointUint(state.readEvent, key)
				if e != nil || v != 0 {
					return invalid
				}
			}
			issueOffset, issueErr := nativeCheckpointUint(state.issueEvent, "issuedAfterOffset")
			observationEpoch, epochErr := nativeCheckpointUint(state.readEvent, "observationEpoch")
			observationOrdinal, ordinalErr := nativeCheckpointUint(state.readEvent, "observationOrdinal")
			if issueErr != nil || epochErr != nil || ordinalErr != nil || issueOffset != 0 || observationEpoch < state.issuedEpoch || observationOrdinal <= state.birth.ordinal {
				return invalid
			}
			if state.readEvent.Data["observedSha256"] != digest.Hash(nil) {
				return invalid
			}
			ie, e := nativeCheckpointUint(state.readEvent, "issuedEpoch")
			if e != nil || ie != state.issuedEpoch {
				return invalid
			}
		} else {
			openCode, ok := hostCaptureInt64(state.openEvent.Data, "errorCode")
			if state.openEvent.Data["event"] != "flow_open_failed" || event.Data["nativeOpenState"] != "open_failed" || event.Data["requestStreamTerminal"] != "unfinished" || domain == "" || !ok || openCode != code || state.openEvent.Data["errorDomain"] != domain || issued != 0 || observed != 0 || first != "" {
				return invalid
			}
		}
		h.terminals[id] = &hostRecordingPreCarrierTerminal{Contract: hostRecordingPreCarrierContract, Kind: kind, FirstReadID: first, OpenErrorDomain: domain, OpenErrorCode: code, Selected: state.selected, Open: state.open, ReadIssued: state.issued, ReadObserved: state.observed, Closed: ref}
	}
	return nil
}

func (t *hostRecordingPreCarrierTerminal) evidenceRefs() []string {
	var refs []string
	for _, ref := range []hostCaptureTCPEventRef{t.Selected, t.Open, t.ReadIssued, t.ReadObserved, t.Closed} {
		if ref.EvidenceID != "" {
			refs = append(refs, ref.EvidenceID)
		}
	}
	return refs
}

// A next-epoch gate may already be retired at release, but only before any
// original input. A current-roster terminal has a different wire proof.
func (n *Netplane) verifyHostCaptureNextEpochOpenFailure(ctx context.Context, r hostCaptureReadOwner, cut hostCaptureCheckpointReceipt, id string, releaseSequence uint64) error {
	invalid := errors.New("HOST_CAPTURE_CHECKPOINT_NEXT_EPOCH_TERMINAL_UNCONFIRMED")
	refs, present := r.SourceCursor.TCPConnections[id]
	if !present || refs.Selected.EventID == "" || refs.Closed.EventID == "" || refs.Connected.EventID != "" ||
		refs.Selected.Sequence <= cut.Started.Sequence || refs.Selected.Sequence >= refs.Closed.Sequence || refs.Closed.Sequence >= releaseSequence {
		return invalid
	}
	selected, err := n.loadHostCaptureTCPEvent(ctx, r.WorkspaceID, r, r.SourceCursor.JournalID, refs.Selected)
	if err != nil {
		return err
	}
	closed, err := n.loadHostCaptureTCPEvent(ctx, r.WorkspaceID, r, r.SourceCursor.JournalID, refs.Closed)
	if err != nil {
		return err
	}
	a, startErr := hostRecordingBirth(selected)
	b, endErr := hostRecordingBirth(closed)
	if startErr != nil || endErr != nil || !a.matches(b) || a.epoch != cut.NextEpoch || a.ordinal <= cut.MarkerOrdinal ||
		selected.Data["event"] != "flow_selected" || selected.Data["connectionID"] != id || closed.Data["event"] != "flow_closed" || closed.Data["connectionID"] != id ||
		closed.Data["preCarrierTerminalContract"] != hostRecordingPreCarrierContract || closed.Data["preCarrierTerminalKind"] != "open_failed_before_carrier" ||
		closed.Data["nativeOpenState"] != "open_failed" || closed.Data["callbacksJoined"] != true || closed.Data["carrierCreated"] != false ||
		closed.Data["drainReason"] != nil || closed.Data["requestStreamTerminal"] != "unfinished" || closed.Data["clientTerminalSend"] != "not_started" ||
		closed.Data["firstReadID"] != "" || closed.Data["clientReadErrorDomain"] != "" || closed.Data["clientTerminalSendErrorDomain"] != "" {
		return invalid
	}
	domain, domainErr := nativeCheckpointString(closed, "nativeOpenErrorDomain")
	if _, ok := hostCaptureInt64(closed.Data, "nativeOpenErrorCode"); !ok || domainErr != nil || domain == "" {
		return invalid
	}
	for _, key := range []string{"clientReadBytes", "clientWrittenBytes", "clientSendCompletedBytes", "cancelledReadContinuations", "cancelledWriteContinuations", "clientReadIssuedCount", "clientReadObservedCount", "clientReadErrorCode", "clientTerminalSendErrorCode"} {
		if v, err := nativeCheckpointUint(closed, key); err != nil || v != 0 {
			return invalid
		}
	}
	empty := digest.Hash(nil)
	if closed.Data["clientObservedSha256"] != empty || closed.Data["clientSendCompletedSha256"] != empty {
		return invalid
	}
	return nil
}

// Reprove the outstanding first-read ticket through release. It remains an
// active source: a next-epoch callback may carry real future application input.
func (n *Netplane) verifyHostRecordingFirstReadRelease(ctx context.Context, r hostCaptureReadOwner, cut hostCaptureCheckpointReceipt, source hostCaptureCheckpointSource, release hostCaptureTCPEventRef, event iossimcapture.Event) error {
	invalid := errors.New("HOST_RECORDING_NATIVE_FIRST_READ_RELEASE_INVALID")
	if !source.pendingFirstReadPrefix() || event.Data["readID"] != source.PendingReadID {
		return invalid
	}
	issued, err := nativeCheckpointUint(event, "issuedEpoch")
	if err != nil || issued != source.PendingReadIssuedEpoch {
		return invalid
	}
	var observed *iossimcapture.Event
	for _, page := range r.SourceCursor.SourcePages {
		if page.First > release.Sequence {
			break
		}
		raw, item, done, e := n.Evidence.ReadOwned(ctx, page.EvidenceID, r.WorkspaceID)
		if e != nil {
			return e
		}
		var events []iossimcapture.Event
		e = contracts.DecodeJSON(raw, &events)
		done()
		if e != nil || item.Hash != page.SHA256 || digest.Hash(raw) != page.SHA256 {
			return invalid
		}
		for _, current := range events {
			if current.Sequence <= cut.HistoryThrough || current.Sequence >= release.Sequence || current.Data["connectionID"] != source.ConnectionID {
				continue
			}
			switch current.Data["event"] {
			case "client_read_observed":
				ep, e := nativeCheckpointUint(current, "observationEpoch")
				ordinal, oe := nativeCheckpointUint(current, "observationOrdinal")
				ie, iee := nativeCheckpointUint(current, "issuedEpoch")
				if e != nil || oe != nil || iee != nil || observed != nil || current.Data["readID"] != source.PendingReadID || ie != issued || ep != cut.NextEpoch || ordinal <= cut.MarkerOrdinal || current.Data["errorDomain"] != nil || current.Data["errorCode"] != nil {
					return invalid
				}
				copy := current
				observed = &copy
			case "client_read_issued", "client_payload_send_issued", "client_payload_send_completed", "client_payload_send_failed", "client_terminal_send_issued", "client_terminal_send_completed", "client_terminal_send_failed", "ingress_connected", "flow_closed":
				return invalid
			}
		}
	}
	if observed == nil {
		ep, e := nativeCheckpointUint(event, "observationEpoch")
		ordinal, oe := nativeCheckpointUint(event, "observationOrdinal")
		if e != nil || oe != nil || ep != 0 || ordinal != 0 || event.Data["readDisposition"] != "pending" || event.Data["disposition"] != "original_operation_continues" {
			return invalid
		}
	} else if event.Data["readDisposition"] != "held" || event.Data["disposition"] != "handed_to_pump" || captureHash(event.Data["observationEpoch"]) != captureHash(observed.Data["observationEpoch"]) || captureHash(event.Data["observationOrdinal"]) != captureHash(observed.Data["observationOrdinal"]) {
		return invalid
	}
	return nil
}
