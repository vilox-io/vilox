package store

import (
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
)

const StateFormat = "vilox-execution-sessions-v2"

var ErrUnsupportedStateFormat = errors.New("UNSUPPORTED_STATE_FORMAT")

func sqliteURI(path string, query url.Values) string {
	return (&url.URL{Scheme: "file", Path: path, RawQuery: query.Encode()}).String()
}

func syncStateDirectory(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	syncError := file.Sync()
	return errors.Join(syncError, file.Close())
}

// Probe a pre-existing root without opening a writer or changing its schema,
// journal settings or objects. There is one final storage format, no implicit
// migration and no legacy file reader/deleter.
func existingStateFormat(root string) (bool, error) {
	path := filepath.Join(root, "state.sqlite")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		if _, err := os.Lstat(filepath.Join(root, "objects")); err == nil || !os.IsNotExist(err) {
			return false, ErrUnsupportedStateFormat
		}
		return false, nil
	} else if err != nil {
		return false, err
	}
	db, err := sql.Open("sqlite", sqliteURI(path, url.Values{"mode": {"ro"}, "_pragma": {"query_only(ON)"}}))
	if err != nil {
		return false, ErrUnsupportedStateFormat
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var format string
	if db.QueryRow("SELECT format FROM state_format WHERE id=1").Scan(&format) != nil || format != StateFormat {
		return false, ErrUnsupportedStateFormat
	}
	return true, nil
}
