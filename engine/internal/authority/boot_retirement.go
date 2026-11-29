package authority

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/store"
)

// RetiredKernelBoot reads the original owner's proof. It neither discovers a
// new device generation nor reopens its execution connection.
func (a *Authority) RetiredKernelBoot(ctx context.Context, workspace, run string, d contracts.Device) (lifecycle.BootRetirement, bool, error) {
	var proof lifecycle.BootRetirement
	if (d.Platform != "android" && d.Platform != "harmony") || d.HoldID == "" || d.SessionID == "" {
		return proof, false, nil
	}
	_, err := a.Store.GetInWorkspace(ctx, "kernel_boot_retirement", lifecycle.BootRetirementID(d), workspace, &proof)
	if errors.Is(err, store.ErrNotFound) {
		return proof, false, nil
	}
	if err != nil {
		return proof, false, err
	}
	if !proof.Matches(d, workspace, run, d.HoldID) {
		return proof, false, errors.New("KERNEL_BOOT_RETIREMENT_OWNER_CHANGED")
	}
	var session contracts.ResourceClosure
	_, err = a.Store.GetInWorkspace(ctx, "closure", sessionResourceID(d.DeviceID, d.SessionID), workspace, &session)
	// Session shutdown and independent kernel retirement may have different
	// valid origins. Verify each exact record without rewriting either proof.
	if err != nil || !nativeSessionClosed(session, d.DeviceID, d.SessionID) {
		return proof, false, errors.Join(errors.New("KERNEL_BOOT_RETIREMENT_CLOSURE_REQUIRED"), err)
	}
	return proof, true, nil
}

func (a *Authority) retireChangedKernelBoot(ctx context.Context, workspace string, expected contracts.Device) (bool, error) {
	if (expected.Platform != "android" && expected.Platform != "harmony") || expected.HoldID == "" {
		return false, nil
	}
	hold, err := a.Hold(ctx, expected.HoldID, workspace)
	if err != nil {
		return false, err
	}
	if hold.OwnerKind != "run" || hold.DeviceID != expected.DeviceID || hold.State == "released" || hold.SessionID != expected.SessionID {
		return false, errors.New("KERNEL_BOOT_RETIREMENT_OWNER_CHANGED")
	}
	if _, found, err := a.RetiredKernelBoot(ctx, workspace, hold.OwnerID, expected); found || err != nil {
		return found, err
	}
	inspector, ok := a.providers[expected.Platform].(interface {
		ObserveKernelBoot(context.Context, contracts.Device) (lifecycle.KernelBootObservation, error)
	})
	if !ok {
		return false, nil
	}
	observed, err := inspector.ObserveKernelBoot(ctx, expected)
	if err != nil {
		return false, err
	}
	if observed.Before == expected.BootIdentity {
		return false, nil
	}
	proof := lifecycle.BootRetirement{WorkspaceID: workspace, RunID: hold.OwnerID, Device: expected, Observation: observed, ProofRef: lifecycle.BootRetirementID(expected), ObservedAt: store.Now()}
	if !proof.Matches(expected, workspace, hold.OwnerID, hold.HoldID) {
		return false, errors.New("KERNEL_BOOT_RETIREMENT_IDENTITY_UNCONFIRMED")
	}
	// Join the actual host calls before publishing that this source can no
	// longer dispatch. Kernel retirement does not end a still-running host call.
	if err = a.closeLiveCalls(ctx, expected.DeviceID); err != nil {
		return false, err
	}
	lane := a.lane(expected.DeviceID)
	lane.Lock()
	defer lane.Unlock()
	var current contracts.Device
	dr, err := a.Store.Get(ctx, "device", expected.DeviceID, &current)
	if err != nil {
		return false, err
	}
	if !sameRecoveryGeneration(expected, current) || !current.Fenced || current.BootIdentity != expected.BootIdentity || current.ConnectionGeneration != expected.ConnectionGeneration {
		return false, errors.New("KERNEL_BOOT_RETIREMENT_OWNER_CHANGED")
	}
	var actual contracts.Hold
	hr, err := a.Store.GetInWorkspace(ctx, "hold", hold.HoldID, workspace, &actual)
	if err != nil || actual.HoldID != hold.HoldID || actual.WorkspaceID != workspace || actual.OwnerKind != hold.OwnerKind || actual.OwnerID != hold.OwnerID ||
		actual.DeviceID != expected.DeviceID || actual.SessionID != expected.SessionID || actual.Epoch != hold.Epoch || actual.PrincipalID != hold.PrincipalID || actual.State == "released" {
		return false, errors.Join(errors.New("KERNEL_BOOT_RETIREMENT_OWNER_CHANGED"), err)
	}
	resource := contracts.ResourceClosure{ResourceID: sessionResourceID(expected.DeviceID, expected.SessionID), Kind: "native_session", OwnerScope: "device", OwnerID: expected.DeviceID, DeviceID: expected.DeviceID, Status: "closed", ProofRef: proof.ProofRef}
	var original contracts.ResourceClosure
	sr, err := a.Store.GetInWorkspace(ctx, "closure", resource.ResourceID, workspace, &original)
	// A read drain records the session under its current holder; an ordinary
	// session closure belongs to the device. Both retain their original owner.
	ownerMatches := original.OwnerScope == "device" && original.OwnerID == expected.DeviceID ||
		original.OwnerScope == actual.OwnerKind && original.OwnerID == actual.OwnerID
	if err != nil || original.ResourceID != resource.ResourceID || original.Kind != resource.Kind || !ownerMatches || original.DeviceID != resource.DeviceID {
		return false, errors.Join(errors.New("KERNEL_BOOT_RETIREMENT_CLOSURE_REQUIRED"), err)
	}
	if current.ActiveInputID != "" {
		var input contracts.NativeInput
		if _, err = a.Store.GetInWorkspace(ctx, "input", current.ActiveInputID, workspace, &input); err != nil {
			return false, err
		}
		if input.CertaintyMode == "native_rpc" && input.DeviceID == current.DeviceID && input.SessionID == current.SessionID && input.HoldID == hold.HoldID {
			current.ActiveInputID = ""
		}
	}
	sessionDoc := store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: workspace, Expected: &sr}
	if nativeSessionClosed(original, expected.DeviceID, expected.SessionID) {
		// Its original terminal source remains authoritative; the new kernel
		// observation is an independent proof, guarded by this same revision.
		sessionDoc.ReadOnly = true
	} else {
		resource = original
		resource.Status, resource.ProofRef = "closed", proof.ProofRef
		sessionDoc.Value = resource
	}
	docs := []store.Doc{
		{Kind: "kernel_boot_retirement", ID: proof.ProofRef, Workspace: workspace, Value: proof, CreateOnly: true},
		{Kind: "hold", ID: hold.HoldID, Workspace: workspace, ReadOnly: true, Expected: &hr},
		sessionDoc,
		{Kind: "device", ID: current.DeviceID, Value: current, Expected: &dr},
	}
	err = a.Store.Batch(ctx, docs, "device.kernel_boot_retired", current.DeviceID, map[string]any{"proofRef": proof.ProofRef, "oldBoot": expected.BootIdentity, "observedBoot": observed.After, "sessionId": expected.SessionID})
	return err == nil, err
}
