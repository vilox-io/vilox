package providers

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
)

// PreparationAdapter never owns host persistence. Plans have stable resource identities;
// ExecutePreparation performs exactly the recorded step, not an entire hidden workflow.
type PreparationAdapter interface {
	PlanPreparation(context.Context, contracts.PreparationRecord, Preparation) (contracts.PreparationRecord, error)
	ExecutePreparation(context.Context, contracts.PreparationRecord, int) (PreparationResult, error)
	ClosePreparationResource(context.Context, contracts.PreparationRecord, contracts.ResourceClosure) (string, error)
}

// The caller selects a currently pinned, completed wireless candidate. Remote
// cleanup may use that carrier without changing the original preparation or its
// local forwarding/process ownership. Local launcher retirement is independent.
type PreparationCarrierCloser interface {
	ClosePreparationResourceVia(context.Context, contracts.PreparationRecord, contracts.ResourceClosure, contracts.Device) (string, error)
}

func ValidatePreparationCarrier(r contracts.PreparationRecord, carrier contracts.Device) error {
	expected := r.CandidateDevice
	if expected.DeviceID == "" || expected.PlatformIdentityRef == "" || expected.ProviderInstance == "" || expected.JournalInstanceID == "" || expected.ControllerBinding == "" || carrier.DebugTarget == "" || !addressValid(carrier.DebugTarget) {
		return errors.New("PREPARATION_CARRIER_IDENTITY_REQUIRED")
	}
	if expected.DeviceID != r.DeviceID || expected.PlatformIdentityRef != r.BaseDevice.PlatformIdentityRef || expected.Platform != r.BaseDevice.Platform || carrier.DeviceID != expected.DeviceID || carrier.Platform != expected.Platform || carrier.PlatformIdentityRef != expected.PlatformIdentityRef || carrier.ProviderInstance != expected.ProviderInstance || carrier.JournalInstanceID != expected.JournalInstanceID || carrier.ControllerBinding != expected.ControllerBinding {
		return errors.New("PREPARATION_CARRIER_IDENTITY_MISMATCH")
	}
	if expected.BootIdentity == "" || carrier.BootIdentity == "" {
		return errors.New("PREPARATION_CARRIER_BOOT_IDENTITY_REQUIRED")
	}
	if carrier.BootIdentity != expected.BootIdentity {
		return errors.New("PREPARATION_CARRIER_BOOT_CHANGED")
	}
	return nil
}

type PreparationResult struct {
	Device    contracts.Device
	Binding   map[string]any
	Resources []contracts.ResourceClosure
}

func AddStep(r *contracts.PreparationRecord, kind string, kinds ...string) {
	step := contracts.PreparationStep{StepID: r.PreparationID + ":" + kind, Kind: kind, State: "planned", ResourceIDs: []string{}}
	for _, resourceKind := range kinds {
		id := r.PreparationID + ":" + resourceKind
		step.ResourceIDs = append(step.ResourceIDs, id)
		r.Resources = append(r.Resources, contracts.ResourceClosure{ResourceID: id, Kind: resourceKind, OwnerScope: "studio", OwnerID: r.PreparationID, DeviceID: r.DeviceID, Critical: true, RequiredForVerdict: false, Status: "pending", Metadata: map[string]any{"preparationId": r.PreparationID, "studioInstance": r.StudioInstance}})
	}
	r.Steps = append(r.Steps, step)
}
func StepResources(r contracts.PreparationRecord, index int) []contracts.ResourceClosure {
	out := []contracts.ResourceClosure{}
	for _, id := range r.Steps[index].ResourceIDs {
		for _, resource := range r.Resources {
			if resource.ResourceID == id {
				out = append(out, resource)
			}
		}
	}
	return out
}
func FinishedResources(r contracts.PreparationRecord, index int, proof string, persistent bool) []contracts.ResourceClosure {
	out := StepResources(r, index)
	for i := range out {
		out[i].ProofRef = proof
		if !persistent {
			out[i].Status = "closed"
		}
	}
	return out
}
func Reference(r contracts.PreparationRecord) string { return "preparation/" + r.PreparationID }
func ProcessKey(r contracts.PreparationRecord) string {
	return r.BaseDevice.Platform + "/" + r.DeviceID + "/" + r.PreparationID
}
func Parameter(r contracts.PreparationRecord, key string) string {
	v, _ := r.Parameters[key].(string)
	return v
}
func BindingString(r contracts.PreparationRecord, key string) string {
	v, _ := r.BindingProof[key].(string)
	return v
}
func BindingInt(r contracts.PreparationRecord, key string) int {
	value, ok := contracts.JSONInteger(r.BindingProof[key])
	if !ok || int64(int(value)) != value {
		return 0
	}
	return int(value)
}
func PreparationTime() string { return store.Now() }

// Read-only evidence for the already-owned installation source. It cannot
// return device/publication changes or resource closure; Authority checkpoints
// Binding under the original preparation revision before material retirement.
type PreparationInstallationInspector interface {
	InspectPreparationInstallation(context.Context, contracts.PreparationRecord, contracts.ResourceClosure) (PreparationResult, error)
}
