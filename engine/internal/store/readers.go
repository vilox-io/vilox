package store

import (
	"database/sql"
	"errors"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
)

func verifyWriterSettings(db *sql.DB) error {
	var journal string
	if err := db.QueryRow("PRAGMA journal_mode").Scan(&journal); err != nil || journal != "wal" {
		return errors.New("SQLITE_WAL_REQUIRED")
	}
	for pragma, wanted := range map[string]int{"synchronous": 2, "fullfsync": 1, "foreign_keys": 1, "secure_delete": 0, "wal_autocheckpoint": 0} {
		var actual int
		if err := db.QueryRow("PRAGMA " + pragma).Scan(&actual); err != nil || actual != wanted {
			return errors.New("SQLITE_DURABILITY_SETTING_UNAVAILABLE:" + pragma)
		}
	}
	return nil
}

func (s *Store) openReaders() error {
	var version string
	if err := s.DB.QueryRow("SELECT sqlite_version()").Scan(&version); err != nil {
		return err
	}
	parts := strings.Split(version, ".")
	if len(parts) != 3 {
		return errors.New("SQLITE_WAL_RUNTIME_UNSUPPORTED")
	}
	numbers := [3]int{}
	for i, part := range parts {
		value, err := strconv.Atoi(part)
		if err != nil || value < 0 {
			return errors.New("SQLITE_WAL_RUNTIME_UNSUPPORTED")
		}
		numbers[i] = value
	}
	// WAL-reset fix: 3.51.3+, with documented 3.50.7/3.44.6 backports.
	fixed := numbers[0] > 3 || numbers[0] == 3 && (numbers[1] > 51 || numbers[1] == 51 && numbers[2] >= 3 || numbers[1] == 50 && numbers[2] >= 7 || numbers[1] == 44 && numbers[2] >= 6)
	if !fixed {
		return errors.New("SQLITE_WAL_RUNTIME_UNSUPPORTED")
	}
	db, err := sql.Open("sqlite", sqliteURI(filepath.Join(s.Root, "state.sqlite"), url.Values{"mode": {"ro"}, "_pragma": {"query_only(ON)", "busy_timeout(5000)"}}))
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)
	var readOnly int
	if err = db.QueryRow("PRAGMA query_only").Scan(&readOnly); err != nil || readOnly != 1 {
		db.Close()
		return errors.New("SQLITE_READ_ONLY_REQUIRED")
	}
	s.readDB = db
	return nil
}

func (s *Store) closeDatabases() error {
	var checkpointError, readerError error
	if s.checkpointDB != nil {
		checkpointError = s.checkpointDB.Close()
	}
	if s.readDB != nil {
		readerError = s.readDB.Close()
	}
	return errors.Join(checkpointError, readerError, s.DB.Close())
}
