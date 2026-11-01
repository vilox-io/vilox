package providers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"dev.vilox/engine/internal/devicestream"
)

// DeviceStreamOwnerObserver reuses the runtime's public process identity reads.
// It never signals a process, probes a port, or owns a second process registry.
type DeviceStreamOwnerObserver struct{}

func (DeviceStreamOwnerObserver) Current(ctx context.Context) (devicestream.HostOwner, error) {
	if err := ctx.Err(); err != nil {
		return devicestream.HostOwner{}, err
	}
	boot, err := ReadHostRuntimeBoot()
	if err != nil {
		return devicestream.HostOwner{}, err
	}
	p, exists, err := ReadRuntimeProcess(os.Getpid())
	if err != nil || !exists {
		return devicestream.HostOwner{}, errors.Join(err, errors.New("DEVICE_STREAM_HOST_OWNER_UNCONFIRMED"))
	}
	return devicestream.HostOwner{HostBoot: boot, PID: p.PID, UID: p.UID, StartSeconds: p.Seconds, StartMicros: p.Microseconds, Executable: p.Executable}, nil
}

func (DeviceStreamOwnerObserver) ConfirmRetired(ctx context.Context, owner devicestream.HostOwner) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if owner.HostBoot == "" || owner.PID <= 1 || owner.UID < 0 || owner.StartSeconds == 0 || owner.StartMicros >= 1000000 || !filepath.IsAbs(owner.Executable) {
		return "", errors.New("DEVICE_STREAM_HOST_OWNER_INVALID")
	}
	boot, err := ReadHostRuntimeBoot()
	if err != nil {
		return "", err
	}
	if boot == owner.HostBoot {
		actual, exists, err := ReadRuntimeProcess(owner.PID)
		if err != nil {
			return "", err
		}
		// exec replaces the executable without retiring the process or its open
		// resources. Keep that path for audit; only process birth identifies its owner.
		if exists && actual.PID == owner.PID && actual.UID == owner.UID && actual.Seconds == owner.StartSeconds && actual.Microseconds == owner.StartMicros {
			return "", errors.New("DEVICE_STREAM_HOST_OWNER_STILL_ALIVE")
		}
	}
	b, _ := json.Marshal(owner)
	h := sha256.Sum256(b)
	return "host-process-retired:" + hex.EncodeToString(h[:]), nil
}
