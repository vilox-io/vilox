package netplane

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/authz"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/url"
	"slices"
	"strconv"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/proxyroute/iossimcapture"
	"dev.vilox/engine/internal/store"
)

// One registry owns the manager; every capture retains an independent lease,
// source journal and original operation. UI/device ownership is not shared.
type hostCaptureRecord struct {
	StoppedLoss                                     *hostCaptureStoppedLoss `json:",omitempty"`
	Connections                                     map[string]string
	ID, WorkspaceID, SessionID, DeviceID, ScopeHash string
	Component                                       iossimcapture.Component
	Registry                                        iossimcapture.RegistryIdentity
	Configuration                                   iossimcapture.Configuration
	State, Pending                                  string
	SourceOperationID                               string
	BridgeJoinedAt                                  string
	SourceCursor                                    *hostCaptureSourceCursor
	After                                           uint64
	LostEvents                                      bool
	ProofRef, EndpointAddress, ErrorCode            string
	ConfigureOperation                              *iossimcapture.ConfigureOperation
	ConfigureHistory                                []iossimcapture.ConfigureOperation
	OperationRequest                                *iossimcapture.RegistryRequest
	LastResult                                      *iossimcapture.Status
	ConfigureStage                                  string
	ConfigureCancelRequested                        bool
	Retirement                                      *hostCaptureEntryRetirement
	RegistryShutdown                                *hostCaptureRegistryRetirement
	SourceRetirement                                *hostCaptureSourceRetirement
}

func isHostCapture(s Session) bool { return s.Capture.Facts.HostCaptureID != "" }
func hostCaptureResource(r hostCaptureRecord) contracts.ResourceClosure {
	return contracts.ResourceClosure{ResourceID: r.ID + ":source", Kind: "host_capture", OwnerScope: "manual", OwnerID: r.SessionID, DeviceID: r.DeviceID, Critical: true, Status: "pending", Metadata: map[string]any{"captureId": r.ID, "scopeHash": r.ScopeHash, "componentIdentity": r.Component.Identity}}
}
func (n *Netplane) hostCaptureRecord(ctx context.Context, s Session) (hostCaptureRecord, int64, error) {
	var r hostCaptureRecord
	revision, err := n.DB.GetInWorkspace(ctx, "host_capture", s.Capture.Facts.HostCaptureID, s.WorkspaceID, &r)
	if err == nil && (r.ID != s.Capture.Facts.HostCaptureID || r.WorkspaceID != s.WorkspaceID || r.SessionID != s.SessionID || r.DeviceID != s.DeviceID || r.ScopeHash != s.Capture.ScopeHash) {
		err = errors.New("HOST_CAPTURE_OWNER_CHANGED")
	}
	if err == nil && (r.Registry.RegistryID == "" || r.Registry.RegistryEpoch == "") {
		err = errors.New("HOST_CAPTURE_REGISTRY_SOURCE_REQUIRED")
	}
	if err == nil {
		err = n.loadHostCaptureCursor(ctx, &r)
	}
	return r, revision, err
}
func (n *Netplane) saveHostCaptureRecord(ctx context.Context, r hostCaptureRecord, revision int64, event string) error {
	return n.DB.Batch(ctx, []store.Doc{{Kind: "host_capture", ID: r.ID, Workspace: r.WorkspaceID, Value: r, Expected: &revision}}, event, r.ID, nil)
}

// The simulator shares Mac loopback with test fixtures and local app services.
// Only loopback destinations owned by this definition's verified device routes
// belong to its capture. Other local traffic stays on the original system path.
func (n *Netplane) hostCaptureLoopbackEndpoints(ctx context.Context, scope contracts.NetworkCaptureAuthorityScope, d contracts.Device) ([]string, error) {
	endpoints := []string{}
	if scope.Authority.Kind != "definition" {
		return endpoints, nil
	}
	var definition contracts.CollectedDefinition
	_, err := n.DB.GetInWorkspace(ctx, "definition", scope.Authority.DefinitionHash, scope.WorkspaceID, &definition)
	if errors.Is(err, store.ErrNotFound) {
		// Exploration definitions have no prepared test fixture routes.
		return endpoints, nil
	}
	if err != nil {
		return nil, err
	}
	for _, fixture := range []struct{ config, origin, proof string }{
		{"labPreparation", "deviceOrigin", "proofRef"},
		{"tlsFixture", "origin", "routeProofRef"},
	} {
		config, _ := definition.Config[fixture.config].(map[string]any)
		devices, _ := config["devices"].(map[string]any)
		receipt, _ := devices[d.DeviceID].(map[string]any)
		if receipt == nil {
			continue
		}
		origin, _ := receipt[fixture.origin].(string)
		uri, err := url.Parse(origin)
		if err != nil || uri.Host == "" {
			return nil, errors.New("HOST_CAPTURE_FIXTURE_ORIGIN_INVALID")
		}
		endpoint := iossimcapture.LoopbackEndpoint(uri.Host)
		if endpoint == "" {
			continue
		}
		id, _ := receipt["routeId"].(string)
		proof, _ := receipt[fixture.proof].(string)
		if id == "" || proof == "" || n.HostRoutes == nil {
			return nil, errors.New("HOST_CAPTURE_FIXTURE_ROUTE_REQUIRED")
		}
		route, err := n.HostRoutes.Get(ctx, scope.WorkspaceID, id)
		if err != nil {
			return nil, err
		}
		if route.State != "ready" || route.Kind != "direct" || route.RouteID != id || route.ProofRef != proof ||
			route.DeviceOrigin != origin || route.DeviceID != d.DeviceID || route.PlatformIdentityRef != d.PlatformIdentityRef ||
			route.ConnectionGeneration != d.ConnectionGeneration || route.BootIdentity != d.BootIdentity {
			return nil, errors.New("HOST_CAPTURE_FIXTURE_ROUTE_CHANGED")
		}
		endpoints = append(endpoints, endpoint)
	}
	slices.Sort(endpoints)
	return slices.Compact(endpoints), nil
}

func (n *Netplane) prepareHostCapture(ctx context.Context, s Session, scope contracts.NetworkCaptureAuthorityScope, d contracts.Device) (Session, error) {
	target, err := n.hostCaptureTarget(ctx, d, scope.Requested)
	if err != nil {
		return s, err
	}
	if len(scope.ServiceIDs) != 0 {
		return s, errors.New("HOST_CAPTURE_EXACT_SOURCE_REQUIRED")
	}
	loopbackEndpoints, err := n.hostCaptureLoopbackEndpoints(ctx, scope, d)
	if err != nil {
		return s, err
	}
	component, err := iossimcapture.Resolve(ctx)
	if err != nil {
		return s, err
	}
	for {
		if err = n.waitHostCaptureRegistryIdle(ctx); err != nil {
			return s, err
		}
		release, acquireErr := n.hostCaptureRegistryGate.acquire(ctx)
		if acquireErr != nil {
			return s, acquireErr
		}
		prepared, retry, prepareErr := func() (Session, bool, error) {
			defer release()
			n.hostCaptureRegistryMu.Lock()
			defer n.hostCaptureRegistryMu.Unlock()
			n.mu.Lock()
			defer n.mu.Unlock()
			var current Session
			revision, err := n.DB.GetInWorkspace(ctx, "network_session", s.SessionID, s.WorkspaceID, &current)
			if err != nil {
				return s, false, err
			}
			if captureHash(current) != captureHash(s) {
				return s, false, store.ErrConflict
			}
			l := n.listeners[s.SessionID]
			if !listenerLive(l) || l.current == nil || l.current.Info.BindingID != s.BindingID || l.closing || l.retiring {
				return s, false, errors.New("HOST_CAPTURE_LISTENER_REQUIRED")
			}
			_, portText, err := net.SplitHostPort(s.Address)
			if err != nil {
				return s, false, err
			}
			port, err := strconv.ParseUint(portText, 10, 16)
			if err != nil || port == 0 {
				return s, false, errors.New("HOST_CAPTURE_ENDPOINT_REQUIRED")
			}
			registry, registryDoc, err := n.reserveHostCaptureRegistry(ctx, component)
			if errors.Is(err, errHostCaptureRegistryMutationPending) {
				return s, true, err
			}
			if err != nil {
				return s, false, err
			}
			id := store.ID("host_capture")
			r := hostCaptureRecord{ID: id, WorkspaceID: s.WorkspaceID, SessionID: s.SessionID, DeviceID: s.DeviceID, ScopeHash: captureHash(scope), Component: component, Registry: registry.Identity, State: "prepared", Configuration: iossimcapture.Configuration{SessionID: s.SessionID, CaptureID: id, Generation: s.BindingID, ProxyHost: "127.0.0.1", ProxyPort: uint16(port), Targets: []iossimcapture.Target{target}, LoopbackEndpoints: loopbackEndpoints}}
			bridge, bridgeErr := n.newHostCaptureBridgeLocked(s, id)
			if bridgeErr != nil {
				return s, false, bridgeErr
			}
			r.EndpointAddress = s.Address
			r.Configuration.IngressToken = bridge.token
			r.Configuration.ProxyPort = uint16(bridge.listener.Addr().(*net.TCPAddr).Port)
			lease := newHostCaptureLease(r)
			registry.Entries[id] = hostCaptureRegistryMember{WorkspaceID: s.WorkspaceID, SessionID: s.SessionID, DeviceID: s.DeviceID}
			registryDoc.Value = registry
			c := contracts.NetworkSessionCapture{State: "authorization_required", Scope: scope, ScopeHash: r.ScopeHash, CreatedAt: store.Now(), UpdatedAt: store.Now(), Facts: contracts.NetworkCaptureFacts{Platform: d.Platform, Permission: "required", SourceStrength: "connection", HostCaptureID: id, ResourceIDs: []string{hostCaptureResource(r).ResourceID}, EvidenceRefs: []string{"host-capture-component:" + component.Identity}}}
			s.Capture = c
			err = n.DB.Batch(ctx, []store.Doc{registryDoc, {Kind: "host_capture_lease", ID: id, Workspace: s.WorkspaceID, Value: lease, CreateOnly: true}, {Kind: "host_capture", ID: id, Workspace: s.WorkspaceID, Value: r, CreateOnly: true}, {Kind: "network_session", ID: s.SessionID, Workspace: s.WorkspaceID, Value: s, Expected: &revision}, {Kind: "closure", ID: hostCaptureResource(r).ResourceID, Workspace: s.WorkspaceID, Value: hostCaptureResource(r), CreateOnly: true}}, "network.host_capture_prepared", id, nil)
			if err == nil {
				l.session = s
			} else {
				_ = bridge.listener.Close()
				delete(n.hostCaptureBridges, id)
			}
			return s, false, err
		}()
		if retry {
			continue
		}
		return prepared, prepareErr
	}
}

// The cursor and its source events commit in the same DB transaction. The
// provider receives only this durable cursor, never an in-memory page position.
// A separate generation-owned document avoids advancing the capture operation's
// revision while it is waiting for a platform effect/readback.
type hostCaptureSourceCursor struct {
	SessionID, CaptureID, Generation, JournalID, BuildIdentity     string
	After, HighWatermark, ObservedSequence, ProviderCommittedAfter uint64
	Drained, LostEvents                                            bool
	Connections                                                    map[string]string
	TCPConnections                                                 map[string]hostCaptureTCPConnectionRefs
	Checkpoints                                                    map[string]hostCaptureCheckpointEventRefs
	SourcePages                                                    []hostCaptureSourcePageRef
}

type hostCaptureEventPublication struct {
	connectionID, eventID string
	event                 iossimcapture.Event
}

type hostCapturePageTiming struct {
	Read                   iossimcapture.RegistryReadTiming `json:"read"`
	After                  uint64                           `json:"after"`
	HighWatermark          uint64                           `json:"highWatermark"`
	Through                uint64                           `json:"through"`
	EventCount             int                              `json:"eventCount"`
	WireBytes              int                              `json:"wireBytes"`
	RunRegistryTotalNs     int64                            `json:"runRegistryTotalNs"`
	EventMaterializationNs int64                            `json:"eventMaterializationNs"`
	PagePublicationNs      int64                            `json:"pagePublicationNs"`
	Outcome                string                           `json:"outcome"`
}

type hostCapturePageTimingKey struct{}

type hostCaptureCollectionTiming struct {
	CaptureID              string                           `json:"captureId"`
	Generation             string                           `json:"generation"`
	SourceOperationID      string                           `json:"sourceOperationId"`
	JournalID              string                           `json:"journalId"`
	AfterBefore            uint64                           `json:"afterBefore"`
	After                  uint64                           `json:"after"`
	Through                uint64                           `json:"through"`
	CollectorTotalNs       int64                            `json:"collectorTotalNs"`
	ReaderInitializationNs int64                            `json:"readerInitializationNs"`
	ReaderInitialization   iossimcapture.RegistryReadTiming `json:"readerInitialization"`
	Outcome                string                           `json:"outcome"`
	ReadCount              int                              `json:"readCount"`
	EventCount             int                              `json:"eventCount"`
	DroppedSpans           int                              `json:"droppedSpans"`
	Spans                  []hostCapturePageTiming          `json:"spans"`
}

func hostCaptureCursorID(r *hostCaptureRecord) string {
	return r.ID + ":" + r.Configuration.Generation + ":" + r.SourceOperationID
}

func (n *Netplane) loadHostCaptureCursor(ctx context.Context, r *hostCaptureRecord) error {
	var cursor hostCaptureSourceCursor
	_, err := n.DB.GetInWorkspace(ctx, "host_capture_source_cursor", hostCaptureCursorID(r), r.WorkspaceID, &cursor)
	if errors.Is(err, store.ErrNotFound) {
		cursor = hostCaptureSourceCursor{SessionID: r.SessionID, CaptureID: r.ID, Generation: r.Configuration.Generation, After: r.After, Connections: maps.Clone(r.Connections)}
	} else if err != nil {
		return err
	}
	if cursor.SessionID != r.SessionID || cursor.CaptureID != r.ID || cursor.Generation != r.Configuration.Generation {
		return errors.New("HOST_CAPTURE_CURSOR_OWNER_CHANGED")
	}
	r.SourceCursor = &cursor
	r.After, r.Connections = cursor.After, maps.Clone(cursor.Connections)
	r.LostEvents = r.LostEvents || cursor.LostEvents
	return nil
}

func (n *Netplane) hostCaptureEvents(ctx context.Context, r *hostCaptureRecord, status *iossimcapture.ProviderStatus) error {
	timing, _ := ctx.Value(hostCapturePageTimingKey{}).(*hostCapturePageTiming)
	if status == nil {
		return nil
	}
	if status.SessionID != r.SessionID || status.CaptureID != r.ID || status.Generation != r.Configuration.Generation || status.JournalID == "" || status.Registry.RegistryID != r.Registry.RegistryID || status.Registry.RegistryEpoch != r.Registry.RegistryEpoch || status.Registry.ProviderEpoch != r.Registry.ProviderEpoch || status.ConfigurationHash != iossimcapture.ConfigurationIdentity(r.Configuration) {
		return errors.Join(errors.New("HOST_CAPTURE_SOURCE_READBACK_CHANGED"), n.hostCaptureSourceGap(ctx, r, "host_capture_source_owner_changed"))
	}
	cursor := *r.SourceCursor
	cursor.Connections = maps.Clone(cursor.Connections)
	cursor.TCPConnections = maps.Clone(cursor.TCPConnections)
	cursor.Checkpoints = cloneHostCaptureCheckpointRefs(cursor.Checkpoints)
	cursor.SourcePages = append([]hostCaptureSourcePageRef(nil), cursor.SourcePages...)
	if status.BuildIdentity == "" {
		return errors.Join(errors.New("HOST_CAPTURE_BUILD_IDENTITY_REQUIRED"), n.hostCaptureSourceGap(ctx, r, "host_capture_source_owner_changed"))
	}
	buildChanged := cursor.BuildIdentity != "" && cursor.BuildIdentity != status.BuildIdentity
	lost := status.EventsLost || status.JournalError != "" || status.Sequence < cursor.After || (cursor.JournalID != "" && cursor.JournalID != status.JournalID) || buildChanged
	if status.After != cursor.After || status.HighWatermark < cursor.After || status.HighWatermark > status.Sequence || status.Through < cursor.After || status.Through > status.HighWatermark || status.More != (status.Through < status.HighWatermark) || len(status.Events) > 128 {
		return errors.Join(errors.New("HOST_CAPTURE_EVENT_PAGE_INVALID"), n.hostCaptureSourceGap(ctx, r, "host_capture_source_page_invalid"))
	}
	if !lost && status.CommittedAfter != cursor.After {
		return errors.Join(errors.New("HOST_CAPTURE_CURSOR_COMMIT_UNCONFIRMED"), n.hostCaptureSourceGap(ctx, r, "host_capture_source_commit_unconfirmed"))
	}
	docs := []store.Doc{}
	publications := []hostCaptureEventPublication{}
	var wirePage bytes.Buffer
	wirePage.WriteByte('[')
	through := cursor.After
	for i, event := range status.Events {
		if event.Sequence != through+1 || event.Sequence > status.HighWatermark || event.Data["sessionID"] != r.SessionID || event.Data["captureID"] != r.ID || event.Data["generation"] != r.Configuration.Generation || event.Data["journalID"] != status.JournalID || event.Data["registryID"] != r.Registry.RegistryID || event.Data["registryEpoch"] != r.Registry.RegistryEpoch || event.Data["providerEpoch"] != r.Registry.ProviderEpoch || event.Data["configurationHash"] != iossimcapture.ConfigurationIdentity(r.Configuration) {
			return errors.Join(errors.New("HOST_CAPTURE_EVENT_PAGE_INVALID"), n.hostCaptureSourceGap(ctx, r, "host_capture_source_page_invalid"))
		}
		raw, err := event.MarshalJSON()
		if err != nil {
			return err
		}
		if i != 0 {
			wirePage.WriteByte(',')
		}
		wirePage.Write(raw)
		eventID := fmt.Sprintf("%s:%s:%s:%d", r.ID, r.Configuration.Generation, status.JournalID, event.Sequence)
		var prior iossimcapture.Event
		_, readErr := n.DB.GetInWorkspace(ctx, "host_capture_event", eventID, r.WorkspaceID, &prior)
		if readErr == nil {
			if captureHash(prior.Data) != captureHash(event.Data) {
				return errors.Join(errors.New("HOST_CAPTURE_EVENT_CHANGED"), n.hostCaptureSourceGap(ctx, r, "host_capture_source_event_changed"))
			}
		} else if errors.Is(readErr, store.ErrNotFound) {
			docs = append(docs, store.Doc{Kind: "host_capture_event", ID: eventID, Workspace: r.WorkspaceID, Value: event.Data, CreateOnly: true})
		} else {
			return readErr
		}
		connectionID, _ := event.Data["connectionID"].(string)
		if event.Data["event"] == "flow_selected" {
			if err := hostCaptureFlowTarget(r.Configuration, event.Data); err != nil {
				return errors.Join(err, n.hostCaptureSourceGap(ctx, r, "host_capture_target_proof_changed"))
			}
		}
		name, _ := event.Data["event"].(string)
		if connectionID != "" && (name == "flow_selected" || name == "ingress_connected" || name == "flow_closed") {
			if !nativeCaptureConnectionIDValid(connectionID) {
				return errors.Join(errors.New("HOST_CAPTURE_TCP_EVENT_IDENTITY_INVALID"), n.hostCaptureSourceGap(ctx, r, "host_capture_tcp_connection_index_invalid"))
			}
			if _, ok := event.Data["transport"].(string); !ok {
				return errors.Join(errors.New("HOST_CAPTURE_TCP_TRANSPORT_MISSING"), n.hostCaptureSourceGap(ctx, r, "host_capture_tcp_connection_index_invalid"))
			}
		}
		tcp := event.Data["transport"] == "tcp"
		if name == "flow_selected" || tcp && (name == "ingress_connected" || name == "flow_closed") {
			if readErr == nil {
				if !tcp {
					original, _, err := n.loadHostCaptureSourceEvent(ctx, r.WorkspaceID, hostCaptureLiveReadOwner(r), status.JournalID, event.Sequence, eventID, cursor.Connections[connectionID])
					if err != nil {
						return err
					}
					if captureHash(original.Data) != captureHash(event.Data) {
						return errors.New("HOST_CAPTURE_EVENT_CHANGED")
					}
					through = event.Sequence
					continue
				}
				refs := cursor.TCPConnections[connectionID]
				ref := refs.Selected
				if name == "ingress_connected" {
					ref = refs.Connected
				} else if name == "flow_closed" {
					ref = refs.Closed
				}
				original, err := n.loadHostCaptureTCPEvent(ctx, r.WorkspaceID, hostCaptureLiveReadOwner(r), status.JournalID, ref)
				if err != nil {
					return err
				}
				if ref.EventID != eventID || captureHash(original.Data) != captureHash(event.Data) ||
					name == "flow_selected" && cursor.Connections[connectionID] != ref.EvidenceID {
					return errors.New("HOST_CAPTURE_TCP_EVENT_REFERENCE_CHANGED")
				}
			} else {
				publications = append(publications, hostCaptureEventPublication{connectionID, eventID, event})
			}
		}
		through = event.Sequence
	}
	wirePage.WriteByte(']')
	if timing != nil {
		timing.WireBytes = wirePage.Len()
	}
	if through != status.Through || (!lost && status.More && through == cursor.After) {
		return errors.Join(errors.New("HOST_CAPTURE_EVENT_PAGE_INVALID"), n.hostCaptureSourceGap(ctx, r, "host_capture_source_page_invalid"))
	}
	// A changed journal cannot inherit a prior process's committed source facts.
	if cursor.JournalID == "" {
		cursor.JournalID = status.JournalID
	}
	if cursor.BuildIdentity == "" && !lost {
		cursor.BuildIdentity = status.BuildIdentity
	}
	cursor.After, cursor.HighWatermark = through, max(cursor.HighWatermark, status.HighWatermark)
	cursor.ObservedSequence = max(cursor.ObservedSequence, status.Sequence)
	cursor.ProviderCommittedAfter = status.CommittedAfter
	cursor.Drained = status.Drained && status.CallbacksJoined && status.ActiveFlows == 0 && !status.More && through == status.Sequence && !lost
	cursor.LostEvents = cursor.LostEvents || lost || r.LostEvents
	kind := "network.host_capture_source_events"
	data := map[string]any{"captureSourceId": r.ID, "sessionId": r.SessionID, "deviceId": r.DeviceID, "journalId": status.JournalID, "eventAfter": through, "highWatermark": status.HighWatermark, "providerCommittedAfter": status.CommittedAfter, "more": status.More, "drained": status.Drained}
	if lost {
		kind = "network.capture_gap"
		data["reason"] = "host_capture_source_events_lost"
		data["journalError"] = status.JournalError
	}
	if len(docs) == 0 && !lost && captureHash(cursor) == captureHash(*r.SourceCursor) {
		return nil
	}
	return n.saveHostCaptureCursor(ctx, r, cursor, docs, kind, data, publications, wirePage.Bytes())
}

func (n *Netplane) saveHostCaptureCursor(ctx context.Context, r *hostCaptureRecord, cursor hostCaptureSourceCursor, docs []store.Doc, kind string, data map[string]any, publications []hostCaptureEventPublication, wirePage []byte) error {
	timing, _ := ctx.Value(hostCapturePageTimingKey{}).(*hostCapturePageTiming)
	var prior hostCaptureSourceCursor
	id := hostCaptureCursorID(r)
	revision, err := n.DB.GetInWorkspace(ctx, "host_capture_source_cursor", id, r.WorkspaceID, &prior)
	doc := store.Doc{Kind: "host_capture_source_cursor", ID: id, Workspace: r.WorkspaceID, Value: cursor}
	if errors.Is(err, store.ErrNotFound) {
		doc.CreateOnly = true
	} else if err != nil {
		return err
	} else {
		if prior.After != r.After || prior.JournalID != r.SourceCursor.JournalID {
			return store.ErrConflict
		}
		doc.Expected = &revision
	}
	birth, err := n.hostCaptureBirthBinding(ctx, hostCaptureLiveReadOwner(r))
	if err != nil {
		return err
	}
	data["bindingId"], data["generation"] = birth.BindingID, r.Configuration.Generation
	if len(wirePage) <= 2 {
		started := time.Now()
		err = n.DB.Batch(ctx, append(docs, doc), kind, birth.BindingID, data)
		if timing != nil {
			timing.PagePublicationNs += time.Since(started).Nanoseconds()
		}
	} else {
		// One original page fits the stage-write bound while event docs and the
		// complete cursor still publish in the same guarded transaction.
		writes := []evidence.StageWrite{{Kind: hostCaptureSourceEventEvidenceKind, Body: wirePage}}
		var indexErr error
		indexReason := "host_capture_tcp_connection_index_invalid"
		started := time.Now()
		_, release, publishErr := n.Evidence.PutStagePinned(ctx, r.WorkspaceID, writes, func(items []contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
			if len(items) != 1 || items[0].WorkspaceID != r.WorkspaceID || items[0].Kind != hostCaptureSourceEventEvidenceKind || items[0].Hash != digest.Hash(wirePage) {
				return nil, nil, errors.New("HOST_CAPTURE_SOURCE_PAGE_EVIDENCE_CHANGED")
			}
			for _, publication := range publications {
				if indexErr = indexHostCaptureTCPEvent(&cursor, publication.connectionID, publication.eventID, publication.event, items[0]); indexErr != nil {
					return nil, nil, indexErr
				}
				if publication.event.Data["event"] == "flow_selected" {
					if cursor.Connections == nil {
						cursor.Connections = map[string]string{}
					}
					cursor.Connections[publication.connectionID] = items[0].EvidenceID
				}
			}
			var originals []iossimcapture.Event
			if err := contracts.DecodeJSON(wirePage, &originals); err != nil {
				return nil, nil, err
			}
			if len(originals) == 0 || originals[0].Sequence != r.After+1 || originals[len(originals)-1].Sequence != cursor.After {
				return nil, nil, errors.New("HOST_CAPTURE_SOURCE_PAGE_RANGE_CHANGED")
			}
			for _, original := range originals {
				if indexErr = indexHostCaptureCheckpointEvent(&cursor, r, original, items[0]); indexErr != nil {
					indexReason = "host_capture_checkpoint_index_invalid"
					return nil, nil, indexErr
				}
			}
			cursor.SourcePages = append(cursor.SourcePages, hostCaptureSourcePageRef{First: originals[0].Sequence, Through: cursor.After, EvidenceID: items[0].EvidenceID, SHA256: items[0].Hash})
			doc.Value = cursor
			return append(docs, doc), []store.EventData{{Workspace: r.WorkspaceID, Kind: kind, Subject: birth.BindingID, Data: data}}, nil
		})
		if timing != nil {
			timing.PagePublicationNs += time.Since(started).Nanoseconds()
		}
		if publishErr == nil {
			release()
		} else if indexErr != nil {
			return errors.Join(publishErr, n.hostCaptureSourceGap(ctx, r, indexReason))
		}
		err = publishErr
	}
	if err != nil {
		return err
	}
	r.SourceCursor, r.After, r.Connections, r.LostEvents = &cursor, cursor.After, maps.Clone(cursor.Connections), cursor.LostEvents
	return nil
}

// The producer's immutable birth is recorded before dispatch. Later rule heads
// add associations but cannot relabel this journal or its original gaps.
func (n *Netplane) hostCaptureBirthBinding(ctx context.Context, r hostCaptureReadOwner) (contracts.Binding, error) {
	rows, err := n.DB.NetworkSourceBindings(ctx, r.WorkspaceID, captureRootSourceID(r.ID, r.Configuration.Generation))
	if err != nil {
		return contracts.Binding{}, err
	}
	var birthID, revision string
	for _, row := range rows {
		if row.SourceID != captureRootSourceID(r.ID, r.Configuration.Generation) || row.CaptureID != r.ID || row.SourceGeneration != r.Configuration.Generation || row.SessionID != r.SessionID || row.DeviceID != r.DeviceID || row.SourceBindingID == "" || row.SourceRulesGeneration == "" || row.TunnelID != "" || row.NativeConnectionID != "" || birthID != "" && (row.SourceBindingID != birthID || row.SourceRulesGeneration != revision) {
			return contracts.Binding{}, errors.New("HOST_CAPTURE_SOURCE_BIRTH_CHANGED")
		}
		birthID, revision = row.SourceBindingID, row.SourceRulesGeneration
	}
	if birthID == "" {
		return contracts.Binding{}, errors.New("HOST_CAPTURE_SOURCE_BIRTH_MISSING")
	}
	var birth contracts.Binding
	if _, err = n.DB.GetInWorkspace(ctx, "binding", birthID, r.WorkspaceID, &birth); err != nil {
		return birth, err
	}
	if birth.BindingID != birthID || birth.Revision != revision || birth.SessionID != r.SessionID || birth.DeviceID != r.DeviceID {
		return birth, errors.New("HOST_CAPTURE_SOURCE_BIRTH_CHANGED")
	}
	return birth, nil
}

func (n *Netplane) hostCaptureSourceGap(ctx context.Context, r *hostCaptureRecord, reason string) error {
	cursor := *r.SourceCursor
	cursor.LostEvents = true
	return n.saveHostCaptureCursor(ctx, r, cursor, nil, "network.capture_gap", map[string]any{"captureSourceId": r.ID, "journalId": cursor.JournalID, "eventAfter": cursor.After, "highWatermark": cursor.HighWatermark, "observedSequence": cursor.ObservedSequence, "providerCommittedAfter": cursor.ProviderCommittedAfter, "reason": reason}, nil, nil)
}

// One immutable high-watermark per collection, so newly arriving traffic cannot
// extend the operation forever. A final read acknowledges the last durable page.
func (n *Netplane) collectHostCaptureEvents(ctx context.Context, r *hostCaptureRecord, action string) (iossimcapture.Status, error) {
	if action != "status" {
		return iossimcapture.Status{}, errors.New("HOST_CAPTURE_READ_ONLY_QUERY_REQUIRED")
	}
	return n.collectHostCaptureEventPages(ctx, r, 0)
}

// A checkpoint already identifies its immutable seal frontier. Reading it
// must not select a later watermark containing unrelated post-cut traffic.
func (n *Netplane) collectHostCaptureEventPages(ctx context.Context, r *hostCaptureRecord, through uint64) (result iossimcapture.Status, collectErr error) {
	return n.collectHostCaptureJournal(ctx, r, through, "")
}

// During failed-release settlement we only need to import through the
// original release record, not the unrelated traffic accumulated since then.
func (n *Netplane) collectHostCaptureJournal(ctx context.Context, r *hostCaptureRecord, through uint64, releasedCheckpoint string) (result iossimcapture.Status, collectErr error) {
	started := time.Now()
	var spans [32]hostCapturePageTiming
	readCount, eventCount := 0, 0
	var readerInitializationNs int64
	var readerInitialization iossimcapture.RegistryReadTiming
	afterBefore := r.After
	defer func() {
		outcome := "completed"
		if collectErr != nil {
			outcome = "failed"
		}
		journalID := ""
		if r.SourceCursor != nil {
			journalID = r.SourceCursor.JournalID
		}
		// Inclusive spans are nested. Publication includes its queue and DB work;
		// controller execution includes startup, preferences, IPC and output.
		// No per-event logging or persistence is added to the measured path.
		summary := hostCaptureCollectionTiming{
			CaptureID: r.ID, Generation: r.Configuration.Generation,
			SourceOperationID: r.SourceOperationID, JournalID: journalID,
			AfterBefore: afterBefore, After: r.After, Through: through,
			CollectorTotalNs: time.Since(started).Nanoseconds(), Outcome: outcome,
			ReaderInitializationNs: readerInitializationNs, ReaderInitialization: readerInitialization,
			ReadCount: readCount, EventCount: eventCount,
			DroppedSpans: max(0, readCount-len(spans)),
			Spans:        spans[:min(readCount, len(spans))],
		}
		raw, err := json.Marshal(summary)
		if err != nil {
			slog.Warn("Host capture journal collection timing unavailable", "reason", "metadata_encode_failed")
			return
		}
		slog.Info("Host capture journal collection timing", "summary", string(raw))
	}()
	if err := n.loadHostCaptureCursor(ctx, r); err != nil {
		return iossimcapture.Status{}, err
	}
	if through != 0 && r.After >= through || releasedCheckpoint != "" && r.SourceCursor.Checkpoints[releasedCheckpoint].Released.EventID != "" {
		return iossimcapture.Status{}, nil
	}
	if err := ctx.Err(); err != nil {
		return iossimcapture.Status{}, err
	}
	initialRequest := n.hostCaptureRequest(*r, "status")
	initialRequest.JournalID = r.SourceCursor.JournalID
	initializationStarted := time.Now()
	reader, err := r.Component.NewRegistryReader(iossimcapture.WithRegistryReadTiming(ctx, &readerInitialization), initialRequest)
	readerInitializationNs = time.Since(initializationStarted).Nanoseconds()
	if err != nil {
		return iossimcapture.Status{}, err
	}
	high := through
	for {
		if err := ctx.Err(); err != nil {
			return iossimcapture.Status{}, err
		}
		request := n.hostCaptureRequest(*r, "status")
		request.After, request.HighWatermark, request.JournalID = r.After, high, r.SourceCursor.JournalID
		pageCtx := ctx
		var timing *hostCapturePageTiming
		if readCount < len(spans) {
			timing = &spans[readCount]
			timing.After, timing.HighWatermark, timing.Outcome = r.After, high, "read_failed"
			pageCtx = context.WithValue(ctx, hostCapturePageTimingKey{}, timing)
			pageCtx = iossimcapture.WithRegistryReadTiming(pageCtx, &timing.Read)
		}
		readCount++
		readStarted := time.Now()
		status, err := reader.Read(pageCtx, request)
		if timing != nil {
			timing.RunRegistryTotalNs = time.Since(readStarted).Nanoseconds()
		}
		if err != nil {
			return status, err
		}
		if timing != nil {
			timing.Outcome = "readback_validation_failed"
		}
		if err = hostCaptureStatusOwner(*r, status); err != nil {
			return status, err
		}
		page := status.Provider
		if page == nil {
			return status, errors.New("HOST_CAPTURE_SOURCE_READBACK_REQUIRED")
		}
		if high != 0 && page.HighWatermark != high {
			return status, errors.New("HOST_CAPTURE_HIGH_WATERMARK_CHANGED")
		}
		before := r.After
		eventCount += len(page.Events)
		if timing != nil {
			timing.HighWatermark, timing.Through = page.HighWatermark, page.Through
			timing.EventCount, timing.Outcome = len(page.Events), "materialization_failed"
		}
		materializationStarted := time.Now()
		err = n.hostCaptureEvents(pageCtx, r, page)
		if timing != nil {
			timing.EventMaterializationNs = time.Since(materializationStarted).Nanoseconds()
		}
		if err != nil {
			return status, err
		}
		if timing != nil {
			timing.Outcome = "completed"
		}
		high = page.HighWatermark
		if page.EventsLost || page.JournalError != "" || !page.More && (through != 0 || before == r.After) || releasedCheckpoint != "" && r.SourceCursor.Checkpoints[releasedCheckpoint].Released.EventID != "" {
			return status, nil
		}
	}
}

// Recording and request boundaries observe the already active producer. They
// drain only its finite journal watermark, never configure or start a source.
func (n *Netplane) syncHostCaptureAttempt(ctx context.Context, s Session, binding contracts.Binding) error {
	return n.syncHostCaptureAttemptThrough(ctx, s, binding, 0)
}

func (n *Netplane) syncHostCaptureAttemptThrough(ctx context.Context, s Session, binding contracts.Binding, through uint64) error {
	unlock := n.lockHostCapture(s.Capture.Facts.HostCaptureID)
	defer unlock()
	return n.syncHostCaptureAttemptThroughLocked(ctx, s, binding, through)
}

func (n *Netplane) syncHostCaptureAttemptThroughLocked(ctx context.Context, s Session, binding contracts.Binding, through uint64) error {
	r, _, err := n.hostCaptureRecord(ctx, s)
	if err != nil {
		return err
	}
	if r.Configuration.Generation != binding.BindingID || binding.SessionID != s.SessionID || binding.DeviceID != s.DeviceID || binding.OwnerScope != "run" || binding.OwnerID != s.Owner.RunID {
		return errors.New("HOST_CAPTURE_ATTEMPT_OWNER_CHANGED")
	}
	if err = n.hostCaptureAttemptAdmission(ctx, s.WorkspaceID, binding, r); err != nil {
		return err
	}
	if through != 0 {
		if r.After >= through {
			return n.hostCaptureAttemptAdmission(ctx, s.WorkspaceID, binding, r)
		}
	}
	status, err := n.collectHostCaptureEventPages(ctx, &r, through)
	if err != nil {
		return err
	}
	if !status.EntryPresent || status.EntryState != "active" || !status.Enabled || status.Status != 3 {
		return errors.New("HOST_CAPTURE_NOT_RUNNING")
	}
	return n.hostCaptureAttemptAdmission(ctx, s.WorkspaceID, binding, r)
}

func (n *Netplane) hostCaptureAttemptAdmission(ctx context.Context, workspace string, binding contracts.Binding, r hostCaptureRecord) error {
	n.mu.Lock()
	l := n.listeners[binding.SessionID]
	if !listenerLive(l) || l.workspaceID != workspace || l.current == nil || l.current.Info.BindingID != binding.BindingID || !l.current.Info.Ready || l.current.Info.State != "active" {
		n.mu.Unlock()
		return errors.New("HOST_CAPTURE_ATTEMPT_OWNER_CHANGED")
	}
	live := l.current
	source := captureIngressSource{Owner: contracts.NativeNetworkCaptureOwner{NetworkSessionID: r.SessionID, DeviceID: r.DeviceID, CaptureID: r.ID, Generation: r.Configuration.Generation}, PlanHash: r.ID}
	err := n.hostCaptureActiveRequestAdmissionLocked(l, source)
	n.mu.Unlock()
	if err != nil {
		return err
	}
	_, err = n.attemptScopeGuards(ctx, workspace, live)
	return err
}

func hostCaptureStatusOwner(r hostCaptureRecord, status iossimcapture.Status) error {
	if status.Registry.RegistryID != r.Registry.RegistryID || status.Registry.RegistryEpoch != r.Registry.RegistryEpoch ||
		r.Registry.ProviderEpoch != "" && status.Registry.ProviderEpoch != r.Registry.ProviderEpoch ||
		status.ConfigurationHash != iossimcapture.ConfigurationIdentity(r.Configuration) ||
		!sameHostCapturePublicConfiguration(status.Configuration, r.Configuration) {
		return errors.New("HOST_CAPTURE_SOURCE_READBACK_CHANGED")
	}
	if !status.EntryPresent && !status.Removed {
		return errors.New("HOST_CAPTURE_ENTRY_MISSING")
	}
	return nil
}

func (n *Netplane) hostCaptureReadback(ctx context.Context, r *hostCaptureRecord) (iossimcapture.Status, error) {
	status, err := n.collectHostCaptureEvents(ctx, r, "status")
	if err != nil {
		return status, err
	}
	switch status.EntryState {
	case "active":
		if !status.EntryPresent || !status.Enabled || status.Status != 3 || status.Provider == nil || !n.hostCaptureBridgeAdmitted(*r) {
			return status, errors.New("HOST_CAPTURE_SOURCE_READBACK_REQUIRED")
		}
		r.State = "active"
	case "detached":
		if status.Provider == nil || !status.Provider.Drained || !status.Provider.CallbacksJoined {
			return status, errors.New("HOST_CAPTURE_DRAIN_UNCONFIRMED")
		}
		r.State = "detached"
	case "removed":
		if !status.Removed || status.EntryTerminal == nil {
			return status, errors.New("HOST_CAPTURE_REMOVE_UNCONFIRMED")
		}
		r.State = "removed"
	default:
		return status, errors.New("HOST_CAPTURE_TRANSITION_UNCONFIRMED")
	}
	return status, nil
}

// Only the original writer and its exact provider operation may settle an
// effect. Neither manager absence nor another entry's status is a receipt.
func (n *Netplane) reconcileHostCaptureOperation(ctx context.Context, r *hostCaptureRecord) error {
	if r.Pending == "" {
		return nil
	}
	if r.ConfigureOperation == nil || r.OperationRequest == nil {
		return errors.New("HOST_CAPTURE_ORIGINAL_WRITER_UNCONFIRMED")
	}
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
		return errors.New("HOST_CAPTURE_OPERATION_EXIT_UNCONFIRMED")
	}
	receipt := observation.Receipt
	if observation.BeforeEffectsFailure != nil && hostCaptureCheckpointWriter(r.Pending) {
		if err := n.rejectHostCaptureCheckpointBeforeEffects(ctx, r, observation); err != nil {
			return err
		}
		return observation.BeforeEffectsFailure
	}
	if observation.BeforeEffectsFailure != nil && r.Pending == "add" && r.OperationRequest.Bootstrap && r.Registry.ProviderEpoch == "" && r.Registry.RegistryRevision == 0 && r.State == "prepared" {
		if err := n.rejectHostCaptureBeforeEffects(ctx, *r, observation); err != nil {
			return err
		}
		return observation.BeforeEffectsFailure
	}
	if receipt.Outcome != "completed" || receipt.Result == nil {
		if r.Pending == "checkpoint-release" && receipt.Outcome == "failed" && hostCaptureCheckpointReleaseRejection(receipt.ErrorDomain) {
			return n.settleHostCaptureFailedCheckpoint(ctx, r, observation)
		}
		// A terminal child failure is still not proof that its provider request did
		// not commit. Query only that original provider operation; never resend it.
		query := *r.OperationRequest
		query.Action, query.Configuration, query.Bootstrap, query.Checkpoint = "operation-status", nil, false, nil
		status, readErr := r.Component.RunRegistry(ctx, query)
		if readErr == nil && status.OperationID == r.ConfigureOperation.ID && status.OperationState == "completed" {
			return n.completeHostCaptureOperation(ctx, r, status)
		}
		// The provider keeps no "never applied" receipt for a request it did not
		// admit, so the owner settles only from the provider's current state.
		return n.settleHostCaptureUnconfirmedOperation(ctx, r, observation)
	}
	if observation.ExitCode != nil && *observation.ExitCode != 0 {
		return errors.New("HOST_CAPTURE_OPERATION_EXIT_UNCONFIRMED")
	}
	return n.completeHostCaptureOperation(ctx, r, *receipt.Result)
}

// A terminal child without a completed provider receipt settles only from a
// read-only observation of the provider that proves what the original request
// did. Remove, and an add whose own readback was lost, stay unconfirmed: their
// effect cannot be told apart from a committed one.
func (n *Netplane) settleHostCaptureUnconfirmedOperation(ctx context.Context, r *hostCaptureRecord, observation iossimcapture.ConfigureObservation) error {
	switch r.Pending {
	case "add":
		return n.settleRejectedHostCaptureAdd(ctx, r, observation)
	case "drain", "stop":
		return n.settleHostCaptureSourceStop(ctx, r)
	}
	return errors.New("HOST_CAPTURE_OPERATION_UNCONFIRMED")
}

// Drain and stop are idempotent and target one entry, so the entry's own status
// proves the outcome. The provider admits a drain on its serial queue and moves
// the entry out of "active" in that same block, so no status read can observe an
// admitted drain on an active entry. Drained is the effect either operation
// produces, a draining entry is still being settled by the provider, and an
// active, enabled entry that is neither draining nor drained, still on the
// journal the owner recorded, never admitted the request. The journal sequence
// is no evidence: live traffic advances it regardless of a drain.
func (n *Netplane) settleHostCaptureSourceStop(ctx context.Context, r *hostCaptureRecord) error {
	if err := n.loadHostCaptureCursor(ctx, r); err != nil {
		return err
	}
	journalID := r.SourceCursor.JournalID
	status, err := n.collectHostCaptureEvents(ctx, r, "status")
	if err != nil {
		return err
	}
	page := status.Provider
	switch {
	case page == nil || !status.EntryPresent:
	case status.EntryState == "detached" && page.Drained && page.CallbacksJoined && page.ActiveFlows == 0:
		r.State = "detached"
		if r.Pending == "drain" {
			r.State = "drained"
		}
		r.Registry = status.Registry
		return n.commitHostCaptureOperation(ctx, r, status)
	case page.Draining:
		return iossimcapture.ErrConfigurePending
	case status.EntryState == "active" && status.Enabled && status.Status == 3 && journalID != "" && page.JournalID == journalID && !page.Draining && !page.Drained && !page.EventsLost && page.JournalError == "":
		return n.releaseHostCaptureUnappliedOperation(ctx, r)
	}
	return errors.New("HOST_CAPTURE_OPERATION_UNCONFIRMED")
}

// The provider rejected this add before changing the registry when it reports a
// rejection other than a lost readback, the registry revision and membership
// are those the request was built against, and no entry of this capture exists.
// A committed add always advances the revision.
func (n *Netplane) settleRejectedHostCaptureAdd(ctx context.Context, r *hostCaptureRecord, observation iossimcapture.ConfigureObservation) error {
	receipt, request := observation.Receipt, r.OperationRequest
	if receipt.LastStage != "dispatching_registry_operation" || receipt.ErrorDomain == "" || receipt.ErrorDomain == "REGISTRY_OPERATION_READBACK_UNCONFIRMED" || request.Registry.ProviderEpoch == "" {
		return errors.New("HOST_CAPTURE_OPERATION_UNCONFIRMED")
	}
	var registry hostCaptureRegistry
	if _, err := n.DB.Get(ctx, "host_capture_registry", hostCaptureRegistryID, &registry); err != nil {
		return err
	}
	// A registry entry is reserved at prepare time; the provider holds only the
	// members that completed their add.
	held := 0
	for id := range registry.Entries {
		if id == r.ID {
			continue
		}
		var member hostCaptureRecord
		if _, err := n.DB.Get(ctx, "host_capture", id, &member); err != nil {
			return err
		}
		if member.State == "active" || member.State == "drained" || member.State == "detached" {
			held++
		}
	}
	status, err := r.Component.RunRegistry(ctx, iossimcapture.RegistryRequest{Action: "status", Registry: request.Registry})
	if err != nil {
		return err
	}
	if status.Registry != request.Registry || status.EntryCount != held {
		return errors.New("HOST_CAPTURE_OPERATION_UNCONFIRMED")
	}
	observation.BeforeEffectsFailure = &iossimcapture.ConfigureBeforeEffectsError{Domain: receipt.ErrorDomain, Code: receipt.ErrorCode}
	if err = n.rejectHostCaptureBeforeEffects(ctx, *r, observation); err != nil {
		return err
	}
	return observation.BeforeEffectsFailure
}

func (n *Netplane) hostCaptureConfigurePending(ctx context.Context, s Session, r hostCaptureRecord) (Session, error) {
	c := s.Capture
	c.State = "preparing"
	c.Facts.Permission = "required"
	c.Facts.ProxyVerified, c.Facts.TrafficVerified, c.Facts.AppTlsVerified = false, false, false
	c.Facts.ErrorCode = "HOST_CAPTURE_CONFIGURE_PENDING"
	if r.ConfigureStage == "saving_preferences" {
		c.Facts.ErrorCode = "HOST_CAPTURE_PREFERENCES_SAVE_PENDING"
	}
	if r.ConfigureCancelRequested {
		c.Facts.ErrorCode = "HOST_CAPTURE_CONFIGURE_CANCELLATION_PENDING"
	}
	if r.ConfigureOperation != nil {
		ref := "ios-simulator-configure:" + r.ConfigureOperation.ID + ":" + r.ConfigureStage
		if !slices.Contains(c.Facts.EvidenceRefs, ref) {
			c.Facts.EvidenceRefs = append(c.Facts.EvidenceRefs, ref)
		}
	}
	return n.saveSessionCapture(ctx, s, c, "network.host_capture_pending")
}

// Every effect has a durable intent. A lost completion keeps that intent until
// exact component/owner readback resolves it; no reset or blind retry occurs.
func (n *Netplane) operateHostCapture(ctx context.Context, s Session, action string, configuration *iossimcapture.Configuration, upstream ...string) (hostCaptureRecord, error) {
	unlock := n.lockHostCapture(s.Capture.Facts.HostCaptureID)
	defer unlock()
	return n.operateHostCaptureLocked(ctx, s, action, configuration, upstream...)
}
func (n *Netplane) operateHostCaptureLocked(ctx context.Context, s Session, action string, configuration *iossimcapture.Configuration, upstream ...string) (hostCaptureRecord, error) {
	current, err := captureCurrentSession(ctx, n, s.WorkspaceID, s.SessionID)
	if err != nil {
		return hostCaptureRecord{}, err
	}
	if !sameSessionControl(current, s) || current.Capture.Facts.HostCaptureID != s.Capture.Facts.HostCaptureID {
		return hostCaptureRecord{}, errors.New("HOST_CAPTURE_SESSION_OWNER_CHANGED")
	}
	r, _, err := n.hostCaptureRecord(ctx, s)
	if err != nil {
		return r, err
	}
	if r.Pending != "" {
		pending := r.Pending
		if err = n.reconcileHostCaptureOperation(ctx, &r); err != nil {
			return r, err
		}
		r, _, err = n.hostCaptureRecord(ctx, s)
		if err != nil {
			return r, err
		}
		if pending == "add" && action == "configure" && configuration != nil && sameHostCapturePublicConfiguration(*configuration, r.Configuration) && (len(upstream) == 0 || upstream[0] == r.EndpointAddress) {
			return r, nil
		}
		if pending == "stop" && action == "stop" && r.State == "detached" || pending == "remove" && action == "remove" && r.State == "removed" {
			return r, nil
		}
	}
	if r.State == "closed" {
		return r, errors.New("HOST_CAPTURE_CLOSED")
	}
	if action == "configure" {
		if r.StoppedLoss != nil {
			return r, errors.New("HOST_CAPTURE_LOSS_REMOVE_REQUIRED")
		}
		// A proved rejected add remains its original result. A new capture
		// lifetime must not silently replay it after an extension update.
		if r.ConfigureStage == "failed" && r.ErrorCode != "" {
			return r, errors.New(r.ErrorCode)
		}
		var device contracts.Device
		if _, err = n.DB.Get(ctx, "device", s.DeviceID, &device); err != nil {
			return r, err
		}
		if configuration == nil || configuration.CaptureID != r.ID || configuration.SessionID != s.SessionID {
			return r, errors.New("HOST_CAPTURE_CONFIGURATION_REQUIRED")
		}
		if err = n.validateHostCaptureTarget(ctx, device, s.Capture.Scope, *configuration, boundConnectionGeneration(s)); err != nil {
			return r, err
		}
		if r.State != "prepared" && r.State != "detached" {
			return r, errors.New("HOST_CAPTURE_DETACH_BEFORE_SWITCH")
		}
		r.Configuration = *configuration
		r.After, r.Connections, r.SourceCursor = 0, nil, nil
		if len(upstream) > 0 {
			r.EndpointAddress = upstream[0]
		}
		port, bridgeErr := n.configureHostCaptureBridge(r, r.EndpointAddress)
		if bridgeErr != nil {
			return r, bridgeErr
		}
		r.Configuration.ProxyPort = port
		return n.launchHostCaptureOperation(ctx, s, r, "add", nil, false)
	}
	if action == "stop" {
		if len(upstream) > 0 && r.Configuration.Generation != upstream[0] {
			return r, errors.New("HOST_CAPTURE_SOURCE_GENERATION_CHANGED")
		}
		if r.State == "prepared" || r.State == "detached" || r.State == "removed" {
			return r, nil
		}
		n.fenceHostCaptureBridge(r.ID)
		if r.State != "drained" {
			r, err = n.launchHostCaptureOperation(ctx, s, r, "drain", nil, true)
			if err != nil {
				return r, err
			}
		}
		status, collectErr := n.collectHostCaptureEvents(ctx, &r, "status")
		if collectErr != nil {
			return r, collectErr
		}
		if r.SourceCursor == nil {
			return r, errors.New("HOST_CAPTURE_DRAIN_UNCONFIRMED")
		}
		if !r.SourceCursor.Drained {
			if err = n.hostCaptureLossDrain(r, status); err != nil {
				return r, err
			}
		}
		return n.launchHostCaptureOperation(ctx, s, r, "stop", nil, true)
	}
	if action == "remove" {
		if r.State != "detached" {
			return r, errors.New("HOST_CAPTURE_DETACH_REQUIRED")
		}
		return n.launchHostCaptureOperation(ctx, s, r, "remove", nil, true)
	}
	return r, errors.New("HOST_CAPTURE_OPERATION_INVALID")
}

func (n *Netplane) authorizeHostCapture(ctx context.Context, s Session) (Session, error) {
	r, _, err := n.hostCaptureRecord(ctx, s)
	if err != nil {
		return s, err
	}
	if s.Capture.Scope.Authority.Kind == "definition" {
		// Prove activation and endpoint configuration, then release all App producers
		// before a Run borrows the frozen definition grant.
		if r.State != "active" {
			if r, err = n.operateHostCapture(ctx, s, "configure", &r.Configuration); err != nil {
				if errors.Is(err, iossimcapture.ErrConfigurePending) {
					return n.verifyHostCapture(ctx, s)
				}
				return s, err
			}
		}
		if _, err = n.operateHostCapture(ctx, s, "stop", nil); err != nil {
			return s, err
		}
	} else if r.State != "active" {
		if r, err = n.operateHostCapture(ctx, s, "configure", &r.Configuration); err != nil {
			if errors.Is(err, iossimcapture.ErrConfigurePending) {
				return n.verifyHostCapture(ctx, s)
			}
			return s, err
		}
	}
	return n.verifyHostCapture(ctx, s)
}

func (n *Netplane) advanceAuthorizedHostCapture(ctx context.Context, s Session) (Session, error) {
	advanced, err := n.authorizeHostCapture(ctx, s)
	if !errors.Is(err, errHostCaptureRegistryMutationPending) {
		return advanced, err
	}
	c := s.Capture
	if c.State == "preparing" && c.Facts.ErrorCode == err.Error() {
		return s, nil
	}
	c.State = "preparing"
	c.Facts.Permission = "required"
	c.Facts.ErrorCode = err.Error()
	return n.saveSessionCapture(ctx, s, c, "network.host_capture_approved_pending")
}

func (n *Netplane) verifyHostCapture(ctx context.Context, s Session) (Session, error) {
	unlock := n.lockHostCapture(s.Capture.Facts.HostCaptureID)
	defer unlock()
	r, revision, err := n.hostCaptureRecord(ctx, s)
	if err != nil {
		return s, err
	}
	if r.Pending != "" || r.State != "prepared" && r.State != "closed" {
		if r.Pending != "" {
			err = n.reconcileHostCaptureOperation(ctx, &r)
		} else {
			_, err = n.hostCaptureReadback(ctx, &r)
		}
		if errors.Is(err, iossimcapture.ErrConfigurePending) {
			if err = n.saveHostCaptureRecord(ctx, r, revision, "network.host_capture_pending"); err != nil {
				return s, err
			}
			return n.hostCaptureConfigurePending(ctx, s, r)
		}
		if err != nil {
			return s, err
		}
		if r.Pending == "" {
			fresh, currentRevision, loadErr := n.hostCaptureRecord(ctx, s)
			if loadErr != nil {
				return s, loadErr
			}
			// A readback may update only this entry's state, not another entry's lease.
			fresh.State = r.State
			r = fresh
			if err = n.saveHostCaptureRecord(ctx, r, currentRevision, "network.host_capture_readback"); err != nil {
				return s, err
			}
		}
	}
	if s.Owner.Kind == "manual" && s.Handover.ManualCapture.ScopeHash == "" && s.Capture.Scope.Authority.Kind == "definition" && r.Pending == "" && r.State == "active" && r.ErrorCode == "" {
		r, err = n.operateHostCaptureLocked(ctx, s, "stop", nil)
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
		c.Facts.ConfiguredScope = hostCaptureConfiguredScope(r.Configuration)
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
				// The attribution strength is exactly what the frozen target
				// proves: a guest application on iOS, the VM host process on a
				// NAT emulator. Neither may claim the other.
				if r.Configuration.Targets[0].Kind == "apps" {
					c.Facts.SourceStrength = "targetApp"
				}
				if r.Configuration.Targets[0].Kind == "vm" {
					c.Facts.SourceStrength = "targetVM"
				}
				if r.Configuration.Targets[0].Kind == "apps" && transport.Protocol == "tls" && flow.SourceLevel == "L3" {
					c.Facts.AppTlsVerified = true
				}
				if r.Configuration.Targets[0].Kind == "vm" && transport.Protocol == "tls" && flow.SourceLevel == "L3" {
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
	return n.saveSessionCapture(ctx, s, c, "network.host_capture_verified")
}
func (n *Netplane) stopHostCapture(ctx context.Context, s Session) error {
	r, _, err := n.hostCaptureRecord(ctx, s)
	if err != nil {
		return err
	}
	if r.State == "closed" || r.State == "prepared" && r.Pending == "" {
		return nil
	}
	_, err = n.operateHostCapture(ctx, s, "stop", nil, r.Configuration.Generation)
	return err
}
func (n *Netplane) closeHostCaptureSessionCapture(ctx context.Context, workspace, id string, shutdown bool) error {
	var s Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", id, workspace, &s); err != nil {
		return err
	}
	if !isHostCapture(s) {
		return nil
	}
	if !shutdown && s.Owner.Kind == "run" {
		return errors.New("SESSION_BORROWED")
	}
	unlock := n.lockHostCapture(s.Capture.Facts.HostCaptureID)
	defer unlock()
	r, revision, err := n.hostCaptureRecord(ctx, s)
	if err != nil || r.State == "closed" {
		return err
	}
	n.revokeHostCaptureAddServing(r.ID)
	if r.Pending == "add" && r.OperationRequest != nil && r.OperationRequest.Bootstrap {
		operation, request := r.ConfigureOperation, r.OperationRequest
		if operation == nil || operation.Action != "add" || request.Action != "add" || operation.ID != request.OperationID || operation.ID != r.SourceOperationID || operation.SessionID != r.SessionID || operation.CaptureID != r.ID || operation.Generation != r.Configuration.Generation || operation.Registry != r.Registry || request.Registry != r.Registry || operation.ConfigurationHash != captureHash(*request) {
			return errors.New("HOST_CAPTURE_ORIGINAL_WRITER_OWNER_CHANGED")
		}
		observation, readErr := r.Component.ReadConfigure(*operation)
		if readErr != nil {
			return readErr
		}
		if !observation.Exited {
			// The original callback owns any save already in progress. Closing
			// records its cancel intent; it does not cancel Apple's pending save
			// or turn an unconfirmed writer into a completed source.
			if !observation.CancelRequested {
				if err = r.Component.CancelConfigure(*operation); err != nil {
					return err
				}
			}
			if !r.ConfigureCancelRequested {
				r.ConfigureCancelRequested = true
				if observation.Receipt != nil {
					r.ConfigureStage = observation.Receipt.Stage
				}
				if err = n.saveHostCaptureRecord(ctx, r, revision, "network.host_capture_cancel_requested"); err != nil {
					return err
				}
			}
			return iossimcapture.ErrConfigurePending
		}
		if observation.BeforeEffectsFailure != nil {
			// Settle the original unused reservation before considering whole-source
			// retirement, which cannot claim another prepared registry member.
			if err = n.rejectHostCaptureBeforeEffects(ctx, r, observation); err != nil {
				return err
			}
			r, revision, err = n.hostCaptureRecord(ctx, s)
			if err != nil {
				return err
			}
		}
	}
	if r.SourceRetirement != nil || r.Pending != "" || r.Registry.ProviderEpoch != "" && r.State != "prepared" {
		retired, retirementErr := n.retireAbsentHostCaptureSource(ctx, s, r)
		if retired || retirementErr != nil {
			return retirementErr
		}
	}
	if r.Pending != "" {
		if err = n.reconcileHostCaptureOperation(ctx, &r); err != nil {
			var rejected *iossimcapture.ConfigureBeforeEffectsError
			if !errors.As(err, &rejected) {
				return err
			}
		}
		r, _, err = n.hostCaptureRecord(ctx, s)
		if err != nil {
			return err
		}
	}
	if r.State != "prepared" && r.State != "removed" {
		if r, err = n.operateHostCaptureLocked(ctx, s, "stop", nil); err != nil {
			return err
		}
		if r, err = n.operateHostCaptureLocked(ctx, s, "remove", nil); err != nil {
			return err
		}
	}
	if r.BridgeJoinedAt == "" {
		n.mu.Lock()
		present := n.hostCaptureBridges[r.ID] != nil
		n.mu.Unlock()
		if !present {
			// A previous Engine can leave an exact provider-removed terminal page
			// after its local bridge is already gone. The terminal page proves the
			// callbacks and active flows were retired even though this bridge never
			// accepted a socket in the current lifetime.
			if !hostCaptureSourceRetiredWithoutBridge(r) {
				return errors.New("HOST_CAPTURE_ENGINE_LIFETIME_CHANGED")
			}
		} else if err = n.closeHostCaptureBridge(ctx, r.ID); err != nil {
			return err
		}
	}
	r, _, err = n.hostCaptureRecord(ctx, s)
	if err != nil {
		return err
	}
	return n.finishHostCaptureLease(ctx, s, r)
}
func (n *Netplane) hostCaptureProofLocked(ctx context.Context, s Session) ([]store.Doc, error) {
	r, revision, err := n.hostCaptureRecord(ctx, s)
	if err != nil {
		return nil, err
	}
	var c contracts.ResourceClosure
	cr, err := n.DB.GetInWorkspace(ctx, "closure", hostCaptureResource(r).ResourceID, s.WorkspaceID, &c)
	if err != nil {
		return nil, err
	}
	proof := r.ProofRef
	if r.SourceRetirement != nil {
		proof = hostCaptureSourceProof(r)
	} else if r.State != "closed" || r.Pending != "" {
		return nil, &recoveredSourceActiveError{code: "HOST_CAPTURE_CLEANUP_REQUIRED"}
	}
	want := hostCaptureResource(r)
	if proof == "" || c.Status != "closed" || c.ProofRef != proof || c.Kind != want.Kind || c.OwnerScope != want.OwnerScope || c.OwnerID != want.OwnerID || c.DeviceID != want.DeviceID || captureHash(c.Metadata) != captureHash(want.Metadata) {
		return nil, errors.New("HOST_CAPTURE_CLEANUP_REQUIRED")
	}
	return []store.Doc{{Kind: "host_capture", ID: r.ID, Workspace: s.WorkspaceID, Expected: &revision, ReadOnly: true}, {Kind: "closure", ID: c.ResourceID, Workspace: s.WorkspaceID, Expected: &cr, ReadOnly: true}}, nil
}
func (n *Netplane) hostCaptureAdmissionLocked(ctx context.Context, s Session) ([]store.Doc, error) {
	r, revision, err := n.hostCaptureRecord(ctx, s)
	if err != nil {
		return nil, err
	}
	if r.Pending != "" || r.State != "detached" && r.State != "closed" {
		return nil, errors.New("HOST_CAPTURE_DETACH_REQUIRED")
	}
	lease, leaseRevision, err := n.hostCaptureLease(ctx, r)
	if err != nil {
		return nil, err
	}
	if lease.State != "detached" {
		return nil, errors.New("HOST_CAPTURE_DETACH_REQUIRED")
	}
	return []store.Doc{{Kind: "host_capture_lease", ID: r.ID, Workspace: r.WorkspaceID, Expected: &leaseRevision, ReadOnly: true}, {Kind: "host_capture", ID: r.ID, Workspace: s.WorkspaceID, Expected: &revision, ReadOnly: true}}, nil
}
func (n *Netplane) hostCaptureMaterials(ctx context.Context, s Session) (contracts.NetworkCaptureMaterials, error) {
	ca, err := ReadHostCA(n.DB)
	if err != nil {
		return contracts.NetworkCaptureMaterials{}, err
	}
	var device contracts.Device
	if _, err := n.DB.Get(ctx, "device", s.DeviceID, &device); err != nil {
		return contracts.NetworkCaptureMaterials{}, err
	}
	guide := "<!doctype html><meta charset=utf-8><p>Use this exact stable public host CA in the selected simulator. CA installation, host source configuration and actual target App HTTPS acceptance are independent. Certificate pinning is preserved.</p>"
	if device.Platform == "ios" {
		guide += "<p>Install with xcrun simctl keychain &lt;exact-simulator-UUID&gt; add-root-cert ca.cer.</p>"
	}
	return contracts.NetworkCaptureMaterials{Platform: device.Platform, CaDer: base64.StdEncoding.EncodeToString(ca.Cert.Raw), GuideHtml: guide, Sha256: map[string]string{"ca.cer": digest.Hash(ca.Cert.Raw)}, Installed: false, TrustVerified: false}, nil
}

func hostCaptureSetupSteps() []string {
	return []string{"Build the reviewed provider using engine/internal/proxyroute/iossimcapture/build.py. Its preflight reports the existing Apple Development identity, cached paid Xcode team and exact missing macOS profiles/capabilities.", "Use the reviewed existing host/provider Network Extension profiles and shared App Group; the host requires System Extension install. Compilation alone does not prove OS activation or an accepted source scope.", "Sign using the two exact profiles, install the containing app under /Applications, and explicitly configure VILOX_IOS_SIMULATOR_CAPTURE_APP to that signed bundle. Vilox verifies its embedded build identity and code signature before use.", "Authorize the frozen NetworkSession App/simulator scope. The controller requests normal macOS system-extension approval and configures only matched source audit tokens. UDP/QUIC, unidentifiable delegated flows and unknown protocols are not HTTP capture; HTTPS acceptance still needs actual App traffic."}
}
func (n *Netplane) startHostCaptureAttempt(ctx context.Context, s Session, b contracts.Binding) error {
	if s.Owner.Kind != "run" || s.Owner.RunID != b.OwnerID || s.Capture.GrantedRunID != b.OwnerID || s.Capture.Scope.Authority.DefinitionHash != s.Owner.DefinitionHash || s.Capture.Grant.ScopeHash != s.Capture.ScopeHash {
		return errors.New("NETWORK_CAPTURE_RUN_SCOPE_CHANGED")
	}
	var d contracts.Device
	if _, err := n.DB.Get(ctx, "device", s.DeviceID, &d); err != nil {
		return err
	}
	var endpoint contracts.NetworkAttemptEndpoint
	if _, err := n.DB.GetInWorkspace(ctx, "network_endpoint", b.EndpointID, s.WorkspaceID, &endpoint); err != nil {
		return err
	}
	if endpoint.State != "active" || endpoint.BindingID != b.BindingID || endpoint.SessionID != s.SessionID || endpoint.RunID != b.OwnerID || endpoint.AttemptID != b.AttemptID || endpoint.DefinitionHash != s.Owner.DefinitionHash || endpoint.AppID == "" || s.Capture.Scope.Requested.Kind == "apps" && !slices.Contains(s.Capture.Scope.Requested.AppIDs, endpoint.AppID) {
		return errors.New("NETWORK_ENDPOINT_OWNER_CHANGED")
	}
	r, _, err := n.hostCaptureRecord(ctx, s)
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
	if configuration.Targets[0].Kind == "apps" && d.Platform == "ios" {
		configuration.Targets = []iossimcapture.Target{{Kind: "apps", SimulatorID: d.DebugTarget, AppIDs: []string{endpoint.AppID}}}
	}
	if err := n.validateHostCaptureTarget(ctx, d, s.Capture.Scope, configuration, boundConnectionGeneration(s)); err != nil {
		return err
	}
	r, err = n.operateHostCapture(ctx, s, "configure", &configuration, endpoint.HostAddress)
	if errors.Is(err, iossimcapture.ErrConfigurePending) {
		return n.awaitHostCaptureConfigure(ctx, s, r)
	}
	return err
}
func (n *Netplane) detachHostCaptureAttempt(ctx context.Context, s Session, endpoint contracts.NetworkAttemptEndpoint) error {
	r, _, err := n.hostCaptureRecord(ctx, s)
	if err != nil {
		return err
	}
	if r.State == "detached" || r.State == "closed" {
		return nil
	}
	if r.Configuration.Generation != endpoint.BindingID || endpoint.SessionID != s.SessionID || endpoint.RunID != s.Owner.RunID {
		return errors.New("HOST_CAPTURE_ATTEMPT_OWNER_CHANGED")
	}
	return n.stopHostCapture(ctx, s)
}
func (n *Netplane) restoreHostCaptureManual(ctx context.Context, s Session) (Session, error) {
	manual := s.Handover.ManualCapture
	if manual.ScopeHash == "" {
		// A rule edit keeps its approved manual source. A Run return instead
		// restores the explicit handover source after the attempt has detached.
		if s.Capture.Scope.Authority.Kind != "manual" {
			return n.verifyHostCapture(ctx, s)
		}
		manual = s.Capture
	}
	if manual.Grant.ScopeHash != manual.ScopeHash || manual.Grant.ApprovedBy != s.Owner.PrincipalID || (manual.Scope.Requested.Kind != "apps" && manual.Scope.Requested.Kind != "connection") {
		return s, errors.New("NETWORK_CAPTURE_MANUAL_SCOPE_CHANGED")
	}
	var principal authz.Principal
	if _, err := n.DB.Get(ctx, "principal", s.Owner.PrincipalID, &principal); err != nil {
		return s, err
	}
	if principal.Revoked {
		return n.verifyHostCapture(ctx, s)
	}
	if principal.ExpiresAt != "" {
		expiry, parseErr := time.Parse(time.RFC3339Nano, principal.ExpiresAt)
		if parseErr != nil {
			return s, parseErr
		}
		if !time.Now().Before(expiry) {
			return n.verifyHostCapture(ctx, s)
		}
	}
	var d contracts.Device
	if _, err := n.DB.Get(ctx, "device", s.DeviceID, &d); err != nil {
		return s, err
	}
	r, _, err := n.hostCaptureRecord(ctx, s)
	if err != nil {
		return s, err
	}
	manualConfiguration := r.Configuration
	if len(manualConfiguration.Targets) == 1 && manualConfiguration.Targets[0].Kind == "apps" && d.Platform == "ios" {
		manualConfiguration.Targets = []iossimcapture.Target{{Kind: "apps", SimulatorID: d.DebugTarget, AppIDs: slices.Clone(manual.Scope.Requested.AppIDs)}}
	}
	if err := n.validateHostCaptureTarget(ctx, d, manual.Scope, manualConfiguration, boundConnectionGeneration(s)); err != nil {
		return s, err
	}
	if s.Handover.ManualCapture.ScopeHash == "" && r.State == "active" && r.Pending == "" && r.EndpointAddress == s.Address {
		// Publishing rules for the same manual grant does not replace its source.
		// Admission checks the actual entry lease and endpoint, not the rule head.
		source := captureIngressSource{Owner: contracts.NativeNetworkCaptureOwner{NetworkSessionID: s.SessionID, DeviceID: s.DeviceID, CaptureID: r.ID, Generation: r.Configuration.Generation}, PlanHash: r.ID, Manual: true}
		n.mu.Lock()
		err = n.hostCaptureActiveRequestAdmissionLocked(n.listeners[s.SessionID], source)
		n.mu.Unlock()
		if err != nil {
			return s, err
		}
		return n.verifyHostCapture(ctx, s)
	}
	if r.Configuration.Generation == s.BindingID && r.State == "active" && r.Pending == "" {
		return n.verifyHostCapture(ctx, s)
	}
	if r.State != "prepared" && r.State != "detached" {
		if err = n.stopHostCapture(ctx, s); err != nil {
			return s, err
		}
		r, _, err = n.hostCaptureRecord(ctx, s)
		if err != nil {
			return s, err
		}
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
	if configuration.Targets[0].Kind == "apps" {
		configuration.Targets = []iossimcapture.Target{{Kind: "apps", SimulatorID: d.DebugTarget, AppIDs: slices.Clone(manual.Scope.Requested.AppIDs)}}
	}
	if err := n.validateHostCaptureTarget(ctx, d, manual.Scope, configuration, boundConnectionGeneration(s)); err != nil {
		return s, err
	}
	r, err = n.operateHostCapture(ctx, s, "configure", &configuration, s.Address)
	if errors.Is(err, iossimcapture.ErrConfigurePending) {
		err = n.awaitHostCaptureConfigure(ctx, s, r)
	}
	if err != nil {
		return s, err
	}
	return n.verifyHostCapture(ctx, s)
}

func sameHostCapturePublicConfiguration(a, b iossimcapture.Configuration) bool {
	a.IngressToken = ""
	b.IngressToken = ""
	return captureHash(a) == captureHash(b)
}

func (n *Netplane) awaitHostCaptureConfigure(ctx context.Context, s Session, original hostCaptureRecord) error {
	if original.ConfigureOperation == nil {
		return errors.New("HOST_CAPTURE_OPERATION_EXIT_UNCONFIRMED")
	}
	if err := original.Component.WaitConfigure(ctx, *original.ConfigureOperation); err != nil {
		return err
	}
	unlock := n.lockHostCapture(s.Capture.Facts.HostCaptureID)
	defer unlock()
	r, _, err := n.hostCaptureRecord(ctx, s)
	if err != nil {
		return err
	}
	if r.ConfigureOperation == nil || r.ConfigureOperation.ID != original.ConfigureOperation.ID {
		return errors.New("HOST_CAPTURE_OPERATION_OWNER_CHANGED")
	}
	if err = n.reconcileHostCaptureOperation(ctx, &r); err != nil {
		return err
	}
	if r.ErrorCode != "" {
		return errors.New(r.ErrorCode)
	}
	if r.Pending != "" || r.State != "active" {
		return errors.New("HOST_CAPTURE_CONFIGURE_UNCONFIRMED")
	}
	return nil
}

// Host capture is the single internal adapter for the iOS simulator and the
// Harmony simulator. The iOS guest runs signed applications the source can
// attribute individually. The Harmony guest reaches the network only through
// its host emulator's user-mode NAT, so its capture target is that signed VM
// host process: kind "vm". Its simulator identity is the exact official
// emulator instance UUID, which the Harmony provider has already established
// as part of discovery.
func (n *Netplane) hostCaptureTarget(ctx context.Context, d contracts.Device, scope contracts.NetworkCaptureScope) (iossimcapture.Target, error) {
	if d.Kind != "simulator" {
		return iossimcapture.Target{}, errors.New("HOST_CAPTURE_SIMULATOR_REQUIRED")
	}
	if scope.Kind != "apps" || len(scope.AppIDs) == 0 {
		return iossimcapture.Target{}, errors.New("HOST_CAPTURE_APP_SCOPE_REQUIRED")
	}
	switch d.Platform {
	case "ios":
		return iossimcapture.Target{Kind: "apps", SimulatorID: d.DebugTarget, AppIDs: slices.Clone(scope.AppIDs)}, nil
	case "harmony":
		uuid, err := n.harmonySimulatorInstanceUUID(ctx, d)
		if err != nil {
			return iossimcapture.Target{}, err
		}
		return iossimcapture.Target{Kind: "vm", SimulatorID: uuid, AppIDs: slices.Clone(scope.AppIDs)}, nil
	}
	return iossimcapture.Target{}, errors.New("HOST_CAPTURE_SIMULATOR_REQUIRED")
}

// The capture configuration freezes this emulator's exact instance identity.
// Resolve it through the same inventory proof discovery uses, and require the
// device's current HDC target to be its owned listener. An instance that is
// not live, or whose listener is owned by another process, never captures.
func (n *Netplane) harmonySimulatorInstanceUUID(ctx context.Context, d contracts.Device) (string, error) {
	if d.Platform != "harmony" || d.Kind != "simulator" || d.DebugTarget == "" {
		return "", errors.New("HOST_CAPTURE_HARMONY_SIMULATOR_REQUIRED")
	}
	if n.HarmonyCapture == nil {
		return "", errors.New("HARMONY_CAPTURE_UNAVAILABLE")
	}
	provider, ok := n.HarmonyCapture.config.Adapter.(providers.HarmonySimulatorInventoryProvider)
	if !ok {
		return "", errors.New("HOST_CAPTURE_HARMONY_INVENTORY_UNAVAILABLE")
	}
	inventory, err := provider.HarmonySimulatorInventory(ctx)
	if err != nil {
		return "", err
	}
	instance, ok := inventory[d.DebugTarget]
	if !ok || instance.UUID == "" || instance.HostPID == 0 {
		return "", errors.New("HOST_CAPTURE_HARMONY_INSTANCE_UNCONFIRMED")
	}
	return instance.UUID, nil
}

func (n *Netplane) validateHostCaptureSource(ctx context.Context, s Session, d contracts.Device) error {
	r, _, err := n.hostCaptureRecord(ctx, s)
	if err != nil {
		return err
	}
	return n.validateHostCaptureTarget(ctx, d, s.Capture.Scope, r.Configuration, boundConnectionGeneration(s))
}

func (n *Netplane) validateHostCaptureTarget(ctx context.Context, d contracts.Device, scope contracts.NetworkCaptureAuthorityScope, configuration iossimcapture.Configuration, generation string) error {
	// generation is the Session bound carrier generation (frozen scope or a
	// completed rebind), never the frozen scope value alone.
	if d.DeviceID != scope.DeviceID || d.PlatformIdentityRef != scope.DeviceIdentity || d.BootIdentity != scope.BootIdentity {
		return errors.New("NETWORK_CAPTURE_DEVICE_IDENTITY_CHANGED")
	}
	if len(configuration.Targets) != 1 {
		return errors.New("HOST_CAPTURE_EXACT_TARGET_REQUIRED")
	}
	target, err := n.hostCaptureTarget(ctx, d, scope.Requested)
	if err != nil {
		return err
	}
	if d.ConnectionGeneration != generation {
		return errors.New("NETWORK_CAPTURE_DEVICE_IDENTITY_CHANGED")
	}
	frozen := configuration.Targets[0]
	if target.Kind != frozen.Kind {
		return errors.New("HOST_CAPTURE_TARGET_CHANGED")
	}
	if target.SimulatorID != frozen.SimulatorID || len(frozen.AppIDs) == 0 {
		return errors.New("HOST_CAPTURE_APP_SOURCE_CHANGED")
	}
	for _, app := range frozen.AppIDs {
		if !slices.Contains(target.AppIDs, app) {
			return errors.New("HOST_CAPTURE_APP_SOURCE_CHANGED")
		}
	}
	return nil
}
func hostCaptureConfiguredScope(configuration iossimcapture.Configuration) contracts.NetworkCaptureScope {
	return contracts.NetworkCaptureScope{Kind: "apps", AppIDs: slices.Clone(configuration.Targets[0].AppIDs)}
}
func hostCaptureFlowTarget(configuration iossimcapture.Configuration, event map[string]any) error {
	if len(configuration.Targets) != 1 {
		return errors.New("HOST_CAPTURE_FLOW_TARGET_UNCONFIRMED")
	}
	target := configuration.Targets[0]
	if event["targetKind"] != target.Kind || (target.Kind != "apps" && target.Kind != "vm") {
		return errors.New("HOST_CAPTURE_FLOW_TARGET_UNCONFIRMED")
	}
	if event["simulatorID"] != target.SimulatorID {
		return errors.New("HOST_CAPTURE_FLOW_APP_CHANGED")
	}
	if endpoint, _ := event["applicationEndpoint"].(string); !configuration.AllowsEndpoint(endpoint) {
		return errors.New("HOST_CAPTURE_FLOW_ENDPOINT_OUTSIDE_SCOPE")
	}
	return nil
}
