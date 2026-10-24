package authority

import (
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"encoding/json"
)

// Connection identity excludes changing readiness and task state. Keep this
// projection shared by control responses and observation admission: neither can
// confirm facts obtained from another native session. Carrier reconnects within
// that session do not invalidate already obtained facts by themselves.
type controlConnection struct {
	DeviceID, PlatformIdentityRef, Platform, PreparationID, SessionID string
}

func connectionIdentity(d contracts.Device) controlConnection {
	return controlConnection{d.DeviceID, d.PlatformIdentityRef, d.Platform, d.PreparationID, d.SessionID}
}
func sameControlConnection(a, b contracts.Device) bool {
	return connectionIdentity(a) == connectionIdentity(b)
}
func observationOrigin(d contracts.Device, hold string) contracts.ObservationOrigin {
	raw, _ := json.Marshal(connectionIdentity(d))
	return contracts.ObservationOrigin{HoldID: hold, ConnectionHash: digest.Hash(raw)}
}
func matchesObservationOrigin(o contracts.Observation, d contracts.Device, hold string) bool {
	return o.Origin == observationOrigin(d, hold)
}
