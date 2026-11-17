package netplane

import (
	"errors"
	"fmt"
	"reflect"
	"slices"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/proxyroute/iossimcapture"
)

const hostRecordingReservationTerminalContract = "mac_app_proxy_reservation_terminal_v1"

// This is the accepted provider reservation's original rejected identity task.
// It is neither a selected TCP source nor an OS flow-close/EOF acknowledgment.
type hostRecordingReservationTerminal struct {
	Contract                                                              string
	ConnectionID, ReservationID, IdentityOperationID                      string
	SourceEpoch, AdmissionOrdinal                                         uint64
	Stage, ErrorDomain                                                    string
	ErrorCode                                                             int64
	HasOSStatus                                                           bool
	Accepted, IdentityTaskReturned, CloseReadReturned, CloseWriteReturned bool
	SelectionIssued, RelayCreated, FlowOpenIssued, CarrierCreated         bool
	ReadIssuedCount, ReadObservedCount, WriteIssuedCount, SendIssuedCount uint64
	Reserved, Settled                                                     hostCaptureTCPEventRef
}

type hostRecordingReservationState struct {
	event                       iossimcapture.Event
	reserved                    hostCaptureTCPEventRef
	selected, effects, rejected bool
}

type hostRecordingReservationHistory struct {
	sources   map[string]*hostRecordingReservationState
	terminals map[string]*hostRecordingReservationTerminal
}

// Called by the existing full identity-checked journal reader. An unsupported
// rejection remains unresolved; missing input rows never establish a terminal.
func (h *hostRecordingReservationHistory) observe(event iossimcapture.Event, eventID string, item contracts.EvidenceItem) error {
	name, _ := event.Data["event"].(string)
	switch name {
	case "source_reserved", "source_not_captured", "flow_selected", "flow_opened", "flow_open_failed", "client_read_issued", "client_read_observed", "client_payload_send_issued", "client_payload_send_completed", "client_payload_send_failed", "client_terminal_send_issued", "client_terminal_send_completed", "client_terminal_send_failed", "ingress_connected", "flow_closed", "checkpoint_roster_source", "checkpoint_source":
	default:
		return nil
	}
	id, _ := event.Data["connectionID"].(string)
	if name == "source_reserved" {
		if !nativeCaptureConnectionIDValid(id) {
			return errors.New("HOST_RECORDING_RESERVATION_ID_INVALID")
		}
		if h.sources == nil {
			h.sources = map[string]*hostRecordingReservationState{}
			h.terminals = map[string]*hostRecordingReservationTerminal{}
		}
		if h.sources[id] != nil {
			return errors.New("HOST_RECORDING_RESERVATION_DUPLICATE")
		}
		ref, err := hostRecordingReservationRef(event, eventID, item)
		if err != nil {
			return err
		}
		h.sources[id] = &hostRecordingReservationState{event: event, reserved: ref}
		return nil
	}
	state := h.sources[id]
	if state == nil {
		return nil
	}
	if state.rejected {
		return errors.New("HOST_RECORDING_RESERVATION_OPERATION_AFTER_REJECTION")
	}
	if name == "checkpoint_roster_source" || name == "checkpoint_source" {
		return nil
	}
	if name != "source_not_captured" {
		if name == "flow_selected" {
			state.selected = true
		} else {
			state.effects = true
		}
		return nil
	}
	state.rejected = true
	if event.Data["reservationTerminalContract"] != hostRecordingReservationTerminalContract {
		return nil
	}
	if state.selected || state.effects {
		return errors.New("HOST_RECORDING_RESERVATION_REJECTION_HAS_INPUT_OWNER")
	}
	proof, err := decodeHostRecordingReservationTerminal(state.event, state.reserved, event, eventID, item)
	if err != nil {
		return err
	}
	h.terminals[id] = proof
	return nil
}

func hostRecordingReservationRef(event iossimcapture.Event, eventID string, item contracts.EvidenceItem) (hostCaptureTCPEventRef, error) {
	raw, err := event.MarshalJSON()
	if err != nil {
		return hostCaptureTCPEventRef{}, err
	}
	return hostCaptureTCPEventRef{Sequence: event.Sequence, EventID: eventID, EvidenceID: item.EvidenceID, SHA256: item.Hash, EventSHA256: digest.Hash(raw)}, nil
}

func decodeHostRecordingReservationTerminal(reserved iossimcapture.Event, reservedRef hostCaptureTCPEventRef, settled iossimcapture.Event, settledID string, item contracts.EvidenceItem) (*hostRecordingReservationTerminal, error) {
	invalid := errors.New("HOST_RECORDING_RESERVATION_TERMINAL_INVALID")
	birth, err := hostRecordingBirth(reserved)
	if err != nil {
		return nil, err
	}
	later, err := hostRecordingBirth(settled)
	if err != nil {
		return nil, err
	}
	if !birth.matches(later) || reserved.Sequence >= settled.Sequence || reserved.Data["transport"] != "tcp" || settled.Data["transport"] != "tcp" || reserved.Data["connectionID"] != settled.Data["connectionID"] || reserved.Data["captured"] != true || settled.Data["captured"] != false || settled.Data["reservationTerminalKind"] != "identity_rejected_before_selection" {
		return nil, invalid
	}
	for _, key := range []string{"identityOperationID", "signingID", "auditToken", "pid", "executablePath", "applicationEndpoint", "connectionID", "targetKind", "simulatorID", "vmProcess", "pidVersion"} {
		if !reflect.DeepEqual(reserved.Data[key], settled.Data[key]) {
			return nil, errors.New("HOST_RECORDING_RESERVATION_IDENTITY_CHANGED")
		}
	}
	operation, err := nativeCheckpointString(settled, "identityOperationID")
	if err != nil || operation == "" {
		return nil, invalid
	}
	if reserved.Data["providerAccepted"] != true {
		return nil, invalid
	}
	// Every zero/false must be an explicitly emitted owner observation.
	for _, key := range []string{"providerAccepted", "identityTaskReturned", "closeReadReturned", "closeWriteReturned"} {
		v, ok := settled.Data[key].(bool)
		if !ok || !v {
			return nil, invalid
		}
	}
	for _, key := range []string{"selectionIssued", "relayCreated", "flowOpenIssued", "carrierCreated"} {
		v, ok := settled.Data[key].(bool)
		if !ok || v {
			return nil, invalid
		}
	}
	for _, key := range []string{"readIssuedCount", "readObservedCount", "writeIssuedCount", "sendIssuedCount"} {
		v, err := nativeCheckpointUint(settled, key)
		if err != nil || v != 0 {
			return nil, invalid
		}
	}
	stage, err := nativeCheckpointString(settled, "identityStage")
	if err != nil {
		return nil, err
	}
	domain, err := nativeCheckpointString(settled, "identityErrorDomain")
	if err != nil {
		return nil, err
	}
	code, ok := hostCaptureInt64(settled.Data, "identityErrorCode")
	if !ok {
		return nil, invalid
	}
	hasOSStatus, ok := settled.Data["identityHasOSStatus"].(bool)
	if !ok {
		return nil, invalid
	}
	ref, err := hostRecordingReservationRef(settled, settledID, item)
	if err != nil {
		return nil, err
	}
	proof := &hostRecordingReservationTerminal{Contract: hostRecordingReservationTerminalContract, ConnectionID: settled.Data["connectionID"].(string), ReservationID: birth.reservation, SourceEpoch: birth.epoch, AdmissionOrdinal: birth.ordinal, IdentityOperationID: operation, Stage: stage, ErrorDomain: domain, ErrorCode: code, HasOSStatus: hasOSStatus, Accepted: true, IdentityTaskReturned: true, CloseReadReturned: true, CloseWriteReturned: true, Reserved: reservedRef, Settled: ref}
	if !validHostRecordingReservationRejection(proof) {
		return nil, invalid
	}
	return proof, nil
}

func validHostRecordingReservationRejection(p *hostRecordingReservationTerminal) bool {
	if p == nil || p.Contract != hostRecordingReservationTerminalContract || !p.Accepted || !p.IdentityTaskReturned || !p.CloseReadReturned || !p.CloseWriteReturned || p.SelectionIssued || p.RelayCreated || p.FlowOpenIssued || p.CarrierCreated || p.ReadIssuedCount != 0 || p.ReadObservedCount != 0 || p.WriteIssuedCount != 0 || p.SendIssuedCount != 0 || p.IdentityOperationID == "" {
		return false
	}
	switch p.Stage {
	case "vm_precheck", "vm_postcheck":
		return !p.HasOSStatus && p.ErrorDomain == "VM_PROCESS_IDENTITY_CHANGED" && p.ErrorCode == 1
	case "audit_guest_code":
		return p.HasOSStatus && p.ErrorDomain == "SOURCE_AUDIT_CODE_UNAVAILABLE"
	case "dynamic_validity":
		return p.HasOSStatus && p.ErrorDomain == "SOURCE_CODE_INVALID" && p.ErrorCode != 0
	case "static_code":
		return p.HasOSStatus && p.ErrorDomain == "SOURCE_STATIC_CODE_UNAVAILABLE"
	case "prepared_identity":
		return p.HasOSStatus && p.ErrorDomain == "SOURCE_PREPARED_CODE_IDENTITY_CHANGED"
	case "dynamic_revalidation":
		return p.HasOSStatus && p.ErrorDomain == "SOURCE_CODE_REVALIDATION_FAILED" && p.ErrorCode != 0
	}
	return false
}

// The historical full-journal verifier must also match ReservationTerminal to
// its independently decoded terminal map. This checks its native-only domain
// and exact cut; no selected/carrier/parser/publication authority is produced.
func verifyHostRecordingReservationTerminal(native hostRecordingNativeSource, cut hostCaptureCheckpointReceipt) bool {
	p := native.ReservationTerminal
	if !validHostRecordingReservationRejection(p) || !nativeCaptureConnectionIDValid(p.ConnectionID) || p.ReservationID == "" || p.SourceEpoch == 0 || p.AdmissionOrdinal == 0 || p.ConnectionID != native.ConnectionID || p.ReservationID != native.ReservationID || p.SourceEpoch != native.SourceEpoch || p.AdmissionOrdinal != native.AdmissionOrdinal || p.SourceEpoch > cut.CutEpoch || p.AdmissionOrdinal >= cut.MarkerOrdinal || native.Current != nil || native.Terminal != nil || native.PreCarrier != nil || native.Selected != (hostCaptureTCPEventRef{}) || native.Connected != (hostCaptureTCPEventRef{}) || native.Closed != (hostCaptureTCPEventRef{}) {
		return false
	}
	if p.Reserved.Sequence == 0 || p.Reserved.Sequence >= p.Settled.Sequence || p.Settled.Sequence > cut.HistoryThrough || cut.HistoryThrough+1 != cut.Started.Sequence {
		return false
	}
	for _, r := range []hostCaptureTCPEventRef{p.Reserved, p.Settled} {
		expected := fmt.Sprintf("%s:%s:%s:%d", cut.CaptureID, cut.Generation, cut.JournalID, r.Sequence)
		if r.EventID != expected || r.EvidenceID == "" || !validLowerSHA256(r.SHA256) || !validLowerSHA256(r.EventSHA256) || !slices.Contains(native.EvidenceRefs, r.EvidenceID) {
			return false
		}
	}
	return true
}
