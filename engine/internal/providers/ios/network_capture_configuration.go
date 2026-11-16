package ios

import (
	"context"
	"reflect"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

var _ providers.IOSConfigurationLeaseAdapter = (*Provider)(nil)

// The effect owner remains frozen in preparationId. A replacement Runner may
// only query that exact request via controllerPreparationId; it never replays it.
func (p *Provider) NetworkCaptureConfigurationRestore(ctx context.Context, d contracts.Device, q contracts.NativeIOSConfigurationRestoreRequest) (r contracts.NativeIOSConfigurationRestoreResult, err error) {
	if contracts.Validate("NativeIOSConfigurationRestoreRequest", q) != nil || d.Platform != "ios" || d.Kind != "physical" ||
		d.DeviceID != q.DeviceID || q.ControllerPreparationID == "" || q.LeaseID != q.NetworkSessionID ||
		!q.QueryOnly && q.PreparationID != q.ControllerPreparationID {
		return r, captureProtocol("IOS_PACKET_CONFIGURATION_RESTORE_AUTHORITY_CHANGED")
	}
	agent, err := p.captureAgent(ctx, d)
	if err != nil {
		return r, err
	}
	if agent.ConfigurationPreparationID != q.ControllerPreparationID {
		return r, captureProtocol("IOS_PACKET_SOURCE_CONTROLLER_MISMATCH")
	}
	if err = agent.Call(ctx, "network-capture/configuration-restore", q, &r); err != nil {
		return r, err
	}
	if contracts.Validate("NativeIOSConfigurationRestoreResult", r) != nil || r.DeviceID != q.DeviceID || r.PreparationID != q.PreparationID ||
		r.RequestID != q.RequestID || r.NetworkSessionID != q.NetworkSessionID || r.LeaseID != q.LeaseID || r.BaselineHash != q.BaselineHash ||
		!reflect.DeepEqual(r.SourceIdentity, q.SourceIdentity) || r.Operation.RequestID != q.RequestID ||
		r.IosForegroundHandoff != nil && r.IosForegroundHandoff.RequestID != q.RequestID {
		return r, captureProtocol("IOS_PACKET_CONFIGURATION_RESTORE_RECEIPT_INVALID")
	}
	return r, nil
}
