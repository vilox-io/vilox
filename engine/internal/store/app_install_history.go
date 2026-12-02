package store

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
)

const appInstallDeviceExpression = "CASE WHEN json_valid(body) THEN json_extract(body,'$.deviceId') END"
const managementInstallPredicate = "kind='app_operation' AND CASE WHEN json_valid(body) THEN json_extract(body,'$.action') END IN ('install','uninstall')"

// These indexes cover only durable installation changes, not the device's UI
// inputs. They remain projections of the authoritative documents in their
// transaction.
func (s *Store) installAppInstallHistoryIndexes(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `
CREATE INDEX IF NOT EXISTS docs_app_install_device ON docs(`+appInstallDeviceExpression+`,created,id) WHERE `+managementInstallPredicate+`;`)
	return err
}

type AppInstallHistoryRow struct {
	Kind, ID, Workspace, CreatedAt string
	Body                           json.RawMessage
}

// AppInstallHistory includes all workspaces so a later change cannot silently
// expose an older package receipt. Its caller controls which source details may
// be disclosed. The management half is filtered in SQLite before any payload is
// decoded; the native half is process-scoped memory input.
func (s *Store) AppInstallHistory(ctx context.Context, device string) ([]AppInstallHistoryRow, error) {
	if device == "" {
		return nil, errors.New("APP_INSTALL_HISTORY_DEVICE_REQUIRED")
	}
	rows, err := s.reader(ctx).QueryContext(ctx, `
SELECT kind,id,workspace,created,body FROM docs INDEXED BY docs_app_install_device WHERE `+managementInstallPredicate+` AND `+appInstallDeviceExpression+`=?
ORDER BY created,id`, device)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []AppInstallHistoryRow{}
	for rows.Next() {
		var value AppInstallHistoryRow
		if err := rows.Scan(&value.Kind, &value.ID, &value.Workspace, &value.CreatedAt, &value.Body); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, doc := range s.memoryDocuments(nil, "input", "") {
		fields := decodeInputMemory(doc.Body)
		if fields.DeviceID != device {
			continue
		}
		if fields.Operation != "install" && !(fields.Operation == "reset" && inputInstallMode(fields.Payload) == "reinstall") {
			continue
		}
		values = append(values, AppInstallHistoryRow{Kind: "input", ID: doc.ID, Workspace: doc.Workspace, CreatedAt: doc.Created, Body: doc.Body})
	}
	sort.Slice(values, func(i, j int) bool {
		if values[i].CreatedAt != values[j].CreatedAt {
			return values[i].CreatedAt < values[j].CreatedAt
		}
		return values[i].ID < values[j].ID
	})
	return values, nil
}

func inputInstallMode(payload json.RawMessage) string {
	var value struct {
		Mode string `json:"mode"`
	}
	if len(payload) == 0 {
		return ""
	}
	_ = json.Unmarshal(payload, &value)
	return value.Mode
}
