package android

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func (p *Provider) NetworkCaptureSourceIdentity(r contracts.PreparationRecord) (providers.NativeCaptureSourceIdentity, error) {
	var process nativeProcessIdentity
	raw, err := json.Marshal(r.BindingProof["androidNativeProcess"])
	if err != nil || contracts.DecodeJSON(raw, &process) != nil ||
		r.BaseDevice.Platform != "android" || process.PreparationID != r.PreparationID || process.PreparationID != providers.BindingString(r, "configurationPreparationId") ||
		process.DeviceID != r.DeviceID || process.PlatformIdentityRef != r.BaseDevice.PlatformIdentityRef ||
		process.BootIdentity != providers.BindingString(r, "androidNativeBootIdentity") || !bootUUID.MatchString(process.BootIdentity) ||
		process.UserID != providers.BindingString(r, "androidUserId") || !canonicalDecimal(process.UserID, 32, false) ||
		!canonicalDecimal(process.PID, 32, true) || !canonicalDecimal(process.UID, 32, true) || !canonicalDecimal(process.StartTicks, 64, true) ||
		process.Endpoint != providers.BindingString(r, "endpoint") || !hashSHA256.MatchString(providers.Parameter(r, "artifactHash")) || !hashSHA256.MatchString(providers.Parameter(r, "artifactSignerSha256")) {
		return providers.NativeCaptureSourceIdentity{}, errors.New("ANDROID_CAPTURE_SOURCE_IDENTITY_UNCONFIRMED")
	}
	uid, _ := strconv.ParseUint(process.UID, 10, 32)
	user, _ := strconv.ParseUint(process.UserID, 10, 32)
	if _, err := nativeServiceURL(process.Endpoint); err != nil || uid/100000 != user {
		return providers.NativeCaptureSourceIdentity{}, errors.New("ANDROID_CAPTURE_SOURCE_IDENTITY_UNCONFIRMED")
	}
	return providers.NativeCaptureSourceIdentity{PreparationID: r.PreparationID, DeviceID: r.DeviceID, Platform: "android", RuntimeKind: r.BaseDevice.Kind, Hardware: process.PlatformIdentityRef, Boot: process.BootIdentity, UserID: process.UserID, UID: process.UID, PID: process.PID, StartTicks: process.StartTicks, Endpoint: process.Endpoint, ArtifactHash: providers.Parameter(r, "artifactHash"), SignerHash: providers.Parameter(r, "artifactSignerSha256")}, nil
}

func (p *Provider) VerifyNetworkCaptureSource(ctx context.Context, d contracts.Device, carrier, source contracts.PreparationRecord) (providers.NativeCaptureSourceIdentity, error) {
	identity, err := p.NetworkCaptureSourceIdentity(source)
	if err != nil {
		return identity, err
	}
	if d.DeviceID != identity.DeviceID || d.Platform != "android" || d.Kind != identity.RuntimeKind ||
		d.PlatformIdentityRef != identity.Hardware || d.BootIdentity != identity.Boot ||
		carrier.PreparationID != d.PreparationID || carrier.DeviceID != d.DeviceID ||
		carrier.BaseDevice.PlatformIdentityRef != identity.Hardware ||
		providers.BindingString(carrier, "configurationPreparationId") != identity.PreparationID ||
		providers.BindingString(carrier, "androidUserId") != identity.UserID {
		return identity, errors.New("ANDROID_CAPTURE_SOURCE_CARRIER_CHANGED")
	}
	transport, err := p.verifiedPreparationTransportForBoot(ctx, carrier, identity.Boot)
	if err != nil {
		return identity, err
	}
	process := nativeProcessIdentity{PreparationID: identity.PreparationID, DeviceID: identity.DeviceID, PlatformIdentityRef: identity.Hardware, BootIdentity: identity.Boot, UserID: identity.UserID, UID: identity.UID, PID: identity.PID, StartTicks: identity.StartTicks, Endpoint: identity.Endpoint}
	if err = readNativeProcessBirth(ctx, transport, process); err != nil {
		return identity, err
	}
	agent, err := p.Registry.Get(d)
	if err != nil {
		return identity, err
	}
	if agent.ConfigurationPreparationID != source.PreparationID {
		return identity, errors.New("ANDROID_CAPTURE_SOURCE_CARRIER_CHANGED")
	}
	var hello contracts.NativeHello
	if err = agent.Call(ctx, "hello", map[string]any{"deviceId": d.DeviceID}, &hello); err != nil {
		return identity, err
	}
	if providers.ValidateHello(hello, d) != nil || hello.Session.SessionID != d.SessionID {
		return identity, providers.ErrNativeControlIdentityChanged
	}
	return identity, nil
}
