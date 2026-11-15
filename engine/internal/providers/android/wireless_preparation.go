package android

import (
	"context"
	"errors"
	"strconv"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

// Planning inherits the prepared owner. A lost USB channel cannot be required
// to confirm that owner's user; the new carrier and native hello prove it
// during the existing wireless steps, before any ready binding is published.
func frozenWirelessIdentity(r contracts.PreparationRecord) (string, string, error) {
	d := r.BaseDevice
	source := providers.Parameter(r, "sourcePreparationId")
	// Claim transfers preparation ownership and records its source dependency;
	// it retains the original executor's session, hardware, user and boot.
	sourceOwner := source != "" && d.PreparationID == source
	claimedOwner := source != "" && d.PreparationID == r.PreparationID &&
		len(r.Dependencies) == 1 && r.Dependencies[0] == source
	if d.DeviceID != r.DeviceID || d.Platform != "android" || !sourceOwner && !claimedOwner || d.SessionID == "" ||
		providers.BindingString(r, "sessionId") != d.SessionID ||
		providers.BindingString(r, "platformIdentityRef") != d.PlatformIdentityRef {
		return "", "", errors.New("ANDROID_PREPARATION_CARRIER_BINDING_REQUIRED")
	}
	user := providers.BindingString(r, "androidUserId")
	number, err := strconv.ParseUint(user, 10, 32)
	if err != nil || strconv.FormatUint(number, 10) != user {
		return "", "", errors.New("ANDROID_PREPARATION_USER_BINDING_REQUIRED")
	}
	boot := providers.BindingString(r, "androidNativeBootIdentity")
	if !bootUUID.MatchString(boot) || d.BootIdentity != "" && d.BootIdentity != boot {
		return "", "", errors.New("ANDROID_LIFECYCLE_BOOT_CHANGED_OR_UNCONFIRMED")
	}
	if _, err := nativeServiceURL(providers.BindingString(r, "endpoint")); err != nil {
		return "", "", err
	}
	return user, boot, nil
}

func (p *Provider) verifiedWirelessTransport(ctx context.Context, r contracts.PreparationRecord) (*lifecycleTransport, error) {
	_, boot, err := frozenWirelessIdentity(r)
	if err != nil {
		return nil, err
	}
	// The connect step must have published this exact requested address. A
	// healthy USB alias cannot stand in for the selected wireless transport.
	if _, err := p.preparationTransport(r); err != nil {
		return nil, err
	}
	carrier := r.BaseDevice
	carrier.DebugTarget = providers.Parameter(r, "address")
	transport, err := p.pinTransport(ctx, carrier, boot)
	if err != nil {
		return nil, err
	}
	if err := p.verifyWirelessTransport(ctx, r, transport); err != nil {
		return nil, err
	}
	return transport, nil
}

func (p *Provider) verifyWirelessTransport(ctx context.Context, r contracts.PreparationRecord, transport *lifecycleTransport) error {
	if transport.target != providers.Parameter(r, "address") {
		return errors.New("ANDROID_REQUESTED_WIRELESS_CARRIER_NOT_VERIFIED")
	}
	user, err := p.currentUser(ctx, transport)
	if err != nil || user != providers.BindingString(r, "androidUserId") {
		return errors.New("ANDROID_PREPARATION_USER_CHANGED_OR_UNCONFIRMED")
	}
	return transport.verify(ctx)
}
