package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"dev.vilox/engine/internal/runtimecontrol"
	"dev.vilox/engine/internal/store"
)

const iosAgentResetBoundary = "Revoke only the reviewed ios_packet_capture_owner admission after the two recorded Agent/Runner uninstall operations. Preserve the original capture, configuration lease, routes, closures, operations, remote unknown effects, evidence, files, logs and stopped-instance pending resources. This is not source closure, VPN restoration, or a successful resolution of an unknown operation."

type iosAgentResetPlan struct {
	Operation         string                         `json:"operation"`
	RuntimeRoot       string                         `json:"runtimeRoot"`
	StoppedRuntimeID  string                         `json:"stoppedRuntimeId"`
	StoppedShutdownID string                         `json:"stoppedShutdownId"`
	InstanceSHA256    string                         `json:"instanceSha256"`
	Inventory         store.OfflineIOSAgentResetPlan `json:"inventory"`
	ResetBoundary     string                         `json:"resetBoundary"`
}

// The caller owns the existing bootstrap, engine and state Singleton locks and
// has verified a formal normal stop for these exact state/runtime roots.
func runIOSAgentReset(ctx context.Context, root, runtimeRoot string, stopped runtimecontrol.Instance, instanceRaw []byte, target store.OfflineIOSAgentResetTarget, planPath, applyPath, receipt string) error {
	inventory, err := store.PlanOfflineIOSAgentReset(ctx, root, target)
	if err != nil {
		return err
	}
	if inventory.StoreID != stopped.StoreID {
		return errors.New("stopped instance store identity mismatch")
	}
	p := iosAgentResetPlan{store.OfflineIOSAgentResetScope, runtimeRoot, stopped.RuntimeID, stopped.ShutdownID, digest(instanceRaw), inventory, iosAgentResetBoundary}
	if planPath != "" {
		if err = writeNew(planPath, p); err != nil {
			return err
		}
		fmt.Printf("iOS Agent admission reset plan written; device=%s capture=%s revision=%d anchors=%d\n", target.DeviceID, inventory.CaptureID, target.Revision, len(inventory.Anchors))
		return nil
	}
	raw, err := os.ReadFile(applyPath)
	if err != nil {
		return err
	}
	var approved iosAgentResetPlan
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&approved) != nil || decoder.Decode(new(any)) != io.EOF {
		return errors.New("OFFLINE_IOS_AGENT_RESET_APPROVED_PLAN_INVALID")
	}
	a, _ := json.Marshal(p)
	b, _ := json.Marshal(approved)
	if !bytes.Equal(a, b) {
		return errors.New("reviewed iOS Agent admission reset plan no longer matches current stopped state")
	}
	if _, err = os.Lstat(receipt + ".completed.json"); !os.IsNotExist(err) {
		return errors.New("completed result receipt must not exist")
	}
	if err = writeNew(receipt, map[string]any{"state": "started", "scope": p.Operation, "planSha256": digest(raw), "resetBoundary": iosAgentResetBoundary, "target": target, "captureId": inventory.CaptureID, "uninstallReceiptIds": inventory.UninstallReceiptIDs, "remoteEffect": "original_unknown_preserved", "sourceClosurePerformed": false, "closureProofProduced": false}); err != nil {
		return err
	}
	if err = store.ApplyOfflineIOSAgentReset(ctx, inventory); err != nil {
		return err
	}
	return writeNew(receipt+".completed.json", map[string]any{"state": "completed", "scope": p.Operation, "planSha256": digest(raw), "resetBoundary": iosAgentResetBoundary, "revokedAdmission": target, "captureId": inventory.CaptureID, "ownerRevisionAfter": target.Revision + 1, "uninstallReceiptIds": inventory.UninstallReceiptIDs, "preservedClosureId": inventory.PreservedClosureID, "remoteEffect": "original_unknown_preserved", "sourceClosurePerformed": false, "closureProofProduced": false})
}
