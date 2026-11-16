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
	var installation agentInstallation
	raw, err = json.Marshal(r.BindingProof["iosAgentInstallation"])
	if err != nil || contracts.DecodeJSON(raw, &installation) != nil || installation.PreparationID != r.PreparationID ||
		installation.DeviceID != r.DeviceID || installation.ArtifactHash != providers.Parameter(r, "artifactHash") ||
		installation.State != "installed" || installation.BundleID != agentBundleID || installation.ToolProof == "" ||
		installation.InventoryRef == "" || installation.ObservedAt == "" {
		return providers.NativeCaptureSourceIdentity{}, errors.New("IOS_PACKET_CAPTURE_INSTALL_RECEIPT_REQUIRED")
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
		d.PlatformIdentityRef != identity.Hardware || carrier.PreparationID != d.PreparationID || carrier.DeviceID != d.DeviceID {
		return identity, errors.New("IOS_PACKET_CAPTURE_SOURCE_CARRIER_CHANGED")
	}
	var installation agentInstallation
	raw, err := json.Marshal(source.BindingProof["iosAgentInstallation"])
	if err != nil || contracts.DecodeJSON(raw, &installation) != nil {
		return identity, errors.New("IOS_PACKET_CAPTURE_INSTALL_RECEIPT_REQUIRED")
	}
	id, _, err := iosTarget(d)
	if err != nil {
		return identity, err
	}
	core, err := p.physicalCoreDevice(ctx, id)
	if err != nil {
		return identity, err
	}
	bundle, err := p.physicalAppBundle(ctx, id, core, agentBundleID)
	if err != nil || bundle == "" || installation.InventoryRef != "devicectl-app-inventory:"+core+":"+bundle {
		return identity, errors.New("IOS_PACKET_CAPTURE_INSTALLATION_CHANGED")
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
	result, err := p.ConnectPrepared(ctx, r, index, endpoint)
	if err != nil {
		return result, err
	}
	agent, err := p.Registry.Get(result.Device)
	if err != nil {
		return result, err
	}
	agent.ConfigurationPreparationID = r.PreparationID
	result.Binding["configurationPreparationId"] = r.PreparationID
	if result.Device.Kind != "physical" {
		return result, nil
	}
	raw, err := json.Marshal(deliveryIdentityFromRecord(r))
	var delivery contracts.IOSPacketTunnelDeliveryIdentity
	if err != nil || contracts.DecodeJSON(raw, &delivery) != nil {
		return result, errors.New("IOS_PACKET_CAPTURE_DELIVERY_CHANGED")
	}
	routing, err := p.NetworkCaptureRouting(ctx, result.Device, contracts.NativeNetworkCaptureRoutingRequest{
		ProtocolVersion: "2.0.0", DeviceID: result.Device.DeviceID, PreparationID: r.PreparationID,
		Platform: "ios", ObservationKind: "source-identity", IosPacketTunnelDeliveryIdentity: delivery,
	})
	if err != nil {
		result.Binding["iosPacketTunnelRoutingError"] = err.Error()
		return result, nil
	}
	result.Binding["iosPacketTunnelRouting"] = routing.IosPacketTunnel
	if routing.IosPacketTunnel.Supported {
		result.Binding["iosPacketTunnelSourceIdentity"] = routing.IosPacketTunnel.SourceIdentity
	}
	return result, nil
}
