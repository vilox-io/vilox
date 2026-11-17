package harmony

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
)

// Certificate traffic uses the retained, qualified native carrier. It never
// discovers a new endpoint or reconnects an unconfirmed material dispatch.
func (p *Provider) certificateCall(ctx context.Context, d contracts.Device, preparation, session, method string, request any) (r contracts.NativeHarmonyCertificateResult, err error) {
	if d.Platform != "harmony" || (d.Kind != "physical" && d.Kind != "simulator") || session == "" || session != d.SessionID {
		return r, errors.New("HARMONY_CERTIFICATE_CONTROL_IDENTITY_CHANGED")
	}
	agent, err := p.captureAgent(ctx, d)
	if err != nil {
		return r, err
	}
	if preparation == "" || agent.ConfigurationPreparationID != preparation {
		return r, errors.New("HARMONY_CERTIFICATE_CONFIGURATION_SOURCE_CHANGED")
	}
	if err = agent.Call(ctx, "network-capture/certificate-"+method, request, &r); err != nil {
		return r, err
	}
	if r.DeviceID != d.DeviceID || r.PreparationID != preparation || r.SessionID != session {
		return r, errors.New("HARMONY_CERTIFICATE_REPLY_OWNER_CHANGED")
	}
	return r, nil
}
func (p *Provider) CertificateMaterial(ctx context.Context, d contracts.Device, q contracts.NativeHarmonyCertificateMaterialRequest) (contracts.NativeHarmonyCertificateResult, error) {
	if q.DeviceID != d.DeviceID || q.CaMaterial.DeviceID != q.DeviceID || q.CaMaterial.PreparationID != q.PreparationID {
		return contracts.NativeHarmonyCertificateResult{}, errors.New("HARMONY_CERTIFICATE_MATERIAL_OWNER_CHANGED")
	}
	return p.certificateCall(ctx, d, q.PreparationID, q.SessionID, "material", q)
}
func (p *Provider) CertificateRead(ctx context.Context, d contracts.Device, q contracts.NativeHarmonyCertificateReadRequest, query bool) (contracts.NativeHarmonyCertificateResult, error) {
	if q.DeviceID != d.DeviceID {
		return contracts.NativeHarmonyCertificateResult{}, errors.New("HARMONY_CERTIFICATE_MATERIAL_OWNER_CHANGED")
	}
	method := "read"
	if query {
		method = "query"
	}
	return p.certificateCall(ctx, d, q.PreparationID, q.SessionID, method, q)
}
