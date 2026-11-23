package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	"dev.vilox/engine/internal/contracts"
)

const OfflineHarmonyRejectedPrepareScope = "correct-one-rejected-harmony-prepare-pending-flag-v1"

type OfflineHarmonyRejectedPrepareTarget struct {
	WorkspaceID       string `json:"workspaceId"`
	SessionID         string `json:"sessionId"`
	CaptureID         string `json:"captureId"`
	PreparationID     string `json:"preparationId"`
	RequestID         string `json:"requestId"`
	CarrierID         string `json:"carrierId"`
	ExpectedError     string `json:"expectedError"`
	CaptureRevision   int64  `json:"captureRevision"`
	CaptureBodySHA256 string `json:"captureBodySha256"`
}

type OfflineHarmonyRejectedPrepareAnchor struct {
	Kind        string `json:"kind"`
	ID          string `json:"id"`
	WorkspaceID string `json:"workspaceId"`
	Revision    int64  `json:"revision"`
	BodySHA256  string `json:"bodySha256"`
}

type OfflineHarmonyHostProducerStopped struct {
	Sequence    int64  `json:"sequence"`
	WorkspaceID string `json:"workspaceId"`
	Kind        string `json:"kind"`
	Subject     string `json:"subject"`
	BodySHA256  string `json:"bodySha256"`
}

type OfflineHarmonyRejectedPreparePlan struct {
	Scope                     string                                `json:"scope"`
	StateRoot                 string                                `json:"stateRoot"`
	StoreID                   string                                `json:"storeId"`
	Target                    OfflineHarmonyRejectedPrepareTarget   `json:"target"`
	Anchors                   []OfflineHarmonyRejectedPrepareAnchor `json:"anchors"`
	HostProducer              OfflineHarmonyHostProducerStopped     `json:"hostProducerStopped"`
	EvidenceReferenceRevision int64                                 `json:"evidenceReferenceRevision"`
}

type offlineHarmonyRejectedPrepareReader struct {
	ctx  context.Context
	tx   *sql.Tx
	plan *OfflineHarmonyRejectedPreparePlan
}

func (r offlineHarmonyRejectedPrepareReader) read(kind, id, workspace string, value any) (int64, string, error) {
	var raw []byte
	var revision int64
	err := r.tx.QueryRowContext(r.ctx,
		"SELECT body,revision FROM docs WHERE kind=? AND id=? AND workspace=?",
		kind, id, workspace,
	).Scan(&raw, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", fmt.Errorf("OFFLINE_HARMONY_REJECTED_PREPARE_ANCHOR_MISSING: kind=%s id=%s", kind, id)
	}
	if err != nil {
		return 0, "", err
	}
	if revision < 1 || contracts.DecodeJSON(raw, value) != nil {
		return 0, "", fmt.Errorf("OFFLINE_HARMONY_REJECTED_PREPARE_ANCHOR_INVALID: kind=%s id=%s", kind, id)
	}
	hash := offlineHash(raw)
	r.plan.Anchors = append(r.plan.Anchors, OfflineHarmonyRejectedPrepareAnchor{
		Kind: kind, ID: id, WorkspaceID: workspace, Revision: revision, BodySHA256: hash,
	})
	return revision, hash, nil
}

func PlanOfflineHarmonyRejectedPrepare(ctx context.Context, root string, target OfflineHarmonyRejectedPrepareTarget) (OfflineHarmonyRejectedPreparePlan, error) {
	db, err := offlineDB(root, false)
	if err != nil {
		return OfflineHarmonyRejectedPreparePlan{}, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return OfflineHarmonyRejectedPreparePlan{}, err
	}
	defer tx.Rollback()
	plan, err := offlineHarmonyRejectedPreparePlan(ctx, tx, root, target)
	if err != nil {
		return plan, err
	}
	return plan, tx.Commit()
}

func offlineHarmonyRejectedPreparePlan(ctx context.Context, tx *sql.Tx, root string, target OfflineHarmonyRejectedPrepareTarget) (OfflineHarmonyRejectedPreparePlan, error) {
	plan := OfflineHarmonyRejectedPreparePlan{
		Scope: OfflineHarmonyRejectedPrepareScope, StateRoot: root, Target: target,
	}
	hash, err := hex.DecodeString(target.CaptureBodySHA256)
	if target.WorkspaceID == "" || target.SessionID == "" || target.CaptureID == "" ||
		target.PreparationID == "" || target.RequestID == "" || target.CarrierID == "" ||
		target.ExpectedError == "" || target.CaptureRevision < 1 || err != nil ||
		len(hash) != 32 || hex.EncodeToString(hash) != target.CaptureBodySHA256 {
		return plan, errors.New("OFFLINE_HARMONY_REJECTED_PREPARE_TARGET_INVALID")
	}
	r := offlineHarmonyRejectedPrepareReader{ctx, tx, &plan}
	var identity struct {
		ID string `json:"id"`
	}
	if _, _, err = r.read("store_identity", "active", "", &identity); err != nil {
		return plan, err
	}
	if identity.ID == "" {
		return plan, errors.New("STORE_IDENTITY_MISSING")
	}
	plan.StoreID = identity.ID
	if err = tx.QueryRowContext(ctx,
		"SELECT revision FROM evidence_reference_revision WHERE workspace=?",
		target.WorkspaceID,
	).Scan(&plan.EvidenceReferenceRevision); err != nil {
		return plan, err
	}
	var workspace contracts.Workspace
	if _, _, err = r.read("workspace", target.WorkspaceID, target.WorkspaceID, &workspace); err != nil {
		return plan, err
	}
	if workspace.WorkspaceID != target.WorkspaceID || workspace.RetiredInto != "" {
		return plan, errors.New("OFFLINE_HARMONY_REJECTED_PREPARE_WORKSPACE_INVALID")
	}

	var capture struct {
		WorkspaceID string           `json:"workspaceId"`
		BindingID   string           `json:"bindingId"`
		CarrierID   string           `json:"carrierId"`
		Device      contracts.Device `json:"device"`
		Plan        struct {
			PlanHash string `json:"PlanHash"`
		} `json:"plan"`
		Result        contracts.NativeNetworkCaptureResult `json:"result"`
		LastRequestID string                               `json:"lastRequestId"`
		LastKind      string                               `json:"lastKind"`
		Pending       bool                                 `json:"pending"`
		Closed        bool                                 `json:"closed"`
		Closing       bool                                 `json:"closing"`
		ErrorCode     string                               `json:"errorCode"`
		SourceRetain  json.RawMessage                      `json:"sourceRetirement"`
	}
	revision, bodyHash, err := r.read("harmony_capture", target.CaptureID, target.WorkspaceID, &capture)
	if err != nil {
		return plan, err
	}
	if revision != target.CaptureRevision || bodyHash != target.CaptureBodySHA256 ||
		capture.WorkspaceID != target.WorkspaceID || capture.CarrierID != target.CarrierID ||
		capture.Device.DeviceID == "" || capture.Device.Platform != "harmony" ||
		capture.Device.PreparationID != target.PreparationID || capture.Plan.PlanHash != "" ||
		capture.LastRequestID != target.RequestID || capture.LastKind != "prepare" ||
		!capture.Pending || capture.Closed || !capture.Closing ||
		(capture.ErrorCode != target.ExpectedError &&
			capture.ErrorCode != "HARMONY_CAPTURE_NATIVE_UNKNOWN" &&
			capture.ErrorCode != "HARMONY_CAPTURE_HOST_INTERRUPTED") ||
		len(capture.SourceRetain) != 0 && string(bytes.TrimSpace(capture.SourceRetain)) != "null" ||
		!reflect.DeepEqual(capture.Result, contracts.NativeNetworkCaptureResult{}) {
		return plan, errors.New("OFFLINE_HARMONY_REJECTED_PREPARE_CAPTURE_UNCONFIRMED")
	}

	var session contracts.NetworkSession
	if _, _, err = r.read("network_session", target.SessionID, target.WorkspaceID, &session); err != nil {
		return plan, err
	}
	if session.SessionID != target.SessionID || session.WorkspaceID != target.WorkspaceID ||
		session.DeviceID != capture.Device.DeviceID || session.State != "paused" ||
		session.Capture.State != "unresolved" || session.Capture.Facts.NativeCaptureID != target.CaptureID ||
		session.Capture.Scope.SessionID != target.SessionID ||
		session.Capture.Scope.DeviceID != capture.Device.DeviceID ||
		session.Capture.Scope.ConnectionGeneration != capture.Device.ConnectionGeneration ||
		session.Capture.Facts.ErrorCode != target.ExpectedError {
		return plan, errors.New("OFFLINE_HARMONY_REJECTED_PREPARE_SESSION_UNCONFIRMED")
	}
	var preparation contracts.PreparationRecord
	if _, _, err = r.read("preparation", target.PreparationID, target.WorkspaceID, &preparation); err != nil {
		return plan, err
	}
	if preparation.PreparationID != target.PreparationID || preparation.WorkspaceID != target.WorkspaceID ||
		preparation.DeviceID != capture.Device.DeviceID || preparation.BaseDevice.Platform != "harmony" ||
		preparation.State != "closing" && preparation.State != "needs_attention" {
		return plan, errors.New("OFFLINE_HARMONY_REJECTED_PREPARE_PREPARATION_UNCONFIRMED")
	}
	var carrier contracts.NetworkCaptureCarrier
	if _, _, err = r.read("network_capture_carrier", target.CarrierID, target.WorkspaceID, &carrier); err != nil {
		return plan, err
	}
	if carrier.CarrierID != target.CarrierID || carrier.WorkspaceID != target.WorkspaceID ||
		carrier.Owner.CaptureID != target.CaptureID || carrier.Owner.PreparationID != target.PreparationID ||
		carrier.Owner.NetworkSessionID != target.SessionID || carrier.State != "planned" {
		return plan, errors.New("OFFLINE_HARMONY_REJECTED_PREPARE_CARRIER_UNCONFIRMED")
	}
	var captureClosure, carrierClosure contracts.ResourceClosure
	if _, _, err = r.read("closure", target.CaptureID+":vpn", target.WorkspaceID, &captureClosure); err != nil {
		return plan, err
	}
	if _, _, err = r.read("closure", target.CaptureID+":carrier", target.WorkspaceID, &carrierClosure); err != nil {
		return plan, err
	}
	if captureClosure.ResourceID != target.CaptureID+":vpn" || captureClosure.Kind != "harmony_vpn_capture" ||
		captureClosure.Status != "pending" || carrierClosure.ResourceID != target.CaptureID+":carrier" ||
		carrierClosure.Kind != "vpn_packet_carrier" || carrierClosure.Status != "pending" {
		return plan, errors.New("OFFLINE_HARMONY_REJECTED_PREPARE_CLOSURE_UNCONFIRMED")
	}
	var owner struct {
		DeviceID    string `json:"deviceId"`
		WorkspaceID string `json:"workspaceId"`
		CaptureID   string `json:"captureId"`
	}
	if _, _, err = r.read("harmony_capture_owner", capture.Device.DeviceID, "", &owner); err != nil {
		return plan, err
	}
	if owner.DeviceID != capture.Device.DeviceID || owner.WorkspaceID != target.WorkspaceID || owner.CaptureID != target.CaptureID {
		return plan, errors.New("OFFLINE_HARMONY_REJECTED_PREPARE_OWNER_UNCONFIRMED")
	}

	var eventBody []byte
	var sequence int64
	var eventWorkspace, eventKind, eventSubject string
	err = tx.QueryRowContext(ctx, `
		SELECT seq,workspace,kind,subject,body
		FROM events
		WHERE workspace=? AND kind='network.capture_host_producers_stopped' AND subject=?
		ORDER BY seq DESC LIMIT 1`, target.WorkspaceID, target.CarrierID,
	).Scan(&sequence, &eventWorkspace, &eventKind, &eventSubject, &eventBody)
	if err != nil {
		return plan, err
	}
	var stopped struct {
		Facts struct {
			Authenticated    bool `json:"authenticated"`
			ListenerClosed   bool `json:"listenerClosed"`
			SocketAccepted   bool `json:"socketAccepted"`
			SocketClosed     bool `json:"socketClosed"`
			TunnelStarted    bool `json:"tunnelStarted"`
			TunnelRetired    bool `json:"tunnelRetired"`
			ProducersRetired bool `json:"producersRetired"`
		} `json:"facts"`
		RemoteCaptureSettled bool `json:"remoteCaptureSettled"`
	}
	if contracts.DecodeJSON(eventBody, &stopped) != nil ||
		eventWorkspace != target.WorkspaceID || eventKind != "network.capture_host_producers_stopped" ||
		eventSubject != target.CarrierID || stopped.Facts.Authenticated ||
		!stopped.Facts.ListenerClosed || stopped.Facts.SocketAccepted ||
		!stopped.Facts.SocketClosed || stopped.Facts.TunnelStarted ||
		!stopped.Facts.TunnelRetired || !stopped.Facts.ProducersRetired ||
		stopped.RemoteCaptureSettled {
		return plan, errors.New("OFFLINE_HARMONY_REJECTED_PREPARE_HOST_PRODUCER_UNCONFIRMED")
	}
	plan.HostProducer = OfflineHarmonyHostProducerStopped{
		Sequence: sequence, WorkspaceID: eventWorkspace, Kind: eventKind,
		Subject: eventSubject, BodySHA256: offlineHash(eventBody),
	}
	return plan, nil
}

func ApplyOfflineHarmonyRejectedPrepare(ctx context.Context, approved OfflineHarmonyRejectedPreparePlan) error {
	if approved.Scope != OfflineHarmonyRejectedPrepareScope {
		return errors.New("OFFLINE_HARMONY_REJECTED_PREPARE_SCOPE_INVALID")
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
	current, err := offlineHarmonyRejectedPreparePlan(ctx, tx, approved.StateRoot, approved.Target)
	if err != nil {
		return err
	}
	left, _ := json.Marshal(approved)
	right, _ := json.Marshal(current)
	if !bytes.Equal(left, right) {
		return errors.New("OFFLINE_HARMONY_REJECTED_PREPARE_PLAN_CHANGED")
	}
	var raw []byte
	if err = tx.QueryRowContext(ctx,
		"SELECT body FROM docs WHERE kind='harmony_capture' AND id=? AND workspace=? AND revision=?",
		approved.Target.CaptureID, approved.Target.WorkspaceID, approved.Target.CaptureRevision,
	).Scan(&raw); err != nil {
		return err
	}
	var document map[string]any
	if err = contracts.DecodeJSON(raw, &document); err != nil {
		return err
	}
	document["pending"] = false
	body, err := json.Marshal(document)
	if err != nil {
		return err
	}
	var before, after int64
	if err = tx.QueryRowContext(ctx, "SELECT total_changes()").Scan(&before); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx,
		"UPDATE docs SET body=?,revision=revision+1 WHERE kind='harmony_capture' AND id=? AND workspace=? AND revision=?",
		body, approved.Target.CaptureID, approved.Target.WorkspaceID, approved.Target.CaptureRevision,
	)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil || rows != 1 {
		return errors.Join(err, errors.New("OFFLINE_HARMONY_REJECTED_PREPARE_TARGET_CHANGED"))
	}
	if err = tx.QueryRowContext(ctx, "SELECT total_changes()").Scan(&after); err != nil {
		return err
	}
	var revision int64
	if err = tx.QueryRowContext(ctx,
		"SELECT revision FROM evidence_reference_revision WHERE workspace=?",
		approved.Target.WorkspaceID,
	).Scan(&revision); err != nil {
		return err
	}
	// The document update and the two existing capture-source evidence
	// triggers are the complete allowed write set.
	if after-before != 3 || revision != approved.EvidenceReferenceRevision+2 {
		return errors.New("OFFLINE_HARMONY_REJECTED_PREPARE_UNEXPECTED_WRITE")
	}
	return tx.Commit()
}
