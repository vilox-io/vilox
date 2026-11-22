package store

import (
	"bytes"
	"encoding/json"

	"dev.vilox/engine/internal/contracts"
)

// DeviceBindingGuard fails the transaction when the device document changed
// after the caller read and validated `observed`, except for observation
// timestamps. Background liveness monitors rewrite Presence, Control and
// Readiness.CheckedAt every few seconds; none of those timestamps identifies
// the carrier, owner or session the caller validated. The corresponding
// status, basis and evidence fields remain part of the guard.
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
	if d.Readiness != nil {
		readiness := make(map[string]contracts.Readiness, len(d.Readiness))
		for name, value := range d.Readiness {
			value.CheckedAt = ""
			readiness[name] = value
		}
		d.Readiness = readiness
	}
	body, err := json.Marshal(d)
	if err != nil {
		return nil
	}
	return body
}
