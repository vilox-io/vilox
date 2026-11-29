package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strconv"
	"strings"

	"dev.vilox/engine/internal/runtimecontrol"
	"dev.vilox/engine/internal/store"
)

const harmonyBootResetBoundary = "Supersede one Harmony simulator preparation after an exact DevEco bootmode reset. The reset destroyed the remote executor and installed package data. Preserve the original preparation failure and every prior operation result; never claim the old remote resources closed or successful."

type harmonyBootResetPlan struct {
	Operation              string                            `json:"operation"`
	RuntimeRoot            string                            `json:"runtimeRoot"`
	StoppedInstance        runtimecontrol.Instance           `json:"stoppedInstance"`
	InstanceSHA256         string                            `json:"instanceSha256"`
	Inventory              store.OfflineHarmonyBootResetPlan `json:"inventory"`
	UnknownOutcomeBoundary string                            `json:"unknownOutcomeBoundary"`
}

func runHarmonyBootReset(ctx context.Context, root, runtimeRoot string, stopped runtimecontrol.Instance, instanceRaw []byte, target store.OfflineHarmonyBootResetTarget, planPath, applyPath, receipt string) error {
	inventory, err := store.PlanOfflineHarmonyBootReset(ctx, root, target)
	if err != nil {
		return err
	}
	plan := harmonyBootResetPlan{
		Operation: store.OfflineHarmonyBootResetScope, RuntimeRoot: runtimeRoot,
		StoppedInstance: stopped, InstanceSHA256: digest(instanceRaw), Inventory: inventory,
		UnknownOutcomeBoundary: harmonyBootResetBoundary,
	}
	if planPath != "" {
		if err := writeNew(planPath, plan); err != nil {
			return err
		}
		rawPlan, err := os.ReadFile(planPath)
		if err != nil {
			return err
		}
		println("Harmony boot-reset preparation plan written; preparation=" + target.PreparationID + " supersededResources=" + strconv.Itoa(len(inventory.SupersededResourceIDs)) + " proof=" + inventory.ProofSHA256)
		_ = rawPlan
		return nil
	}
	approvedRaw, err := os.ReadFile(applyPath)
	if err != nil {
		return err
	}
	var approved harmonyBootResetPlan
	if err = json.Unmarshal(approvedRaw, &approved); err != nil {
		return err
	}
	if approved.Operation != plan.Operation || approved.RuntimeRoot != plan.RuntimeRoot ||
		!reflect.DeepEqual(approved.StoppedInstance, plan.StoppedInstance) ||
		approved.InstanceSHA256 != plan.InstanceSHA256 ||
		approved.UnknownOutcomeBoundary != plan.UnknownOutcomeBoundary {
		return errors.New("reviewed Harmony boot-reset runtime identity changed")
	}
	approvedInventory, _ := json.Marshal(approved.Inventory)
	currentInventory, _ := json.Marshal(plan.Inventory)
	if string(approvedInventory) != string(currentInventory) {
		return errors.New("reviewed Harmony boot-reset plan no longer matches stopped state")
	}
	remainingPending, removedPending, err := harmonyPendingAfterReset(
		stopped.PendingResources, stopped.PendingResourcesTruncated,
		target.WorkspaceID, target.PreparationID, inventory.SupersededResourceIDs,
	)
	if err != nil {
		return err
	}
	if err = writeNew(receipt, map[string]any{
		"state": "started", "operation": store.OfflineHarmonyBootResetScope,
		"planSha256": digest(approvedRaw), "preparationId": target.PreparationID,
		"proofSha256": inventory.ProofSHA256, "unknownOutcomeBoundary": harmonyBootResetBoundary,
	}); err != nil {
		return err
	}
	if err = store.ApplyOfflineHarmonyBootReset(ctx, approved.Inventory); err != nil {
		return err
	}
	stopped.PendingResources = remainingPending
	stopped.PendingResourcesTruncated = false
	if err = (runtimecontrol.Paths{Root: runtimeRoot}).Write("instance", stopped); err != nil {
		return err
	}
	return writeNew(receipt+".completed.json", map[string]any{
		"state": "completed", "operation": store.OfflineHarmonyBootResetScope,
		"planSha256": digest(approvedRaw), "preparationId": target.PreparationID,
		"supersededResourceIds":     inventory.SupersededResourceIDs,
		"removedPendingResourceIds": removedPending,
		"proofSha256":               inventory.ProofSHA256,
		"unknownOutcomeBoundary":    harmonyBootResetBoundary,
	})
}

func harmonyPendingAfterReset(pending []runtimecontrol.Resource, truncated bool, workspaceID, preparationID string, superseded []string) ([]runtimecontrol.Resource, []string, error) {
	if truncated {
		return nil, nil, errors.New("Harmony boot-reset pending resource list is truncated")
	}
	expected := make(map[string]bool, len(superseded))
	for _, id := range superseded {
		expected[id] = true
	}
	remaining := make([]runtimecontrol.Resource, 0, len(pending))
	removed := make([]string, 0, len(expected))
	for _, resource := range pending {
		if resource.WorkspaceID == workspaceID && strings.HasPrefix(resource.ID, preparationID+":") {
			if !expected[resource.ID] {
				return nil, nil, errors.New("Harmony boot-reset pending resource set changed")
			}
			removed = append(removed, resource.ID)
			continue
		}
		remaining = append(remaining, resource)
	}
	if len(removed) != len(expected) {
		return nil, nil, errors.New("Harmony boot-reset pending resource set changed")
	}
	return remaining, removed, nil
}
