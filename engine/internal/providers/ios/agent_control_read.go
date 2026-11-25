package ios

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

// Reads use only CoreDevice's paired private App Group file service. They do
// not launch the Agent, acquire foreground ownership or assert new OS facts.
func (p *Provider) ReadIOSAgentJournal(ctx context.Context, d contracts.Device, method string, input, output any) error {
	binding := d.IosAgentControl
	if binding.State != "ready" || binding.ControlPreparationID == "" {
		return captureProtocol("IOS_AGENT_CONTROL_NOT_PREPARED")
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return err
	}
	var q map[string]json.RawMessage
	if err = json.Unmarshal(raw, &q); err != nil {
		return err
	}
	field := func(name string) string { var v string; _ = json.Unmarshal(q[name], &v); return v }
	read := func(name string, result any) error {
		bytes, e := p.copyAgentPrivateFile(ctx, d, "appGroupDataContainer", agentAppGroup, "Library/Application Support/ViloxCapture/"+name)
		if e != nil {
			return e
		}
		if contracts.DecodeJSON(bytes, result) != nil {
			return captureProtocol("IOS_AGENT_CONTROL_JOURNAL_INVALID")
		}
		return nil
	}
	encode := func(value any) error {
		bytes, e := json.Marshal(value)
		if e != nil {
			return e
		}
		return contracts.DecodeJSON(bytes, output)
	}
	if method == "routing" && field("observationKind") == "source-identity" {
		var install struct {
			ConfigurationID string `json:"configurationId"`
			OwnerEpoch      string `json:"ownerEpoch"`
		}
		if err = read("installation.json", &install); err != nil {
			return err
		}
		if install.ConfigurationID != binding.SourceIdentity.ConfigurationID || install.OwnerEpoch != binding.SourceIdentity.OwnerEpoch {
			return captureProtocol("IOS_PACKET_CAPTURE_SOURCE_CHANGED")
		}
		versions := strings.Split(d.OSVersion, ".")
		major, me := strconv.Atoi(versions[0])
		minor := 0
		var ne error
		if len(versions) > 1 {
			minor, ne = strconv.Atoi(versions[1])
		}
		if me != nil || ne != nil {
			return captureProtocol("IOS_AGENT_OS_VERSION_UNCONFIRMED")
		}
		supported := major > 17 || major == 17 && minor >= 4
		facts := map[string]any{"supported": supported, "minimumOSVersion": "17.4", "systemVPNStatus": "unknown"}
		if supported {
			facts["sourceIdentity"] = binding.SourceIdentity
		} else {
			facts["unavailableReason"] = "IOS_PACKET_REQUIRES_IOS_17_4"
		}
		return encode(map[string]any{"deviceId": d.DeviceID, "preparationId": binding.ControlPreparationID, "platform": "ios", "permission": "unknown", "observationKind": "source-identity", "iosPacketTunnel": facts})
	}
	requestID := field("requestId")
	foreground := func(id string) (map[string]any, error) {
		if id == "" {
			return nil, nil
		}
		var f struct {
			Handoff struct {
				ID string `json:"id"`
			} `json:"handoff"`
			RestoreBundleID      string `json:"restoreBundleId"`
			Stage                string `json:"stage"`
			ActivationDispatched *bool  `json:"activationDispatched"`
			ActivationConfirmed  *bool  `json:"activationConfirmed"`
			RestoreDispatched    *bool  `json:"restoreDispatched"`
			RestoreConfirmed     *bool  `json:"restoreConfirmed"`
			ControlQuiescent     *bool  `json:"controlQuiescent"`
			ObservedAt           string `json:"observedAt"`
		}
		err := read("foreground-"+agentControlHash(id)+".json", &f)
		if err != nil {
			return nil, err
		}
		if f.Handoff.ID != id || f.ObservedAt == "" {
			return nil, captureProtocol("IOS_PACKET_FOREGROUND_FINALIZER_OWNER_CHANGED")
		}
		value := map[string]any{"requestId": id, "returnState": "unknown", "observedAt": f.ObservedAt}
		if f.Stage == "restored" {
			value["returnState"] = "restored"
		}
		if f.RestoreBundleID != "" {
			value["restoreBundleId"] = f.RestoreBundleID
		}
		if f.ActivationDispatched != nil {
			value["activationDispatched"] = *f.ActivationDispatched
		}
		if f.ActivationConfirmed != nil {
			value["activationConfirmed"] = *f.ActivationConfirmed
		}
		if f.RestoreDispatched != nil {
			value["restoreDispatched"] = *f.RestoreDispatched
		}
		if f.RestoreConfirmed != nil {
			value["restoreConfirmed"] = *f.RestoreConfirmed
		}
		if f.ControlQuiescent != nil {
			value["controlQuiescent"] = *f.ControlQuiescent
		}
		return value, nil
	}
	if method == "routing" {
		var value map[string]any
		if err = read("routing-"+agentControlHash(requestID)+".json", &value); err != nil {
			return err
		}
		// Original routing results are immutable effect observations; Provider's
		// routing consumer validates exact request, owner and source delivery.
		return encode(value)
	}
	if method == "configuration-restore" {
		var lease struct {
			LeaseID          string                                          `json:"leaseId"`
			NetworkSessionID string                                          `json:"networkSessionId"`
			SourceIdentity   contracts.IOSPacketTunnelSourceIdentity         `json:"sourceIdentity"`
			BaselineHash     string                                          `json:"baselineHash"`
			RestoreRequest   *contracts.NativeIOSConfigurationRestoreRequest `json:"restoreRequest"`
			RestoreResult    json.RawMessage                                 `json:"restoreResult"`
		}
		if err = read("lease-"+agentControlHash(field("leaseId"))+".json", &lease); err != nil {
			return err
		}
		var request contracts.NativeIOSConfigurationRestoreRequest
		if contracts.DecodeJSON(raw, &request) != nil {
			return captureProtocol("NATIVE_REQUEST_SHAPE_INVALID")
		}
		if lease.LeaseID != request.LeaseID || lease.NetworkSessionID != request.NetworkSessionID || lease.BaselineHash != request.BaselineHash || !reflect.DeepEqual(lease.SourceIdentity, request.SourceIdentity) {
			return captureProtocol("IOS_PACKET_CONFIGURATION_RESTORE_RECEIPT_INVALID")
		}
		if lease.RestoreRequest == nil {
			if len(lease.RestoreResult) != 0 {
				return captureProtocol("IOS_PACKET_CONFIGURATION_RESTORE_RECEIPT_INVALID")
			}
			return captureProtocol("IOS_PACKET_CONFIGURATION_RESTORE_UNRESOLVED")
		}
		original := *lease.RestoreRequest
		original.QueryOnly = request.QueryOnly
		original.ControllerPreparationID = request.ControllerPreparationID
		if !reflect.DeepEqual(original, request) {
			return captureProtocol("IOS_PACKET_CONFIGURATION_RESTORE_REQUEST_REUSE")
		}
		if len(lease.RestoreResult) == 0 {
			return captureProtocol("IOS_PACKET_CONFIGURATION_RESTORE_UNRESOLVED")
		}
		return contracts.DecodeJSON(lease.RestoreResult, output)
	}
	var owner contracts.NativeNetworkCaptureOwner
	if contracts.DecodeJSON(q["owner"], &owner) != nil || owner.DeviceID != d.DeviceID {
		return captureProtocol("NETWORK_CAPTURE_OWNER_MISMATCH")
	}
	key, e := IOSAgentControlSHA(owner)
	if e != nil {
		return e
	}
	var snapshot struct {
		Version        string                                  `json:"version"`
		Bootstrap      string                                  `json:"controlBootstrapSHA256"`
		Owner          contracts.NativeNetworkCaptureOwner     `json:"owner"`
		SourceIdentity contracts.IOSPacketTunnelSourceIdentity `json:"sourceIdentity"`
		PlanHash       string                                  `json:"planHash"`
		Result         map[string]any                          `json:"result"`
		SourceResult   map[string]any                          `json:"sourceResult"`
		Operations     map[string]json.RawMessage              `json:"operations"`
		Events         []contracts.NativeNetworkCaptureEvent   `json:"events"`
		Fence          map[string]any                          `json:"fence"`
	}
	if err = read("observation-"+key+".json", &snapshot); err != nil {
		return err
	}
	if snapshot.Version != "1" || snapshot.Bootstrap != binding.BootstrapSHA256 || snapshot.Owner != owner || !reflect.DeepEqual(snapshot.SourceIdentity, binding.SourceIdentity) || snapshot.PlanHash == "" {
		return captureProtocol("IOS_AGENT_CONTROL_JOURNAL_OWNER_CHANGED")
	}
	if method == "events" || method == "source-events" {
		after, ae := strconv.ParseInt(field("after"), 10, 64)
		var limit int64
		if json.Unmarshal(q["limit"], &limit) != nil || ae != nil || after < 0 || limit < 1 {
			return captureProtocol("IOS_PACKET_EVENT_WATERMARK_INVALID")
		}
		selected := []contracts.NativeNetworkCaptureEvent{}
		next := after
		for _, event := range snapshot.Events {
			seq, se := strconv.ParseInt(event.Sequence, 10, 64)
			if se != nil {
				return captureProtocol("NETWORK_CAPTURE_EVENT_SEQUENCE_INVALID")
			}
			if seq > after && int64(len(selected)) < limit {
				selected = append(selected, event)
				next = seq
			}
		}
		return encode(contracts.NativeNetworkCaptureEventsResult{ProtocolVersion: "2.0.0", Owner: owner, EventHighWatermark: strconv.Itoa(len(snapshot.Events)), Events: selected, NextAfter: strconv.FormatInt(next, 10)})
	}
	value := snapshot.Result
	if method == "source-observe" {
		value = snapshot.SourceResult
	}
	if len(value) == 0 {
		return captureProtocol("IOS_AGENT_CONTROL_JOURNAL_INVALID")
	}
	if operation, ok := snapshot.Operations[requestID]; ok {
		var op contracts.NativeNetworkCaptureOperation
		if contracts.DecodeJSON(operation, &op) != nil || op.RequestID != requestID || contracts.Validate("NativeNetworkCaptureOperation", op) != nil {
			return captureProtocol("IOS_AGENT_CONTROL_JOURNAL_INVALID")
		}
		value["operation"] = op
		// Prepare and source retirement commit in the shared journal without
		// handing off to the foreground Agent. They never create this file.
		// Consent progress is read before the completion of that handoff.
		if method != "consent-progress" && (op.Kind == "consent" || op.Kind == "start" || op.Kind == "stop" || op.Kind == "source_fence") {
			facts, fe := foreground(requestID)
			if fe != nil {
				var pending *providers.IOSAgentControlResponsePending
				if !errors.As(fe, &pending) {
					return fe
				}
			} else if facts != nil {
				value["iosForegroundHandoff"] = facts
			}
		}
	}
	if method == "status" || method == "consent-progress" {
		return encode(value)
	}
	if method == "source-observe" {
		if field("planHash") != snapshot.PlanHash || field("controllerPreparationId") != binding.ControlPreparationID {
			return captureProtocol("IOS_PACKET_CONTROLLER_PREPARATION_CHANGED")
		}
		var source contracts.IOSPacketTunnelSourceIdentity
		if contracts.DecodeJSON(q["sourceIdentity"], &source) != nil || !reflect.DeepEqual(source, snapshot.SourceIdentity) {
			return captureProtocol("IOS_PACKET_SOURCE_IDENTITY_CHANGED")
		}
		result := map[string]any{"protocolVersion": "2.0.0", "owner": owner, "planHash": snapshot.PlanHash, "controllerPreparationId": binding.ControlPreparationID, "sourceIdentity": source, "requestId": requestID, "capture": value}
		if snapshot.Fence != nil {
			operation, _ := snapshot.Fence["operation"].(map[string]any)
			fenceID, _ := operation["requestId"].(string)
			if fenceID == "" || operation["kind"] != "source_fence" {
				return captureProtocol("IOS_AGENT_CONTROL_JOURNAL_INVALID")
			}
			// The capture snapshot predates the foreground finalizer. Publish
			// the original fence's own receipt, never the queried operation's.
			facts := value["iosForegroundHandoff"]
			if fenceID != requestID {
				proof, err := foreground(fenceID)
				var pending *providers.IOSAgentControlResponsePending
				if err != nil && !errors.As(err, &pending) {
					return err
				}
				facts = nil
				if proof != nil {
					facts = proof
				}
			}
			if facts != nil {
				snapshot.Fence["iosForegroundHandoff"] = facts
			}
			result["fence"] = snapshot.Fence
		}
		return encode(result)
	}
	return captureProtocol("IOS_AGENT_CONTROL_READ_METHOD_INVALID")
}
