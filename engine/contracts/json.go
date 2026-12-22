package contracts

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"strconv"
	"strings"
)

var ErrJSONTrailingData = errors.New("INVALID_JSON_TRAILING_DATA")

// DecodeJSON retains exact JSON numbers across durable and RPC boundaries.
// Trailing data is rejected rather than interpreting only a valid prefix.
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
	raw, err := json.Marshal(value)
	if err != nil || len(raw) > 64 {
		return 0, false
	}
	if index := strings.IndexAny(string(raw), "eE"); index >= 0 {
		exponent, err := strconv.Atoi(string(raw[index+1:]))
		if err != nil || exponent < -64 || exponent > 64 {
			return 0, false
		}
	}
	number, ok := new(big.Rat).SetString(string(raw))
	if !ok || !number.IsInt() || !number.Num().IsInt64() {
		return 0, false
	}
	return number.Num().Int64(), true
}
