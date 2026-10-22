//go:build !darwin

package harmony

import (
	"dev.vilox/engine/internal/providers"
	"errors"
	"os"
)

func runtimeDiskIdentity(os.FileInfo) (providers.RuntimeDiskIdentity, error) {
	return providers.RuntimeDiskIdentity{}, errors.New("HARMONY_VM_DURABLE_SOURCE_UNSUPPORTED")
}
