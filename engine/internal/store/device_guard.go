package store

import (
	"bytes"
	"encoding/json"

	"dev.vilox/engine/internal/contracts"
)

// DeviceBindingGuard fails the transaction when the device document changed
// after the caller read and validated `observed`, except for Presence and
// Control. Background liveness monitors rewrite those two facts every few
// seconds, and neither identifies the carrier, owner or session the caller
// validated; a whole-document revision guard would turn each refresh into a
// spurious conflict.
func DeviceBindingGuard(observed contracts.Device) Doc {
	want := bindingFacts(observed)
	return Doc{Kind: "device", ID: observed.DeviceID, ReadOnly: true, Check: func(raw json.RawMessage) error {
		var current contracts.Device
		if err := contracts.DecodeJSON(raw, &current); err != nil {
			return err
		}
		if !bytes.Equal(want, bindingFacts(current)) {
			return ErrConflict
		}
		return nil
	}}
}

func bindingFacts(d contracts.Device) []byte {
	d.Presence, d.Control = contracts.DevicePresence{}, contracts.DeviceControl{}
	body, err := json.Marshal(d)
	if err != nil {
		return nil
	}
	return body
}
