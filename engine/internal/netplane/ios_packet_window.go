package netplane

import (
	"context"
	"errors"
	"net"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/vpncarrier"
)

type iosPacketWindow struct {
	SessionID, DeviceID, RunID, AttemptID, BindingID, EndpointID, CaptureID, CarrierID string
	State, ProofRef                                                                    string
}

func (n *Netplane) iosPacketWindow(ctx context.Context, b contracts.Binding) (w iosPacketWindow, revision int64, err error) {
	var s Session
	if _, err = n.DB.Get(ctx, "network_session", b.SessionID, &s); err != nil {
		return w, 0, err
	}
	revision, err = n.DB.GetInWorkspace(ctx, "ios_packet_window", b.AttemptID, s.WorkspaceID, &w)
	if err == nil && (b.OwnerScope != "run" || w.SessionID != b.SessionID || w.DeviceID != b.DeviceID ||
		w.RunID != b.OwnerID || w.AttemptID != b.AttemptID || w.BindingID != b.BindingID || w.EndpointID != b.EndpointID ||
		w.CaptureID == "" || w.CarrierID == "") {
		err = errors.New("IOS_PACKET_CAPTURE_WINDOW_OWNER_CHANGED")
	}
	return
}

func (n *Netplane) openIOSPacketWindow(ctx context.Context, r iosPacketCaptureRecord, b contracts.Binding) error {
	var endpoint contracts.NetworkAttemptEndpoint
	w := iosPacketWindow{SessionID: b.SessionID, DeviceID: b.DeviceID, RunID: b.OwnerID, AttemptID: b.AttemptID,
		BindingID: b.BindingID, EndpointID: b.EndpointID, CaptureID: r.Plan.Owner.CaptureID, CarrierID: r.CarrierID, State: "open"}

	n.mu.Lock()
	l, carrier := n.listeners[b.SessionID], n.carriers[r.CarrierID]
	if !listenerLive(l) || l.current == nil || l.current.Info.BindingID != b.BindingID ||
		l.session.WorkspaceID != r.WorkspaceID || l.session.Owner.RunID != r.RunID ||
		l.session.Capture.Facts.NativeCaptureID != r.Plan.Owner.CaptureID ||
		carrier == nil || carrier.host == nil || carrier.closing || !r.runScoped() {
		n.mu.Unlock()
		return errors.New("IOS_PACKET_CAPTURE_WINDOW_NOT_ADMISSIBLE")
	}
	endpointRevision, err := n.DB.GetInWorkspace(ctx, "network_endpoint", b.EndpointID, r.WorkspaceID, &endpoint)
	if err == nil && (endpoint.SessionID != w.SessionID || endpoint.DeviceID != w.DeviceID ||
		endpoint.RunID != w.RunID || endpoint.AttemptID != w.AttemptID || endpoint.BindingID != w.BindingID ||
		endpoint.EndpointID != w.EndpointID || endpoint.State != "active") {
		err = errors.New("IOS_PACKET_CAPTURE_WINDOW_OWNER_CHANGED")
	}
	if err == nil {
		old, _, readErr := n.iosPacketWindow(ctx, b)
		switch {
		case errors.Is(readErr, store.ErrNotFound):
			docs := []store.Doc{
				{Kind: "network_endpoint", ID: endpoint.EndpointID, Workspace: r.WorkspaceID, Expected: &endpointRevision, ReadOnly: true},
				{Kind: "ios_packet_window", ID: w.AttemptID, Workspace: r.WorkspaceID, Value: w, CreateOnly: true},
			}
			if b.BindingID != r.BindingID {
				docs = append(docs, captureRootSourceDoc(l.session, b, w.CaptureID, r.Plan.Owner.Generation, store.NetworkSourceIOSPacket))
			}
			err = n.DB.Batch(ctx, docs, "network.ios_packet_window_open", w.AttemptID, w)
		case readErr != nil:
			err = readErr
		case old != w:
			err = errors.New("IOS_PACKET_CAPTURE_WINDOW_OWNER_CHANGED")
		}
	}
	host := carrier.host
	n.mu.Unlock()
	if err != nil {
		return err
	}
	source := captureIngressSource{Owner: r.Plan.Owner, PlanHash: r.Plan.PlanHash, CarrierID: r.CarrierID, GatewayTCP: true}
	return host.OpenWindow(ctx, vpncarrier.WindowConfig{
		ID: w.AttemptID, ProxyAddress: endpoint.HostAddress, OnEvent: n.IOSPacketCapture.windowEvents(r, w.BindingID),
		ProxyDialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
			return n.captureProxyDial(ctx, source, w.BindingID, address)
		},
	})
}

func (n *Netplane) closeIOSPacketWindow(ctx context.Context, workspace string, e contracts.NetworkAttemptEndpoint) (bool, error) {
	var b contracts.Binding
	if _, err := n.DB.GetInWorkspace(ctx, "binding", e.BindingID, workspace, &b); err != nil {
		return false, err
	}
	w, revision, err := n.iosPacketWindow(ctx, b)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	if w.State == "closed" && w.ProofRef != "" {
		return true, nil
	}
	if n.IOSPacketCapture == nil {
		return true, errors.New("IOS_PACKET_CAPTURE_CLEANUP_REQUIRED")
	}
	r, _, err := n.IOSPacketCapture.record(ctx, workspace, w.CaptureID)
	if err != nil {
		return true, err
	}
	if !r.runScoped() || r.RunID != w.RunID || r.Plan.Owner.NetworkSessionID != w.SessionID ||
		r.Device.DeviceID != w.DeviceID || r.CarrierID != w.CarrierID {
		return true, errors.New("IOS_PACKET_CAPTURE_WINDOW_OWNER_CHANGED")
	}
	var evidenceErr error
	if !r.Closed || r.ProofRef == "" {
		n.mu.Lock()
		carrier := n.carriers[w.CarrierID]
		n.mu.Unlock()
		if carrier == nil || carrier.host == nil {
			return true, errors.New("IOS_PACKET_CAPTURE_WINDOW_RETIREMENT_UNCONFIRMED")
		}
		var retired bool
		retired, evidenceErr = carrier.host.CloseWindow(ctx, w.AttemptID)
		if !retired {
			return true, errors.Join(evidenceErr, errors.New("IOS_PACKET_CAPTURE_WINDOW_RETIREMENT_UNCONFIRMED"))
		}
	}
	persist, cancel := capturePersistence(ctx)
	defer cancel()
	sourceID := captureRootSourceID(w.CaptureID, r.Plan.Owner.Generation)
	rootID := store.NetworkBindingSourceID(workspace, w.BindingID, sourceID)
	var root store.NetworkBindingSource
	rootRevision, err := n.DB.GetInWorkspace(persist, "network_binding_source", rootID, workspace, &root)
	if err != nil {
		return true, err
	}
	if root.SourceID != sourceID || root.SourceKind != store.NetworkSourceIOSPacket ||
		root.SourceBindingID != b.BindingID || root.BindingID != b.BindingID ||
		root.SourceRulesGeneration != b.Revision || root.RulesGeneration != b.Revision ||
		root.SessionID != w.SessionID || root.DeviceID != w.DeviceID || root.AttemptID != w.AttemptID ||
		root.OwnerScope != "run" || root.OwnerID != w.RunID || root.CaptureID != w.CaptureID ||
		root.SourceGeneration != r.Plan.Owner.Generation || root.TunnelID != "" || root.NativeConnectionID != "" {
		return true, errors.New("NETWORK_SOURCE_ROOT_OWNER_CHANGED")
	}
	w.State, w.ProofRef = "closed", "ios-packet-window-closed:"+w.AttemptID+":"+w.CarrierID
	docs := []store.Doc{{Kind: "ios_packet_window", ID: w.AttemptID, Workspace: workspace, Expected: &revision, Value: w}}
	if root.State == "active" {
		root.State, root.RetiredAt = "retired", store.Now()
		docs = append(docs, store.Doc{Kind: "network_binding_source", ID: rootID, Workspace: workspace, Expected: &rootRevision, Value: root})
	} else if root.State != "retired" || root.RetiredAt == "" {
		return true, errors.New("NETWORK_SOURCE_ROOT_RETIREMENT_UNCONFIRMED")
	}
	if evidenceErr != nil {
		gap := iosPacketCaptureEvent(r)
		gap["bindingId"] = w.BindingID
		gap["reason"] = "ios_packet_host_transport_unconfirmed"
		gap["transportError"] = evidenceErr.Error()
		return true, n.DB.Batch(persist, docs, "network.capture_gap", w.BindingID, gap)
	}
	return true, n.DB.Batch(persist, docs, "network.ios_packet_window_closed", w.AttemptID, w)
}
