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

const harmonyRejectedPrepareBoundary = "Correct only the pending bit of a locally rejected Harmony prepare after proving the local protocol rejection, empty native result, closed host producer, absent tunnel and inactive socket. Preserve the original error, Session, resources, routes, events and evidence. This is not native settlement or a success."

type harmonyRejectedPreparePlan struct {
	Operation          string                                  `json:"operation"`
	RuntimeRoot        string                                  `json:"runtimeRoot"`
	StoppedRuntimeID   string                                  `json:"stoppedRuntimeId"`
	StoppedShutdownID  string                                  `json:"stoppedShutdownId"`
	InstanceSHA256     string                                  `json:"instanceSha256"`
	Inventory          store.OfflineHarmonyRejectedPreparePlan `json:"inventory"`
	CorrectionBoundary string                                  `json:"correctionBoundary"`
}

func runHarmonyRejectedPrepare(ctx context.Context, root, runtimeRoot string, stopped runtimecontrol.Instance, instanceRaw []byte, target store.OfflineHarmonyRejectedPrepareTarget, planPath, applyPath, receipt string) error {
	inventory, err := store.PlanOfflineHarmonyRejectedPrepare(ctx, root, target)
	if err != nil {
		return err
	}
	if inventory.StoreID != stopped.StoreID {
		return errors.New("stopped instance store identity mismatch")
	}
	p := harmonyRejectedPreparePlan{
		Operation:   store.OfflineHarmonyRejectedPrepareScope,
		RuntimeRoot: runtimeRoot, StoppedRuntimeID: stopped.RuntimeID,
		StoppedShutdownID: stopped.ShutdownID, InstanceSHA256: digest(instanceRaw),
		Inventory: inventory, CorrectionBoundary: harmonyRejectedPrepareBoundary,
	}
	if planPath != "" {
		if err = writeNew(planPath, p); err != nil {
			return err
		}
		fmt.Printf("Harmony rejected-prepare correction plan written; capture=%s revision=%d anchors=%d\n", target.CaptureID, target.CaptureRevision, len(inventory.Anchors))
		return nil
	}
	raw, err := os.ReadFile(applyPath)
	if err != nil {
		return err
	}
	var approved harmonyRejectedPreparePlan
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&approved) != nil || decoder.Decode(new(any)) != io.EOF {
		return errors.New("OFFLINE_HARMONY_REJECTED_PREPARE_APPROVED_PLAN_INVALID")
	}
	expected, _ := json.Marshal(p)
	actual, _ := json.Marshal(approved)
	if !bytes.Equal(expected, actual) {
		return errors.New("reviewed Harmony rejected-prepare plan no longer matches current stopped state")
	}
	if _, err = os.Lstat(receipt + ".completed.json"); !os.IsNotExist(err) {
		return errors.New("completed result receipt must not exist")
	}
	started := map[string]any{
		"state": "started", "scope": p.Operation, "planSha256": digest(raw),
		"correctionBoundary": harmonyRejectedPrepareBoundary,
		"target":             target, "hostProducerStopped": inventory.HostProducer,
	}
	if err = writeNew(receipt, started); err != nil {
		return err
	}
	if err = store.ApplyOfflineHarmonyRejectedPrepare(ctx, inventory); err != nil {
		return err
	}
	completed := map[string]any{
		"state": "completed", "scope": p.Operation, "planSha256": digest(raw),
		"correctionBoundary": harmonyRejectedPrepareBoundary,
		"target":             target, "hostProducerStopped": inventory.HostProducer,
		"pendingCorrectedTo": false, "originalErrorPreserved": target.ExpectedError,
		"nativeAdmissionProven": false, "sourceRetirementPerformed": false,
	}
	return writeNew(receipt+".completed.json", completed)
}
