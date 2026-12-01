package android

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func (p *Provider) currentUser(ctx context.Context, transport *lifecycleTransport) (string, error) {
	out, err := transport.shell(ctx, []string{"am", "get-current-user"})
	user := strings.TrimSpace(string(out))
	n, parseErr := strconv.ParseUint(user, 10, 32)
	if err != nil || parseErr != nil || strconv.FormatUint(n, 10) != user {
		return "", errors.New("ANDROID_CURRENT_USER_UNCONFIRMED")
	}
	return user, nil
}

func (p *Provider) verifyProcessCarrier(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device) (*lifecycleTransport, error) {
	if carrier.PlatformIdentityRef != r.BaseDevice.PlatformIdentityRef || carrier.Platform != "android" || carrier.Kind != r.BaseDevice.Kind {
		return nil, errors.New("PREPARATION_CARRIER_IDENTITY_MISMATCH")
	}
	return p.cleanupPreparationTransport(ctx, r)
}

func (p *Provider) forceStopOwnedMobile(ctx context.Context, r contracts.PreparationRecord, transport *lifecycleTransport) error {
	user := providers.BindingString(r, "androidUserId")
	if !canonicalDecimal(user, 32, false) {
		return errors.New("ANDROID_PREPARATION_USER_BINDING_REQUIRED")
	}
	out, err := transport.shell(ctx, []string{"am", "force-stop", "--user", user, "dev.vilox.mobile"})
	if err != nil || strings.TrimSpace(string(out)) != "" {
		return errors.New("ANDROID_OWNED_MOBILE_STOP_UNCONFIRMED")
	}
	return p.verifyMobileProcessAbsent(ctx, transport, user)
}

// The executor runs under the prepared Android user; other users keep their
// own process. A remaining process means the stop did not take effect.
func (p *Provider) verifyMobileProcessAbsent(ctx context.Context, transport *lifecycleTransport, user string) error {
	userID, err := strconv.ParseUint(user, 10, 32)
	if err != nil {
		return errors.New("ANDROID_PREPARATION_USER_BINDING_REQUIRED")
	}
	processes, err := nativeProcessInventory(ctx, transport)
	if err != nil {
		return err
	}
	for _, process := range processes {
		uid, _ := strconv.ParseUint(process.uid, 10, 32)
		if uid/100000 == userID && (process.name == "dev.vilox.mobile" || strings.HasPrefix(process.name, "dev.vilox.mobile:")) {
			return errors.New("ANDROID_OWNED_MOBILE_PROCESS_STILL_PRESENT")
		}
	}
	return nil
}

func (p *Provider) closeOwnedNativeProcess(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device) (string, error) {
	transport, err := p.verifyProcessCarrier(ctx, r, carrier)
	if err != nil {
		return "", err
	}
	if err = p.forceStopOwnedMobile(ctx, r, transport); err != nil {
		return "", err
	}
	return "owned-android-mobile-process-closed:" + r.PreparationID, nil
}

func (p *Provider) ClosePreparationResourceVia(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, carrier contracts.Device) (string, error) {
	if resource.OwnerID != r.PreparationID || resource.DeviceID != r.DeviceID {
		return "", errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
	}
	if resource.Kind != "android_native_process" {
		return "", errors.New("PREPARATION_RESOURCE_CARRIER_UNSUPPORTED")
	}
	return p.closeOwnedNativeProcess(ctx, r, carrier)
}
