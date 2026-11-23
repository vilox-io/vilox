package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
)

const OfflineIOSAgentResetScope = "release-ios-capture-and-control-admission-after-app-removal-v1"

type OfflineIOSAgentResetTarget struct {
	DeviceID          string `json:"deviceId"`
	WorkspaceID       string `json:"workspaceId"`
	Revision          int64  `json:"revision"`
	BodySHA256        string `json:"bodySha256"`
	AgentOperationID  string `json:"agentOperationId"`
	RunnerOperationID string `json:"runnerOperationId"`
}

type OfflineIOSAgentResetAnchor struct {
	Kind        string `json:"kind"`
	ID          string `json:"id"`
	WorkspaceID string `json:"workspaceId"`
	Revision    int64  `json:"revision"`
	BodySHA256  string `json:"bodySha256"`
	CreatedAt   string `json:"createdAt"`
}

// OfflineIOSAgentRemovalReceipt pins an official CoreDevice uninstall result.
// This is used only when the old Agent source prevents its own management hold
// from admitting the removal that would otherwise prove the reset safe.
type OfflineIOSAgentRemovalReceipt struct {
	AppID         string `json:"appId"`
	Path          string `json:"path"`
	SHA256        string `json:"sha256"`
	CommandType   string `json:"commandType"`
	CoreDeviceID  string `json:"coreDeviceId"`
	DeviceUDID    string `json:"deviceUdid"`
	SchemaVersion int64  `json:"schemaVersion"`
}

// OfflineIOSPacketTunnelExitProof is generated from an official CoreDevice
// process inventory after both Agent bundles are absent. The raw-output hash
// pins the exact observation; AbsenceSHA256 pins the semantic fact used when
// the reviewed plan is rechecked.
type OfflineIOSPacketTunnelExitProof struct {
	CommandType         string `json:"commandType"`
	DeviceUDID          string `json:"deviceUdid"`
	CoreDeviceID        string `json:"coreDeviceId"`
	SchemaVersion       int64  `json:"schemaVersion"`
	ProcessOutputBase64 string `json:"processOutputBase64"`
	ProcessOutputSHA256 string `json:"processOutputSha256"`
	AbsenceSHA256       string `json:"absenceSha256"`
	ExtensionExited     bool   `json:"extensionExited"`
	ObservedAt          string `json:"observedAt"`
}

// OfflineIOSPacketTunnelAbsenceSHA256 pins the semantic fact established by an
// official process inventory. The raw output hash separately pins the complete
// observation used to produce it.
func OfflineIOSPacketTunnelAbsenceSHA256(commandType, deviceUDID, coreDeviceID string, extensionExited bool) string {
	raw, _ := json.Marshal(struct {
		CommandType     string `json:"commandType"`
		DeviceUDID      string `json:"deviceUdid"`
		CoreDeviceID    string `json:"coreDeviceId"`
		ExtensionExited bool   `json:"extensionExited"`
	}{
		CommandType: commandType, DeviceUDID: deviceUDID,
		CoreDeviceID: coreDeviceID, ExtensionExited: extensionExited,
	})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// This plan revokes admission only. It contains no capture body, device output,
// source-close claim, or resolution of an original unknown operation.
type OfflineIOSAgentResetPlan struct {
	Scope                 string                           `json:"scope"`
	StateRoot             string                           `json:"stateRoot"`
	StoreID               string                           `json:"storeId"`
	Target                OfflineIOSAgentResetTarget       `json:"target"`
	CaptureID             string                           `json:"captureId"`
	ControlPreparationID  string                           `json:"controlPreparationId"`
	SourceCreatedAt       string                           `json:"sourceCreatedAt"`
	PreservedClosureID    string                           `json:"preservedClosureId"`
	Anchors               []OfflineIOSAgentResetAnchor     `json:"anchors"`
	UninstallReceiptIDs   []string                         `json:"uninstallReceiptIds"`
	RemovalReceipts       []OfflineIOSAgentRemovalReceipt  `json:"removalReceipts,omitempty"`
	RemovalProof          string                           `json:"removalProof,omitempty"`
	RemovalHoldID         string                           `json:"removalHoldId,omitempty"`
	PacketTunnelExitProof *OfflineIOSPacketTunnelExitProof `json:"packetTunnelExitProof,omitempty"`
}

type offlineIOSPacketOwner struct {
	DeviceID    string `json:"deviceId"`
	WorkspaceID string `json:"workspaceId"`
	CaptureID   string `json:"captureId"`
}

type offlineIOSAgentControlOwner struct {
	PreparationID string
	SessionID     string
	WorkspaceID   string
}

type offlineIOSAgentAppReceipt struct {
	ReceiptID   string `json:"receiptId"`
	OperationID string `json:"operationId"`
	SourceID    string `json:"sourceId"`
	WorkspaceID string `json:"workspaceId"`
	PrincipalID string `json:"principalId"`
	DeviceID    string `json:"deviceId"`
	HoldID      string `json:"holdId"`
	Outcome     string `json:"outcome"`
	Proof       string `json:"proof"`
	At          string `json:"at"`
	ErrorCode   string `json:"errorCode"`
}

type offlineIOSAgentResetReader struct {
	ctx  context.Context
	tx   *sql.Tx
	plan *OfflineIOSAgentResetPlan
}

// IDs are canonical document keys. The stored workspace is returned so each
// management operation retains its own original workspace, including "".
func (r offlineIOSAgentResetReader) read(kind, id string, value any) (OfflineIOSAgentResetAnchor, error) {
	a := OfflineIOSAgentResetAnchor{Kind: kind, ID: id}
	if id == "" {
		return a, errors.New("OFFLINE_IOS_AGENT_RESET_ANCHOR_ID_REQUIRED")
	}
	if err := r.tx.QueryRowContext(r.ctx, "SELECT workspace,created FROM docs WHERE kind=? AND id=?", kind, id).Scan(&a.WorkspaceID, &a.CreatedAt); err != nil {
		return a, err
	}
	// Reuse the formal offline document reader for decoding and exact revision /
	// body anchoring; only the creation-time metadata is additional here.
	documents := OfflineTransportDiscardPlan{}
	reader := offlineTransportDiscardReader{r.ctx, r.tx, &documents}
	if err := reader.read(kind, id, a.WorkspaceID, value); err != nil {
		return a, err
	}
	a.Revision, a.BodySHA256 = documents.Anchors[0].Revision, documents.Anchors[0].BodySHA256
	r.plan.Anchors = append(r.plan.Anchors, a)
	return a, nil
}

func PlanOfflineIOSAgentReset(ctx context.Context, root string, target OfflineIOSAgentResetTarget) (OfflineIOSAgentResetPlan, error) {
	return PlanOfflineIOSAgentResetWithRemoval(ctx, root, target, nil, OfflineIOSPacketTunnelExitProof{})
}

// PlanOfflineIOSAgentResetWithRemoval is the explicit reset path for a stale
// source which still owns the device. The callers must supply two exact,
// successful CoreDevice uninstall receipts for the Agent and Runner and prove
// both bundles absent before entering the stopped-state transaction.
func PlanOfflineIOSAgentResetWithRemoval(ctx context.Context, root string, target OfflineIOSAgentResetTarget, receipts []OfflineIOSAgentRemovalReceipt, exitProof OfflineIOSPacketTunnelExitProof) (OfflineIOSAgentResetPlan, error) {
	db, err := offlineDB(root, false)
	if err != nil {
		return OfflineIOSAgentResetPlan{}, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return OfflineIOSAgentResetPlan{}, err
	}
	defer tx.Rollback()
	p, err := offlineIOSAgentResetPlan(ctx, tx, root, target, receipts, exitProof)
	if err != nil {
		return p, err
	}
	return p, tx.Commit()
}

func offlineIOSAgentResetPlan(ctx context.Context, tx *sql.Tx, root string, target OfflineIOSAgentResetTarget, removalReceipts []OfflineIOSAgentRemovalReceipt, exitProof OfflineIOSPacketTunnelExitProof) (OfflineIOSAgentResetPlan, error) {
	p := OfflineIOSAgentResetPlan{Scope: OfflineIOSAgentResetScope, StateRoot: root, Target: target}
	hash, err := hex.DecodeString(target.BodySHA256)
	removalMode := len(removalReceipts) != 0
	operationIDsValid := target.AgentOperationID != "" && target.RunnerOperationID != "" && target.AgentOperationID != target.RunnerOperationID
	if removalMode {
		operationIDsValid = target.AgentOperationID == "" && target.RunnerOperationID == ""
	}
	if target.DeviceID == "" || target.WorkspaceID == "" || target.Revision < 1 || err != nil || len(hash) != 32 || hex.EncodeToString(hash) != target.BodySHA256 || !operationIDsValid {
		return p, errors.New("OFFLINE_IOS_AGENT_RESET_TARGET_INVALID")
	}
	r := offlineIOSAgentResetReader{ctx, tx, &p}
	var identity struct {
		ID string `json:"id"`
	}
	if _, err = r.read("store_identity", "active", &identity); err != nil {
		return p, err
	}
	if identity.ID == "" {
		return p, errors.New("STORE_IDENTITY_MISSING")
	}
	p.StoreID = identity.ID
	var device contracts.Device
	if _, err = r.read("device", target.DeviceID, &device); err != nil {
		return p, err
	}
	if device.DeviceID != target.DeviceID || device.Platform != "ios" || device.Kind != "physical" || device.PlatformIdentityRef == "" || device.ActiveInputID != "" || !removalMode && device.HoldID != "" {
		return p, errors.New("OFFLINE_IOS_AGENT_RESET_DEVICE_UNCONFIRMED")
	}
	var owningRun contracts.Run
	var owningHold contracts.Hold
	if removalMode {
		validated, validateErr := validateOfflineIOSAgentRemovalReceipts(device, removalReceipts)
		if validateErr != nil {
			return p, validateErr
		}
		if validateErr = validateOfflineIOSPacketTunnelExitProof(device, validated, exitProof); validateErr != nil {
			return p, validateErr
		}
		p.RemovalReceipts = validated
		p.PacketTunnelExitProof = &exitProof
		if device.HoldID == "" {
			return p, errors.New("OFFLINE_IOS_AGENT_REMOVAL_HOLD_REQUIRED")
		}
		holdAnchor, holdErr := r.read("hold", device.HoldID, &owningHold)
		if holdErr != nil {
			return p, holdErr
		}
		if holdAnchor.WorkspaceID != target.WorkspaceID || owningHold.HoldID != device.HoldID || owningHold.DeviceID != device.DeviceID || owningHold.WorkspaceID != target.WorkspaceID || owningHold.OwnerKind != "run" || owningHold.OwnerID == "" || device.SessionID == "" || device.Epoch == "" || owningHold.Epoch != device.Epoch || owningHold.SessionID != device.SessionID || (owningHold.State != "active" && owningHold.State != "needs_attention") {
			return p, errors.New("OFFLINE_IOS_AGENT_REMOVAL_HOLD_CHANGED")
		}
		p.RemovalHoldID = owningHold.HoldID
		var holdClosure contracts.ResourceClosure
		closureAnchor, closureErr := r.read("closure", device.HoldID, &holdClosure)
		if closureErr != nil {
			return p, closureErr
		}
		if closureAnchor.WorkspaceID != target.WorkspaceID || holdClosure.ResourceID != device.HoldID || holdClosure.Kind != "device_hold" || holdClosure.OwnerScope != "run" || holdClosure.OwnerID != owningHold.OwnerID || holdClosure.DeviceID != device.DeviceID || holdClosure.Status == "closed" {
			return p, errors.New("OFFLINE_IOS_AGENT_REMOVAL_HOLD_CLOSURE_CHANGED")
		}
		proofInput, _ := json.Marshal(validated)
		proofHash := sha256.Sum256(proofInput)
		p.RemovalProof = "ios-agent-removal-receipts:" + hex.EncodeToString(proofHash[:])
		owningRun, err = r.terminalRun(device, owningHold)
		if err != nil {
			return p, err
		}
	} else if exitProof != (OfflineIOSPacketTunnelExitProof{}) {
		return p, errors.New("OFFLINE_IOS_PACKET_TUNNEL_EXIT_PROOF_UNEXPECTED")
	}
	var owner offlineIOSPacketOwner
	anchor, err := r.read("ios_packet_capture_owner", target.DeviceID, &owner)
	if err != nil {
		return p, err
	}
	if anchor.WorkspaceID != "" || anchor.Revision != target.Revision || anchor.BodySHA256 != target.BodySHA256 || owner.DeviceID != target.DeviceID || owner.WorkspaceID != target.WorkspaceID || owner.CaptureID == "" {
		return p, errors.New("OFFLINE_IOS_AGENT_RESET_OWNER_CHANGED")
	}
	p.CaptureID, p.PreservedClosureID = owner.CaptureID, owner.CaptureID+":vpn"
	var closure contracts.ResourceClosure
	anchor, err = r.read("closure", p.PreservedClosureID, &closure)
	if err != nil {
		return p, err
	}
	if anchor.WorkspaceID != owner.WorkspaceID || closure.ResourceID != p.PreservedClosureID || closure.Kind != "ios_packet_vpn_capture" || closure.DeviceID != device.DeviceID || !closure.Critical || closure.OwnerID == "" || (closure.OwnerScope != "network_session" && closure.OwnerScope != "attempt") || closure.Metadata["captureId"] != owner.CaptureID {
		return p, errors.New("OFFLINE_IOS_AGENT_RESET_CLOSURE_OWNER_CHANGED")
	}
	// This unique capture closure is created in the source-admission transaction.
	// Unlike an owner index's first-created time, its birth cannot refer to a
	// previous capture which once occupied the same reusable device index.
	born, err := time.Parse(time.RFC3339Nano, anchor.CreatedAt)
	if err != nil {
		return p, errors.New("OFFLINE_IOS_AGENT_RESET_SOURCE_TIME_UNCONFIRMED")
	}
	p.SourceCreatedAt = anchor.CreatedAt
	var control offlineIOSAgentControlOwner
	anchor, err = r.read("ios_agent_control_owner", target.DeviceID, &control)
	if err != nil {
		return p, err
	}
	binding := device.IosAgentControl
	if anchor.WorkspaceID != "" || control.WorkspaceID != target.WorkspaceID || control.PreparationID == "" ||
		control.SessionID == "" || binding.ControlPreparationID != control.PreparationID ||
		binding.NetworkSessionID != control.SessionID || binding.WorkspaceID != control.WorkspaceID ||
		binding.DeviceID != device.DeviceID || binding.ActiveOperationID != "" {
		return p, errors.New("OFFLINE_IOS_AGENT_RESET_CONTROL_CHANGED")
	}
	if closure.Metadata["sessionId"] != control.SessionID {
		return p, errors.New("OFFLINE_IOS_AGENT_RESET_CONTROL_CAPTURE_MISMATCH")
	}
	if removalMode {
		if closure.OwnerScope != "network_session" || closure.OwnerID != control.SessionID {
			return p, errors.New("OFFLINE_IOS_AGENT_RESET_CAPTURE_OWNER_CHANGED")
		}
		if err = r.networkProducersRetired(device, owningHold, owningRun, control.SessionID); err != nil {
			return p, err
		}
	}
	var preparation contracts.PreparationRecord
	anchor, err = r.read("preparation", control.PreparationID, &preparation)
	if err != nil {
		return p, err
	}
	if anchor.WorkspaceID != target.WorkspaceID || preparation.PreparationID != control.PreparationID ||
		preparation.Kind != "agent_control" || preparation.DeviceID != device.DeviceID ||
		preparation.CandidateDevice.IosAgentControl.BootstrapSHA256 != binding.BootstrapSHA256 {
		return p, errors.New("OFFLINE_IOS_AGENT_RESET_CONTROL_PREPARATION_CHANGED")
	}
	p.ControlPreparationID = control.PreparationID
	if !removalMode {
		for _, removal := range []struct{ operation, app string }{{target.AgentOperationID, "dev.vilox.agent"}, {target.RunnerOperationID, "dev.vilox.automation.xctrunner"}} {
			if err = r.removal(device, born, removal.operation, removal.app); err != nil {
				return p, err
			}
		}
	}
	return p, nil
}

func validateOfflineIOSAgentRemovalReceipts(device contracts.Device, receipts []OfflineIOSAgentRemovalReceipt) ([]OfflineIOSAgentRemovalReceipt, error) {
	if len(receipts) != 2 {
		return nil, errors.New("OFFLINE_IOS_AGENT_REMOVAL_RECEIPTS_REQUIRED")
	}
	udid := strings.TrimPrefix(device.PlatformIdentityRef, "ios:")
	if udid == device.PlatformIdentityRef || udid == "" {
		return nil, errors.New("OFFLINE_IOS_AGENT_REMOVAL_DEVICE_INVALID")
	}
	wantApps := []string{"dev.vilox.agent", "dev.vilox.automation.xctrunner"}
	seen := map[string]bool{}
	validated := make([]OfflineIOSAgentRemovalReceipt, 0, len(receipts))
	for _, receipt := range receipts {
		if receipt.AppID == "" || receipt.Path == "" || !filepath.IsAbs(receipt.Path) || receipt.SHA256 == "" || receipt.SchemaVersion < 1 || receipt.DeviceUDID != udid || receipt.CommandType != "devicectl.device.uninstall.app" || !slices.Contains(wantApps, receipt.AppID) || seen[receipt.AppID] {
			return nil, errors.New("OFFLINE_IOS_AGENT_REMOVAL_RECEIPT_INVALID")
		}
		raw, err := os.ReadFile(receipt.Path)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(raw)
		if hex.EncodeToString(sum[:]) != receipt.SHA256 {
			return nil, errors.New("OFFLINE_IOS_AGENT_REMOVAL_RECEIPT_CHANGED")
		}
		var value struct {
			Info struct {
				Arguments   []string `json:"arguments"`
				CommandType string   `json:"commandType"`
				JSONVersion int64    `json:"jsonVersion"`
				Outcome     string   `json:"outcome"`
			} `json:"info"`
			Result struct {
				DeviceIdentifier        string `json:"deviceIdentifier"`
				UninstalledApplications []struct {
					BundleID string `json:"bundleID"`
				} `json:"uninstalledApplications"`
			} `json:"result"`
		}
		if err = contracts.DecodeJSON(raw, &value); err != nil {
			return nil, errors.New("OFFLINE_IOS_AGENT_REMOVAL_RECEIPT_INVALID")
		}
		deviceArg := -1
		for i := range value.Info.Arguments {
			if value.Info.Arguments[i] == "--device" || value.Info.Arguments[i] == "-d" {
				deviceArg = i
				break
			}
		}
		if value.Info.Outcome != "success" || value.Info.CommandType != receipt.CommandType || value.Info.JSONVersion != receipt.SchemaVersion || deviceArg < 0 || deviceArg+1 >= len(value.Info.Arguments) || value.Info.Arguments[deviceArg+1] != udid || value.Result.DeviceIdentifier == "" || value.Result.DeviceIdentifier != receipt.CoreDeviceID || len(value.Result.UninstalledApplications) != 1 || value.Result.UninstalledApplications[0].BundleID != receipt.AppID {
			return nil, errors.New("OFFLINE_IOS_AGENT_REMOVAL_RECEIPT_INVALID")
		}
		seen[receipt.AppID] = true
		validated = append(validated, receipt)
	}
	if !seen[wantApps[0]] || !seen[wantApps[1]] {
		return nil, errors.New("OFFLINE_IOS_AGENT_REMOVAL_RECEIPTS_REQUIRED")
	}
	slices.SortFunc(validated, func(a, b OfflineIOSAgentRemovalReceipt) int {
		if a.AppID < b.AppID {
			return -1
		}
		if a.AppID > b.AppID {
			return 1
		}
		return 0
	})
	return validated, nil
}

func validateOfflineIOSPacketTunnelExitProof(device contracts.Device, receipts []OfflineIOSAgentRemovalReceipt, proof OfflineIOSPacketTunnelExitProof) error {
	udid := strings.TrimPrefix(device.PlatformIdentityRef, "ios:")
	schemaValid := proof.SchemaVersion >= 1
	observedAt, observedErr := time.Parse(time.RFC3339Nano, proof.ObservedAt)
	output, outputDecodeErr := base64.StdEncoding.DecodeString(proof.ProcessOutputBase64)
	outputHash, outputErr := hex.DecodeString(proof.ProcessOutputSHA256)
	computedOutputHash := sha256.Sum256(output)
	if device.Platform != "ios" || device.Kind != "physical" || udid == "" || udid == device.PlatformIdentityRef ||
		len(receipts) != 2 || receipts[0].DeviceUDID != udid || receipts[1].DeviceUDID != udid ||
		receipts[0].CoreDeviceID == "" || receipts[0].CoreDeviceID != receipts[1].CoreDeviceID ||
		proof.CommandType != "devicectl.device.info.processes" ||
		proof.DeviceUDID != udid || proof.CoreDeviceID != receipts[0].CoreDeviceID ||
		!schemaValid || !proof.ExtensionExited || observedErr != nil || observedAt.IsZero() ||
		outputDecodeErr != nil || len(output) == 0 || outputErr != nil || len(outputHash) != sha256.Size ||
		hex.EncodeToString(outputHash) != proof.ProcessOutputSHA256 ||
		hex.EncodeToString(computedOutputHash[:]) != proof.ProcessOutputSHA256 ||
		proof.AbsenceSHA256 != OfflineIOSPacketTunnelAbsenceSHA256(proof.CommandType, proof.DeviceUDID, proof.CoreDeviceID, proof.ExtensionExited) {
		return errors.New("OFFLINE_IOS_PACKET_TUNNEL_EXIT_PROOF_INVALID")
	}
	var inventory struct {
		Info struct {
			Arguments   []string `json:"arguments"`
			CommandType string   `json:"commandType"`
			JSONVersion int64    `json:"jsonVersion"`
			Outcome     string   `json:"outcome"`
		} `json:"info"`
		Result struct {
			DeviceIdentifier string `json:"deviceIdentifier"`
			Processes        []struct {
				PID        int64  `json:"processIdentifier"`
				Executable string `json:"executable"`
			} `json:"runningProcesses"`
		} `json:"result"`
	}
	if contracts.DecodeJSON(output, &inventory) != nil ||
		inventory.Info.Outcome != "success" ||
		inventory.Info.CommandType != proof.CommandType ||
		inventory.Info.JSONVersion != proof.SchemaVersion ||
		inventory.Result.DeviceIdentifier != proof.CoreDeviceID ||
		inventory.Result.Processes == nil || len(inventory.Result.Processes) == 0 {
		return errors.New("OFFLINE_IOS_PACKET_TUNNEL_EXIT_PROOF_INVALID")
	}
	deviceIndex := -1
	for index, argument := range inventory.Info.Arguments {
		if argument == "--device" || argument == "-d" {
			if deviceIndex >= 0 {
				return errors.New("OFFLINE_IOS_PACKET_TUNNEL_EXIT_PROOF_INVALID")
			}
			deviceIndex = index + 1
		}
	}
	if deviceIndex < 1 || deviceIndex >= len(inventory.Info.Arguments) || inventory.Info.Arguments[deviceIndex] != proof.DeviceUDID {
		return errors.New("OFFLINE_IOS_PACKET_TUNNEL_EXIT_PROOF_INVALID")
	}
	seen := map[int64]bool{}
	for _, process := range inventory.Result.Processes {
		if process.PID <= 0 || process.PID > 1<<31-1 || seen[process.PID] {
			return errors.New("OFFLINE_IOS_PACKET_TUNNEL_EXIT_PROOF_INVALID")
		}
		seen[process.PID] = true
		value, parseErr := url.Parse(process.Executable)
		if parseErr != nil || value.Scheme != "file" || value.Host != "" || value.User != nil ||
			value.RawQuery != "" || value.Fragment != "" || !filepath.IsAbs(value.Path) ||
			strings.ContainsAny(value.Path, "\\\x00\r\n") || filepath.Clean(value.Path) != strings.TrimSuffix(value.Path, "/") {
			return errors.New("OFFLINE_IOS_PACKET_TUNNEL_EXIT_PROOF_INVALID")
		}
		executable := filepath.ToSlash(filepath.Clean(value.Path))
		if strings.Contains(executable, "/ViloxAgent.app/") ||
			strings.Contains(executable, "/ViloxPacketTunnel.appex/") {
			return errors.New("OFFLINE_IOS_PACKET_TUNNEL_EXIT_PROOF_INVALID")
		}
	}
	return nil
}

func (r offlineIOSAgentResetReader) terminalRun(device contracts.Device, hold contracts.Hold) (contracts.Run, error) {
	var run contracts.Run
	anchor, err := r.read("run", hold.OwnerID, &run)
	if err != nil {
		return run, err
	}
	terminal := false
	switch run.Lifecycle {
	case "finished", "cancelled", "failed":
		terminal = run.SealedAt != ""
	case "host_interrupted":
		terminal = true
	}
	if anchor.WorkspaceID != hold.WorkspaceID || run.RunID != hold.OwnerID || run.WorkspaceID != hold.WorkspaceID || run.DefinitionHash == "" ||
		!terminal || !slices.Contains(run.DeviceIDs, device.DeviceID) ||
		run.NetworkSessions[device.DeviceID] == "" {
		return run, errors.New("OFFLINE_IOS_AGENT_RESET_RUN_NOT_TERMINAL")
	}
	seen := map[string]bool{}
	for _, id := range run.AttemptIDs {
		if id == "" || seen[id] {
			return run, errors.New("OFFLINE_IOS_AGENT_RESET_ATTEMPT_INVENTORY_INVALID")
		}
		seen[id] = true
		var attempt contracts.Attempt
		anchor, err = r.read("attempt", id, &attempt)
		if err != nil {
			return run, err
		}
		if anchor.WorkspaceID != run.WorkspaceID || attempt.AttemptID != id || attempt.RunID != run.RunID ||
			attempt.DefinitionHash != run.DefinitionHash ||
			attempt.SealedAt == "" || attempt.Lifecycle == "running" || attempt.Lifecycle == "queued" ||
			attempt.DeviceID == device.DeviceID && attempt.HoldID != hold.HoldID {
			return run, errors.New("OFFLINE_IOS_AGENT_RESET_ATTEMPT_LIVE")
		}
	}
	return run, nil
}

func (r offlineIOSAgentResetReader) networkProducersRetired(device contracts.Device, hold contracts.Hold, run contracts.Run, sessionID string) error {
	if sessionID == "" || run.NetworkSessions[device.DeviceID] != sessionID {
		return errors.New("OFFLINE_IOS_AGENT_RESET_NETWORK_SESSION_CHANGED")
	}
	var session contracts.NetworkSession
	anchor, err := r.read("network_session", sessionID, &session)
	if err != nil {
		return err
	}
	scope := session.Capture.Scope
	if anchor.WorkspaceID != run.WorkspaceID || session.SessionID != sessionID ||
		session.WorkspaceID != run.WorkspaceID || session.DeviceID != device.DeviceID ||
		session.State != "ended" || session.Capture.State != "closed" ||
		session.Owner.Kind != "run" || session.Owner.RunID != run.RunID ||
		session.Owner.DefinitionHash != run.DefinitionHash ||
		scope.WorkspaceID != run.WorkspaceID || scope.SessionID != sessionID ||
		scope.DeviceID != device.DeviceID || scope.DeviceIdentity != device.PlatformIdentityRef ||
		scope.BootIdentity == "" || scope.BootIdentity != device.BootIdentity ||
		scope.ConnectionGeneration == "" || scope.ConnectionGeneration != device.ConnectionGeneration ||
		scope.Authority.Kind != "definition" || scope.Authority.DefinitionHash != run.DefinitionHash ||
		session.BindingID == "" {
		return errors.New("OFFLINE_IOS_AGENT_RESET_NETWORK_SESSION_LIVE")
	}

	var binding contracts.Binding
	anchor, err = r.read("binding", session.BindingID, &binding)
	if err != nil {
		return err
	}
	if anchor.WorkspaceID != run.WorkspaceID || binding.BindingID != session.BindingID ||
		binding.SessionID != sessionID || binding.DeviceID != device.DeviceID ||
		binding.OwnerScope != "run" || binding.OwnerID != run.RunID ||
		binding.AttemptID == "" || !slices.Contains(run.AttemptIDs, binding.AttemptID) ||
		binding.State != "sealed" || binding.Ready || binding.ClosedAt == "" {
		return errors.New("OFFLINE_IOS_AGENT_RESET_NETWORK_BINDING_ACTIVE")
	}
	var attempt contracts.Attempt
	anchor, err = r.read("attempt", binding.AttemptID, &attempt)
	if err != nil {
		return err
	}
	if anchor.WorkspaceID != run.WorkspaceID || attempt.AttemptID != binding.AttemptID ||
		attempt.RunID != run.RunID || attempt.DeviceID != device.DeviceID ||
		attempt.HoldID != hold.HoldID || attempt.BindingID != binding.BindingID ||
		attempt.DefinitionHash != run.DefinitionHash || attempt.SealedAt == "" ||
		attempt.Lifecycle == "running" || attempt.Lifecycle == "queued" {
		return errors.New("OFFLINE_IOS_AGENT_RESET_NETWORK_BINDING_ACTIVE")
	}

	bindings, err := r.ids(`SELECT id FROM docs
 WHERE kind='binding' AND json_extract(body,'$.deviceId')=?
 AND COALESCE(json_extract(body,'$.state'),'')!='sealed'
 ORDER BY workspace,created,id`, device.DeviceID)
	if err != nil {
		return err
	}
	if len(bindings) != 0 {
		return errors.New("OFFLINE_IOS_AGENT_RESET_NETWORK_BINDING_ACTIVE")
	}

	sessions, err := r.ids(`SELECT id FROM docs
 WHERE kind='network_session' AND json_extract(body,'$.deviceId')=?
 AND COALESCE(json_extract(body,'$.state'),'')!='ended'
 ORDER BY workspace,created,id`, device.DeviceID)
	if err != nil {
		return err
	}
	if len(sessions) != 0 {
		return errors.New("OFFLINE_IOS_AGENT_RESET_NETWORK_SESSION_LIVE")
	}

	endpoints, err := r.ids(`SELECT id FROM docs
 WHERE kind='network_endpoint' AND workspace=? AND json_extract(body,'$.runId')=?
 AND json_extract(body,'$.deviceId')=?
 ORDER BY created,id`, run.WorkspaceID, run.RunID, device.DeviceID)
	if err != nil {
		return err
	}
	for _, id := range endpoints {
		var endpoint contracts.NetworkAttemptEndpoint
		anchor, err = r.read("network_endpoint", id, &endpoint)
		if err != nil {
			return err
		}
		if anchor.WorkspaceID != run.WorkspaceID || endpoint.EndpointID != id ||
			endpoint.WorkspaceID != run.WorkspaceID || endpoint.SessionID != sessionID ||
			endpoint.RunID != run.RunID || endpoint.DeviceID != device.DeviceID ||
			endpoint.State != "closed" || endpoint.ClosedAt == "" ||
			endpoint.RetirementStatus != "reclaimable" || endpoint.RetirementProofRef == "" {
			return errors.New("OFFLINE_IOS_AGENT_RESET_NETWORK_ENDPOINT_ACTIVE")
		}
	}
	unretired, err := r.ids(`SELECT id FROM docs INDEXED BY docs_endpoint_unretired
 WHERE `+unretiredEndpoint+` AND json_extract(body,'$.deviceId')=?
 ORDER BY id`, device.DeviceID)
	if err != nil {
		return err
	}
	if len(unretired) != 0 {
		return errors.New("OFFLINE_IOS_AGENT_RESET_NETWORK_ENDPOINT_ACTIVE")
	}

	sources, err := r.ids(`SELECT id FROM docs
 WHERE kind='network_binding_source' AND json_extract(body,'$.deviceId')=?
 ORDER BY workspace,id`, device.DeviceID)
	if err != nil {
		return err
	}
	for _, id := range sources {
		var source NetworkBindingSource
		anchor, err = r.read("network_binding_source", id, &source)
		if err != nil {
			return err
		}
		if anchor.WorkspaceID != source.WorkspaceID || source.DeviceID != device.DeviceID ||
			source.State != "retired" || source.RetiredAt == "" {
			return errors.New("OFFLINE_IOS_AGENT_RESET_NETWORK_PRODUCER_LIVE")
		}
	}
	return nil
}

func (r offlineIOSAgentResetReader) ids(query string, args ...any) ([]string, error) {
	rows, err := r.tx.QueryContext(r.ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (r offlineIOSAgentResetReader) removal(device contracts.Device, born time.Time, id, app string) error {
	var op contracts.AppOperation
	a, err := r.read("app_operation", id, &op)
	if err != nil {
		return err
	}
	created, createdErr := time.Parse(time.RFC3339Nano, op.CreatedAt)
	if op.OperationID != id || op.WorkspaceID != a.WorkspaceID || op.DeviceID != device.DeviceID || op.PrincipalID == "" || op.Action != "uninstall" || op.AppID != app || op.State != "settled_ok" || op.Resolution != "terminal_ok" || op.ErrorCode != "" || op.SourceID == "" || op.HoldID == "" || op.ReceiptID != "app_receipt_"+op.SourceID || createdErr != nil || !created.After(born) {
		return errors.New("OFFLINE_IOS_AGENT_RESET_UNINSTALL_UNCONFIRMED")
	}
	var source struct {
		Binding struct {
			Spec struct {
				SourceID    string           `json:"sourceId"`
				OperationID string           `json:"operationId"`
				WorkspaceID string           `json:"workspaceId"`
				PrincipalID string           `json:"principalId"`
				HoldID      string           `json:"holdId"`
				RequestHash string           `json:"requestHash"`
				Deadline    string           `json:"deadline"`
				Device      contracts.Device `json:"device"`
				Request     json.RawMessage  `json:"request"`
				Retire      json.RawMessage  `json:"retire"`
			} `json:"spec"`
		} `json:"binding"`
		Native json.RawMessage `json:"native"`
	}
	a, err = r.read("app_source", op.SourceID, &source)
	if err != nil {
		return err
	}
	s := source.Binding.Spec
	var request struct {
		Action string `json:"action"`
		AppID  string `json:"appId"`
	}
	if err = contracts.DecodeJSON(s.Request, &request); err != nil {
		return err
	}
	if a.WorkspaceID != op.WorkspaceID || s.SourceID != op.SourceID || s.OperationID != op.OperationID || s.WorkspaceID != op.WorkspaceID || s.PrincipalID != op.PrincipalID || s.HoldID != op.HoldID || s.RequestHash != op.RequestHash || offlineHash(s.Request) != op.RequestHash || s.Deadline != op.Deadline || len(s.Retire) != 0 || len(source.Native) != 0 || request.Action != "uninstall" || request.AppID != app || s.Device.DeviceID != device.DeviceID || s.Device.Platform != device.Platform || s.Device.Kind != device.Kind || s.Device.PlatformIdentityRef != device.PlatformIdentityRef {
		return errors.New("OFFLINE_IOS_AGENT_RESET_UNINSTALL_SOURCE_CHANGED")
	}
	var receipt offlineIOSAgentAppReceipt
	a, err = r.read("app_execution_receipt", op.ReceiptID, &receipt)
	if err != nil {
		return err
	}
	ended, endedErr := time.Parse(time.RFC3339Nano, receipt.At)
	prefix := "devicectl-uninstall:" + app + ":"
	proofHash := ""
	if len(receipt.Proof) == len(prefix)+64 && receipt.Proof[:len(prefix)] == prefix {
		proofHash = receipt.Proof[len(prefix):]
	}
	decoded, proofErr := hex.DecodeString(proofHash)
	if a.WorkspaceID != op.WorkspaceID || receipt.ReceiptID != op.ReceiptID || receipt.OperationID != op.OperationID || receipt.SourceID != op.SourceID || receipt.WorkspaceID != op.WorkspaceID || receipt.PrincipalID != op.PrincipalID || receipt.DeviceID != device.DeviceID || receipt.HoldID != op.HoldID || receipt.Outcome != "settled_ok" || receipt.ErrorCode != "" || receipt.Proof != op.Proof || proofErr != nil || len(decoded) != 32 || hex.EncodeToString(decoded) != proofHash || endedErr != nil || ended.Before(created) || !ended.After(born) {
		return errors.New("OFFLINE_IOS_AGENT_RESET_UNINSTALL_RECEIPT_CHANGED")
	}
	var closure contracts.ResourceClosure
	a, err = r.read("closure", op.OperationID, &closure)
	if err != nil {
		return err
	}
	if a.WorkspaceID != op.WorkspaceID || closure.ResourceID != op.OperationID || closure.Kind != "app_operation" || closure.OwnerScope != "management" || closure.OwnerID != op.OperationID || closure.DeviceID != device.DeviceID || closure.Status != "closed" || closure.ProofRef != receipt.ReceiptID {
		return errors.New("OFFLINE_IOS_AGENT_RESET_UNINSTALL_PRODUCER_UNCLOSED")
	}
	var hold contracts.Hold
	a, err = r.read("hold", op.HoldID, &hold)
	if err != nil {
		return err
	}
	if a.WorkspaceID != op.WorkspaceID || hold.HoldID != op.HoldID || hold.WorkspaceID != op.WorkspaceID || hold.DeviceID != device.DeviceID || hold.OwnerKind != "management" || hold.OwnerID != op.OperationID || hold.State != "released" || hold.ReleaseProof != receipt.ReceiptID {
		return errors.New("OFFLINE_IOS_AGENT_RESET_UNINSTALL_HOLD_UNRELEASED")
	}
	r.plan.UninstallReceiptIDs = append(r.plan.UninstallReceiptIDs, receipt.ReceiptID)
	return nil
}

func ApplyOfflineIOSAgentReset(ctx context.Context, approved OfflineIOSAgentResetPlan, exitProof OfflineIOSPacketTunnelExitProof) error {
	if approved.Scope != OfflineIOSAgentResetScope {
		return errors.New("OFFLINE_IOS_AGENT_RESET_SCOPE_INVALID")
	}
	db, err := offlineDB(approved.StateRoot, true)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	current, err := offlineIOSAgentResetPlan(ctx, tx, approved.StateRoot, approved.Target, approved.RemovalReceipts, exitProof)
	if err != nil {
		return err
	}
	if !OfflineIOSAgentResetPlanMatches(approved, current) {
		return errors.New("OFFLINE_IOS_AGENT_RESET_PLAN_CHANGED")
	}
	var before int64
	if err = tx.QueryRowContext(ctx, "SELECT total_changes()").Scan(&before); err != nil {
		return err
	}
	changedKinds := 0
	for _, anchor := range approved.Anchors {
		removeAdmission := anchor.ID == approved.Target.DeviceID && (anchor.Kind == "ios_packet_capture_owner" || anchor.Kind == "ios_agent_control_owner" || anchor.Kind == "device")
		var original []byte
		if err = tx.QueryRowContext(ctx, "SELECT body FROM docs WHERE kind=? AND id=? AND workspace=? AND revision=?", anchor.Kind, anchor.ID, anchor.WorkspaceID, anchor.Revision).Scan(&original); err != nil {
			return err
		}
		if offlineHash(original) != anchor.BodySHA256 {
			return errors.New("OFFLINE_IOS_AGENT_RESET_OWNER_CHANGED")
		}
		var value any
		switch {
		case removeAdmission && anchor.Kind == "ios_packet_capture_owner":
			value = offlineIOSPacketOwner{DeviceID: approved.Target.DeviceID}
		case removeAdmission && anchor.Kind == "ios_agent_control_owner":
			value = offlineIOSAgentControlOwner{}
		case removeAdmission && anchor.Kind == "device":
			var device map[string]json.RawMessage
			if err = json.Unmarshal(original, &device); err != nil {
				return err
			}
			delete(device, "iosAgentControl")
			if len(approved.RemovalReceipts) != 0 {
				delete(device, "fenced")
				delete(device, "holdId")
				delete(device, "preparationId")
				delete(device, "sessionId")
				delete(device, "activeInputId")
			}
			value = device
		case len(approved.RemovalReceipts) != 0 && anchor.Kind == "hold" && anchor.ID == approved.RemovalHoldID:
			var hold contracts.Hold
			if err = json.Unmarshal(original, &hold); err != nil {
				return err
			}
			hold.State, hold.ReleaseProof = "released", approved.RemovalProof
			value = hold
		case len(approved.RemovalReceipts) != 0 && anchor.Kind == "closure" && anchor.ID == approved.RemovalHoldID:
			var closure contracts.ResourceClosure
			if err = json.Unmarshal(original, &closure); err != nil {
				return err
			}
			closure.Status, closure.ProofRef, closure.Reason = "closed", approved.RemovalProof, ""
			value = closure
		default:
			continue
		}
		cleared, err := json.Marshal(value)
		if err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, "UPDATE docs SET body=?,revision=revision+1 WHERE kind=? AND id=? AND workspace=? AND revision=? AND body=?", cleared, anchor.Kind, anchor.ID, anchor.WorkspaceID, anchor.Revision, original)
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil || count != 1 {
			return errors.Join(err, errors.New("OFFLINE_IOS_AGENT_RESET_OWNER_CHANGED"))
		}
		changedKinds++
	}
	var after int64
	if err = tx.QueryRowContext(ctx, "SELECT total_changes()").Scan(&after); err != nil {
		return err
	}
	// The capture and control slots and their device binding are one admission.
	// Source/lease history and the outcome of every original operation stay intact.
	expectedChangedKinds := 3
	expectedSQLChanges := int64(expectedChangedKinds)
	if len(approved.RemovalReceipts) != 0 {
		expectedChangedKinds = 5
		// Updating the workspace-scoped hold advances its canonical evidence
		// reference revision in the same transaction before the closure update.
		expectedSQLChanges = 6
	}
	if changedKinds != expectedChangedKinds || after-before != expectedSQLChanges {
		return fmt.Errorf("OFFLINE_IOS_AGENT_RESET_UNEXPECTED_WRITE changed=%d expected=%d sqlite_changes=%d expected_sqlite_changes=%d", changedKinds, expectedChangedKinds, after-before, expectedSQLChanges)
	}
	for _, anchor := range approved.Anchors {
		if anchor.ID == approved.Target.DeviceID && (anchor.Kind == "ios_packet_capture_owner" || anchor.Kind == "ios_agent_control_owner" || anchor.Kind == "device") {
			continue
		}
		if len(approved.RemovalReceipts) != 0 && anchor.ID == approved.RemovalHoldID && (anchor.Kind == "hold" || anchor.Kind == "closure") {
			continue
		}
		var raw []byte
		var revision int64
		var created string
		if err = tx.QueryRowContext(ctx, "SELECT body,revision,created FROM docs WHERE kind=? AND id=? AND workspace=?", anchor.Kind, anchor.ID, anchor.WorkspaceID).Scan(&raw, &revision, &created); err != nil {
			return err
		}
		if revision != anchor.Revision || offlineHash(raw) != anchor.BodySHA256 || created != anchor.CreatedAt {
			return errors.New("OFFLINE_IOS_AGENT_RESET_ANCHOR_CHANGED")
		}
	}
	return tx.Commit()
}

// OfflineIOSAgentResetPlanMatches compares the immutable DB snapshot exactly.
// Apple process inventories legitimately change in unrelated rows between plan
// and apply, so a fresh proof is compared by command/device/absence identity and
// the newly observed inventory must not predate the reviewed observation.
func OfflineIOSAgentResetPlanMatches(approved, current OfflineIOSAgentResetPlan) bool {
	if len(approved.RemovalReceipts) == 0 {
		a, _ := json.Marshal(approved)
		b, _ := json.Marshal(current)
		return bytes.Equal(a, b)
	}
	if approved.PacketTunnelExitProof == nil || current.PacketTunnelExitProof == nil {
		return false
	}
	aProof, bProof := *approved.PacketTunnelExitProof, *current.PacketTunnelExitProof
	approvedAt, approvedErr := time.Parse(time.RFC3339Nano, aProof.ObservedAt)
	currentAt, currentErr := time.Parse(time.RFC3339Nano, bProof.ObservedAt)
	if approvedErr != nil || currentErr != nil || currentAt.Before(approvedAt) ||
		aProof.CommandType != bProof.CommandType ||
		aProof.DeviceUDID != bProof.DeviceUDID ||
		aProof.CoreDeviceID != bProof.CoreDeviceID ||
		aProof.SchemaVersion != bProof.SchemaVersion ||
		aProof.AbsenceSHA256 != bProof.AbsenceSHA256 ||
		!aProof.ExtensionExited || !bProof.ExtensionExited {
		return false
	}
	approvedCopy, currentCopy := approved, current
	approvedCopyProof, currentCopyProof := aProof, bProof
	currentCopyProof.ObservedAt = approvedCopyProof.ObservedAt
	currentCopyProof.ProcessOutputBase64 = approvedCopyProof.ProcessOutputBase64
	currentCopyProof.ProcessOutputSHA256 = approvedCopyProof.ProcessOutputSHA256
	approvedCopy.PacketTunnelExitProof = &approvedCopyProof
	currentCopy.PacketTunnelExitProof = &currentCopyProof
	a, _ := json.Marshal(approvedCopy)
	b, _ := json.Marshal(currentCopy)
	return bytes.Equal(a, b)
}
