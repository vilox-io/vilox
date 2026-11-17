package ios

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

var _ providers.NetworkCaptureSourceProvider = (*Provider)(nil)

// The PacketTunnel source is the installed delivery plus its actual persistent
// configuration epoch. Runner boot/session fields describe control only.
func (p *Provider) NetworkCaptureSourceIdentity(r contracts.PreparationRecord) (providers.NativeCaptureSourceIdentity, error) {
	var source contracts.IOSPacketTunnelSourceIdentity
	raw, err := json.Marshal(r.BindingProof["iosPacketTunnelSourceIdentity"])
	if err != nil || contracts.DecodeJSON(raw, &source) != nil || contracts.Validate("IOSPacketTunnelSourceIdentity", source) != nil ||
		r.BaseDevice.Platform != "ios" || r.BaseDevice.Kind != "physical" || r.DeviceID != r.BaseDevice.DeviceID ||
		providers.BindingString(r, "configurationPreparationId") != r.PreparationID {
		return providers.NativeCaptureSourceIdentity{}, errors.New("IOS_PACKET_CAPTURE_SOURCE_IDENTITY_UNCONFIRMED")
	}
	deliveryRaw, err := json.Marshal(deliveryIdentityFromRecord(r))
	var delivery contracts.IOSPacketTunnelDeliveryIdentity
	if err != nil || contracts.DecodeJSON(deliveryRaw, &delivery) != nil || !reflect.DeepEqual(source.Delivery, delivery) {
		return providers.NativeCaptureSourceIdentity{}, errors.New("IOS_PACKET_CAPTURE_DELIVERY_CHANGED")
	}
	if r.Kind != "agent_control" || r.CandidateDevice.IosAgentControl.ControlPreparationID != r.PreparationID || r.CandidateDevice.IosAgentControl.State != "ready" || !reflect.DeepEqual(r.CandidateDevice.IosAgentControl.SourceIdentity, source) {
		return providers.NativeCaptureSourceIdentity{}, errors.New("IOS_AGENT_CONTROL_SOURCE_REQUIRED")
	}
	return providers.NativeCaptureSourceIdentity{
		PreparationID: r.PreparationID, DeviceID: r.DeviceID, Platform: "ios", RuntimeKind: r.BaseDevice.Kind,
		Hardware: r.BaseDevice.PlatformIdentityRef, ArtifactHash: providers.Parameter(r, "artifactHash"),
		IOSPacketTunnel: &source,
	}, nil
}

func (p *Provider) VerifyNetworkCaptureSource(ctx context.Context, d contracts.Device, carrier, source contracts.PreparationRecord) (providers.NativeCaptureSourceIdentity, error) {
	identity, err := p.NetworkCaptureSourceIdentity(source)
	if err != nil {
		return identity, err
	}
	if d.DeviceID != identity.DeviceID || d.Platform != "ios" || d.Kind != identity.RuntimeKind ||
		d.PlatformIdentityRef != identity.Hardware || carrier.PreparationID != d.IosAgentControl.ControlPreparationID || carrier.DeviceID != d.DeviceID {
		return identity, errors.New("IOS_PACKET_CAPTURE_SOURCE_CARRIER_CHANGED")
	}
	if d.IosAgentControl.ControlPreparationID != carrier.PreparationID || d.IosAgentControl.State != "ready" {
		return identity, errors.New("IOS_AGENT_CONTROL_SOURCE_REQUIRED")
	}
	delivery := identity.IOSPacketTunnel.Delivery
	result, err := p.NetworkCaptureRouting(ctx, d, contracts.NativeNetworkCaptureRoutingRequest{
		ProtocolVersion: "2.0.0", DeviceID: d.DeviceID, PreparationID: providers.BindingString(carrier, "configurationPreparationId"), Platform: "ios", ObservationKind: "source-identity",
		IosPacketTunnelDeliveryIdentity: delivery,
	})
	if err != nil {
		return identity, err
	}
	if result.IosPacketTunnel == nil || !result.IosPacketTunnel.Supported ||
		!reflect.DeepEqual(result.IosPacketTunnel.SourceIdentity, *identity.IOSPacketTunnel) {
		return identity, errors.New("IOS_PACKET_CAPTURE_SOURCE_CHANGED")
	}
	return identity, nil
}

func (p *Provider) connectAgentDelivery(ctx context.Context, r contracts.PreparationRecord, index int, endpoint string) (providers.PreparationResult, error) {
	// UI preparation does not initialize or claim the Agent network source.
	return p.ConnectPrepared(ctx, r, index, endpoint)
}
