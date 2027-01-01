package contracts

import device "github.com/vilox-io/vilox-device/contracts"

var ErrJSONTrailingData = device.ErrJSONTrailingData

// DecodeJSON retains exact numbers and rejects trailing data at RPC and storage boundaries.
func DecodeJSON(data []byte, value any) error {
	return device.DecodeJSON(data, value)
}

func JSONInteger(value any) (int64, bool) {
	return device.JSONInteger(value)
}
