package store

import (
	"context"
	"encoding/json"
	"errors"
)

const appInstallDeviceExpression = "CASE WHEN json_valid(body) THEN json_extract(body,'$.deviceId') END"
const managementInstallPredicate = "kind='app_operation' AND CASE WHEN json_valid(body) THEN json_extract(body,'$.action') END IN ('install','uninstall')"
const nativeInstallPredicate = "kind='input' AND (CASE WHEN json_valid(body) THEN json_extract(body,'$.operation') END='install' OR (CASE WHEN json_valid(body) THEN json_extract(body,'$.operation') END='reset' AND CASE WHEN json_valid(body) THEN json_extract(body,'$.payload.mode') END='reinstall'))"

// These indexes cover only installation changes, not the device's UI inputs.
// They remain projections of the authoritative documents in their transaction.
func (s *Store) installAppInstallHistoryIndexes(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `
CREATE INDEX IF NOT EXISTS docs_app_install_device ON docs(`+appInstallDeviceExpression+`,created,id) WHERE `+managementInstallPredicate+`;
CREATE INDEX IF NOT EXISTS docs_native_install_device ON docs(`+appInstallDeviceExpression+`,created,id) WHERE `+nativeInstallPredicate+`;`)
	return err
}

type AppInstallHistoryRow struct {
	Kind, ID, Workspace, CreatedAt string
	Body                           json.RawMessage
}

// AppInstallHistory includes all workspaces so a later change cannot silently
// expose an older package receipt. Its caller controls which source details may
// be disclosed. Filtering happens in SQLite before any payload is decoded.
func (s *Store) AppInstallHistory(ctx context.Context, device string) ([]AppInstallHistoryRow, error) {
	if device == "" {
		return nil, errors.New("APP_INSTALL_HISTORY_DEVICE_REQUIRED")
	}
	rows, err := s.reader(ctx).QueryContext(ctx, `
SELECT kind,id,workspace,created,body FROM docs INDEXED BY docs_app_install_device WHERE `+managementInstallPredicate+` AND `+appInstallDeviceExpression+`=?
UNION ALL
SELECT kind,id,workspace,created,body FROM docs INDEXED BY docs_native_install_device WHERE `+nativeInstallPredicate+` AND `+appInstallDeviceExpression+`=?
ORDER BY created,id`, device, device)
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
	return values, rows.Err()
}
