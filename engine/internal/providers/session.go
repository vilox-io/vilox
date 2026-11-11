package providers

import (
	"errors"
	"strings"

	"dev.vilox/engine/internal/contracts"
)

// Hardware identity comes from the platform carrier. Hello binds that carrier
// to the executor's current in-memory session, without a history proof.
func ValidateHello(hello contracts.NativeHello, device contracts.Device) error {
	if contracts.Validate("NativeHello", hello) != nil || hello.ProtocolVersion != contracts.NativeProtocolVersion ||
		hello.DeviceID != device.DeviceID || hello.Platform != device.Platform || hello.Session.SessionID == "" {
		return errors.New("NATIVE_HELLO_INVALID")
	}
	if device.Platform == "ios" && device.Kind == "physical" && device.BootIdentity != "" && !strings.EqualFold(hello.BootIdentity, device.BootIdentity) {
		return errors.New("NATIVE_RUNTIME_IDENTITY_CHANGED_OR_UNCONFIRMED")
	}
	return nil
}
