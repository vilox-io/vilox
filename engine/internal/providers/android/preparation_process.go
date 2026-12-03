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
	if err != nil {
		return "", err
	}
	user := strings.TrimSpace(string(out))
	n, parseErr := strconv.ParseUint(user, 10, 32)
	if parseErr != nil || strconv.FormatUint(n, 10) != user {
		return "", errors.New("invalid Android current user")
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
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(out)) != "" {
		return errors.New("am force-stop returned output")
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
	if resource.Kind != "android_native_process" {
		return "", errors.New("PREPARATION_RESOURCE_CARRIER_UNSUPPORTED")
	}
	proof, err := p.closeOwnedNativeProcess(ctx, r, carrier)
	if err != nil {
		return proof, err
	}
	return proof, p.endSessionIME(ctx, carrier)
}
