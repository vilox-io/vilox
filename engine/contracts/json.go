package contracts

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"

	device "github.com/vilox-io/vilox-device/contracts"
)

var ErrJSONTrailingData = errors.New("INVALID_JSON_TRAILING_DATA")

// DecodeJSON preserves first-value errors from caller-supplied unmarshallers.
// Only this decoder's own trailing input has the Engine sentinel.
func DecodeJSON(data []byte, value any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(value); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return ErrJSONTrailingData
	}
	return nil
}

func JSONInteger(value any) (int64, bool) {
	return device.JSONInteger(value)
}
