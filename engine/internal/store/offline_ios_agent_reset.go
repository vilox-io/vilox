package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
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

// This plan revokes admission only. It contains no capture body, device output,
// source-close claim, or resolution of an original unknown operation.
type OfflineIOSAgentResetPlan struct {
	Scope                string                       `json:"scope"`
	StateRoot            string                       `json:"stateRoot"`
	StoreID              string                       `json:"storeId"`
	Target               OfflineIOSAgentResetTarget   `json:"target"`
	CaptureID            string                       `json:"captureId"`
	ControlPreparationID string                       `json:"controlPreparationId"`
	SourceCreatedAt      string                       `json:"sourceCreatedAt"`
	PreservedClosureID   string                       `json:"preservedClosureId"`
	Anchors              []OfflineIOSAgentResetAnchor `json:"anchors"`
	UninstallReceiptIDs  []string                     `json:"uninstallReceiptIds"`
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
	p, err := offlineIOSAgentResetPlan(ctx, tx, root, target)
	if err != nil {
		return p, err
	}
	return p, tx.Commit()
}

func offlineIOSAgentResetPlan(ctx context.Context, tx *sql.Tx, root string, target OfflineIOSAgentResetTarget) (OfflineIOSAgentResetPlan, error) {
	p := OfflineIOSAgentResetPlan{Scope: OfflineIOSAgentResetScope, StateRoot: root, Target: target}
	hash, err := hex.DecodeString(target.BodySHA256)
	if target.DeviceID == "" || target.WorkspaceID == "" || target.Revision < 1 || err != nil || len(hash) != 32 || hex.EncodeToString(hash) != target.BodySHA256 || target.AgentOperationID == "" || target.RunnerOperationID == "" || target.AgentOperationID == target.RunnerOperationID {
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
	if device.DeviceID != target.DeviceID || device.Platform != "ios" || device.Kind != "physical" || device.PlatformIdentityRef == "" || device.ActiveInputID != "" || device.HoldID != "" {
		return p, errors.New("OFFLINE_IOS_AGENT_RESET_DEVICE_UNCONFIRMED")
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
	for _, removal := range []struct{ operation, app string }{{target.AgentOperationID, "dev.vilox.agent"}, {target.RunnerOperationID, "dev.vilox.automation.xctrunner"}} {
		if err = r.removal(device, born, removal.operation, removal.app); err != nil {
			return p, err
		}
	}
	return p, nil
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

func ApplyOfflineIOSAgentReset(ctx context.Context, approved OfflineIOSAgentResetPlan) error {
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
	current, err := offlineIOSAgentResetPlan(ctx, tx, approved.StateRoot, approved.Target)
	if err != nil {
		return err
	}
	a, _ := json.Marshal(approved)
	b, _ := json.Marshal(current)
	if !bytes.Equal(a, b) {
		return errors.New("OFFLINE_IOS_AGENT_RESET_PLAN_CHANGED")
	}
	var before int64
	if err = tx.QueryRowContext(ctx, "SELECT total_changes()").Scan(&before); err != nil {
		return err
	}
	changedKinds := 0
	for _, anchor := range approved.Anchors {
		if anchor.ID != approved.Target.DeviceID {
			continue
		}
		var original []byte
		if err = tx.QueryRowContext(ctx, "SELECT body FROM docs WHERE kind=? AND id=? AND workspace=? AND revision=?", anchor.Kind, anchor.ID, anchor.WorkspaceID, anchor.Revision).Scan(&original); err != nil {
			return err
		}
		if offlineHash(original) != anchor.BodySHA256 {
			return errors.New("OFFLINE_IOS_AGENT_RESET_OWNER_CHANGED")
		}
		var value any
		switch anchor.Kind {
		case "ios_packet_capture_owner":
			value = offlineIOSPacketOwner{DeviceID: approved.Target.DeviceID}
		case "ios_agent_control_owner":
			value = offlineIOSAgentControlOwner{}
		case "device":
			var device map[string]json.RawMessage
			if err = json.Unmarshal(original, &device); err != nil {
				return err
			}
			delete(device, "iosAgentControl")
			value = device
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
	if changedKinds != 3 || after-before != int64(changedKinds) {
		return errors.New("OFFLINE_IOS_AGENT_RESET_UNEXPECTED_WRITE")
	}
	for _, anchor := range approved.Anchors {
		if anchor.ID == approved.Target.DeviceID && (anchor.Kind == "ios_packet_capture_owner" || anchor.Kind == "ios_agent_control_owner" || anchor.Kind == "device") {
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
