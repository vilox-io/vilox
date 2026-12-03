package providers

import (
	"errors"

	"dev.vilox/engine/internal/contracts"
)

// Hardware identity comes from the platform carrier. Hello binds that carrier
// to the executor's current in-memory session, without a history proof.
func ValidateHello(hello contracts.NativeHello, device contracts.Device) error {
	if contracts.Validate("NativeHello", hello) != nil || hello.ProtocolVersion != contracts.NativeProtocolVersion ||
		hello.DeviceID != device.DeviceID || hello.Platform != device.Platform || hello.Session.SessionID == "" {
		return errors.New("NATIVE_HELLO_INVALID")
	}
	return nil
}
