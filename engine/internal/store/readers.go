package store

import (
	"database/sql"
	"errors"
	"net/url"
	"path/filepath"
)

func (s *Store) openReaders() error {
	db, err := sql.Open("sqlite", sqliteURI(filepath.Join(s.Root, StateFile), url.Values{"mode": {"ro"}, "_pragma": {"query_only(ON)", "busy_timeout(5000)"}}))
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)
	s.readDB = db
	return nil
}

func (s *Store) closeDatabases() error {
	var readerError error
	if s.readDB != nil {
		readerError = s.readDB.Close()
	}
	return errors.Join(readerError, s.DB.Close())
}
