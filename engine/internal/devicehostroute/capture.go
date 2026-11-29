package devicehostroute

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// The relay attachment owns socket admission and producer retirement. Netplane's
// separate host_route_capture record owns the decoding session and rule binding.
type attachmentReceipt struct {
	AttachmentID, RelayID, RouteID, OwnerHash string
	State, ProofRef                           string
	NewConnectionsOnly, ProducersRetired      bool
}

type attachmentRetirement struct {
	receipt  attachmentReceipt
	revision int64
}

func (m *Manager) SupportsCapture(platform string) bool {
	if m == nil || platform != "android" && platform != "harmony" {
		return false
	}
	_, ok := m.adapters[platform].(ReverseAdapter)
	return ok
}

func captureDeviceAvailable(device contracts.Device) bool {
	if device.Fenced {
		return false
	}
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

// CaptureGuards join the consumer admission transaction. They contain no locks
// or IO, so selecting the consumer binding under its own mutex is safe.
func (m *Manager) CaptureGuards(selected Selection) []store.Doc {
	route := selected.Route
	guards := admissionGuards(route)
	deviceCheck := guards[1].Check
	guards[1].Check = func(raw json.RawMessage) error {
		if err := deviceCheck(raw); err != nil {
			return err
		}
		var device contracts.Device
		if err := contracts.DecodeJSON(raw, &device); err != nil {
			return err
		}
		if !captureDeviceAvailable(device) {
			return errors.New("HOST_ROUTE_CAPTURE_DEVICE_CHANGED")
		}
		return nil
	}
	return append(guards,
		store.Doc{Kind: "host_service_route", ID: route.RouteID, Workspace: route.WorkspaceID, ReadOnly: true, Check: func(raw json.RawMessage) error {
			var r record
			if err := json.Unmarshal(raw, &r); err != nil {
				return err
			}
			if r.State != "ready" || r.ProofRef == "" || r.ProofRef != route.ProofRef || r.RelayID == "" || routeOwner(r) != selected.OwnerHash {
				return errors.New("HOST_ROUTE_CAPTURE_OWNER_CHANGED")
			}
			return nil
		}},
		store.Doc{Kind: "closure", ID: route.ResourceID, Workspace: route.WorkspaceID, ReadOnly: true, Check: func(raw json.RawMessage) error {
			var c contracts.ResourceClosure
			if err := json.Unmarshal(raw, &c); err != nil {
				return err
			}
			if c.Status != "pending" || c.OwnerScope != "management" || c.OwnerID != route.RouteID || c.DeviceID != route.DeviceID || c.Kind != "host_service_route" || c.ProofRef != route.ProofRef {
				return errors.New("HOST_ROUTE_CAPTURE_ROUTE_NOT_READY")
			}
			return nil
		}})
}

func (m *Manager) captureRoute(ctx context.Context, workspace, id string, device contracts.Device) (Selection, *relay, error) {
	r, closure, _, _, err := m.load(ctx, workspace, id)
	if err != nil {
		return Selection{}, nil, err
	}
	if r.Kind != "reverse" || !m.SupportsCapture(r.Platform) {
		return Selection{}, nil, Reject("HOST_ROUTE_CAPTURE_REVERSE_REQUIRED")
	}
	if r.State != "ready" || closure.Status != "pending" || r.ProofRef == "" || closure.ProofRef != r.ProofRef || r.StudioInstance != m.studio || r.RelayID == "" {
		return Selection{}, nil, errors.New("HOST_ROUTE_CAPTURE_OWNED_RELAY_REQUIRED")
	}
	if device.DeviceID != r.DeviceID || device.PlatformIdentityRef != r.PlatformIdentityRef || device.Platform != r.Platform || device.Kind != r.RuntimeKind || device.DebugTarget != r.DebugTarget || device.BootIdentity != r.BootIdentity || device.ConnectionGeneration != r.ConnectionGeneration || !captureDeviceAvailable(device) {
		return Selection{}, nil, errors.New("HOST_ROUTE_CAPTURE_DEVICE_CHANGED")
	}
	m.mu.Lock()
	live := m.relays[id]
	m.mu.Unlock()
	if live == nil || live.id != r.RelayID || live.selection.OwnerHash != routeOwner(r) {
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
	return Selection{Route: r.HostServiceRoute, OwnerHash: routeOwner(r)}, live, nil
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

func attachmentProof(state string, receipt attachmentReceipt) string {
	return "host-route-capture-" + state + ":" + receipt.RelayID + ":" + receipt.AttachmentID + ":" + receipt.OwnerHash
}

func (m *Manager) attachment(ctx context.Context, selected Selection, id string) (attachmentReceipt, int64, error) {
	var receipt attachmentReceipt
	revision, err := m.db.GetInWorkspace(ctx, "host_route_relay_attachment", id, selected.Route.WorkspaceID, &receipt)
	if err == nil && (receipt.AttachmentID != id || receipt.RouteID != selected.Route.RouteID || receipt.OwnerHash != selected.OwnerHash || receipt.RelayID == "") {
		err = errors.New("HOST_ROUTE_CAPTURE_OWNER_CHANGED")
	}
	return receipt, revision, err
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
	current, live, err := m.captureRoute(ctx, selected.Route.WorkspaceID, selected.Route.RouteID, device)
	if err != nil {
		return err
	}
	if current.OwnerHash != selected.OwnerHash {
		return errors.New("HOST_ROUTE_CAPTURE_OWNER_CHANGED")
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
		receipt, _, err := m.attachment(ctx, selected, id)
		if err != nil {
			return err
		}
		if receipt.RelayID != live.id || receipt.State != "attached" || receipt.ProofRef != attachmentProof("attached", receipt) {
			return errors.New("HOST_ROUTE_CAPTURE_ATTACHMENT_UNCONFIRMED")
		}
		return nil
	}
	if len(live.attachments) != 0 {
		return errors.New("HOST_ROUTE_CAPTURE_DRAIN_REQUIRED")
	}
	if _, _, err := m.attachment(ctx, selected, id); err == nil {
		return errors.New("HOST_ROUTE_CAPTURE_ATTACHMENT_RETIRED")
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	receipt := attachmentReceipt{AttachmentID: id, RelayID: live.id, RouteID: selected.Route.RouteID, OwnerHash: selected.OwnerHash, State: "attached", NewConnectionsOnly: true}
	receipt.ProofRef = attachmentProof("attached", receipt)
	docs := append(m.CaptureGuards(selected), store.Doc{Kind: "host_route_relay_attachment", ID: id, Workspace: selected.Route.WorkspaceID, Value: receipt, CreateOnly: true})
	if err := m.db.Batch(ctx, docs, "device.route_capture_attached", id, receipt); err != nil {
		return err
	}
	live.capture = &relayCapture{id: id, accept: accept}
	live.attachments[id] = true
	return nil
}

// CaptureAttached is a read-only check of the selected owner and current
// admission callback. Callers must not hold their consumer mutex here.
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
	current, live, err := m.captureRoute(ctx, selected.Route.WorkspaceID, selected.Route.RouteID, device)
	if err != nil {
		return err
	}
	if current.OwnerHash != selected.OwnerHash {
		return errors.New("HOST_ROUTE_CAPTURE_OWNER_CHANGED")
	}
	live.mu.Lock()
	defer live.mu.Unlock()
	if live.closing || live.closeErr != nil || live.capture == nil || live.capture.id != id || !live.attachments[id] {
		return errors.New("HOST_ROUTE_CAPTURE_ATTACHMENT_UNCONFIRMED")
	}
	receipt, _, err := m.attachment(ctx, selected, id)
	if err != nil {
		return err
	}
	if receipt.RelayID != live.id || receipt.State != "attached" || receipt.ProofRef != attachmentProof("attached", receipt) {
		return errors.New("HOST_ROUTE_CAPTURE_ATTACHMENT_UNCONFIRMED")
	}
	return nil
}

func (m *Manager) beginAttachmentRetirement(ctx context.Context, selected Selection, relayID, id string) (attachmentRetirement, error) {
	receipt, revision, err := m.attachment(ctx, selected, id)
	retirement := attachmentRetirement{receipt: receipt, revision: revision}
	if err != nil {
		return retirement, err
	}
	if receipt.RelayID != relayID || receipt.State != "attached" && receipt.State != "retiring" {
		return retirement, errors.New("HOST_ROUTE_CAPTURE_ATTACHMENT_UNCONFIRMED")
	}
	if receipt.State == "retiring" {
		return retirement, nil
	}
	if receipt.ProofRef != attachmentProof("attached", receipt) {
		return retirement, errors.New("HOST_ROUTE_CAPTURE_ATTACHMENT_UNCONFIRMED")
	}
	receipt.State, receipt.ProofRef = "retiring", ""
	err = m.db.Batch(ctx, []store.Doc{{Kind: "host_route_relay_attachment", ID: id, Workspace: selected.Route.WorkspaceID, Value: receipt, Expected: &revision}}, "device.route_capture_retiring", id, receipt)
	retirement.receipt, retirement.revision = receipt, revision+1
	return retirement, err
}

func (m *Manager) finishAttachmentRetirement(ctx context.Context, live *relay, retirement attachmentRetirement) error {
	receipt := retirement.receipt
	receipt.State, receipt.ProofRef = "detached", attachmentProof("detached", receipt)
	receipt.ProducersRetired = true
	err := m.db.Batch(ctx, []store.Doc{{Kind: "host_route_relay_attachment", ID: receipt.AttachmentID, Workspace: live.selection.Route.WorkspaceID, Value: receipt, Expected: &retirement.revision}}, "device.route_capture_detached", receipt.AttachmentID, receipt)
	live.mu.Lock()
	if err == nil {
		delete(live.attachments, receipt.AttachmentID)
	}
	live.closeErr = errors.Join(live.closeErr, err)
	live.mu.Unlock()
	return err
}

func (m *Manager) DetachCapture(ctx context.Context, selected Selection, id string) error {
	unlock, err := m.lock(ctx, selected.Route.RouteID)
	if err != nil {
		return err
	}
	defer unlock()
	receipt, _, receiptErr := m.attachment(ctx, selected, id)
	retired := receipt.State == "detached" && receipt.ProofRef == attachmentProof("detached", receipt) || receipt.State == "never_attached" && receipt.ProofRef == attachmentProof("never-attached", receipt)
	if receiptErr == nil && receipt.ProducersRetired && retired {
		// Route close can retire this source before its consumer session closes.
		// The exact durable proof remains valid after the live relay is gone.
		return nil
	}
	m.mu.Lock()
	live := m.relays[selected.Route.RouteID]
	m.mu.Unlock()
	if live == nil {
		return errors.Join(receiptErr, errors.New("HOST_ROUTE_CAPTURE_RELAY_UNAVAILABLE"))
	}
	if live.selection.OwnerHash != selected.OwnerHash || receiptErr == nil && receipt.RelayID != live.id {
		return errors.New("HOST_ROUTE_CAPTURE_OWNER_CHANGED")
	}
	live.mu.Lock()
	if errors.Is(receiptErr, store.ErrNotFound) && !live.attachments[id] && (live.capture == nil || live.capture.id != id) {
		found := false
		for _, c := range live.connections {
			found = found || c.attachment == id
		}
		if !found {
			// An attaching consumer journal may precede a rejected AttachCapture.
			// Prove absence from this exact live admission owner, never from a
			// missing receipt or a missing Engine alone.
			receipt = attachmentReceipt{AttachmentID: id, RelayID: live.id, RouteID: selected.Route.RouteID, OwnerHash: selected.OwnerHash,
				State: "never_attached", NewConnectionsOnly: true, ProducersRetired: true}
			receipt.ProofRef = attachmentProof("never-attached", receipt)
			docs := []store.Doc{{Kind: "host_service_route", ID: selected.Route.RouteID, Workspace: selected.Route.WorkspaceID, ReadOnly: true, Check: func(raw json.RawMessage) error {
				var current record
				if err := json.Unmarshal(raw, &current); err != nil {
					return err
				}
				if routeOwner(current) != selected.OwnerHash || current.RelayID != live.id {
					return errors.New("HOST_ROUTE_CAPTURE_OWNER_CHANGED")
				}
				return nil
			}}, {Kind: "host_route_relay_attachment", ID: id, Workspace: selected.Route.WorkspaceID, Value: receipt, CreateOnly: true}}
			err := m.db.Batch(ctx, docs, "device.route_capture_never_attached", id, receipt)
			live.mu.Unlock()
			return err
		}
	}
	if !live.attachments[id] || live.capture != nil && live.capture.id != id {
		live.mu.Unlock()
		return errors.Join(receiptErr, errors.New("HOST_ROUTE_CAPTURE_OWNER_CHANGED"))
	}
	live.capture = nil
	connections := []*relayConnection{}
	for _, c := range live.connections {
		if c.attachment == id {
			connections = append(connections, c)
		}
	}
	live.mu.Unlock()
	retirement, err := m.beginAttachmentRetirement(ctx, selected, live.id, id)
	result := errors.Join(receiptErr, err, live.drain(ctx, connections))
	if result != nil {
		return result
	}
	return m.finishAttachmentRetirement(ctx, live, retirement)
}

// A lease keeps the original reverse/listener bound while no attempt admits
// traffic. Detaching an attempt cannot temporarily restore raw passthrough.
type captureLeaseReceipt struct {
	ID, RouteID, RelayID, OwnerHash, State, ProofRef string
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
	current, live, err := m.captureRoute(ctx, selected.Route.WorkspaceID, selected.Route.RouteID, device)
	if err != nil {
		return err
	}
	if id == "" || current.OwnerHash != selected.OwnerHash {
		return errors.New("HOST_ROUTE_CAPTURE_OWNER_CHANGED")
	}
	live.mu.Lock()
	if live.lease != "" && live.lease != id || live.capture != nil || len(live.attachments) != 0 {
		live.mu.Unlock()
		return errors.New("HOST_ROUTE_CAPTURE_BUSY")
	}
	var receipt captureLeaseReceipt
	rev, readErr := m.db.GetInWorkspace(ctx, "host_route_relay_lease", id, selected.Route.WorkspaceID, &receipt)
	if readErr == nil && (receipt.ID != id || receipt.RouteID != selected.Route.RouteID || receipt.RelayID != live.id || receipt.OwnerHash != selected.OwnerHash || receipt.State != "claiming" && receipt.State != "claimed" || live.lease != id) {
		live.mu.Unlock()
		return errors.New("HOST_ROUTE_CAPTURE_LEASE_CHANGED")
	}
	if readErr != nil && !errors.Is(readErr, store.ErrNotFound) {
		live.mu.Unlock()
		return readErr
	}
	if errors.Is(readErr, store.ErrNotFound) {
		receipt = captureLeaseReceipt{ID: id, RouteID: selected.Route.RouteID, RelayID: live.id, OwnerHash: selected.OwnerHash, State: "claiming"}
		docs := append(m.CaptureGuards(selected), store.Doc{Kind: "host_route_relay_lease", ID: id, Workspace: selected.Route.WorkspaceID, Value: receipt, CreateOnly: true})
		if err = m.db.Batch(ctx, docs, "device.route_capture_lease_claiming", id, receipt); err != nil {
			live.mu.Unlock()
			return err
		}
		rev = 1
	}
	live.lease = id
	connections := []*relayConnection{}
	for _, c := range live.connections {
		connections = append(connections, c)
	}
	live.mu.Unlock()
	if err = live.drain(ctx, connections); err != nil {
		return err
	}
	if receipt.State == "claimed" {
		return nil
	}
	receipt.State, receipt.ProofRef = "claimed", "host-route-lease-drained:"+live.id+":"+id+":"+selected.OwnerHash
	return m.db.Batch(ctx, []store.Doc{{Kind: "host_route_relay_lease", ID: id, Workspace: selected.Route.WorkspaceID, Value: receipt, Expected: &rev}}, "device.route_capture_lease_claimed", id, receipt)
}

func (m *Manager) CaptureLeaseGuards(selected Selection, id string) []store.Doc {
	return append(m.CaptureGuards(selected), captureLeaseGuard(selected, id))
}

// Removing a rule from the original leased relay requires proof of ownership,
// even after the executor disconnects. It does not admit new traffic.
func (m *Manager) CaptureLeaseRemovalGuards(selected Selection, id string) []store.Doc {
	guards := slices.DeleteFunc(m.CaptureGuards(selected), func(guard store.Doc) bool { return guard.Kind == "device" })
	return append(guards, captureLeaseGuard(selected, id))
}

func captureLeaseGuard(selected Selection, id string) store.Doc {
	return store.Doc{Kind: "host_route_relay_lease", ID: id, Workspace: selected.Route.WorkspaceID, ReadOnly: true, Check: func(raw json.RawMessage) error {
		var receipt captureLeaseReceipt
		if err := contracts.DecodeJSON(raw, &receipt); err != nil {
			return err
		}
		if receipt.ID != id || receipt.RouteID != selected.Route.RouteID || receipt.OwnerHash != selected.OwnerHash || receipt.State != "claimed" || receipt.ProofRef != "host-route-lease-drained:"+receipt.RelayID+":"+id+":"+selected.OwnerHash {
			return errors.New("HOST_ROUTE_CAPTURE_LEASE_UNCONFIRMED")
		}
		return nil
	}}
}

// Return is authorized by the consumer only after its run's client retirement.
// A newly restored manual attachment may already own admission at this point.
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
		if manualAttachment != "" {
			return errors.New("HOST_ROUTE_CAPTURE_RELAY_UNAVAILABLE")
		}
		return m.releaseRetiredCaptureLease(ctx, selected, id)
	}
	if live.selection.OwnerHash != selected.OwnerHash {
		return errors.New("HOST_ROUTE_CAPTURE_RELAY_UNAVAILABLE")
	}
	live.mu.Lock()
	if live.stopping && manualAttachment == "" {
		live.mu.Unlock()
		// The original host retains its stopped relay pointer. Returning its
		// lease still requires the same durable route and relay retirement.
		return m.releaseRetiredCaptureLease(ctx, selected, id)
	}
	defer live.mu.Unlock()
	var receipt captureLeaseReceipt
	rev, err := m.db.GetInWorkspace(ctx, "host_route_relay_lease", id, selected.Route.WorkspaceID, &receipt)
	if errors.Is(err, store.ErrNotFound) && live.lease != id {
		receipt = captureLeaseReceipt{ID: id, RouteID: selected.Route.RouteID, RelayID: live.id, OwnerHash: selected.OwnerHash, State: "released", ProofRef: "host-route-lease-never-claimed:" + live.id + ":" + id + ":" + selected.OwnerHash}
		return m.db.Batch(ctx, []store.Doc{{Kind: "host_route_relay_lease", ID: id, Workspace: selected.Route.WorkspaceID, Value: receipt, CreateOnly: true}}, "device.route_capture_lease_never_claimed", id, receipt)
	}
	if err != nil {
		return err
	}
	if receipt.ID != id || receipt.RelayID != live.id || receipt.OwnerHash != selected.OwnerHash {
		return errors.New("HOST_ROUTE_CAPTURE_LEASE_CHANGED")
	}
	if receipt.State == "released" && live.lease == "" {
		return nil
	}
	if receipt.State != "claimed" || live.lease != id || live.closing || live.closeErr != nil || manualAttachment == "" && (live.capture != nil || len(live.attachments) != 0) || manualAttachment != "" && (live.capture == nil || live.capture.id != manualAttachment || len(live.attachments) != 1) {
		return errors.New("HOST_ROUTE_CAPTURE_LEASE_CHANGED")
	}
	receipt.State, receipt.ProofRef = "released", "host-route-lease-returned:"+live.id+":"+id+":"+selected.OwnerHash
	if err = m.db.Batch(ctx, []store.Doc{{Kind: "host_route_relay_lease", ID: id, Workspace: selected.Route.WorkspaceID, Value: receipt, Expected: &rev}}, "device.route_capture_lease_released", id, receipt); err != nil {
		return err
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
		return m.retiredCaptureLeaseIdle(ctx, selected, id)
	}
	if live.selection.OwnerHash != selected.OwnerHash {
		return errors.New("HOST_ROUTE_CAPTURE_RELAY_UNAVAILABLE")
	}
	live.mu.Lock()
	defer live.mu.Unlock()
	if live.lease != id || live.capture != nil || len(live.attachments) != 0 || len(live.connections) != 0 || live.closeErr != nil {
		return errors.New("HOST_ROUTE_CAPTURE_PRODUCERS_UNCONFIRMED")
	}
	return nil
}
