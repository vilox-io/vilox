package store

import (
	"bytes"
	"encoding/json"

	"dev.vilox/engine/internal/contracts"
)

// DeviceBindingGuard protects the execution binding independently of
// presence and control observations.
func DeviceBindingGuard(observed contracts.Device) Doc {
	return deviceGuard(observed, bindingFacts)
}

// DeviceObservationGuard also protects presence and control, while allowing
// a newer observation of the same facts.
func DeviceObservationGuard(observed contracts.Device) Doc {
	return deviceGuard(observed, deviceFacts)
}

func deviceGuard(observed contracts.Device, facts func(contracts.Device) []byte) Doc {
	want := facts(observed)
	return Doc{Kind: "device", ID: observed.DeviceID, ReadOnly: true, Check: func(raw json.RawMessage) error {
		var current contracts.Device
		if err := contracts.DecodeJSON(raw, &current); err != nil {
			return err
		}
		if !bytes.Equal(want, facts(current)) {
			return ErrConflict
		}
		return nil
	}}
}

func bindingFacts(d contracts.Device) []byte {
	d.Presence, d.Control = contracts.DevicePresence{}, contracts.DeviceControl{}
	if _, ok := d.Readiness["debug"]; ok {
		readiness := make(map[string]contracts.Readiness, len(d.Readiness))
		for name, value := range d.Readiness {
			if name != "debug" {
				readiness[name] = value
			}
		}
		d.Readiness = readiness
	}
	return deviceFacts(d)
}

func deviceFacts(d contracts.Device) []byte {
	d.Presence.CheckedAt, d.Control.CheckedAt = "", ""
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
