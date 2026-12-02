package store

import (
	"context"
	"database/sql"
	"encoding/json"

	"dev.vilox/engine/internal/contracts"
)

// Runtime state belongs to one Engine process. Test cases and explicit user
// configuration keep their documents; everything a run, session, capture or
// preparation produced is removed before the next process starts serving.
const startupKeepPredicate = `kind IN (
 'definition','workspace','principal','store_identity','network_ca','device','device_alias','app_source',
 'case_draft','case_version','model_settings','coverage_head','coverage_revision'
) OR (kind='network_rule_revision' AND length(id)=38)`

var startupRuntimeTables = []string{
	"events",
	"requests",
	"evidence_index",
	"evidence_objects",
	"evidence_object_refs",
	"evidence_workspace_objects",
	"evidence_workspace_usage",
	"evidence_reference_revision",
	"network_index",
	"input_generation",
}

// ResetRuntimeState removes every document and index row that belongs to a
// previous Engine process. Device rows keep their stable identity and alias,
// but their live presence, control and ownership fields are cleared for
// discovery to republish.
func (s *Store) ResetRuntimeState(ctx context.Context) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	devices, err := resetDeviceDocuments(ctx, tx)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM docs WHERE NOT (`+startupKeepPredicate+`)`); err != nil {
		return err
	}
	for _, table := range startupRuntimeTables {
		if _, err = tx.ExecContext(ctx, `DELETE FROM `+table); err != nil {
			return err
		}
	}
	now := Now()
	for _, device := range devices {
		device = resetDeviceRuntime(device, now)
		body, err := json.Marshal(device)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "UPDATE docs SET body=?,revision=revision+1 WHERE kind='device' AND id=?", body, device.DeviceID); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.closureMu.Lock()
	s.closures = map[string]closureRow{}
	s.closureMu.Unlock()
	s.notify()
	return nil
}

func resetDeviceDocuments(ctx context.Context, tx *sql.Tx) ([]contracts.Device, error) {
	rows, err := tx.QueryContext(ctx, "SELECT id,body FROM docs WHERE kind='device'")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	devices := []contracts.Device{}
	for rows.Next() {
		var id string
		var body []byte
		if err = rows.Scan(&id, &body); err != nil {
			return nil, err
		}
		var device contracts.Device
		if err = json.Unmarshal(body, &device); err != nil {
			return nil, err
		}
		device.DeviceID = id
		devices = append(devices, device)
	}
	return devices, rows.Err()
}

func resetDeviceRuntime(device contracts.Device, now string) contracts.Device {
	if device.Epoch == "" {
		device.Epoch = "1"
	}
	device.Fenced = false
	device.HoldID = ""
	device.ConnectionGeneration = ""
	device.ActiveInputID = ""
	device.DebugTarget = ""
	device.PreparationID = ""
	device.SessionID = ""
	device.NativeSequence = 0
	device.IosAgentControl = contracts.IOSAgentControlBinding{}
	device.Readiness = map[string]contracts.Readiness{}
	device.Capabilities = map[string]contracts.Capability{}
	device.Presence = contracts.DevicePresence{Status: "absent", CheckedAt: now, Basis: "engine restarted; live discovery repopulates presence", Carriers: []contracts.DeviceCarrier{}}
	device.Control = contracts.DeviceControl{Status: "disconnected", CheckedAt: now, Basis: "engine restarted; explicit preparation required"}
	return device
}
