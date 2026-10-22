package authority

import (
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"encoding/json"
)

// Connection identity excludes changing readiness and task state. Keep this
// projection shared by control responses and observation admission: neither can
// confirm facts obtained from another native source or carrier generation.
type controlConnection struct {
	DeviceID             string `json:"deviceId"`
	Platform             string `json:"platform"`
	Kind                 string `json:"kind"`
	PlatformIdentityRef  string `json:"platformIdentityRef"`
	DebugTarget          string `json:"debugTarget"`
	BootIdentity         string `json:"bootIdentity"`
	Epoch                string `json:"epoch"`
	ProviderInstance     string `json:"providerInstance"`
	JournalInstanceID    string `json:"journalInstanceId"`
	ControllerBinding    string `json:"controllerBinding"`
	PreparationID        string `json:"preparationId"`
	ConnectionGeneration string `json:"connectionGeneration"`
}

func connectionIdentity(d contracts.Device) controlConnection {
	return controlConnection{
		DeviceID: d.DeviceID, Platform: d.Platform, Kind: d.Kind,
		PlatformIdentityRef: d.PlatformIdentityRef, DebugTarget: d.DebugTarget,
		BootIdentity: d.BootIdentity, Epoch: d.Epoch, ProviderInstance: d.ProviderInstance,
		JournalInstanceID: d.JournalInstanceID, ControllerBinding: d.ControllerBinding,
		PreparationID: d.PreparationID, ConnectionGeneration: d.ConnectionGeneration,
	}
}

func sameControlConnection(a, b contracts.Device) bool {
	return connectionIdentity(a) == connectionIdentity(b)
}

func observationOrigin(d contracts.Device, hold string) contracts.ObservationOrigin {
	// The projection contains only strings, so JSON encoding cannot fail. This
	// hash is a source binding, not a credential or connection authorization.
	raw, _ := json.Marshal(connectionIdentity(d))
	return contracts.ObservationOrigin{HoldID: hold, ConnectionHash: privacy.Hash(raw)}
}

func matchesObservationOrigin(o contracts.Observation, d contracts.Device, hold string) bool {
	return o.Origin == observationOrigin(d, hold)
}
