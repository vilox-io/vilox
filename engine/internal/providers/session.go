package providers

import (
	"errors"

	"github.com/vilox-io/vilox/engine/contracts"
)

// Hardware identity comes from the platform carrier. Hello binds that carrier
// to the executor without consulting a protocol version or prior generation.
func ValidateHello(hello contracts.NativeHello, device contracts.Device) error {
	if hello.DeviceID != device.DeviceID || hello.Platform != device.Platform || hello.Session.SessionID == "" {
		return errors.New("NATIVE_HELLO_INVALID")
	}
	return nil
}
