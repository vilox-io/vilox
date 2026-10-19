package lifecycle

import "dev.vilox/engine/internal/contracts"

// Every managed source has an owned resource before it can cause effects.
// Finishing an input is separate from retiring the code that can issue another.
func DeviceExecutionResource(h contracts.Hold) contracts.ResourceClosure {
	return contracts.ResourceClosure{ResourceID: h.HoldID + ":execution", Kind: "device_execution", OwnerScope: "run", OwnerID: h.OwnerID, DeviceID: h.DeviceID, Critical: true, RequiredForVerdict: true, Status: "pending"}
}

func AttemptOperationsResource(a contracts.Attempt) contracts.ResourceClosure {
	return contracts.ResourceClosure{ResourceID: a.AttemptID + ":operations", Kind: "attempt_operations", OwnerScope: "attempt", OwnerID: a.AttemptID, DeviceID: a.DeviceID, Critical: true, RequiredForVerdict: true, Status: "pending"}
}

func BindingResource(b contracts.Binding) contracts.ResourceClosure {
	return contracts.ResourceClosure{ResourceID: b.BindingID, Kind: "transport_binding", OwnerScope: b.OwnerScope, OwnerID: b.OwnerID, DeviceID: b.DeviceID, Critical: true, RequiredForVerdict: true, Status: "pending"}
}
