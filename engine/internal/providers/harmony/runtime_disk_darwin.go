//go:build darwin

package harmony

import (
	"dev.vilox/engine/internal/providers"
	"errors"
	"os"
	"syscall"
)

func runtimeDiskIdentity(info os.FileInfo) (providers.RuntimeDiskIdentity, error) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return providers.RuntimeDiskIdentity{}, errors.New("HARMONY_VM_DISK_IDENTITY_UNCONFIRMED")
	}
	id := providers.RuntimeDiskIdentity{Device: int64(stat.Dev), Inode: stat.Ino, Generation: stat.Gen, BirthSeconds: stat.Birthtimespec.Sec, BirthNanoseconds: stat.Birthtimespec.Nsec}
	if !id.Valid() {
		return id, errors.New("HARMONY_VM_DISK_IDENTITY_UNCONFIRMED")
	}
	return id, nil
}
