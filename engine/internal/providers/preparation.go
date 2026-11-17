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
	// Read only: identify supplied artifacts before reusing or closing a source.
	PreparationArtifactsMatch(context.Context, contracts.PreparationRecord, Preparation) (bool, error)
	PlanPreparation(context.Context, contracts.PreparationRecord, Preparation) (contracts.PreparationRecord, error)
	ExecutePreparation(context.Context, contracts.PreparationRecord, int) (PreparationResult, error)
	ClosePreparationResource(context.Context, contracts.PreparationRecord, contracts.ResourceClosure) (string, error)
}

// Explicit carrier requirements must be checked before source reuse or retirement.
// This observes platform state; it does not switch or pin a connection.
type PreparationTransportValidator interface {
	ValidatePreparationTransport(context.Context, contracts.Device, Preparation) error
}

// Resolve only a currently observed carrier of the exact canonical hardware.
// Authority owns its admission/CAS; this neither attaches an executor nor
// supplies a new boot/source identity.
type PreparationCarrierResolver interface {
	ResolvePreparationCarrier(context.Context, contracts.Device) (contracts.Device, error)
}

// The caller admits a verified current carrier. Remote
// cleanup may use that carrier without changing the original preparation or its
// local forwarding/process ownership. Local launcher retirement is independent.
type PreparationCarrierCloser interface {
	ClosePreparationResourceVia(context.Context, contracts.PreparationRecord, contracts.ResourceClosure, contracts.Device) (string, error)
}

func ValidatePreparationCarrier(r contracts.PreparationRecord, carrier contracts.Device) error {
	expected := r.CandidateDevice
	if expected.DeviceID == "" || expected.PlatformIdentityRef == "" || expected.BootIdentity == "" || carrier.SessionID == "" || carrier.DebugTarget == "" ||
		!WirelessNetworkAddress(carrier.DebugTarget) && carrier.Platform != "harmony" {
		return errors.New("PREPARATION_CARRIER_IDENTITY_REQUIRED")
	}
	// A new UI execution session does not replace the configured native source.
	// The platform closer verifies that source's bootstrap/process ownership;
	// this carrier must still reach the same hardware in the same device boot.
	if expected.DeviceID != r.DeviceID || expected.PlatformIdentityRef != r.BaseDevice.PlatformIdentityRef || expected.Platform != r.BaseDevice.Platform || carrier.DeviceID != expected.DeviceID || carrier.Platform != expected.Platform || carrier.Kind != expected.Kind || carrier.PlatformIdentityRef != expected.PlatformIdentityRef || carrier.BootIdentity != expected.BootIdentity {
		return errors.New("PREPARATION_CARRIER_IDENTITY_MISMATCH")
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
// carrier is the admitted current observation transport, not a new source plan.
type PreparationInstallationInspector interface {
	InspectPreparationInstallation(context.Context, contracts.PreparationRecord, contracts.ResourceClosure, contracts.Device) (PreparationResult, error)
}

// Retire only the original installation source after Inspector's observation
// has been checkpointed. This cannot dispatch installation or return resource
// closure. Authority checkpoints the returned observation even on error before
// allowing effect settlement or material removal.
type PreparationInstallationRetirer interface {
	RetirePreparationInstallation(context.Context, contracts.PreparationRecord, contracts.ResourceClosure, contracts.Device) (PreparationResult, error)
}

// Diagnostics are original producer bytes, never an effect receipt. Authority
// publishes them through Evidence and checkpoints only their references before
// allowing the exact preparation's private material to be deleted.
type PreparationDiagnostic struct {
	Kind     string
	Bytes    []byte
	Metadata map[string]string
}

type PreparationDiagnostics struct {
	ProducerClosed bool
	Items          []PreparationDiagnostic
}

type PreparationDiagnosticReference struct {
	EvidenceID string            `json:"evidenceId"`
	Kind       string            `json:"kind"`
	SHA256     string            `json:"sha256"`
	Metadata   map[string]string `json:"metadata"`
}

type PreparationDiagnosticsInspector interface {
	InspectPreparationDiagnostics(context.Context, contracts.PreparationRecord, contracts.ResourceClosure) (PreparationDiagnostics, error)
}
