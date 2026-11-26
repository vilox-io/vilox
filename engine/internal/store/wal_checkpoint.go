package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"path/filepath"
	"time"
)

func (s *Store) openWALCheckpointer() error {
	path := filepath.Join(s.Root, "state.sqlite")
	db, err := sql.Open("sqlite", sqliteURI(path, url.Values{
		"mode":    {"rw"},
		"_pragma": {"synchronous(FULL)", "fullfsync(ON)"},
	}))
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		return errors.Join(fmt.Errorf("open WAL checkpoint connection: %w", err), db.Close())
	}
	s.checkpointDB = db
	return nil
}

// MaintainWAL backfills through a dedicated connection. A passive checkpoint
// leaves concurrent readers and writers running, even when a reader pins an
// older WAL snapshot. Commits still synchronize the WAL before acknowledging.
// The Engine cancels and joins this loop before closing the Store.
func (s *Store) MaintainWAL(ctx context.Context) {
	const interval = time.Second
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		start := time.Now()
		var busy, frames, backfilled int
		err := s.checkpointDB.QueryRowContext(ctx, "PRAGMA main.wal_checkpoint(PASSIVE)").Scan(&busy, &frames, &backfilled)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			slog.Warn("State WAL checkpoint failed", "error", err)
		} else if elapsed := time.Since(start); elapsed >= interval {
			slog.Info("State WAL checkpoint completed", "elapsedMs", elapsed.Milliseconds(), "frames", frames, "backfilled", backfilled, "busy", busy != 0)
		}
	}
}
