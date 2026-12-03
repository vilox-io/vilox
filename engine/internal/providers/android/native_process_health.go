package android

import (
	"context"
	"errors"
	"strconv"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

type nativeProcessIdentity struct {
	PreparationID, DeviceID, PlatformIdentityRef, BootIdentity string
	UserID, UID, PID, StartTicks, SessionID, Endpoint          string
}

func (p *Provider) nativeProcessIdentity(ctx context.Context, r contracts.PreparationRecord, transport *lifecycleTransport, pid, endpoint string) (nativeProcessIdentity, error) {
	boot, user := providers.BindingString(r, "androidNativeBootIdentity"), providers.BindingString(r, "androidUserId")
	if !bootUUID.MatchString(boot) || !canonicalDecimal(user, 32, false) || !canonicalDecimal(pid, 32, true) {
		return nativeProcessIdentity{}, errors.New("invalid Android native process binding")
	}
	process := nativeProcessIdentity{PreparationID: r.PreparationID, DeviceID: r.DeviceID,
		PlatformIdentityRef: r.BaseDevice.PlatformIdentityRef, BootIdentity: boot,
		UserID: user, PID: pid, Endpoint: endpoint}
	inventory, err := nativeProcessInventory(ctx, transport)
	if err != nil {
		return process, err
	}
	userID, _ := strconv.ParseUint(user, 10, 32)
	for _, item := range inventory {
		uid, _ := strconv.ParseUint(item.uid, 10, 32)
		if item.pid == pid && item.name == "dev.vilox.mobile" && uid/100000 == userID {
			process.UID = item.uid
		}
	}
	if process.UID == "" {
		return process, errors.New("Android native process identity not found")
	}
	raw, err := transport.shell(ctx, []string{"cat", "/proc/" + pid + "/stat"})
	if err != nil {
		return process, err
	}
	process.StartTicks, err = sourceProcessBirth(raw, pid)
	if err != nil {
		return process, err
	}
	return process, nil
}
