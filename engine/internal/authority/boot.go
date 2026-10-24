package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"strings"

	"errors"
)

type BootProof struct {
	ProofID            string `json:"proofId"`
	DeviceID           string `json:"deviceId"`
	OldBoot            string `json:"oldBoot"`
	NewBoot            string `json:"newBoot"`
	OldProducerClosure string `json:"oldProducerClosure"`
	NewProvider        string `json:"newProvider"`
	At                 string `json:"at"`
}

func (a *Authority) RecoverBoot(ctx context.Context, workspace, device string, prep providers.Preparation) (BootProof, error) {
	d, e := a.Device(ctx, device)
	if e != nil {
		return BootProof{}, e
	}
	if !d.Fenced || d.HoldID == "" {
		return BootProof{}, errors.New("FENCED_OWNED_DEVICE_REQUIRED")
	}
	h, e := a.Hold(ctx, d.HoldID, workspace)
	if e != nil {
		return BootProof{}, e
	}
	cap, ok := d.Capabilities["boot.identity"]
	if !ok || cap.Status != "available" || d.BootIdentity == "" {
		return BootProof{}, errors.New("BOOT_IDENTITY_UNAVAILABLE")
	}
	provider := a.providers[d.Platform]
	if d.PreparationID == "" {
		return BootProof{}, errors.New("DURABLE_PREPARATION_OWNER_REQUIRED")
	}
	closed, e := a.closePreparation(ctx, workspace, d.PreparationID, h.HoldID, map[string]bool{}, nil)
	if e != nil || closed.State != "resources_closed" {
		return BootProof{}, errors.New("OLD_PRODUCERS_NOT_CLOSED")
	}
	closure := "preparation-resources-closed:" + closed.PreparationID
	if e = a.closeLiveCalls(ctx, device); e != nil {
		return BootProof{}, e
	}
	observed, e := provider.Boot(ctx, d)
	if e != nil || observed == "" || observed == d.BootIdentity {
		return BootProof{}, errors.New("NEW_DEVICE_BOOT_NOT_VERIFIED")
	}
	prep.WorkspaceID = workspace
	record, e := a.runPreparation(ctx, device, prep, "boot", map[string]any{"oldProducerClosure": closure}, true, nil)
	prepared := providers.Prepared{Device: record.CandidateDevice, BindingProof: record.BindingProof, Resources: record.Resources}
	if e != nil {
		return BootProof{}, e
	}
	confirmed, e := provider.Boot(ctx, prepared.Device)
	if e != nil || confirmed != observed || prepared.Device.ProviderInstance == "" || prepared.Device.ControllerBinding == d.ControllerBinding {
		return BootProof{}, errors.New("NEW_BINDING_BOOT_PROOF_INCOMPLETE")
	}
	proof := BootProof{ProofID: store.ID("boot_proof"), DeviceID: device, OldBoot: d.BootIdentity, NewBoot: observed, OldProducerClosure: closure, NewProvider: prepared.Device.ProviderInstance, At: store.Now()}
	lock := a.lane(device)
	lock.Lock()
	defer lock.Unlock()
	current, e := a.Device(ctx, device)
	if e != nil {
		return BootProof{}, e
	}
	if current.HoldID != h.HoldID || !current.Fenced || current.PreparationID != record.PreparationID || current.Epoch != prepared.Device.Epoch || current.ProviderInstance != prepared.Device.ProviderInstance || current.ControllerBinding != prepared.Device.ControllerBinding {
		return BootProof{}, errors.New("RECOVERY_OWNER_CHANGED")
	}
	clear, e := a.ClosuresClearDevice(ctx, h.OwnerID, device)
	if e != nil || !clear {
		return BootProof{}, errors.New("CRITICAL_RESOURCE_UNRESOLVED")
	}
	inputs, e := a.Inputs(ctx, h.OwnerID)
	if e != nil {
		return BootProof{}, e
	}
	docs := []store.Doc{{Kind: "boot_proof", ID: proof.ProofID, Workspace: workspace, Value: proof}}
	for _, input := range inputs {
		if input.DeviceID == device && pending(input) {
			input.ReleaseProofRef = proof.ProofID
			docs = append(docs, store.Doc{Kind: "input", ID: input.InputID, Workspace: workspace, Value: input})
		}
	}
	next := prepared.Device
	next.Epoch = current.Epoch
	next.BootIdentity = observed
	next.Fenced = false
	next.HoldID = ""
	next.ActiveInputID = ""
	next.Alias = current.Alias
	h.State = "released"
	h.ReleaseProof = proof.ProofID
	docs = append(docs, store.Doc{Kind: "device", ID: device, Value: next}, store.Doc{Kind: "hold", ID: h.HoldID, Workspace: workspace, Value: h}, store.Doc{Kind: "closure", ID: h.HoldID, Workspace: workspace, Value: contracts.ResourceClosure{ResourceID: h.HoldID, Kind: "device_hold", OwnerScope: h.OwnerKind, OwnerID: h.OwnerID, DeviceID: device, Critical: true, RequiredForVerdict: true, Status: "closed", ProofRef: proof.ProofID}})
	return proof, a.Store.Batch(ctx, docs, "device.boot_recovered", device, map[string]any{"proofId": proof.ProofID, "originalEffectsRemainUnknown": true})
}
func (a *Authority) releaseResolved(ctx context.Context, input contracts.NativeInput) bool {
	if !pending(input) {
		return true
	}
	if input.ReleaseProofRef == "" {
		return false
	}
	if a.lifecycleReleaseResolved(ctx, input) {
		return true
	}
	var proof BootProof
	if _, e := a.Store.Get(ctx, "boot_proof", input.ReleaseProofRef, &proof); e != nil {
		if errors.Is(e, store.ErrNotFound) {
			return a.runtimeReleaseResolved(ctx, input)
		}
		return false
	}
	if proof.ProofID != input.ReleaseProofRef || proof.DeviceID != input.DeviceID || proof.OldBoot == "" || proof.NewBoot == "" ||
		proof.OldBoot == proof.NewBoot || proof.NewProvider == "" || proof.NewProvider == input.ProviderInstance || proof.At == "" {
		return false
	}
	const closedPrefix = "preparation-resources-closed:"
	if !strings.HasPrefix(proof.OldProducerClosure, closedPrefix) {
		return false
	}
	var old contracts.PreparationRecord
	oldID := strings.TrimPrefix(proof.OldProducerClosure, closedPrefix)
	if oldID == "" {
		return false
	}
	if _, err := a.Store.Get(ctx, "preparation", oldID, &old); err != nil || old.PreparationID != oldID || old.WorkspaceID == "" || old.DeviceID != input.DeviceID || old.State != "resources_closed" {
		return false
	}
	if _, err := a.Store.GetScoped(ctx, "preparation", oldID, old.WorkspaceID, &old); err != nil {
		return false
	}
	if _, err := a.Store.GetScoped(ctx, "boot_proof", proof.ProofID, old.WorkspaceID, &proof); err != nil {
		return false
	}
	for _, resource := range old.Resources {
		if resource.Status != "closed" || resource.ProofRef == "" {
			return false
		}
	}
	var recorded contracts.NativeInput
	if _, err := a.Store.GetScoped(ctx, "input", input.InputID, old.WorkspaceID, &recorded); err != nil ||
		runtimeInput(recorded) != runtimeInput(input) || recorded.ReleaseProofRef != proof.ProofID {
		return false
	}
	holds, err := a.Store.List(ctx, "hold", old.WorkspaceID)
	if err != nil {
		return false
	}
	for _, raw := range holds {
		var hold contracts.Hold
		if contracts.DecodeJSON(raw, &hold) != nil {
			return false
		}
		if hold.WorkspaceID != old.WorkspaceID || hold.DeviceID != input.DeviceID || hold.OwnerID != input.OwnerID ||
			hold.State != "released" || hold.ReleaseProof != proof.ProofID {
			continue
		}
		var closure contracts.ResourceClosure
		if _, err := a.Store.GetScoped(ctx, "closure", hold.HoldID, old.WorkspaceID, &closure); err != nil ||
			closure.Kind != "device_hold" || closure.ResourceID != hold.HoldID || closure.OwnerID != input.OwnerID ||
			closure.DeviceID != input.DeviceID || closure.Status != "closed" || closure.ProofRef != proof.ProofID {
			return false
		}
		preparations, err := a.Preparations(ctx, old.WorkspaceID, input.DeviceID)
		if err != nil {
			return false
		}
		for _, next := range preparations {
			if next.Kind == "boot" && (next.State == "completed" || next.State == "resources_closed") && next.KeepFenced &&
				next.Parameters["oldProducerClosure"] == proof.OldProducerClosure && next.BaseDevice.HoldID == hold.HoldID &&
				next.BaseDevice.BootIdentity == proof.OldBoot && next.CandidateDevice.DeviceID == input.DeviceID &&
				next.CandidateDevice.PreparationID == next.PreparationID && next.CandidateDevice.BootIdentity == proof.NewBoot &&
				next.CandidateDevice.ProviderInstance == proof.NewProvider && next.CandidateDevice.ControllerBinding != "" &&
				next.CandidateDevice.ControllerBinding != next.BaseDevice.ControllerBinding {
				return true
			}
		}
	}
	return false
}
