package testdevice

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
)

type Multi struct{ Devices map[string]*Provider }

func NewMulti(root string, count int) (*Multi, error) {
	if count < 1 || count > 8 {
		return nil, errors.New("fake device count outside isolated test budget")
	}
	m := &Multi{Devices: map[string]*Provider{}}
	for i := 0; i < count; i++ {
		id := "fake-device"
		if count > 1 {
			id = fmt.Sprintf("fake-device-%d", i+1)
		}
		p, e := NewDevice(filepath.Join(root, id), id)
		if e != nil {
			m.Close()
			return nil, e
		}
		m.Devices[id] = p
	}
	return m, nil
}
func (m *Multi) Close() {
	for _, p := range m.Devices {
		p.Close()
	}
}
func (m *Multi) Platform() string { return "android" }
func (m *Multi) ValidateInstallArtifact(ctx context.Context, d contracts.Device, app, artifact string) error {
	p, err := m.p(d)
	if err != nil {
		return err
	}
	return p.ValidateInstallArtifact(ctx, d, app, artifact)
}
func (m *Multi) p(d contracts.Device) (*Provider, error) {
	p := m.Devices[d.DeviceID]
	if p == nil {
		return nil, errors.New("unknown isolated fake device")
	}
	return p, nil
}
func (m *Multi) Discover(ctx context.Context, selected ...contracts.Device) (providers.Discovery, error) {
	out := []contracts.Device{}
	ids := []string{}
	for id := range m.Devices {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		ds, e := m.Devices[id].Discover(ctx, selected...)
		if e != nil {
			return providers.Discovery{}, e
		}
		out = append(out, ds.Devices...)
	}
	return providers.Discovery{Devices: out, CompletedKinds: []string{"physical", "simulator", "unknown"}}, nil
}
func (m *Multi) PreparationArtifactsMatch(ctx context.Context, r contracts.PreparationRecord, args providers.Preparation) (bool, error) {
	p, err := m.p(r.BaseDevice)
	if err != nil {
		return false, err
	}
	return p.PreparationArtifactsMatch(ctx, r, args)
}
func (m *Multi) PlanPreparation(ctx context.Context, r contracts.PreparationRecord, args providers.Preparation) (contracts.PreparationRecord, error) {
	p, e := m.p(r.BaseDevice)
	if e != nil {
		return r, e
	}
	return p.PlanPreparation(ctx, r, args)
}
func (m *Multi) ProbeControl(ctx context.Context, d contracts.Device) error {
	p, err := m.p(d)
	if err != nil {
		return err
	}
	return p.ProbeControl(ctx, d)
}
func (m *Multi) ExecutePreparation(ctx context.Context, r contracts.PreparationRecord, index int) (providers.PreparationResult, error) {
	p, e := m.p(r.BaseDevice)
	if e != nil {
		return providers.PreparationResult{}, e
	}
	return p.ExecutePreparation(ctx, r, index)
}
func (m *Multi) ClosePreparationResource(ctx context.Context, r contracts.PreparationRecord, c contracts.ResourceClosure) (string, error) {
	p, e := m.p(r.BaseDevice)
	if e != nil {
		return "", e
	}
	return p.ClosePreparationResource(ctx, r, c)
}
func (m *Multi) Observe(ctx context.Context, d contracts.Device, projection contracts.ObservationProjection, options providers.CaptureOptions) (providers.RawObservation, error) {
	p, e := m.p(d)
	if e != nil {
		return providers.RawObservation{}, e
	}
	return p.Observe(ctx, d, projection, options)
}

func (m *Multi) AppContext(ctx context.Context, d contracts.Device) (string, error) {
	p, err := m.p(d)
	if err != nil {
		return "", err
	}
	return p.AppContext(ctx, d)
}

func (m *Multi) ObserveCandidate(ctx context.Context, d contracts.Device, options providers.CaptureOptions) (contracts.NativeCandidate, error) {
	p, err := m.p(d)
	if err != nil {
		return contracts.NativeCandidate{}, err
	}
	return p.ObserveCandidate(ctx, d, options)
}
func (m *Multi) Execute(ctx context.Context, d contracts.Device, c contracts.NativeCommand) (contracts.NativeExecutionReply, error) {
	p, err := m.p(d)
	if err != nil {
		return contracts.NativeExecutionReply{}, err
	}
	return p.Execute(ctx, d, c)
}

func (m *Multi) ExecuteTool(ctx context.Context, d contracts.Device, c contracts.NativeCommand) (contracts.Receipt, error) {
	p, err := m.p(d)
	if err != nil {
		return contracts.Receipt{}, err
	}
	return p.ExecuteTool(ctx, d, c)
}
func (m *Multi) SessionStatus(ctx context.Context, d contracts.Device) (contracts.NativeExecutionStatus, error) {
	p, err := m.p(d)
	if err != nil {
		return contracts.NativeExecutionStatus{}, err
	}
	return p.SessionStatus(ctx, d)
}
func (m *Multi) QueryAct(ctx context.Context, d contracts.Device, q contracts.NativeActQuery) (contracts.NativeActQueryResult, error) {
	p, err := m.p(d)
	if err != nil {
		return contracts.NativeActQueryResult{}, err
	}
	return p.QueryAct(ctx, d, q)
}
func (m *Multi) StopSession(ctx context.Context, d contracts.Device) (contracts.NativeSessionStopResult, error) {
	p, err := m.p(d)
	if err != nil {
		return contracts.NativeSessionStopResult{}, err
	}
	return p.StopSession(ctx, d)
}
func (m *Multi) OpenSession(ctx context.Context, d contracts.Device) (contracts.NativeHello, error) {
	p, err := m.p(d)
	if err != nil {
		return contracts.NativeHello{}, err
	}
	return p.OpenSession(ctx, d)
}
func (m *Multi) Reattach(ctx context.Context, d contracts.Device, r contracts.PreparationRecord) (contracts.Device, error) {
	p, err := m.p(d)
	if err != nil {
		return d, err
	}
	return p.Reattach(ctx, d, r)
}
func (m *Multi) Reset(ctx context.Context, d contracts.Device, request providers.ResetRequest) (string, error) {
	p, e := m.p(d)
	if e != nil {
		return "", e
	}
	return p.Reset(ctx, d, request)
}
func (m *Multi) Boot(ctx context.Context, d contracts.Device) (string, error) {
	p, e := m.p(d)
	if e != nil {
		return "", e
	}
	return p.Boot(ctx, d)
}
