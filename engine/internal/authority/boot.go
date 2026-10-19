package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"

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
	record, e := a.runPreparation(ctx, device, prep, "boot", map[string]any{"oldProducerClosure": closure}, true)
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
	var proof BootProof
	if _, e := a.Store.Get(ctx, "boot_proof", input.ReleaseProofRef, &proof); e != nil {
		return false
	}
	return proof.DeviceID == input.DeviceID && proof.OldBoot != "" && proof.NewBoot != "" && proof.OldBoot != proof.NewBoot && proof.OldProducerClosure != ""
}
