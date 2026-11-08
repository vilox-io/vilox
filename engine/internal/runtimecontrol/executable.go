package runtimecontrol

import (
	"context"
	"errors"
	"os"
	"path/filepath"
)

// The executable is a real file at one stable path, so macOS can retain its
// file-access consent across payload upgrades. Never use a symlink into a
// version directory: its resolved privacy identity would change on each install.
// The caller holds bootstrap; engine excludes replacement of a running Engine.
func (p Paths) publishExecutable(ctx context.Context, base string, size int64) (string, error) {
	lock, err := p.Lock(ctx, "engine", false)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	if err = ctx.Err(); err != nil {
		return "", err
	}
	destination := filepath.Join(p.Root, "Vilox Engine")
	if info, e := os.Lstat(destination); e == nil {
		if !info.Mode().IsRegular() {
			return "", errors.New("RUNTIME_EXECUTABLE_TYPE_INVALID")
		}
	} else if !os.IsNotExist(e) {
		return "", e
	}
	source, err := os.OpenRoot(base)
	if err != nil {
		return "", err
	}
	defer source.Close()
	staging, err := os.MkdirTemp(p.Root, ".engine-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(staging)
	staged := filepath.Join(staging, "Vilox Engine")
	if err = copyRuntimeFile(source, "bin/vilox-engine", staged, size); err != nil {
		return "", err
	}
	if err = preserveSigningIdentity(ctx, []string{staged}, destination); err != nil {
		return "", err
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	if err = os.Rename(staged, destination); err != nil {
		return "", err
	}
	directory, err := os.Open(p.Root)
	if err != nil {
		return "", err
	}
	return destination, errors.Join(directory.Sync(), directory.Close())
}
