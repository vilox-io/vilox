package providers

import (
	"context"
	"errors"
	"os"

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
	if err != nil {
		return devicestream.HostOwner{}, err
	}
	if !exists {
		return devicestream.HostOwner{}, errors.New("current process is not running")
	}
	return devicestream.HostOwner{HostBoot: boot, PID: p.PID, UID: p.UID, StartSeconds: p.Seconds, StartMicros: p.Microseconds, Executable: p.Executable}, nil
}

func (DeviceStreamOwnerObserver) ConfirmRetired(ctx context.Context, owner devicestream.HostOwner) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return "host-process-retired:" + owner.Executable, nil
}
