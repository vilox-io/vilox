package devicehostroute

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
)

func (m *Manager) SupportsCapture(platform string) bool {
	if m == nil || platform != "android" && platform != "harmony" && platform != "ios" {
		return false
	}
	_, ok := m.adapters[platform].(ReverseAdapter)
	return ok
}

func captureDeviceAvailable(device contracts.Device) bool {
	if device.Presence.Status == "present" {
		return true
	}
	// A Harmony discovery miss can coexist with the same responsive native
	// executor. The route still requires the exact boot, carrier generation
	// and owned reverse mapping. An observed absence still blocks capture.
	return device.Platform == "harmony" && device.Kind == "simulator" &&
		device.Presence.Status == "unknown" && device.Control.Status == "connected" &&
		device.SessionID != "" && device.Control.SessionID == device.SessionID
}

func (m *Manager) captureRoute(ctx context.Context, workspace, id string, device contracts.Device) (Selection, *relay, error) {
	r, _, err := m.load(ctx, workspace, id)
	if err != nil {
		return Selection{}, nil, err
	}
	if r.Kind != "reverse" || !m.SupportsCapture(r.Platform) {
		return Selection{}, nil, Reject("HOST_ROUTE_CAPTURE_REVERSE_REQUIRED")
	}
	if r.State != "ready" || r.RelayID == "" {
		return Selection{}, nil, errors.New("HOST_ROUTE_CAPTURE_OWNED_RELAY_REQUIRED")
	}
	if !captureDeviceAvailable(device) {
		return Selection{}, nil, errors.New("HOST_ROUTE_CAPTURE_RELAY_UNAVAILABLE")
	}
	m.mu.Lock()
	live := m.relays[id]
	m.mu.Unlock()
	if live == nil {
		return Selection{}, nil, errors.New("HOST_ROUTE_CAPTURE_RELAY_UNAVAILABLE")
	}
	live.mu.Lock()
	unavailable := live.closing || live.closeErr != nil
	live.mu.Unlock()
	if unavailable {
		return Selection{}, nil, errors.New("HOST_ROUTE_CAPTURE_RELAY_UNAVAILABLE")
	}
	if err := m.adapters[r.Platform].VerifyHostRoute(ctx, r.carrierBinding()); err != nil {
		return Selection{}, nil, err
	}
	return Selection{Route: r.HostServiceRoute}, live, nil
}

func (m *Manager) SelectCapture(ctx context.Context, workspace, id string, device contracts.Device) (Selection, error) {
	unlock, err := m.lock(ctx, id)
	if err != nil {
		return Selection{}, err
	}
	defer unlock()
	selected, _, err := m.captureRoute(ctx, workspace, id, device)
	return selected, err
}

func (m *Manager) AttachCapture(ctx context.Context, selected Selection, id string, accept CaptureAccept) error {
	return m.attachCapture(ctx, selected, "", id, accept)
}

func (m *Manager) AttachLeasedCapture(ctx context.Context, selected Selection, lease, id string, accept CaptureAccept) error {
	return m.attachCapture(ctx, selected, lease, id, accept)
}

func (m *Manager) attachCapture(ctx context.Context, selected Selection, lease, id string, accept CaptureAccept) error {
	unlock, err := m.lock(ctx, selected.Route.RouteID)
	if err != nil {
		return err
	}
	defer unlock()
	var device contracts.Device
	if _, err := m.db.Get(ctx, "device", selected.Route.DeviceID, &device); err != nil {
		return err
	}
	_, live, err := m.captureRoute(ctx, selected.Route.WorkspaceID, selected.Route.RouteID, device)
	if err != nil {
		return err
	}
	live.mu.Lock()
	defer live.mu.Unlock()
	if live.closing || live.closeErr != nil {
		return errors.New("HOST_ROUTE_CAPTURE_RELAY_UNAVAILABLE")
	}
	if live.lease != lease {
		return errors.New("HOST_ROUTE_CAPTURE_LEASE_CHANGED")
	}
	if live.capture != nil {
		if live.capture.id != id {
			return errors.New("HOST_ROUTE_CAPTURE_BUSY")
		}
		return nil
	}
	if len(live.attachments) != 0 {
		return errors.New("HOST_ROUTE_CAPTURE_DRAIN_REQUIRED")
	}
	live.capture = &relayCapture{id: id, accept: accept}
	live.attachments[id] = true
	return nil
}

// CaptureAttached checks the live admission callback. Callers must not hold
// their consumer mutex here.
func (m *Manager) CaptureAttached(ctx context.Context, selected Selection, id string) error {
	unlock, err := m.lock(ctx, selected.Route.RouteID)
	if err != nil {
		return err
	}
	defer unlock()
	var device contracts.Device
	if _, err := m.db.Get(ctx, "device", selected.Route.DeviceID, &device); err != nil {
		return err
	}
	_, live, err := m.captureRoute(ctx, selected.Route.WorkspaceID, selected.Route.RouteID, device)
	if err != nil {
		return err
	}
	live.mu.Lock()
	defer live.mu.Unlock()
	if live.closing || live.closeErr != nil || live.capture == nil || live.capture.id != id || !live.attachments[id] {
		return errors.New("HOST_ROUTE_CAPTURE_RELAY_UNAVAILABLE")
	}
	return nil
}

func (m *Manager) DetachCapture(ctx context.Context, selected Selection, id string) error {
	unlock, err := m.lock(ctx, selected.Route.RouteID)
	if err != nil {
		return err
	}
	defer unlock()
	m.mu.Lock()
	live := m.relays[selected.Route.RouteID]
	m.mu.Unlock()
	if live == nil {
		return errors.New("HOST_ROUTE_CAPTURE_RELAY_UNAVAILABLE")
	}
	live.mu.Lock()
	if !live.attachments[id] || live.capture != nil && live.capture.id != id {
		live.mu.Unlock()
		return nil
	}
	live.capture = nil
	connections := []*relayConnection{}
	for _, c := range live.connections {
		if c.attachment == id {
			connections = append(connections, c)
		}
	}
	live.mu.Unlock()
	if err := live.drain(ctx, connections); err != nil {
		return err
	}
	live.mu.Lock()
	delete(live.attachments, id)
	live.mu.Unlock()
	return nil
}

func (m *Manager) ClaimCaptureLease(ctx context.Context, selected Selection, id string) error {
	unlock, err := m.lock(ctx, selected.Route.RouteID)
	if err != nil {
		return err
	}
	defer unlock()
	var device contracts.Device
	if _, err = m.db.Get(ctx, "device", selected.Route.DeviceID, &device); err != nil {
		return err
	}
	_, live, err := m.captureRoute(ctx, selected.Route.WorkspaceID, selected.Route.RouteID, device)
	if err != nil {
		return err
	}
	if id == "" {
		return errors.New("HOST_ROUTE_CAPTURE_LEASE_CHANGED")
	}
	live.mu.Lock()
	if live.lease != "" && live.lease != id || live.capture != nil || len(live.attachments) != 0 {
		live.mu.Unlock()
		return errors.New("HOST_ROUTE_CAPTURE_BUSY")
	}
	live.lease = id
	connections := []*relayConnection{}
	for _, c := range live.connections {
		connections = append(connections, c)
	}
	live.mu.Unlock()
	return live.drain(ctx, connections)
}

func (m *Manager) ReleaseCaptureLease(ctx context.Context, selected Selection, id, manualAttachment string) error {
	unlock, err := m.lock(ctx, selected.Route.RouteID)
	if err != nil {
		return err
	}
	defer unlock()
	m.mu.Lock()
	live := m.relays[selected.Route.RouteID]
	m.mu.Unlock()
	if live == nil {
		return nil
	}
	live.mu.Lock()
	if live.lease != id {
		live.mu.Unlock()
		return nil
	}
	if live.stopping && manualAttachment == "" {
		live.lease = ""
		live.mu.Unlock()
		return nil
	}
	defer live.mu.Unlock()
	if live.closing || live.closeErr != nil || manualAttachment == "" && (live.capture != nil || len(live.attachments) != 0) || manualAttachment != "" && (live.capture == nil || live.capture.id != manualAttachment || len(live.attachments) != 1) {
		return errors.New("HOST_ROUTE_CAPTURE_LEASE_CHANGED")
	}
	live.lease = ""
	return nil
}

func (m *Manager) CaptureLeaseIdle(ctx context.Context, selected Selection, id string) error {
	unlock, err := m.lock(ctx, selected.Route.RouteID)
	if err != nil {
		return err
	}
	defer unlock()
	m.mu.Lock()
	live := m.relays[selected.Route.RouteID]
	m.mu.Unlock()
	if live == nil {
		return nil
	}
	live.mu.Lock()
	defer live.mu.Unlock()
	if live.lease != id || live.capture != nil || len(live.attachments) != 0 || len(live.connections) != 0 || live.closeErr != nil {
		return errors.New("HOST_ROUTE_CAPTURE_LEASE_CHANGED")
	}
	return nil
}
