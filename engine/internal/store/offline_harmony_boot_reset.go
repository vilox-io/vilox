package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
)

const OfflineHarmonyBootResetScope = "supersede-one-harmony-simulator-preparation-after-bootmode-reset-v1"

type OfflineHarmonyBootResetTarget struct {
	WorkspaceID          string `json:"workspaceId"`
	DeviceID             string `json:"deviceId"`
	PreparationID        string `json:"preparationId"`
	ExpectedBootIdentity string `json:"expectedBootIdentity"`
	ProofPath            string `json:"proofPath"`
	ProofSHA256          string `json:"proofSha256"`
	PreparationRevision  int64  `json:"preparationRevision"`
	PreparationSHA256    string `json:"preparationSha256"`
	DeviceRevision       int64  `json:"deviceRevision"`
	DeviceSHA256         string `json:"deviceSha256"`
}

type OfflineHarmonyBootResetProof struct {
	Kind            string   `json:"kind"`
	DeviceID        string   `json:"deviceId"`
	PreparationID   string   `json:"preparationId"`
	OldBootIdentity string   `json:"oldBootIdentity"`
	ResetCommand    []string `json:"resetCommand"`
	ObservedAt      string   `json:"observedAt"`
	Commands        []struct {
		Args       []string `json:"args"`
		ReturnCode int      `json:"returncode"`
		Stdout     string   `json:"stdout"`
		Stderr     string   `json:"stderr"`
	} `json:"commands"`
}

type OfflineHarmonyBootResetPlan struct {
	Scope                 string                                   `json:"scope"`
	StateRoot             string                                   `json:"stateRoot"`
	Target                OfflineHarmonyBootResetTarget            `json:"target"`
	ProofSHA256           string                                   `json:"proofSha256"`
	SupersededResourceIDs []string                                 `json:"supersededResourceIds"`
	ClosureResources      []OfflineHarmonyBootResetClosureResource `json:"closureResources"`
}

type OfflineHarmonyBootResetClosureResource struct {
	ResourceID string `json:"resourceId"`
	Revision   int64  `json:"revision"`
	SHA256     string `json:"sha256"`
}

func PlanOfflineHarmonyBootReset(ctx context.Context, root string, target OfflineHarmonyBootResetTarget) (OfflineHarmonyBootResetPlan, error) {
	db, err := offlineDB(root, false)
	if err != nil {
		return OfflineHarmonyBootResetPlan{}, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return OfflineHarmonyBootResetPlan{}, err
	}
	defer tx.Rollback()
	return offlineHarmonyBootResetPlan(ctx, tx, root, target)
}

func offlineHarmonyBootResetPlan(ctx context.Context, tx *sql.Tx, root string, target OfflineHarmonyBootResetTarget) (OfflineHarmonyBootResetPlan, error) {
	plan := OfflineHarmonyBootResetPlan{Scope: OfflineHarmonyBootResetScope, StateRoot: root, Target: target}
	if target.WorkspaceID == "" || target.DeviceID == "" || target.PreparationID == "" ||
		target.ExpectedBootIdentity == "" || target.ProofPath == "" ||
		target.ProofSHA256 == "" || target.PreparationRevision < 1 ||
		target.PreparationSHA256 == "" || target.DeviceRevision < 1 || target.DeviceSHA256 == "" {
		return plan, errors.New("OFFLINE_HARMONY_BOOT_RESET_TARGET_INCOMPLETE")
	}
	proofRaw, proof, err := readOfflineHarmonyBootResetProof(target)
	if err != nil {
		return plan, err
	}
	plan.ProofSHA256 = offlineHash(proofRaw)
	if proof.Kind != "vilox-harmony-emulator-boot-reset-proof" ||
		proof.DeviceID != target.DeviceID || proof.PreparationID != target.PreparationID ||
		proof.OldBootIdentity != target.ExpectedBootIdentity ||
		!containsOfflineBootResetCommand(proof.ResetCommand) {
		return plan, errors.New("OFFLINE_HARMONY_BOOT_RESET_PROOF_IDENTITY_CHANGED")
	}
	observed, err := time.Parse(time.RFC3339Nano, proof.ObservedAt)
	if err != nil {
		return plan, errors.New("OFFLINE_HARMONY_BOOT_RESET_PROOF_TIME_INVALID")
	}
	bootComplete, hdcObserved, appAbsent := false, false, false
	for _, command := range proof.Commands {
		args := strings.Join(command.Args, " ")
		switch {
		case args == "shell param get bootevent.boot.completed":
			bootComplete = command.ReturnCode == 0 && strings.TrimSpace(strings.Split(command.Stdout, "\n")[0]) == "true"
		case len(command.Args) >= 2 && command.Args[0] == "shell" && command.Args[1] == "date":
			value := strings.Fields(command.Stdout)
			hdcObserved = command.ReturnCode == 0 && len(value) > 0 && value[0] != ""
		case args == "shell ps -A -o PID,UID,NAME":
			appAbsent = command.ReturnCode == 0 && !strings.Contains(command.Stdout, "dev.vilox.mobile")
		}
	}
	if !bootComplete || !hdcObserved || !appAbsent {
		return plan, errors.New("OFFLINE_HARMONY_BOOT_RESET_PROOF_INCOMPLETE")
	}

	var raw []byte
	var revision int64
	if err = tx.QueryRowContext(ctx,
		"SELECT body,revision FROM docs WHERE kind='preparation' AND id=? AND workspace=?",
		target.PreparationID, target.WorkspaceID).Scan(&raw, &revision); err != nil {
		return plan, err
	}
	if revision != target.PreparationRevision || offlineHash(raw) != target.PreparationSHA256 {
		return plan, errors.New("OFFLINE_HARMONY_BOOT_RESET_PREPARATION_CHANGED")
	}
	var preparation contracts.PreparationRecord
	if err = json.Unmarshal(raw, &preparation); err != nil {
		return plan, err
	}
	if preparation.PreparationID != target.PreparationID || preparation.WorkspaceID != target.WorkspaceID ||
		preparation.DeviceID != target.DeviceID || preparation.Kind != "native" ||
		preparation.BaseDevice.Platform != "harmony" || preparation.BaseDevice.Kind != "simulator" ||
		preparation.BaseDevice.BootIdentity != target.ExpectedBootIdentity ||
		(preparation.State != "needs_attention" && preparation.State != "closing" && preparation.State != "superseded") {
		return plan, errors.New("OFFLINE_HARMONY_BOOT_RESET_PREPARATION_INVALID")
	}

	raw, revision = nil, 0
	if err = tx.QueryRowContext(ctx,
		"SELECT body,revision FROM docs WHERE kind='device' AND id=?",
		target.DeviceID).Scan(&raw, &revision); err != nil {
		return plan, err
	}
	if revision != target.DeviceRevision || offlineHash(raw) != target.DeviceSHA256 {
		return plan, errors.New("OFFLINE_HARMONY_BOOT_RESET_DEVICE_CHANGED")
	}
	var device contracts.Device
	if err = json.Unmarshal(raw, &device); err != nil {
		return plan, err
	}
	if device.DeviceID != target.DeviceID || device.Platform != "harmony" || device.Kind != "simulator" ||
		(device.PreparationID != target.PreparationID && device.PreparationID != "") ||
		device.HoldID != "" || device.ActiveInputID != "" {
		return plan, errors.New("OFFLINE_HARMONY_BOOT_RESET_DEVICE_INVALID")
	}
	checks := []struct {
		query string
		code  string
	}{
		{
			"SELECT count(*) FROM docs WHERE kind='hold' AND json_extract(body,'$.deviceId')=? AND coalesce(json_extract(body,'$.state'),'')!='released'",
			"OFFLINE_HARMONY_BOOT_RESET_HOLD_ACTIVE",
		},
		{
			"SELECT count(*) FROM docs WHERE kind='input' AND json_extract(body,'$.deviceId')=? AND json_extract(body,'$.settlement')='running'",
			"OFFLINE_HARMONY_BOOT_RESET_INPUT_ACTIVE",
		},
		{
			"SELECT count(*) FROM docs WHERE kind='network_session' AND json_extract(body,'$.deviceId')=? AND json_extract(body,'$.state') NOT IN ('ended','paused')",
			"OFFLINE_HARMONY_BOOT_RESET_NETWORK_ACTIVE",
		},
	}
	for _, check := range checks {
		var count int
		if err = tx.QueryRowContext(ctx, check.query, target.DeviceID).Scan(&count); err != nil {
			return plan, err
		}
		if count != 0 {
			return plan, errors.New(check.code)
		}
	}
	for _, resource := range preparation.Resources {
		if resource.OwnerID != preparation.PreparationID || resource.DeviceID != preparation.DeviceID {
			return plan, errors.New("OFFLINE_HARMONY_BOOT_RESET_RESOURCE_IDENTITY_INVALID")
		}
		if resource.Status == "unresolved" || resource.Status == "superseded" {
			plan.SupersededResourceIDs = append(plan.SupersededResourceIDs, resource.ResourceID)
		} else if resource.Status != "closed" {
			return plan, errors.New("OFFLINE_HARMONY_BOOT_RESET_RESOURCE_STATUS_INVALID")
		}
	}
	if len(plan.SupersededResourceIDs) == 0 {
		return plan, errors.New("OFFLINE_HARMONY_BOOT_RESET_NO_UNRESOLVED_RESOURCE")
	}
	expectedClosures := make(map[string]bool, len(plan.SupersededResourceIDs))
	for _, id := range plan.SupersededResourceIDs {
		expectedClosures[id] = true
	}
	rows, err := tx.QueryContext(ctx,
		"SELECT id,workspace,revision,body FROM docs WHERE kind='closure' AND json_extract(body,'$.ownerId')=?",
		target.PreparationID)
	if err != nil {
		return plan, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, workspace string
		var revision int64
		var raw []byte
		if err = rows.Scan(&id, &workspace, &revision, &raw); err != nil {
			return plan, err
		}
		var closure map[string]any
		if err = json.Unmarshal(raw, &closure); err != nil {
			return plan, errors.New("OFFLINE_HARMONY_BOOT_RESET_CLOSURE_INVALID")
		}
		resourceID, _ := closure["resourceId"].(string)
		ownerID, _ := closure["ownerId"].(string)
		deviceID, _ := closure["deviceId"].(string)
		status, _ := closure["status"].(string)
		proofRef, _ := closure["proofRef"].(string)
		if workspace != target.WorkspaceID || resourceID != id || ownerID != target.PreparationID ||
			deviceID != target.DeviceID {
			return plan, errors.New("OFFLINE_HARMONY_BOOT_RESET_CLOSURE_IDENTITY_INVALID")
		}
		if !expectedClosures[id] {
			if status == "closed" || (status == "superseded" && proofRef != "") {
				continue
			}
			return plan, errors.New("OFFLINE_HARMONY_BOOT_RESET_CLOSURE_SET_CHANGED")
		}
		switch status {
		case "unresolved":
			plan.ClosureResources = append(plan.ClosureResources, OfflineHarmonyBootResetClosureResource{
				ResourceID: id, Revision: revision, SHA256: offlineHash(raw),
			})
		case "superseded":
			if proofRef == "" {
				return plan, errors.New("OFFLINE_HARMONY_BOOT_RESET_CLOSURE_PROOF_MISSING")
			}
		default:
			return plan, errors.New("OFFLINE_HARMONY_BOOT_RESET_CLOSURE_STATUS_INVALID")
		}
		delete(expectedClosures, id)
	}
	if err = rows.Err(); err != nil {
		return plan, err
	}
	if len(expectedClosures) != 0 {
		return plan, errors.New("OFFLINE_HARMONY_BOOT_RESET_CLOSURE_MISSING")
	}
	if observed.After(time.Now().Add(5 * time.Minute)) {
		return plan, errors.New("OFFLINE_HARMONY_BOOT_RESET_PROOF_TIME_FUTURE")
	}
	return plan, nil
}

func readOfflineHarmonyBootResetProof(target OfflineHarmonyBootResetTarget) ([]byte, OfflineHarmonyBootResetProof, error) {
	var proof OfflineHarmonyBootResetProof
	path, err := filepath.Abs(target.ProofPath)
	if err != nil || path != target.ProofPath {
		return nil, proof, errors.New("OFFLINE_HARMONY_BOOT_RESET_PROOF_PATH_INVALID")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 2 || info.Size() > 1024*1024 {
		return nil, proof, errors.New("OFFLINE_HARMONY_BOOT_RESET_PROOF_FILE_INVALID")
	}
	raw, err := os.ReadFile(path)
	if err != nil || offlineHash(raw) != target.ProofSHA256 {
		return nil, proof, errors.New("OFFLINE_HARMONY_BOOT_RESET_PROOF_CHANGED")
	}
	if err = json.Unmarshal(raw, &proof); err != nil {
		return nil, proof, err
	}
	return raw, proof, nil
}

func containsOfflineBootResetCommand(command []string) bool {
	for index := 0; index+1 < len(command); index++ {
		if command[index] == "-bootmode" && command[index+1] == "reset" {
			return true
		}
	}
	return false
}

func ApplyOfflineHarmonyBootReset(ctx context.Context, approved OfflineHarmonyBootResetPlan) error {
	if approved.Scope != OfflineHarmonyBootResetScope {
		return errors.New("OFFLINE_HARMONY_BOOT_RESET_SCOPE_INVALID")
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
	current, err := offlineHarmonyBootResetPlan(ctx, tx, approved.StateRoot, approved.Target)
	if err != nil {
		return err
	}
	left, _ := json.Marshal(approved)
	right, _ := json.Marshal(current)
	if !bytes.Equal(left, right) {
		return errors.New("OFFLINE_HARMONY_BOOT_RESET_PLAN_CHANGED")
	}
	proof := "harmony-emulator-boot-reset:" + approved.ProofSHA256
	var preparationRaw, deviceRaw []byte
	if err = tx.QueryRowContext(ctx,
		"SELECT body FROM docs WHERE kind='preparation' AND id=? AND workspace=? AND revision=?",
		approved.Target.PreparationID, approved.Target.WorkspaceID, approved.Target.PreparationRevision).Scan(&preparationRaw); err != nil {
		return err
	}
	var preparation contracts.PreparationRecord
	if err = json.Unmarshal(preparationRaw, &preparation); err != nil {
		return err
	}
	for _, expected := range approved.ClosureResources {
		var closureRaw []byte
		if err = tx.QueryRowContext(ctx,
			"SELECT body FROM docs WHERE kind='closure' AND id=? AND workspace=? AND revision=?",
			expected.ResourceID, approved.Target.WorkspaceID, expected.Revision).Scan(&closureRaw); err != nil {
			return err
		}
		if offlineHash(closureRaw) != expected.SHA256 {
			return errors.New("OFFLINE_HARMONY_BOOT_RESET_CLOSURE_CHANGED")
		}
		var closure map[string]any
		if err = json.Unmarshal(closureRaw, &closure); err != nil {
			return err
		}
		if closure["status"] != "unresolved" ||
			closure["ownerId"] != approved.Target.PreparationID ||
			closure["deviceId"] != approved.Target.DeviceID ||
			closure["resourceId"] != expected.ResourceID {
			return errors.New("OFFLINE_HARMONY_BOOT_RESET_CLOSURE_STATE_CHANGED")
		}
		closure["status"] = "superseded"
		closure["proofRef"] = proof
		closure["reason"] = "remote owner invalidated by the emulator bootmode reset"
		closure["updatedAt"] = Now()
		updatedClosure, err := json.Marshal(closure)
		if err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx,
			"UPDATE docs SET body=?,revision=revision+1 WHERE kind='closure' AND id=? AND workspace=? AND revision=? AND body=?",
			updatedClosure, expected.ResourceID, approved.Target.WorkspaceID, expected.Revision, closureRaw)
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil || count != 1 {
			return errors.Join(err, errors.New("OFFLINE_HARMONY_BOOT_RESET_CLOSURE_CAS_FAILED"))
		}
	}
	superseded := make(map[string]bool, len(approved.SupersededResourceIDs))
	for _, id := range approved.SupersededResourceIDs {
		superseded[id] = true
	}
	for index := range preparation.Resources {
		resource := &preparation.Resources[index]
		if resource.Status == "closed" {
			continue
		}
		if !superseded[resource.ResourceID] {
			return errors.New("OFFLINE_HARMONY_BOOT_RESET_RESOURCE_SET_CHANGED")
		}
		resource.Status = "superseded"
		resource.ProofRef = proof
		resource.Reason = "remote owner invalidated by the emulator bootmode reset"
	}
	preparation.State = "superseded"
	preparation.UpdatedAt = Now()
	updatedPreparation, err := json.Marshal(preparation)
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx,
		"UPDATE docs SET body=?,revision=revision+1 WHERE kind='preparation' AND id=? AND workspace=? AND revision=? AND body=?",
		updatedPreparation, approved.Target.PreparationID, approved.Target.WorkspaceID,
		approved.Target.PreparationRevision, preparationRaw)
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		return errors.Join(err, errors.New("OFFLINE_HARMONY_BOOT_RESET_PREPARATION_CAS_FAILED"))
	}

	if err = tx.QueryRowContext(ctx,
		"SELECT body FROM docs WHERE kind='device' AND id=? AND revision=?",
		approved.Target.DeviceID, approved.Target.DeviceRevision).Scan(&deviceRaw); err != nil {
		return err
	}
	var device contracts.Device
	if err = json.Unmarshal(deviceRaw, &device); err != nil {
		return err
	}
	device.BootIdentity = ""
	device.Fenced = false
	device.HoldID = ""
	device.ConnectionGeneration = ""
	device.ActiveInputID = ""
	device.PreparationID = ""
	device.SessionID = ""
	device.Capabilities = map[string]contracts.Capability{}
	device.Readiness = map[string]contracts.Readiness{
		"debug":   {Status: "ready", Basis: "HDC carrier reconnected after emulator bootmode reset"},
		"native":  {Status: "unknown", Basis: "the reset removed the prior native executor"},
		"program": {Status: "needs_setup", Basis: "prepare a new execution connection"},
		"proxy":   {Status: "unknown", Basis: "independent traffic configuration"},
	}
	device.Control = contracts.DeviceControl{
		Status: "needs_attention", CheckedAt: Now(),
		Basis: "emulator reset invalidated the prior preparation; prepare a new execution connection",
	}
	updatedDevice, err := json.Marshal(device)
	if err != nil {
		return err
	}
	result, err = tx.ExecContext(ctx,
		"UPDATE docs SET body=?,revision=revision+1 WHERE kind='device' AND id=? AND revision=? AND body=?",
		updatedDevice, approved.Target.DeviceID, approved.Target.DeviceRevision, deviceRaw)
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		return errors.Join(err, errors.New("OFFLINE_HARMONY_BOOT_RESET_DEVICE_CAS_FAILED"))
	}
	return tx.Commit()
}
