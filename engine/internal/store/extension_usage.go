package store

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
)

type ExtensionPackageUse struct {
	WorkspaceID string
	ResourceID  string
	Kind        string
	Status      string
}

// ExtensionPackageUses observes only the explicitly supplied state root. An
// orphaned process may outlive its Engine's package flock, so only its owning
// resource's durable closed receipt with a retirement proof releases this guard.
// This path must never open the Store writer, install indexes or run recovery.
func ExtensionPackageUses(ctx context.Context, root, pluginID, version string) (uses []ExtensionPackageUse, err error) {
	uses = []ExtensionPackageUse{}
	path := filepath.Join(root, "state.sqlite")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return uses, nil
	} else if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", sqliteURI(path, url.Values{"mode": {"ro"}, "_pragma": {"query_only(ON)", "busy_timeout(5000)"}}))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	defer func() { err = errors.Join(err, db.Close()) }()
	var format string
	if err := db.QueryRowContext(ctx, "SELECT format FROM state_format WHERE id=1").Scan(&format); err != nil {
		return nil, err
	}
	if format != StateFormat {
		return nil, ErrUnsupportedStateFormat
	}
	rows, err := db.QueryContext(ctx, `SELECT workspace,id,COALESCE(json_extract(body,'$.kind'),''),COALESCE(json_extract(body,'$.status'),'')
 FROM docs WHERE kind='closure' AND json_extract(body,'$.metadata.pluginId')=?
 AND json_extract(body,'$.metadata.pluginVersion')=?
 AND NOT(COALESCE(json_extract(body,'$.status'),'')='closed'
  AND typeof(json_extract(body,'$.proofRef'))='text' AND COALESCE(json_extract(body,'$.proofRef'),'')!='')
 ORDER BY workspace,id`, pluginID, version)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var use ExtensionPackageUse
		if err := rows.Scan(&use.WorkspaceID, &use.ResourceID, &use.Kind, &use.Status); err != nil {
			return nil, err
		}
		uses = append(uses, use)
	}
	return uses, rows.Err()
}
