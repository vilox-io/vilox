package authority

import (
	"dev.vilox/engine/internal/contracts"
)

// An executor preparation that never started its native session has no runner
// available to acknowledge a normal session close.
func unadmittedExecutor(r contracts.PreparationRecord, d contracts.Device) bool {
	if r.Kind != "executor" || !r.KeepFenced || r.CandidateDevice.SessionID != "" || d.SessionID == "" ||
		d.ActiveInputID != "" || !preparationOwns(r, d) ||
		!sameNativeBindingIdentity(r.BaseDevice, d) || r.BaseDevice.BootIdentity != d.BootIdentity ||
		r.BaseDevice.ConnectionGeneration != d.ConnectionGeneration {
		return false
	}
	for _, step := range r.Steps {
		if step.Kind == "native_session" {
			return step.State == "planned" && step.StartedAt == ""
		}
	}
	return false
}
