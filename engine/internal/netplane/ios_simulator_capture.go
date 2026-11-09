package netplane

import (
	"context"
	"dev.vilox/engine/internal/authz"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"strconv"
	"sync"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/proxyroute/iossimcapture"
	"dev.vilox/engine/internal/store"
)

// macOS owns one transparent provider configuration. Durable singleton ownership
// excludes competing sessions; this mutex only serializes this Engine's I/O.
var iosSimulatorOperation sync.Mutex

const iosSimulatorOwnerID = "macos-transparent-proxy"

type iosSimulatorOwner struct {
	CaptureID   string
	WorkspaceID string
	SessionID   string
}
type iosSimulatorCaptureRecord struct {
	Connections              map[string]string
	ID                       string
	WorkspaceID              string
	SessionID                string
	DeviceID                 string
	ScopeHash                string
	Component                iossimcapture.Component
	Configuration            iossimcapture.Configuration
	State                    string
	Pending                  string
	SourceCursor             *iosSimulatorSourceCursor
	After                    uint64
	LostEvents               bool
	ProofRef                 string
	EndpointAddress          string
	ErrorCode                string
	ConfigureOperation       *iossimcapture.ConfigureOperation
	ConfigureHistory         []iossimcapture.ConfigureOperation
	ConfigureStage           string
	ConfigureCancelRequested bool
	SourceRetirement         *iosSimulatorSourceRetirement
}

func isIOSSimulatorCapture(s Session) bool { return s.Capture.Facts.IosSimulatorCaptureID != "" }
func iosSimulatorResource(r iosSimulatorCaptureRecord) contracts.ResourceClosure {
	return contracts.ResourceClosure{ResourceID: r.ID + ":source", Kind: "ios_simulator_capture", OwnerScope: "manual", OwnerID: r.SessionID, DeviceID: r.DeviceID, Critical: true, Status: "pending", Metadata: map[string]any{"captureId": r.ID, "scopeHash": r.ScopeHash, "componentIdentity": r.Component.Identity}}
}
func (n *Netplane) iosSimulatorRecord(ctx context.Context, s Session) (iosSimulatorCaptureRecord, int64, error) {
	var r iosSimulatorCaptureRecord
	revision, err := n.DB.GetInWorkspace(ctx, "ios_simulator_capture", s.Capture.Facts.IosSimulatorCaptureID, s.WorkspaceID, &r)
	if err == nil && (r.SessionID != s.SessionID || r.DeviceID != s.DeviceID || r.ScopeHash != s.Capture.ScopeHash) {
		err = errors.New("IOS_SIMULATOR_CAPTURE_OWNER_CHANGED")
	}
	if err == nil {
		err = n.loadIOSSimulatorCursor(ctx, &r)
	}
	return r, revision, err
}
func (n *Netplane) saveIOSSimulatorRecord(ctx context.Context, r iosSimulatorCaptureRecord, revision int64, event string) error {
	return n.DB.Batch(ctx, []store.Doc{{Kind: "ios_simulator_capture", ID: r.ID, Workspace: r.WorkspaceID, Value: r, Expected: &revision}}, event, r.ID, nil)
}
func (n *Netplane) prepareIOSSimulatorCapture(ctx context.Context, s Session, scope contracts.NetworkCaptureAuthorityScope, d contracts.Device) (Session, error) {
	if scope.Requested.Kind != "apps" || len(scope.Requested.AppIDs) == 0 || len(scope.ServiceIDs) != 0 {
		return s, errors.New("IOS_SIMULATOR_CAPTURE_APP_SCOPE_REQUIRED")
	}
	component, err := iossimcapture.Resolve(ctx)
	if err != nil {
		return s, err
	}
	iosSimulatorOperation.Lock()
	defer iosSimulatorOperation.Unlock()
	n.mu.Lock()
	defer n.mu.Unlock()
	var current Session
	revision, err := n.DB.GetInWorkspace(ctx, "network_session", s.SessionID, s.WorkspaceID, &current)
	if err != nil {
		return s, err
	}
	if captureHash(current) != captureHash(s) {
		return s, store.ErrConflict
	}
	l := n.listeners[s.SessionID]
	if !listenerLive(l) || l.current == nil || l.current.Info.BindingID != s.BindingID || l.closing || l.retiring {
		return s, errors.New("IOS_SIMULATOR_CAPTURE_LISTENER_REQUIRED")
	}
	_, portText, err := net.SplitHostPort(s.Address)
	if err != nil {
		return s, err
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil || port == 0 {
		return s, errors.New("IOS_SIMULATOR_CAPTURE_ENDPOINT_REQUIRED")
	}
	var owner iosSimulatorOwner
	or, loadErr := n.DB.Get(ctx, "ios_simulator_capture_owner", iosSimulatorOwnerID, &owner)
	ownerDoc := store.Doc{Kind: "ios_simulator_capture_owner", ID: iosSimulatorOwnerID}
	if errors.Is(loadErr, store.ErrNotFound) {
		ownerDoc.CreateOnly = true
	} else if loadErr != nil {
		return s, loadErr
	} else {
		if owner.CaptureID != "" {
			return s, errors.New("IOS_SIMULATOR_CAPTURE_PROVIDER_BUSY")
		}
		ownerDoc.Expected = &or
	}
	id := store.ID("ios_simulator_capture")
	r := iosSimulatorCaptureRecord{ID: id, WorkspaceID: s.WorkspaceID, SessionID: s.SessionID, DeviceID: s.DeviceID, ScopeHash: captureHash(scope), Component: component, State: "prepared", Configuration: iossimcapture.Configuration{SessionID: s.SessionID, CaptureID: id, Generation: s.BindingID, ProxyHost: "127.0.0.1", ProxyPort: uint16(port), Targets: []iossimcapture.Target{{SimulatorID: d.DebugTarget, AppIDs: slices.Clone(scope.Requested.AppIDs)}}}}
	bridge, bridgeErr := n.newIOSSimulatorBridgeLocked(s, id)
	if bridgeErr != nil {
		return s, bridgeErr
	}
	r.EndpointAddress = s.Address
	r.Configuration.IngressToken = bridge.token
	r.Configuration.ProxyPort = uint16(bridge.listener.Addr().(*net.TCPAddr).Port)
	ownerDoc.Value = iosSimulatorOwner{CaptureID: id, WorkspaceID: s.WorkspaceID, SessionID: s.SessionID}
	c := contracts.NetworkSessionCapture{State: "authorization_required", Scope: scope, ScopeHash: r.ScopeHash, CreatedAt: store.Now(), UpdatedAt: store.Now(), Facts: contracts.NetworkCaptureFacts{Platform: "ios", Permission: "required", SourceStrength: "connection", IosSimulatorCaptureID: id, ResourceIDs: []string{iosSimulatorResource(r).ResourceID}, EvidenceRefs: []string{"ios-simulator-component:" + component.Identity}}}
	s.Capture = c
	err = n.DB.Batch(ctx, []store.Doc{ownerDoc, {Kind: "ios_simulator_capture", ID: id, Workspace: s.WorkspaceID, Value: r, CreateOnly: true}, {Kind: "network_session", ID: s.SessionID, Workspace: s.WorkspaceID, Value: s, Expected: &revision}, {Kind: "closure", ID: iosSimulatorResource(r).ResourceID, Workspace: s.WorkspaceID, Value: iosSimulatorResource(r), CreateOnly: true}}, "network.ios_simulator_capture_prepared", id, nil)
	if err == nil {
		l.session = s
	} else {
		_ = bridge.listener.Close()
		delete(n.iosSimulatorBridges, id)
	}
	return s, err
}

// The cursor and its source events commit in the same DB transaction. The
// provider receives only this durable cursor, never an in-memory page position.
// A separate generation-owned document avoids advancing the capture operation's
// revision while it is waiting for a platform effect/readback.
type iosSimulatorSourceCursor struct {
	SessionID, CaptureID, Generation, JournalID                    string
	After, HighWatermark, ObservedSequence, ProviderCommittedAfter uint64
	Drained, LostEvents, StopDispatched                            bool
	Connections                                                    map[string]string
}

func iosSimulatorCursorID(r *iosSimulatorCaptureRecord) string {
	operation := "unknown"
	if r.ConfigureOperation != nil {
		operation = r.ConfigureOperation.ID
	}
	return r.ID + ":" + r.Configuration.Generation + ":" + operation
}

func (n *Netplane) loadIOSSimulatorCursor(ctx context.Context, r *iosSimulatorCaptureRecord) error {
	var cursor iosSimulatorSourceCursor
	_, err := n.DB.GetInWorkspace(ctx, "ios_simulator_source_cursor", iosSimulatorCursorID(r), r.WorkspaceID, &cursor)
	if errors.Is(err, store.ErrNotFound) {
		cursor = iosSimulatorSourceCursor{SessionID: r.SessionID, CaptureID: r.ID, Generation: r.Configuration.Generation, After: r.After, Connections: maps.Clone(r.Connections)}
	} else if err != nil {
		return err
	}
	if cursor.SessionID != r.SessionID || cursor.CaptureID != r.ID || cursor.Generation != r.Configuration.Generation {
		return errors.New("IOS_SIMULATOR_CAPTURE_CURSOR_OWNER_CHANGED")
	}
	r.SourceCursor = &cursor
	r.After, r.Connections = cursor.After, maps.Clone(cursor.Connections)
	r.LostEvents = r.LostEvents || cursor.LostEvents
	return nil
}

func (n *Netplane) iosSimulatorEvents(ctx context.Context, r *iosSimulatorCaptureRecord, status *iossimcapture.ProviderStatus) error {
	if status == nil {
		return nil
	}
	if status.SessionID != r.SessionID || status.CaptureID != r.ID || status.Generation != r.Configuration.Generation || status.JournalID == "" {
		return errors.Join(errors.New("IOS_SIMULATOR_CAPTURE_SOURCE_READBACK_CHANGED"), n.iosSimulatorSourceGap(ctx, r, "ios_simulator_source_owner_changed"))
	}
	cursor := *r.SourceCursor
	cursor.Connections = maps.Clone(cursor.Connections)
	lost := status.EventsLost || status.JournalError != "" || status.Sequence < cursor.After || (cursor.JournalID != "" && cursor.JournalID != status.JournalID)
	if status.After != cursor.After || status.HighWatermark < cursor.After || status.HighWatermark > status.Sequence || status.Through < cursor.After || status.Through > status.HighWatermark || status.More != (status.Through < status.HighWatermark) || len(status.Events) > 128 {
		return errors.Join(errors.New("IOS_SIMULATOR_CAPTURE_EVENT_PAGE_INVALID"), n.iosSimulatorSourceGap(ctx, r, "ios_simulator_source_page_invalid"))
	}
	if !lost && status.CommittedAfter != cursor.After {
		return errors.Join(errors.New("IOS_SIMULATOR_CAPTURE_CURSOR_COMMIT_UNCONFIRMED"), n.iosSimulatorSourceGap(ctx, r, "ios_simulator_source_commit_unconfirmed"))
	}
	docs := []store.Doc{}
	through := cursor.After
	for _, event := range status.Events {
		if event.Sequence != through+1 || event.Sequence > status.HighWatermark || event.Data["sessionID"] != r.SessionID || event.Data["captureID"] != r.ID || event.Data["generation"] != r.Configuration.Generation || event.Data["journalID"] != status.JournalID {
			return errors.Join(errors.New("IOS_SIMULATOR_CAPTURE_EVENT_PAGE_INVALID"), n.iosSimulatorSourceGap(ctx, r, "ios_simulator_source_page_invalid"))
		}
		eventID := fmt.Sprintf("%s:%s:%s:%d", r.ID, r.Configuration.Generation, status.JournalID, event.Sequence)
		var prior iossimcapture.Event
		_, readErr := n.DB.GetInWorkspace(ctx, "ios_simulator_capture_event", eventID, r.WorkspaceID, &prior)
		if readErr == nil {
			if captureHash(prior.Data) != captureHash(event.Data) {
				return errors.Join(errors.New("IOS_SIMULATOR_CAPTURE_EVENT_CHANGED"), n.iosSimulatorSourceGap(ctx, r, "ios_simulator_source_event_changed"))
			}
		} else if errors.Is(readErr, store.ErrNotFound) {
			docs = append(docs, store.Doc{Kind: "ios_simulator_capture_event", ID: eventID, Workspace: r.WorkspaceID, Value: event.Data, CreateOnly: true})
		} else {
			return readErr
		}
		if event.Data["event"] == "flow_selected" {
			if connectionID, ok := event.Data["connectionID"].(string); ok && connectionID != "" {
				if cursor.Connections == nil {
					cursor.Connections = map[string]string{}
				}
				cursor.Connections[connectionID] = "ios-simulator-source-event:" + eventID
			}
		}
		through = event.Sequence
	}
	if through != status.Through || (!lost && status.More && through == cursor.After) {
		return errors.Join(errors.New("IOS_SIMULATOR_CAPTURE_EVENT_PAGE_INVALID"), n.iosSimulatorSourceGap(ctx, r, "ios_simulator_source_page_invalid"))
	}
	// A changed journal cannot inherit a prior process's committed source facts.
	if cursor.JournalID == "" {
		cursor.JournalID = status.JournalID
	}
	cursor.After, cursor.HighWatermark = through, max(cursor.HighWatermark, status.HighWatermark)
	cursor.ObservedSequence = max(cursor.ObservedSequence, status.Sequence)
	cursor.ProviderCommittedAfter = status.CommittedAfter
	cursor.Drained = status.Drained && status.ActiveFlows == 0 && !status.More && through == status.Sequence && !lost
	cursor.LostEvents = cursor.LostEvents || lost || r.LostEvents
	kind := "network.ios_simulator_source_events"
	data := map[string]any{"captureSourceId": r.ID, "bindingId": r.Configuration.Generation, "sessionId": r.SessionID, "deviceId": r.DeviceID, "journalId": status.JournalID, "eventAfter": through, "highWatermark": status.HighWatermark, "providerCommittedAfter": status.CommittedAfter, "more": status.More, "drained": status.Drained}
	if lost {
		kind = "network.capture_gap"
		data["reason"] = "ios_simulator_source_events_lost"
		data["journalError"] = status.JournalError
	}
	if len(docs) == 0 && !lost && captureHash(cursor) == captureHash(*r.SourceCursor) {
		return nil
	}
	return n.saveIOSSimulatorCursor(ctx, r, cursor, docs, kind, data)
}

func (n *Netplane) saveIOSSimulatorCursor(ctx context.Context, r *iosSimulatorCaptureRecord, cursor iosSimulatorSourceCursor, docs []store.Doc, kind string, data map[string]any) error {
	var prior iosSimulatorSourceCursor
	id := iosSimulatorCursorID(r)
	revision, err := n.DB.GetInWorkspace(ctx, "ios_simulator_source_cursor", id, r.WorkspaceID, &prior)
	doc := store.Doc{Kind: "ios_simulator_source_cursor", ID: id, Workspace: r.WorkspaceID, Value: cursor}
	if errors.Is(err, store.ErrNotFound) {
		doc.CreateOnly = true
	} else if err != nil {
		return err
	} else {
		if prior.After != r.After || prior.JournalID != r.SourceCursor.JournalID || prior.StopDispatched != r.SourceCursor.StopDispatched {
			return store.ErrConflict
		}
		doc.Expected = &revision
	}
	docs = append(docs, doc)
	if err = n.DB.Batch(ctx, docs, kind, r.Configuration.Generation, data); err != nil {
		return err
	}
	r.SourceCursor, r.After, r.Connections, r.LostEvents = &cursor, cursor.After, maps.Clone(cursor.Connections), cursor.LostEvents
	return nil
}

func (n *Netplane) iosSimulatorSourceGap(ctx context.Context, r *iosSimulatorCaptureRecord, reason string) error {
	cursor := *r.SourceCursor
	cursor.LostEvents = true
	return n.saveIOSSimulatorCursor(ctx, r, cursor, nil, "network.capture_gap", map[string]any{"captureSourceId": r.ID, "bindingId": r.Configuration.Generation, "journalId": cursor.JournalID, "eventAfter": cursor.After, "highWatermark": cursor.HighWatermark, "observedSequence": cursor.ObservedSequence, "providerCommittedAfter": cursor.ProviderCommittedAfter, "reason": reason})
}

// One immutable high-watermark per collection, so newly arriving traffic cannot
// extend the operation forever. A final read acknowledges the last durable page.
func (n *Netplane) collectIOSSimulatorEvents(ctx context.Context, r *iosSimulatorCaptureRecord, action string) (iossimcapture.Status, error) {
	if err := n.loadIOSSimulatorCursor(ctx, r); err != nil {
		return iossimcapture.Status{}, err
	}
	var high uint64
	for {
		if err := ctx.Err(); err != nil {
			return iossimcapture.Status{}, err
		}
		args := []string{action}
		if action == "drain" {
			args = append(args, r.ID, r.Configuration.Generation)
		}
		args = append(args, strconv.FormatUint(r.After, 10), strconv.FormatUint(high, 10), r.SourceCursor.JournalID)
		status, err := r.Component.Run(ctx, nil, args...)
		if err != nil {
			return status, err
		}
		if status.InstalledConfiguration && !sameIOSSimulatorPublicConfiguration(status.Configuration, r.Configuration) {
			return status, errors.New("IOS_SIMULATOR_CAPTURE_CONFIGURATION_OWNER_CHANGED")
		}
		page := status.Provider
		if page == nil {
			if (r.State == "active" || r.SourceCursor.JournalID != "") && !r.SourceCursor.Drained {
				if err = n.iosSimulatorSourceGap(ctx, r, "ios_simulator_source_unread_tail"); err != nil {
					return status, err
				}
			}
			return status, nil
		}
		if high != 0 && page.HighWatermark != high {
			return status, errors.Join(errors.New("IOS_SIMULATOR_CAPTURE_HIGH_WATERMARK_CHANGED"), n.iosSimulatorSourceGap(ctx, r, "ios_simulator_source_high_watermark_changed"))
		}
		before := r.After
		if err = n.iosSimulatorEvents(ctx, r, page); err != nil {
			return status, err
		}
		high = page.HighWatermark
		if page.EventsLost || page.JournalError != "" {
			return status, nil
		}
		if !page.More && before == r.After {
			return status, nil
		}
		action = "status"
	}
}

func (n *Netplane) stopIOSSimulatorSource(ctx context.Context, r *iosSimulatorCaptureRecord) (iossimcapture.Status, error) {
	status, err := n.collectIOSSimulatorEvents(ctx, r, "drain")
	if err != nil {
		return status, err
	}
	return n.finishIOSSimulatorStop(ctx, r, status)
}

func (n *Netplane) finishIOSSimulatorStop(ctx context.Context, r *iosSimulatorCaptureRecord, status iossimcapture.Status) (iossimcapture.Status, error) {
	if status.Provider == nil {
		if !r.SourceCursor.Drained && !r.SourceCursor.LostEvents {
			if err := n.iosSimulatorSourceGap(ctx, r, "ios_simulator_source_unread_tail"); err != nil {
				return status, err
			}
		}
		// No producer remains to stop; independent readback still proves detach.
		if status.Status != 1 && status.InstalledConfiguration {
			return status, errors.New("IOS_SIMULATOR_CAPTURE_STOP_UNCONFIRMED")
		}
		return status, nil
	}
	page := status.Provider
	if !page.Drained || page.ActiveFlows != 0 {
		return status, errors.New("IOS_SIMULATOR_CAPTURE_DRAIN_UNCONFIRMED")
	}
	if r.SourceCursor.StopDispatched {
		return status, errors.New("IOS_SIMULATOR_CAPTURE_STOP_COMPLETION_UNKNOWN")
	}
	cursor := *r.SourceCursor
	cursor.StopDispatched = true
	if err := n.saveIOSSimulatorCursor(ctx, r, cursor, nil, "network.ios_simulator_source_stop_dispatch", map[string]any{"captureSourceId": r.ID, "bindingId": r.Configuration.Generation, "journalId": cursor.JournalID, "eventAfter": cursor.After, "highWatermark": page.HighWatermark, "eventsLost": cursor.LostEvents}); err != nil {
		return status, err
	}
	return r.Component.Run(ctx, nil, "stop", r.ID, r.Configuration.Generation, strconv.FormatUint(r.After, 10), strconv.FormatUint(page.HighWatermark, 10), r.SourceCursor.JournalID)
}

func (n *Netplane) iosSimulatorReadback(ctx context.Context, r *iosSimulatorCaptureRecord) (iossimcapture.Status, error) {
	status, err := n.collectIOSSimulatorEvents(ctx, r, "status")
	if err != nil {
		return status, err
	}
	if !status.InstalledConfiguration {
		if r.Pending == "configure" || r.State == "active" {
			return status, errors.New("IOS_SIMULATOR_CAPTURE_CONFIGURATION_DISAPPEARED")
		}
		r.State = "detached"
		return status, nil
	}
	if status.Configuration.CaptureID != r.ID || !sameIOSSimulatorPublicConfiguration(status.Configuration, r.Configuration) {
		return status, errors.New("IOS_SIMULATOR_CAPTURE_CONFIGURATION_OWNER_CHANGED")
	}
	if status.Status == 3 {
		if !status.Enabled || status.Provider == nil {
			return status, errors.New("IOS_SIMULATOR_CAPTURE_SOURCE_READBACK_REQUIRED")
		}
		if status.Provider.SessionID != r.SessionID {
			return status, errors.New("IOS_SIMULATOR_CAPTURE_SOURCE_READBACK_CHANGED")
		}
	}
	switch status.Status {
	case 3:
		r.State = "active"
	case 1:
		r.State = "detached"
	default:
		return status, errors.New("IOS_SIMULATOR_CAPTURE_TRANSITION_UNCONFIRMED")
	}
	return status, nil
}

func (n *Netplane) iosSimulatorOperationReadback(ctx context.Context, r *iosSimulatorCaptureRecord, action string) error {
	if action == "activate" {
		activation, err := r.Component.Run(ctx, nil, "activation-status")
		if err != nil {
			return err
		}
		active := false
		for _, p := range activation.Properties {
			if p.BundleID == iossimcapture.ProviderID && p.Enabled {
				active = true
			}
			if p.AwaitingApproval {
				return errors.New("IOS_SIMULATOR_CAPTURE_SYSTEM_APPROVAL_REQUIRED")
			}
		}
		if !active {
			return errors.New("IOS_SIMULATOR_CAPTURE_ACTIVATION_UNCONFIRMED")
		}
		return nil
	}
	status, err := n.iosSimulatorReadback(ctx, r)
	if err != nil {
		return err
	}
	switch action {
	case "configure":
		if r.State != "active" {
			return errors.New("IOS_SIMULATOR_CAPTURE_CONFIGURE_UNCONFIRMED")
		}
	case "stop":
		if r.State != "detached" {
			return errors.New("IOS_SIMULATOR_CAPTURE_STOP_UNCONFIRMED")
		}
	case "remove":
		if status.InstalledConfiguration {
			return errors.New("IOS_SIMULATOR_CAPTURE_REMOVE_UNCONFIRMED")
		}
	default:
		return errors.New("IOS_SIMULATOR_CAPTURE_OPERATION_INVALID")
	}
	return nil
}

// A missing manager alone never settles an original writer. New configure
// operations additionally require its exact terminal receipt and process exit.
func (n *Netplane) reconcileIOSSimulatorOperation(ctx context.Context, r *iosSimulatorCaptureRecord) error {
	if r.Pending == "stop" {
		if err := n.loadIOSSimulatorCursor(ctx, r); err != nil {
			return err
		}
		if !r.SourceCursor.StopDispatched {
			status, err := n.collectIOSSimulatorEvents(ctx, r, "status")
			if err != nil {
				return err
			}
			if status.Provider != nil && !status.Provider.Drained {
				if status.Provider.Draining {
					return errors.New("IOS_SIMULATOR_CAPTURE_DRAIN_UNCONFIRMED")
				}
				_, err = n.stopIOSSimulatorSource(ctx, r)
			} else {
				_, err = n.finishIOSSimulatorStop(ctx, r, status)
			}
			if err != nil {
				return err
			}
		}
	}

	if r.Pending == "configure" && r.ConfigureOperation != nil {
		observation, err := r.Component.ReadConfigure(*r.ConfigureOperation)
		if err != nil {
			return err
		}
		r.ConfigureCancelRequested = observation.CancelRequested
		r.ConfigureStage = "launching"
		if observation.Receipt != nil {
			r.ConfigureStage = observation.Receipt.Stage
		}
		if !observation.Exited {
			return iossimcapture.ErrConfigurePending
		}
		if observation.Receipt == nil || !observation.Receipt.Terminal {
			return errors.New("IOS_SIMULATOR_CAPTURE_CONFIGURE_EXIT_UNCONFIRMED")
		}
		if observation.Receipt.Outcome != "configured" {
			// A final callback + retired writer + fresh platform observation
			// can close this intent without claiming it never changed the OS.
			status, readErr := r.Component.Run(ctx, nil, "status")
			if readErr != nil {
				return readErr
			}
			if status.InstalledConfiguration {
				if _, readErr = n.iosSimulatorReadback(ctx, r); readErr != nil {
					return readErr
				}
			} else {
				r.State = "prepared"
			}
			r.ErrorCode = "IOS_SIMULATOR_CAPTURE_CONFIGURE_FAILED"
			if observation.Receipt.Outcome == "cancelled" {
				r.ErrorCode = "IOS_SIMULATOR_CAPTURE_CONFIGURE_CANCELLED"
			}
			r.Pending = ""
			return nil
		}
		if observation.ExitCode != nil && *observation.ExitCode != 0 {
			return errors.New("IOS_SIMULATOR_CAPTURE_CONFIGURE_EXIT_UNCONFIRMED")
		}
	}
	if err := n.iosSimulatorOperationReadback(ctx, r, r.Pending); err != nil {
		return err
	}
	r.Pending = ""
	return nil
}

func (n *Netplane) iosSimulatorConfigurePending(ctx context.Context, s Session, r iosSimulatorCaptureRecord) (Session, error) {
	c := s.Capture
	c.State = "preparing"
	c.Facts.Permission = "required"
	c.Facts.ProxyVerified, c.Facts.TrafficVerified, c.Facts.AppTlsVerified = false, false, false
	c.Facts.ErrorCode = "IOS_SIMULATOR_CAPTURE_CONFIGURE_PENDING"
	if r.ConfigureStage == "saving_preferences" {
		c.Facts.ErrorCode = "IOS_SIMULATOR_CAPTURE_PREFERENCES_SAVE_PENDING"
	}
	if r.ConfigureCancelRequested {
		c.Facts.ErrorCode = "IOS_SIMULATOR_CAPTURE_CONFIGURE_CANCELLATION_PENDING"
	}
	if r.ConfigureOperation != nil {
		ref := "ios-simulator-configure:" + r.ConfigureOperation.ID + ":" + r.ConfigureStage
		if !slices.Contains(c.Facts.EvidenceRefs, ref) {
			c.Facts.EvidenceRefs = append(c.Facts.EvidenceRefs, ref)
		}
	}
	return n.saveSessionCapture(ctx, s, c, "network.ios_simulator_capture_pending")
}

// Every effect has a durable intent. A lost completion keeps that intent until
// exact component/owner readback resolves it; no reset or blind retry occurs.
func (n *Netplane) operateIOSSimulator(ctx context.Context, s Session, action string, configuration *iossimcapture.Configuration, upstream ...string) (iosSimulatorCaptureRecord, error) {
	iosSimulatorOperation.Lock()
	defer iosSimulatorOperation.Unlock()
	return n.operateIOSSimulatorLocked(ctx, s, action, configuration, upstream...)
}
func (n *Netplane) operateIOSSimulatorLocked(ctx context.Context, s Session, action string, configuration *iossimcapture.Configuration, upstream ...string) (iosSimulatorCaptureRecord, error) {
	current, controlErr := captureCurrentSession(ctx, n, s.WorkspaceID, s.SessionID)
	if controlErr != nil {
		return iosSimulatorCaptureRecord{}, controlErr
	}
	if !sameSessionControl(current, s) || current.Capture.Facts.IosSimulatorCaptureID != s.Capture.Facts.IosSimulatorCaptureID {
		return iosSimulatorCaptureRecord{}, errors.New("IOS_SIMULATOR_CAPTURE_SESSION_OWNER_CHANGED")
	}
	r, revision, err := n.iosSimulatorRecord(ctx, s)
	if err != nil {
		return r, err
	}
	if r.State == "closed" {
		return r, errors.New("IOS_SIMULATOR_CAPTURE_CLOSED")
	}
	if r.Pending != "" {
		pending := r.Pending
		if pending == "configure" && r.ConfigureOperation != nil && (action == "stop" || action == "remove") {
			if err = r.Component.CancelConfigure(*r.ConfigureOperation); err != nil {
				return r, err
			}
		}
		if err = n.reconcileIOSSimulatorOperation(ctx, &r); err != nil {
			if errors.Is(err, iossimcapture.ErrConfigurePending) {
				if saveErr := n.saveIOSSimulatorRecord(ctx, r, revision, "network.ios_simulator_capture_pending"); saveErr != nil {
					return r, saveErr
				}
			}
			return r, err
		}
		if err = n.saveIOSSimulatorRecord(ctx, r, revision, "network.ios_simulator_capture_reconciled"); err != nil {
			return r, err
		}
		r, revision, err = n.iosSimulatorRecord(ctx, s)
		if err != nil {
			return r, err
		}
		if pending == action {
			if action == "configure" && r.ErrorCode != "" {
				return r, errors.New(r.ErrorCode)
			}
			switch action {
			case "configure":
				if configuration != nil && captureHash(*configuration) == captureHash(r.Configuration) && (len(upstream) == 0 || upstream[0] == r.EndpointAddress) {
					return r, nil
				}
			case "stop":
				if len(upstream) == 0 || upstream[0] == r.Configuration.Generation {
					return r, nil
				}
			case "remove":
				return r, nil
			}
		}
	}
	if action == "stop" && len(upstream) > 0 && r.Configuration.Generation != upstream[0] {
		return r, errors.New("IOS_SIMULATOR_CAPTURE_SOURCE_GENERATION_CHANGED")
	}
	if action == "configure" {
		activation, activationErr := r.Component.Run(ctx, nil, "activation-status")
		if activationErr != nil {
			return r, activationErr
		}
		active := false
		for _, p := range activation.Properties {
			if p.BundleID == iossimcapture.ProviderID && p.Enabled {
				active = true
			}
			if p.AwaitingApproval {
				return r, errors.New("IOS_SIMULATOR_CAPTURE_SYSTEM_APPROVAL_REQUIRED")
			}
		}
		if !active {
			r.Pending = "activate"
			if err = n.saveIOSSimulatorRecord(ctx, r, revision, "network.ios_simulator_capture_activation_intent"); err != nil {
				return r, err
			}
			_, err = r.Component.Run(ctx, nil, "activate")
			if err != nil {
				return r, err
			}
			r.Pending = ""
			if err = n.saveIOSSimulatorRecord(ctx, r, revision+1, "network.ios_simulator_capture_activated"); err != nil {
				return r, err
			}
			r, revision, err = n.iosSimulatorRecord(ctx, s)
			if err != nil {
				return r, err
			}
		}
		if r.State == "active" {
			return r, errors.New("IOS_SIMULATOR_CAPTURE_DETACH_BEFORE_SWITCH")
		}
		if configuration == nil || configuration.CaptureID != r.ID || configuration.SessionID != s.SessionID {
			return r, errors.New("IOS_SIMULATOR_CAPTURE_CONFIGURATION_REQUIRED")
		}
		r.Configuration = *configuration
		r.After = 0
		r.Connections = nil
		r.SourceCursor = nil
		if len(upstream) > 0 {
			r.EndpointAddress = upstream[0]
		}
		bridgePort, bridgeErr := n.configureIOSSimulatorBridge(r, r.EndpointAddress)
		if bridgeErr != nil {
			return r, bridgeErr
		}
		r.Configuration.ProxyPort = bridgePort
	}
	if action == "stop" || action == "remove" {
		n.fenceIOSSimulatorBridge(r.ID)
	}
	r.Pending = action
	if action == "configure" {
		operation, operationErr := r.Component.NewConfigureOperation(n.DB.Root, store.ID("ios_simulator_configure"), r.Configuration)
		if operationErr != nil {
			return r, operationErr
		}
		if r.ConfigureOperation != nil {
			r.ConfigureHistory = append(r.ConfigureHistory, *r.ConfigureOperation)
		}
		r.ConfigureOperation, r.ConfigureStage, r.ConfigureCancelRequested, r.ErrorCode = &operation, "launching", false, ""
	}
	if err = n.saveIOSSimulatorRecord(ctx, r, revision, "network.ios_simulator_capture_operation_intent"); err != nil {
		return r, err
	}
	var result iossimcapture.Status
	switch action {
	case "configure":
		err = r.Component.LaunchConfigure(ctx, r.Configuration, *r.ConfigureOperation, func(operation iossimcapture.ConfigureOperation) error {
			r.ConfigureOperation = &operation
			if saveErr := n.saveIOSSimulatorRecord(ctx, r, revision+1, "network.ios_simulator_capture_writer_admitted"); saveErr != nil {
				return saveErr
			}
			return nil
		})
		if err != nil {
			var launch *iossimcapture.ConfigureLaunchError
			if errors.As(err, &launch) {
				r.Pending, r.ConfigureStage, r.ErrorCode = "", "launch_failed", launch.Error()
				if saveErr := n.saveIOSSimulatorRecord(ctx, r, revision+1, "network.ios_simulator_capture_launch_failed"); saveErr != nil {
					return r, errors.Join(err, saveErr)
				}
			}
			return r, err
		}
		return r, iossimcapture.ErrConfigurePending
	case "stop":
		result, err = n.stopIOSSimulatorSource(ctx, &r)
	case "remove":
		result, err = r.Component.Run(ctx, nil, "remove", r.ID, r.Configuration.Generation)
	default:
		err = errors.New("IOS_SIMULATOR_CAPTURE_OPERATION_INVALID")
	}
	if err != nil {
		return r, err
	}
	if action == "stop" && result.Provider == nil && !r.SourceCursor.Drained {
		r.LostEvents = true
	}
	if err = n.iosSimulatorOperationReadback(ctx, &r, action); err != nil {
		return r, err
	}
	r.Pending = ""
	revision++
	err = n.saveIOSSimulatorRecord(ctx, r, revision, "network.ios_simulator_capture_operation_completed")
	return r, err
}

func (n *Netplane) authorizeIOSSimulatorCapture(ctx context.Context, s Session) (Session, error) {
	r, _, err := n.iosSimulatorRecord(ctx, s)
	if err != nil {
		return s, err
	}
	if s.Capture.Scope.Authority.Kind == "definition" {
		// Prove activation and endpoint configuration, then release all App producers
		// before a Run borrows the frozen definition grant.
		if r.State != "active" {
			if r, err = n.operateIOSSimulator(ctx, s, "configure", &r.Configuration); err != nil {
				if errors.Is(err, iossimcapture.ErrConfigurePending) {
					return n.verifyIOSSimulatorCapture(ctx, s)
				}
				return s, err
			}
		}
		if _, err = n.operateIOSSimulator(ctx, s, "stop", nil); err != nil {
			return s, err
		}
	} else if r.State != "active" {
		if r, err = n.operateIOSSimulator(ctx, s, "configure", &r.Configuration); err != nil {
			if errors.Is(err, iossimcapture.ErrConfigurePending) {
				return n.verifyIOSSimulatorCapture(ctx, s)
			}
			return s, err
		}
	}
	return n.verifyIOSSimulatorCapture(ctx, s)
}
func (n *Netplane) verifyIOSSimulatorCapture(ctx context.Context, s Session) (Session, error) {
	iosSimulatorOperation.Lock()
	defer iosSimulatorOperation.Unlock()
	r, revision, err := n.iosSimulatorRecord(ctx, s)
	if err != nil {
		return s, err
	}
	if r.Pending != "" || r.State != "prepared" && r.State != "closed" {
		if r.Pending != "" {
			err = n.reconcileIOSSimulatorOperation(ctx, &r)
		} else {
			_, err = n.iosSimulatorReadback(ctx, &r)
		}
		if errors.Is(err, iossimcapture.ErrConfigurePending) {
			if err = n.saveIOSSimulatorRecord(ctx, r, revision, "network.ios_simulator_capture_pending"); err != nil {
				return s, err
			}
			return n.iosSimulatorConfigurePending(ctx, s, r)
		}
		if err != nil {
			return s, err
		}
		if err = n.saveIOSSimulatorRecord(ctx, r, revision, "network.ios_simulator_capture_readback"); err != nil {
			return s, err
		}
	}
	if s.Owner.Kind == "manual" && s.Handover.ManualCapture.ScopeHash == "" && s.Capture.Scope.Authority.Kind == "definition" && r.Pending == "" && r.State == "active" && r.ErrorCode == "" {
		r, err = n.operateIOSSimulatorLocked(ctx, s, "stop", nil)
		if err != nil {
			return s, err
		}
	}
	c := s.Capture
	c.Facts.ProxyVerified = r.State == "active"
	c.Facts.ErrorCode = r.ErrorCode
	c.State, c.Facts.Permission = "authorization_required", "required"
	if r.ErrorCode == "" && c.Grant.ScopeHash == c.ScopeHash && (r.State == "active" || r.State == "detached") {
		c.State, c.Facts.Permission = "ready", "granted"
		if r.State == "active" && c.Scope.Authority.Kind == "manual" {
			c.State = "active"
		}
	}
	c.Facts.ConfiguredScope = contracts.NetworkCaptureScope{}
	if r.State == "active" {
		c.Facts.ConfiguredScope = contracts.NetworkCaptureScope{Kind: "apps", AppIDs: slices.Clone(r.Configuration.Targets[0].AppIDs)}
	}
	c.Facts.TrafficVerified = false
	c.Facts.AppTlsVerified = false
	c.Facts.SourceStrength = "connection"
	if !r.LostEvents {
		var after, high int64
		for {
			rows, h, more, readErr := n.DB.NetworkRows(ctx, "flow", s.WorkspaceID, "binding", s.BindingID, after, high, 100, true, nil)
			if readErr != nil {
				return s, readErr
			}
			high = h
			for _, row := range rows {
				var summary contracts.NetworkFlowSummary
				if readErr = json.Unmarshal(row.Body, &summary); readErr != nil {
					return s, readErr
				}
				var flow contracts.Flow
				if _, readErr = n.DB.GetInWorkspace(ctx, "flow", summary.FlowID, s.WorkspaceID, &flow); readErr != nil {
					return s, readErr
				}
				transport := flow.TransportFacts
				if flow.SessionID != s.SessionID || flow.BindingID != s.BindingID || transport == nil || transport.CaptureSourceID != r.ID || r.Connections[transport.NativeConnectionID] == "" {
					continue
				}
				c.Facts.TrafficVerified = true
				c.Facts.SourceStrength = "targetApp"
				if transport.Protocol == "tls" && flow.SourceLevel == "L3" {
					c.Facts.AppTlsVerified = true
				}
				for _, ref := range []string{"flow:" + flow.FlowID, r.Connections[transport.NativeConnectionID]} {
					if !slices.Contains(c.Facts.EvidenceRefs, ref) {
						c.Facts.EvidenceRefs = append(c.Facts.EvidenceRefs, ref)
					}
				}
			}
			if !more || c.Facts.AppTlsVerified {
				break
			}
			after = rows[len(rows)-1].Sequence
		}
	}
	return n.saveSessionCapture(ctx, s, c, "network.ios_simulator_capture_verified")
}
func (n *Netplane) stopIOSSimulatorCapture(ctx context.Context, s Session) error {
	r, _, err := n.iosSimulatorRecord(ctx, s)
	if err != nil {
		return err
	}
	if r.State == "closed" || r.State == "prepared" && r.Pending == "" {
		return nil
	}
	_, err = n.operateIOSSimulator(ctx, s, "stop", nil, r.Configuration.Generation)
	return err
}
func (n *Netplane) closeIOSSimulatorSessionCapture(ctx context.Context, workspace, id string, shutdown bool) error {
	var s Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", id, workspace, &s); err != nil {
		return err
	}
	if !isIOSSimulatorCapture(s) {
		return nil
	}
	if !shutdown && s.Owner.Kind == "run" {
		return errors.New("SESSION_BORROWED")
	}
	iosSimulatorOperation.Lock()
	defer iosSimulatorOperation.Unlock()
	r, _, err := n.iosSimulatorRecord(ctx, s)
	if err != nil || r.State == "closed" {
		return err
	}
	detached := false
	if s.Owner.Kind == "manual" && r.Pending == "configure" && r.ConfigureOperation != nil &&
		(!shutdown || r.SourceRetirement != nil && r.SourceRetirement.DetachedConfiguration != nil) {
		observer, resolveErr := iossimcapture.Resolve(ctx)
		if resolveErr != nil {
			return resolveErr
		}
		independentAbsence := observer.Identity != r.Component.Identity
		if !independentAbsence {
			observation, readErr := r.Component.ReadConfigure(*r.ConfigureOperation)
			if readErr != nil {
				return readErr
			}
			if observation.Exited {
				_, absenceErr := observer.ObserveConfigurationAbsent(ctx)
				if absenceErr == nil {
					independentAbsence = true
				} else if !errors.Is(absenceErr, iossimcapture.ErrConfigurationPresent) {
					return absenceErr
				}
			}
		}
		if independentAbsence {
			r, err = n.retireAbsentIOSSimulatorSource(ctx, s, r, observer, !shutdown)
			if err != nil {
				return err
			}
			detached = true
		}
	}
	if !detached {
		if r.SourceRetirement != nil || r.Pending == "configure" && r.ConfigureOperation == nil {
			r, err = n.retireUnknownIOSSimulatorSource(ctx, s, r, !shutdown)
			if err != nil {
				return err
			}
		} else {
			if r.Pending != "" {
				if _, err = n.operateIOSSimulatorLocked(ctx, s, "stop", nil); err != nil {
					return err
				}
				r, _, err = n.iosSimulatorRecord(ctx, s)
				if err != nil {
					return err
				}
			}
			status, err := r.Component.Run(ctx, nil, "status")
			if err != nil {
				return err
			}
			if status.InstalledConfiguration {
				if _, err = n.operateIOSSimulatorLocked(ctx, s, "stop", nil); err != nil {
					return err
				}
			}
			if status.InstalledConfiguration {
				if _, err = n.operateIOSSimulatorLocked(ctx, s, "remove", nil); err != nil {
					return err
				}
			}
		}
	}

	if err = n.closeIOSSimulatorBridge(ctx, r.ID); err != nil {
		return err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	r, revision, err := n.iosSimulatorRecord(ctx, s)
	if err != nil {
		return err
	}
	var owner iosSimulatorOwner
	or, err := n.DB.Get(ctx, "ios_simulator_capture_owner", iosSimulatorOwnerID, &owner)
	if err != nil {
		return err
	}
	if owner.CaptureID != r.ID || owner.WorkspaceID != workspace || owner.SessionID != id {
		return errors.New("IOS_SIMULATOR_CAPTURE_OWNER_CHANGED")
	}
	resource := iosSimulatorResource(r)
	cr, err := n.DB.GetInWorkspace(ctx, "closure", resource.ResourceID, workspace, &resource)
	if err != nil {
		return err
	}
	if r.SourceRetirement != nil && !iosSimulatorSourceRetired(r) {
		return errors.New("IOS_SIMULATOR_CAPTURE_SOURCE_RETIREMENT_UNCONFIRMED")
	}
	r.State = "closed"
	if r.SourceRetirement == nil {
		r.Pending = ""
	}
	r.ProofRef = "ios-simulator-source-closed:" + captureHash(r)
	resource.Status, resource.ProofRef = "closed", r.ProofRef
	return n.DB.Batch(ctx, []store.Doc{{Kind: "ios_simulator_capture", ID: r.ID, Workspace: workspace, Value: r, Expected: &revision}, {Kind: "ios_simulator_capture_owner", ID: iosSimulatorOwnerID, Value: iosSimulatorOwner{}, Expected: &or}, {Kind: "closure", ID: resource.ResourceID, Workspace: workspace, Value: resource, Expected: &cr}}, "network.ios_simulator_capture_closed", r.Configuration.Generation, map[string]any{"captureSourceId": r.ID, "captureSourceRetired": true, "bindingId": r.Configuration.Generation, "proofRef": r.ProofRef, "eventsLost": r.LostEvents})
}
func (n *Netplane) iosSimulatorCaptureProofLocked(ctx context.Context, s Session) ([]store.Doc, error) {
	r, revision, err := n.iosSimulatorRecord(ctx, s)
	if err != nil {
		return nil, err
	}
	var c contracts.ResourceClosure
	cr, err := n.DB.GetInWorkspace(ctx, "closure", iosSimulatorResource(r).ResourceID, s.WorkspaceID, &c)
	if err != nil {
		return nil, err
	}
	if r.State != "closed" || r.Pending != "" && !iosSimulatorSourceRetired(r) || r.ProofRef == "" || c.Status != "closed" || c.ProofRef != r.ProofRef {
		return nil, errors.New("IOS_SIMULATOR_CAPTURE_CLEANUP_REQUIRED")
	}
	return []store.Doc{{Kind: "ios_simulator_capture", ID: r.ID, Workspace: s.WorkspaceID, Expected: &revision, ReadOnly: true}, {Kind: "closure", ID: c.ResourceID, Workspace: s.WorkspaceID, Expected: &cr, ReadOnly: true}}, nil
}
func (n *Netplane) iosSimulatorCaptureAdmissionLocked(ctx context.Context, s Session) ([]store.Doc, error) {
	r, revision, err := n.iosSimulatorRecord(ctx, s)
	if err != nil {
		return nil, err
	}
	if r.Pending != "" || r.State != "detached" && r.State != "closed" {
		return nil, errors.New("IOS_SIMULATOR_CAPTURE_DETACH_REQUIRED")
	}
	var owner iosSimulatorOwner
	or, ownerErr := n.DB.Get(ctx, "ios_simulator_capture_owner", iosSimulatorOwnerID, &owner)
	if ownerErr != nil {
		return nil, ownerErr
	}
	if owner.CaptureID != r.ID || owner.SessionID != s.SessionID || owner.WorkspaceID != s.WorkspaceID {
		return nil, errors.New("IOS_SIMULATOR_CAPTURE_OWNER_CHANGED")
	}
	return []store.Doc{{Kind: "ios_simulator_capture_owner", ID: iosSimulatorOwnerID, Expected: &or, ReadOnly: true}, {Kind: "ios_simulator_capture", ID: r.ID, Workspace: s.WorkspaceID, Expected: &revision, ReadOnly: true}}, nil
}
func (n *Netplane) iosSimulatorMaterials(ctx context.Context, s Session) (contracts.NetworkCaptureMaterials, error) {
	ca, err := ReadHostCA(n.DB)
	if err != nil {
		return contracts.NetworkCaptureMaterials{}, err
	}
	return contracts.NetworkCaptureMaterials{Platform: "ios", CaDer: base64.StdEncoding.EncodeToString(ca.Cert.Raw), GuideHtml: "<!doctype html><meta charset=utf-8><p>Install this stable host CA using xcrun simctl keychain &lt;exact-simulator-UUID&gt; add-root-cert ca.cer. CA installation, source configuration, and actual target App HTTPS acceptance are separate facts. Certificate pinning is preserved.</p>", Sha256: map[string]string{"ca.cer": digest.Hash(ca.Cert.Raw)}, Installed: false, TrustVerified: false}, nil
}

func iosSimulatorSetupSteps() []string {
	return []string{"Build the reviewed provider using engine/internal/proxyroute/iossimcapture/build.py. Its preflight reports the existing Apple Development identity, cached paid Xcode team and exact missing macOS profiles/capabilities.", "Provision dev.vilox.simulatorcapture and dev.vilox.simulatorcapture.provider on the same team with app-proxy-provider Network Extension and shared TEAMID.dev.vilox.simulatorcapture App Group; the host additionally needs System Extension install. Local Apple Development signing is supported; Developer ID is a distribution alternative.", "Sign using the two exact profiles, install the containing app under /Applications, and explicitly configure VILOX_IOS_SIMULATOR_CAPTURE_APP to that signed bundle. Vilox verifies its embedded build identity and code signature before use.", "Authorize the frozen NetworkSession App/simulator scope. The controller requests normal macOS system-extension approval and configures only matched source audit tokens. UDP/QUIC, unidentifiable delegated flows and unknown protocols are not HTTP capture; HTTPS acceptance still needs actual App traffic."}
}
func (n *Netplane) startIOSSimulatorAttempt(ctx context.Context, s Session, b contracts.Binding) error {
	if s.Owner.Kind != "run" || s.Owner.RunID != b.OwnerID || s.Capture.GrantedRunID != b.OwnerID || s.Capture.Scope.Authority.DefinitionHash != s.Owner.DefinitionHash || s.Capture.Grant.ScopeHash != s.Capture.ScopeHash {
		return errors.New("NETWORK_CAPTURE_RUN_SCOPE_CHANGED")
	}
	var d contracts.Device
	if _, err := n.DB.Get(ctx, "device", s.DeviceID, &d); err != nil {
		return err
	}
	if d.BootIdentity != s.Capture.Scope.BootIdentity || d.ConnectionGeneration != s.Capture.Scope.ConnectionGeneration || d.PlatformIdentityRef != s.Capture.Scope.DeviceIdentity {
		return errors.New("NETWORK_CAPTURE_DEVICE_IDENTITY_CHANGED")
	}
	var endpoint contracts.NetworkAttemptEndpoint
	if _, err := n.DB.GetInWorkspace(ctx, "network_endpoint", b.EndpointID, s.WorkspaceID, &endpoint); err != nil {
		return err
	}
	if endpoint.State != "active" || endpoint.BindingID != b.BindingID || endpoint.SessionID != s.SessionID || endpoint.RunID != b.OwnerID || endpoint.AttemptID != b.AttemptID || endpoint.DefinitionHash != s.Owner.DefinitionHash || endpoint.AppID == "" || !slices.Contains(s.Capture.Scope.Requested.AppIDs, endpoint.AppID) {
		return errors.New("NETWORK_ENDPOINT_OWNER_CHANGED")
	}
	r, _, err := n.iosSimulatorRecord(ctx, s)
	if err != nil {
		return err
	}
	_, portText, err := net.SplitHostPort(endpoint.HostAddress)
	if err != nil {
		return err
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		return err
	}
	configuration := r.Configuration
	configuration.Generation = b.BindingID
	_ = port
	configuration.Targets = []iossimcapture.Target{{SimulatorID: d.DebugTarget, AppIDs: []string{endpoint.AppID}}}
	r, err = n.operateIOSSimulator(ctx, s, "configure", &configuration, endpoint.HostAddress)
	if errors.Is(err, iossimcapture.ErrConfigurePending) {
		return n.awaitIOSSimulatorConfigure(ctx, s, r)
	}
	return err
}
func (n *Netplane) detachIOSSimulatorAttempt(ctx context.Context, s Session, endpoint contracts.NetworkAttemptEndpoint) error {
	r, _, err := n.iosSimulatorRecord(ctx, s)
	if err != nil {
		return err
	}
	if r.State == "detached" || r.State == "closed" {
		return nil
	}
	if r.Configuration.Generation != endpoint.BindingID || endpoint.SessionID != s.SessionID || endpoint.RunID != s.Owner.RunID {
		return errors.New("IOS_SIMULATOR_CAPTURE_ATTEMPT_OWNER_CHANGED")
	}
	return n.stopIOSSimulatorCapture(ctx, s)
}
func (n *Netplane) restoreIOSSimulatorManual(ctx context.Context, s Session) (Session, error) {
	manual := s.Handover.ManualCapture
	if manual.ScopeHash == "" {
		return n.verifyIOSSimulatorCapture(ctx, s)
	}
	if manual.Grant.ScopeHash != manual.ScopeHash || manual.Grant.ApprovedBy != s.Owner.PrincipalID || manual.Scope.Requested.Kind != "apps" {
		return s, errors.New("NETWORK_CAPTURE_MANUAL_SCOPE_CHANGED")
	}
	var principal authz.Principal
	if _, err := n.DB.Get(ctx, "principal", s.Owner.PrincipalID, &principal); err != nil {
		return s, err
	}
	if principal.Revoked {
		return n.verifyIOSSimulatorCapture(ctx, s)
	}
	if principal.ExpiresAt != "" {
		expiry, parseErr := time.Parse(time.RFC3339Nano, principal.ExpiresAt)
		if parseErr != nil {
			return s, parseErr
		}
		if !time.Now().Before(expiry) {
			return n.verifyIOSSimulatorCapture(ctx, s)
		}
	}
	var d contracts.Device
	if _, err := n.DB.Get(ctx, "device", s.DeviceID, &d); err != nil {
		return s, err
	}
	if d.BootIdentity != manual.Scope.BootIdentity || d.ConnectionGeneration != manual.Scope.ConnectionGeneration || d.PlatformIdentityRef != manual.Scope.DeviceIdentity {
		return n.verifyIOSSimulatorCapture(ctx, s)
	}
	r, _, err := n.iosSimulatorRecord(ctx, s)
	if err != nil {
		return s, err
	}
	_, portText, err := net.SplitHostPort(s.Address)
	if err != nil {
		return s, err
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		return s, err
	}
	configuration := r.Configuration
	configuration.Generation = s.BindingID
	_ = port
	configuration.Targets = []iossimcapture.Target{{SimulatorID: d.DebugTarget, AppIDs: slices.Clone(manual.Scope.Requested.AppIDs)}}
	r, err = n.operateIOSSimulator(ctx, s, "configure", &configuration, s.Address)
	if errors.Is(err, iossimcapture.ErrConfigurePending) {
		err = n.awaitIOSSimulatorConfigure(ctx, s, r)
	}
	if err != nil {
		return s, err
	}
	return n.verifyIOSSimulatorCapture(ctx, s)
}

func sameIOSSimulatorPublicConfiguration(a, b iossimcapture.Configuration) bool {
	a.IngressToken = ""
	b.IngressToken = ""
	return captureHash(a) == captureHash(b)
}

func (n *Netplane) awaitIOSSimulatorConfigure(ctx context.Context, s Session, original iosSimulatorCaptureRecord) error {
	if original.ConfigureOperation == nil {
		return errors.New("IOS_SIMULATOR_CAPTURE_CONFIGURE_EXIT_UNCONFIRMED")
	}
	if err := original.Component.WaitConfigure(ctx, *original.ConfigureOperation); err != nil {
		return err
	}
	iosSimulatorOperation.Lock()
	defer iosSimulatorOperation.Unlock()
	r, revision, err := n.iosSimulatorRecord(ctx, s)
	if err != nil {
		return err
	}
	if r.ConfigureOperation == nil || r.ConfigureOperation.ID != original.ConfigureOperation.ID {
		return errors.New("IOS_SIMULATOR_CAPTURE_OPERATION_OWNER_CHANGED")
	}
	if r.Pending == "configure" {
		if err = n.reconcileIOSSimulatorOperation(ctx, &r); err != nil {
			return err
		}
		if err = n.saveIOSSimulatorRecord(ctx, r, revision, "network.ios_simulator_capture_reconciled"); err != nil {
			return err
		}
	}
	if r.ErrorCode != "" {
		return errors.New(r.ErrorCode)
	}
	if r.Pending != "" || r.State != "active" {
		return errors.New("IOS_SIMULATOR_CAPTURE_CONFIGURE_UNCONFIRMED")
	}
	return nil
}
