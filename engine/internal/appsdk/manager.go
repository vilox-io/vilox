package appsdk

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicestream"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

var errAppSDKScopeChanged = errors.New("APP_SDK_SCOPE_CHANGED")

const (
	appSDKReadinessWindow = 20 * time.Second
	appSDKReadinessPoll   = 250 * time.Millisecond
)

type entry struct {
	session    Session
	bridge     *extensions.Bridge
	stream     devicestream.Record
	gate       chan struct{}
	cancel     context.CancelFunc
	life       context.Context
	connectErr error
	closing    bool
	holder     contracts.Hold
}
type Manager struct {
	db             *store.Store
	authority      *authority.Authority
	streams        *devicestream.Manager
	plugins        extensions.Manager
	mu             sync.Mutex
	sessions       map[string]*entry
	byID           map[string]*entry
	closedScopes   map[string]bool
	closedAttempts map[string]bool
	closedHolds    map[string]bool
	closing        bool
}

func New(db *store.Store, auth *authority.Authority, streams *devicestream.Manager, plugins extensions.Manager) *Manager {
	return &Manager{db: db, authority: auth, streams: streams, plugins: plugins, sessions: map[string]*entry{}, byID: map[string]*entry{}, closedScopes: map[string]bool{}, closedAttempts: map[string]bool{}, closedHolds: map[string]bool{}}
}
func scopeKey(workspace, hold, attempt string) string {
	return workspace + "\x00" + hold + "\x00" + attempt
}
func key(workspace, hold, attempt string, q ConnectRequest) string {
	// Pairing is a condition on this scoped session, not another route. Once
	// explicitly paired, later calls can use that same binding by omission.
	q.ExpectedSDKDeviceID = ""
	b, _ := json.Marshal(q)
	return scopeKey(workspace, hold, attempt) + "\x00" + string(b)
}
func lock(ctx context.Context, e *entry) error {
	select {
	case e.gate <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func unlock(e *entry) { <-e.gate }

func retryableAppSDKReadiness(errorCode string) bool {
	return errorCode == "APP_SDK_ROUTE_CONNECT_FAILED" ||
		errorCode == "APP_SDK_RESPONSE_UNCONFIRMED"
}

func (m *Manager) openAppSDKSession(ctx context.Context, b *extensions.Bridge, address, expectedSDKDeviceID string) (extensions.BridgeResponse, error) {
	readiness, cancel := context.WithTimeout(ctx, appSDKReadinessWindow)
	defer cancel()
	for {
		connected, err := b.Call(readiness, extensions.BridgeRequest{
			RequestID:           store.ID("sdkconnect"),
			Operation:           "connect",
			Mode:                "dial",
			Address:             address,
			ExpectedSDKDeviceID: expectedSDKDeviceID,
		}, nil)
		if err != nil {
			return connected, err
		}
		if connected.Error == nil || !retryableAppSDKReadiness(connected.Error.Code) {
			return connected, nil
		}
		timer := time.NewTimer(appSDKReadinessPoll)
		select {
		case <-timer.C:
		case <-readiness.Done():
			timer.Stop()
			return connected, nil
		}
	}
}

func (m *Manager) save(ctx context.Context, e *entry, closed bool) error {
	s := e.session
	scope, owner := "attempt", s.AttemptID
	if owner == "" {
		scope, owner = e.holder.OwnerKind, e.holder.OwnerID
	}
	c := contracts.ResourceClosure{ResourceID: s.SessionID + ":app_sdk_session", Kind: "app_sdk_session", OwnerScope: scope, OwnerID: owner, DeviceID: s.DeviceID, Critical: true, RequiredForVerdict: true, Status: "pending", Metadata: map[string]any{"sessionId": s.SessionID, "streamId": s.StreamID, "holdId": s.HoldID, "pluginId": s.PluginID, "pluginVersion": s.PluginVersion}}
	if s.State == "unresolved" {
		c.Status = "unresolved"
		c.Reason = "SDK bridge or device stream retirement unconfirmed"
	}
	if closed {
		c.Status = "closed"
		c.ProofRef = "app-sdk-bridge-reaped:" + s.SessionID
		if e.bridge == nil {
			c.ProofRef = "app-sdk-bridge-not-started:" + s.SessionID
		}
	}
	return m.db.Batch(ctx, []store.Doc{{Kind: "app_sdk_session", ID: s.SessionID, Workspace: s.WorkspaceID, Value: s}, {Kind: "closure", ID: c.ResourceID, Workspace: s.WorkspaceID, Value: c}}, "app_sdk.updated", s.SessionID, nil)
}

func (m *Manager) Connect(ctx context.Context, workspace, hold, attempt string, q ConnectRequest) (Session, error) {
	if q.PluginID == "" || q.PluginVersion == "" || q.BridgeID == "" || q.App == "" {
		return Session{}, errors.New("APP_SDK_REQUEST_INVALID")
	}
	d, holder, err := m.authority.SDKScope(ctx, workspace, hold, attempt, q.App)
	if err != nil {
		return Session{}, err
	}
	k := key(workspace, hold, attempt, q)
	m.mu.Lock()
	if m.closing || m.closedHolds[workspace+"\x00"+hold] || m.closedScopes[scopeKey(workspace, hold, attempt)] || attempt != "" && m.closedAttempts[workspace+"\x00"+attempt] {
		m.mu.Unlock()
		return Session{}, errors.New("APP_SDK_SCOPE_CLOSED")
	}
	e, exists := m.sessions[k]
	if !exists {
		life, cancel := context.WithCancel(context.Background())
		e = &entry{holder: holder, gate: make(chan struct{}, 1), life: life, cancel: cancel, session: Session{SessionID: store.ID("sdk"), WorkspaceID: workspace, HoldID: hold, AttemptID: attempt, DeviceID: d.DeviceID, NativeSessionID: d.SessionID, Epoch: d.Epoch, OwnerKind: holder.OwnerKind, OwnerID: holder.OwnerID, StreamID: store.ID("sdkstream"), ConnectRequest: q, Tools: []extensions.DeviceTool{}, State: "connecting", CreatedAt: store.Now()}}
		e.gate <- struct{}{}
		m.sessions[k], m.byID[e.session.SessionID] = e, e
	}
	m.mu.Unlock()
	if exists {
		if err = lock(ctx, e); err != nil {
			return Session{}, err
		}
		if e.connectErr != nil {
			unlock(e)
			return e.session, e.connectErr
		}
		if q.ExpectedSDKDeviceID != "" && q.ExpectedSDKDeviceID != e.session.SDKDeviceID {
			unlock(e)
			return e.session, errors.New("APP_SDK_REGISTRATION_IDENTITY_MISMATCH")
		}
		if err = m.verify(ctx, e); err == nil {
			unlock(e)
			return e.session, nil
		}
		if !errors.Is(err, errAppSDKScopeChanged) {
			unlock(e)
			return e.session, err
		}
		oldNativeSession := e.session.NativeSessionID
		closeErr := m.closeEntry(ctx, e)
		unlock(e)
		if closeErr != nil {
			return e.session, closeErr
		}
		m.mu.Lock()
		if m.sessions[k] == e {
			delete(m.sessions, k)
		}
		if m.byID[e.session.SessionID] == e {
			delete(m.byID, e.session.SessionID)
		}
		m.mu.Unlock()
		if _, err = m.authority.RecoverAppSDKSessionSuccessor(ctx, workspace, d.DeviceID, attempt, oldNativeSession); err != nil {
			return e.session, err
		}
		return m.Connect(ctx, workspace, hold, attempt, q)
	}
	defer unlock(e)
	if err = m.save(ctx, e, false); err == nil {
		err = m.connect(ctx, e)
	}
	if err != nil {
		e.connectErr = err
		e.session.State = "failed"
		closeErr := m.closeEntry(context.Background(), e)
		return e.session, errors.Join(err, closeErr)
	}
	return e.session, nil
}
func (m *Manager) connect(ctx context.Context, e *entry) error {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(e.life, cancel)
	defer stop()
	defer cancel()
	s := &e.session
	b, err := m.plugins.OpenBridge(e.life, s.PluginID, s.PluginVersion, s.BridgeID)
	if err != nil {
		return err
	}
	e.bridge = b
	boot, err := providers.ReadHostRuntimeBoot()
	if err != nil {
		return err
	}
	process, exists, err := providers.ReadRuntimeProcess(b.ProcessID())
	if err != nil {
		return err
	}
	if !exists {
		return errors.New("APP_SDK_BRIDGE_PROCESS_UNCONFIRMED")
	}
	s.ProcessOwner = &devicestream.HostOwner{HostBoot: boot, PID: process.PID, UID: process.UID, StartSeconds: process.Seconds, StartMicros: process.Microseconds, Executable: process.Executable}
	if err = m.save(ctx, e, false); err != nil {
		return err
	}
	manifest, err := os.ReadFile(filepath.Join(b.Plugin.Directory, "vilox-plugin.json"))
	if err != nil {
		return err
	}
	s.ManifestHash = digest.Hash(manifest)
	s.StreamAttempted = true
	if err = m.save(ctx, e, false); err != nil {
		return err
	}
	e.stream, err = m.streams.Open(ctx, s.WorkspaceID, devicestream.Request{StreamID: s.StreamID, DeviceID: s.DeviceID, PluginID: s.PluginID, PluginVersion: s.PluginVersion, BridgeID: s.BridgeID, AppID: s.App, HoldID: s.HoldID, AttemptID: s.AttemptID})
	if err != nil {
		if e.stream.StreamID == "" {
			s.StreamAttempted = false
		}
		return err
	}
	r := e.stream
	if r.ManifestSHA256 != s.ManifestHash {
		return errors.New("APP_SDK_MANIFEST_MISMATCH")
	}
	connected, err := m.openAppSDKSession(ctx, b, r.HostAddress, s.ExpectedSDKDeviceID)
	if err != nil {
		return err
	}
	if connected.Error != nil {
		return errors.New(connected.Error.Code)
	}
	identity, _ := connected.Identity["deviceId"].(string)
	if connected.State != "connected" || connected.SessionID == "" || identity == "" {
		return errors.New("APP_SDK_HANDSHAKE_UNCONFIRMED")
	}
	if s.ExpectedSDKDeviceID != "" && identity != s.ExpectedSDKDeviceID {
		return errors.New("APP_SDK_REGISTRATION_IDENTITY_MISMATCH")
	}
	s.SDKSessionID, s.SDKDeviceID = connected.SessionID, identity
	s.Identity = connected.Identity
	discovered, err := b.Call(ctx, extensions.BridgeRequest{RequestID: store.ID("sdkdiscover"), Operation: "discover", SessionID: s.SDKSessionID}, nil)
	if err != nil {
		return err
	}
	if discovered.Error != nil {
		return errors.New(discovered.Error.Code)
	}
	if discovered.SessionID != s.SDKSessionID || discovered.State != "connected" || discovered.Identity["deviceId"] != identity {
		return errors.New("APP_SDK_DISCOVERY_IDENTITY_MISMATCH")
	}
	s.Tools = discovered.Tools
	seen := map[string]bool{}
	for i, tool := range s.Tools {
		if tool.ID == "" || seen[tool.ID] || tool.Parameters == nil {
			return errors.New("APP_SDK_CATALOG_INVALID")
		}
		if tool.Effect != "read" && tool.Effect != "write" {
			s.Tools[i].Effect = "unknown"
		}
		seen[tool.ID] = true
	}
	if err = m.verify(ctx, e); err != nil {
		return err
	}
	s.State = "ready"
	return m.save(ctx, e, false)
}
func (m *Manager) verify(ctx context.Context, e *entry) error {
	if e.closing || e.life.Err() != nil {
		return errors.New("APP_SDK_SESSION_CLOSED")
	}
	s := e.session
	d, _, err := m.authority.SDKScope(ctx, s.WorkspaceID, s.HoldID, s.AttemptID, s.App)
	if err != nil {
		return err
	}
	if d.DeviceID != s.DeviceID || d.SessionID != s.NativeSessionID || d.Epoch != s.Epoch {
		return errAppSDKScopeChanged
	}
	_, err = m.streams.Verify(ctx, s.WorkspaceID, s.StreamID)
	return err
}
func (m *Manager) closeEntry(ctx context.Context, e *entry) error {
	e.closing = true
	e.cancel()
	var bridgeErr, streamErr error
	if e.bridge != nil {
		bridgeErr = e.bridge.Close()
	}
	if e.stream.StreamID != "" {
		if bridgeErr == nil {
			streamErr = m.closeRetiredStream(ctx, e.session.WorkspaceID, e.session.StreamID)
		} else {
			_, streamErr = m.streams.Close(ctx, e.session.WorkspaceID, e.session.StreamID)
		}
	}
	if err := errors.Join(bridgeErr, streamErr); err != nil {
		e.session.State = "unresolved"
		return errors.Join(err, m.save(ctx, e, false))
	}
	e.session.State, e.session.ClosedAt = "closed", store.Now()
	return m.save(ctx, e, true)
}

// The caller has sealed this SDK session and retired its exact producer. Stream
// admission is durable before Carrier.Open, and admitted stream records are not
// deleted. No record for this server-generated ID therefore proves no carrier
// was admitted; a missing closure on an existing record proves nothing.
func (m *Manager) closeRetiredStream(ctx context.Context, workspace, id string) error {
	_, err := m.streams.Close(ctx, workspace, id)
	if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	var existing devicestream.Record
	_, lookupErr := m.db.GetInWorkspace(ctx, "device_stream", id, workspace, &existing)
	if errors.Is(lookupErr, store.ErrNotFound) {
		return nil
	}
	return errors.Join(err, lookupErr)
}

func (m *Manager) CloseSession(ctx context.Context, workspace, id string) error {
	m.mu.Lock()
	e := m.byID[id]
	if e != nil && e.session.WorkspaceID == workspace {
		e.cancel()
	}
	m.mu.Unlock()
	if e == nil || e.session.WorkspaceID != workspace {
		return store.ErrNotFound
	}
	if err := lock(ctx, e); err != nil {
		return err
	}
	defer unlock(e)
	if e.session.State == "closed" {
		return nil
	}
	return m.closeEntry(ctx, e)
}
func (m *Manager) CloseAttempt(ctx context.Context, workspace, attempt string) error {
	m.mu.Lock()
	m.closedAttempts[workspace+"\x00"+attempt] = true
	ids := []string{}
	for _, e := range m.sessions {
		if e.session.WorkspaceID == workspace && e.session.AttemptID == attempt {
			m.closedScopes[scopeKey(workspace, e.session.HoldID, attempt)] = true
			e.cancel()
			ids = append(ids, e.session.SessionID)
		}
	}
	m.mu.Unlock()
	var result error
	for _, id := range ids {
		result = errors.Join(result, m.CloseSession(ctx, workspace, id))
	}
	return result
}
func (m *Manager) Close(ctx context.Context) error {
	m.mu.Lock()
	m.closing = true
	scopes := map[string]string{}
	for id, e := range m.byID {
		e.cancel()
		scopes[id] = e.session.WorkspaceID
	}
	m.mu.Unlock()
	var result error
	for id, workspace := range scopes {
		result = errors.Join(result, m.CloseSession(ctx, workspace, id))
	}
	return result
}

func (m *Manager) CloseHold(ctx context.Context, workspace, hold string) error {
	m.mu.Lock()
	m.closedHolds[workspace+"\x00"+hold] = true
	ids := []string{}
	m.closedScopes[scopeKey(workspace, hold, "")] = true
	for id, e := range m.byID {
		if e.session.WorkspaceID == workspace && e.session.HoldID == hold {
			e.cancel()
			ids = append(ids, id)
		}
	}
	m.mu.Unlock()
	var result error
	for _, id := range ids {
		result = errors.Join(result, m.CloseSession(ctx, workspace, id))
	}
	return result
}
