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
		return nativeProcessIdentity{}, errors.New("ANDROID_NATIVE_PROCESS_BINDING_UNCONFIRMED")
	}
	process := nativeProcessIdentity{PreparationID: r.PreparationID, DeviceID: r.DeviceID,
		PlatformIdentityRef: r.BaseDevice.PlatformIdentityRef, BootIdentity: boot,
		UserID: user, PID: pid, Endpoint: endpoint}
	verified := *transport
	verified.boot = boot
	if err := p.verifyNativeReadScope(ctx, r, &verified); err != nil {
		return process, err
	}
	inventory, err := nativeProcessInventory(ctx, &verified)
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
		return process, errors.New("ANDROID_NATIVE_PROCESS_IDENTITY_UNCONFIRMED")
	}
	raw, err := verified.shell(ctx, []string{"cat", "/proc/" + pid + "/stat"})
	if err != nil {
		return process, err
	}
	process.StartTicks, err = sourceProcessBirth(raw, pid)
	if err != nil {
		return process, err
	}
	return process, nil
}

func (p *Provider) verifyNativeProcess(ctx context.Context, r contracts.PreparationRecord, transport *lifecycleTransport, process nativeProcessIdentity) error {
	if process.DeviceID != r.DeviceID || process.PlatformIdentityRef != transport.identity ||
		process.BootIdentity != providers.BindingString(r, "androidNativeBootIdentity") || !bootUUID.MatchString(process.BootIdentity) ||
		process.UserID != providers.BindingString(r, "androidUserId") || !canonicalDecimal(process.PID, 32, true) || !canonicalDecimal(process.StartTicks, 64, true) {
		return errors.New("ANDROID_NATIVE_PROCESS_BINDING_UNCONFIRMED")
	}
	verified := *transport
	verified.boot = process.BootIdentity
	if err := p.verifyNativeReadScope(ctx, r, &verified); err != nil {
		return err
	}
	return readNativeProcessBirth(ctx, &verified, process)
}

func readNativeProcessBirth(ctx context.Context, verified *lifecycleTransport, process nativeProcessIdentity) error {
	raw, err := verified.shell(ctx, []string{"cat", "/proc/" + process.PID + "/stat"})
	if err != nil {
		return err
	}
	birth, err := sourceProcessBirth(raw, process.PID)
	if err != nil || birth != process.StartTicks {
		return errors.New("ANDROID_NATIVE_PROCESS_IDENTITY_CHANGED_OR_UNCONFIRMED")
	}
	return nil
}
