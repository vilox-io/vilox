package lifecycle

import "dev.vilox/engine/internal/contracts"

// KernelBootObservation is a platform read made on one verified debug carrier.
// It proves a kernel generation, never a command's historical outcome.
type KernelBootObservation struct {
	PlatformIdentityRef string `json:"platformIdentityRef"`
	RuntimeKind         string `json:"runtimeKind"`
	DebugTarget         string `json:"debugTarget"`
	CarrierID           string `json:"carrierId"`
	Before              string `json:"before"`
	After               string `json:"after"`
}

// BootRetirement is private closure evidence for one original execution owner.
// Later boots do not resurrect that generation; another hold/session cannot
// consume it. The original inputs, native receipts and sealed reports remain.
type BootRetirement struct {
	WorkspaceID string                `json:"workspaceId"`
	RunID       string                `json:"runId"`
	Device      contracts.Device      `json:"device"`
	Observation KernelBootObservation `json:"observation"`
	ProofRef    string                `json:"proofRef"`
	ObservedAt  string                `json:"observedAt"`
}

func BootRetirementID(d contracts.Device) string {
	return "kernel-boot-retirement:" + d.DeviceID + ":" + d.PreparationID + ":" + d.SessionID
}

// Matches identifies the retired kernel's original owner. A debug/control
// connection can be reattached within that same preparation/session; its
// generation is retained as observation provenance, not a new kernel owner.
// Publishing the proof still compares the live connection under Authority CAS.
func (p BootRetirement) Matches(d contracts.Device, workspace, run, hold string) bool {
	old, observed := p.Device, p.Observation
	return workspace != "" && run != "" && hold != "" && (d.Platform == "android" || d.Platform == "harmony") &&
		d.DeviceID != "" && d.PlatformIdentityRef != "" && d.PreparationID != "" && d.SessionID != "" && d.ConnectionGeneration != "" && d.BootIdentity != "" &&
		p.WorkspaceID == workspace && p.RunID == run && p.ProofRef == BootRetirementID(d) && p.ObservedAt != "" &&
		old.DeviceID == d.DeviceID && old.Platform == d.Platform && old.Kind == d.Kind && old.PlatformIdentityRef == d.PlatformIdentityRef &&
		old.PreparationID == d.PreparationID && old.SessionID == d.SessionID && old.ConnectionGeneration != "" && old.BootIdentity == d.BootIdentity && old.HoldID == hold &&
		observed.PlatformIdentityRef == old.PlatformIdentityRef && observed.RuntimeKind == old.Kind && observed.DebugTarget != "" && observed.CarrierID != "" &&
		observed.Before != "" && observed.Before == observed.After && observed.Before != old.BootIdentity
}
