// Package hoststorage identifies capacity failures on the host running Vilox.
package hoststorage

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// Available reports bytes available to the current user. The state or runs
// directory may not exist yet on first launch.
func Available(path string) (int64, error) {
	dir, err := filepath.Abs(path)
	if err != nil {
		return 0, err
	}
	for {
		var stat unix.Statfs_t
		err := unix.Statfs(dir, &stat)
		if err == nil {
			return int64(stat.Bavail) * int64(stat.Bsize), nil
		}
		parent := filepath.Dir(dir)
		if !errors.Is(err, fs.ErrNotExist) || dir == parent {
			return 0, &fs.PathError{Op: "statfs", Path: dir, Err: err}
		}
		dir = parent
	}
}

// Failure returns nil for errors unrelated to host disk capacity.
func Failure(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, unix.ENOSPC):
		return fmt.Errorf("RUN_DISK_FULL: free space on the host volume holding the run archive: %w", err)
	case errors.Is(err, unix.EDQUOT):
		return fmt.Errorf("RUN_DISK_QUOTA_EXCEEDED: check the host quota for the run archive: %w", err)
	}
	return nil
}
