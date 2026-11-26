package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/netplane"
)

const (
	codeNetworkTestSessionRebindInProgress = "NETWORK_TEST_SESSION_REBIND_IN_PROGRESS"
	codeNetworkTestSessionRebindAmbiguous  = "NETWORK_TEST_SESSION_REBIND_AMBIGUOUS"
	codeNetworkTestSessionRebindScanFailed = "NETWORK_TEST_SESSION_REBIND_SCAN_FAILED"
	// autoRebindTimeout bounds one automatic pass; each step keeps its own
	// existing deadline inside it.
	autoRebindTimeout = 5 * time.Minute
)

// rebindGate admits one rebind executor per Session in this Engine. A caller
// that meets a running executor is refused and marks the Session so the
// automatic path re-reads it once, after the running executor returns.
type rebindGate struct {
	mu      sync.Mutex
	running map[string]chan struct{}
	again   map[string]bool
}

func (g *rebindGate) enter(id string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.running == nil {
		g.running, g.again = map[string]chan struct{}{}, map[string]bool{}
	}
	if g.running[id] != nil {
		g.again[id] = true
		return false
	}
	g.running[id] = make(chan struct{})
	return true
}

func (g *rebindGate) leave(id string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	close(g.running[id])
	delete(g.running, id)
	again := g.again[id]
	delete(g.again, id)
	return again
}

func (g *rebindGate) wait(ctx context.Context, id string) error {
	g.mu.Lock()
	done := g.running[id]
	g.mu.Unlock()
	if done == nil {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		return nil
	}
}

// AutoRebindDevice is the authoritative notification that the same executor
// of an already bound device now serves a new connection generation. It never
// creates or selects a Session for a Run: per workspace it considers only the
// existing Sessions of exactly this device whose own computed lifecycle is
// rebinding (same identity and boot on a new generation). A changed identity
// or boot is computed as cut_pending and is never rebound. It returns
// immediately; every scan failure is logged and recorded as an event.
func (s *Server) AutoRebindDevice(d contracts.Device) {
	if d.DeviceID == "" || s.Net == nil || s.Store == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), autoRebindTimeout)
		defer cancel()
		rows, err := s.Store.List(ctx, "workspace", "")
		if err != nil {
			slog.WarnContext(ctx, "network test session automatic rebind scan failed",
				"code", codeNetworkTestSessionRebindScanFailed, "deviceId", d.DeviceID,
				"connectionGeneration", d.ConnectionGeneration, "error", err)
			return
		}
		for _, raw := range rows {
			var w contracts.Workspace
			if err := json.Unmarshal(raw, &w); err != nil || w.WorkspaceID == "" {
				slog.WarnContext(ctx, "network test session automatic rebind scan skipped an unreadable workspace",
					"code", codeNetworkTestSessionRebindScanFailed, "deviceId", d.DeviceID, "error", err)
				continue
			}
			s.autoRebindWorkspaceDevice(ctx, w.WorkspaceID, d.DeviceID)
		}
	}()
}

// autoRebindWorkspaceDevice moves exactly one rebinding Session of the
// device in this workspace. Several candidates are ambiguous: none is moved
// and each records the ambiguity code. A candidate whose lifecycle cannot be
// read makes the choice undecidable, so nothing is moved.
func (s *Server) autoRebindWorkspaceDevice(ctx context.Context, workspace, deviceID string) {
	sessions, err := s.Net.Sessions(ctx, workspace)
	if err != nil {
		s.reportAutoRebind(ctx, workspace, deviceID, codeNetworkTestSessionRebindScanFailed, err)
		return
	}
	var candidates []netplane.Session
	for _, session := range sessions {
		if session.DeviceID != deviceID || session.State == "ended" {
			continue
		}
		lifecycle, _, found, err := s.Net.NetworkTestLifecycle(ctx, session)
		if err != nil {
			s.reportAutoRebind(ctx, workspace, session.SessionID, codeNetworkTestSessionRebindScanFailed, err)
			return
		}
		if found && lifecycle.State == "rebinding" {
			candidates = append(candidates, session)
		}
	}
	switch len(candidates) {
	case 0:
		return
	case 1:
		s.autoRebind(ctx, workspace, candidates[0])
	default:
		cause := errors.New(codeNetworkTestSessionRebindAmbiguous)
		for _, candidate := range candidates {
			if err := s.Net.RecordNetworkTestRebindFailure(ctx, workspace, candidate.SessionID, sessionPrincipalID(candidate), cause); err != nil {
				s.reportAutoRebind(ctx, workspace, candidate.SessionID, codeNetworkTestSessionRebindScanFailed, err)
			}
		}
		s.reportAutoRebind(ctx, workspace, deviceID, codeNetworkTestSessionRebindAmbiguous, cause)
	}
}

// autoRebind runs the same executor as network.testSession.rebind under the
// Session's own manual principal. The Run or manual owner is unchanged; the
// executor records any failure and the Session stays rebinding.
func (s *Server) autoRebind(ctx context.Context, workspace string, session netplane.Session) {
	scope := session.Capture.Scope
	var device contracts.Device
	if _, err := s.Store.Get(ctx, "device", session.DeviceID, &device); err != nil {
		s.reportAutoRebind(ctx, workspace, session.SessionID, codeNetworkTestSessionRebindScanFailed, err)
		return
	}
	if scope.DeviceIdentity != "" && device.PlatformIdentityRef != scope.DeviceIdentity ||
		scope.BootIdentity != "" && device.BootIdentity != scope.BootIdentity {
		return
	}
	principalID := sessionPrincipalID(session)
	p, err := s.autoRebindPrincipal(ctx, workspace, principalID)
	if err != nil {
		s.reportAutoRebind(ctx, workspace, session.SessionID, "", err)
		if recordErr := s.Net.RecordNetworkTestRebindFailure(ctx, workspace, session.SessionID, principalID, err); recordErr != nil {
			s.reportAutoRebind(ctx, workspace, session.SessionID, codeNetworkTestSessionRebindScanFailed, recordErr)
		}
		return
	}
	if _, err = s.rebindNetworkTestSession(ctx, p, workspace, networkTestSessionRebindParams{SessionRef: session.SessionID, ExpectedRevision: session.Generation}); err != nil {
		slog.WarnContext(ctx, "network test session automatic rebind failed", "workspaceId", workspace,
			"sessionId", session.SessionID, "deviceId", session.DeviceID, "code", firstErrorCode(err), "error", err)
	}
}

// redriveAutoRebind re-reads the device of a Session whose rebind was asked
// for while another executor held it, and applies the same single-candidate
// rule.
func (s *Server) redriveAutoRebind(workspace, sessionID string) {
	ctx, cancel := context.WithTimeout(context.Background(), autoRebindTimeout)
	defer cancel()
	var session netplane.Session
	if _, err := s.Store.GetInWorkspace(ctx, "network_session", sessionID, workspace, &session); err != nil {
		s.reportAutoRebind(ctx, workspace, sessionID, codeNetworkTestSessionRebindScanFailed, err)
		return
	}
	if session.DeviceID != "" {
		s.autoRebindWorkspaceDevice(ctx, workspace, session.DeviceID)
	}
}

// reportAutoRebind is the structured record of an automatic rebind problem:
// one log line and one workspace event with the exact code. It never changes
// a Session.
func (s *Server) reportAutoRebind(ctx context.Context, workspace, subject, code string, cause error) {
	if code == "" {
		code = firstErrorCode(cause)
	}
	slog.WarnContext(ctx, "network test session automatic rebind not run", "workspaceId", workspace,
		"subject", subject, "code", code, "error", cause)
	if err := s.Store.Append(context.WithoutCancel(ctx), workspace, "network.test_session_rebind_skipped", subject, map[string]any{"code": code, "error": cause.Error()}); err != nil {
		slog.WarnContext(ctx, "network test session automatic rebind event not recorded", "workspaceId", workspace,
			"subject", subject, "code", code, "error", err)
	}
}

func firstErrorCode(err error) string {
	if err == nil {
		return ""
	}
	for i, r := range err.Error() {
		if r == '\n' || r == ':' {
			return err.Error()[:i]
		}
	}
	return err.Error()
}

// autoRebindPrincipal loads the Session's own manual principal and applies
// the same credential checks as a request from it: present, not revoked, not
// expired, live parent, and the network.manual scope in this workspace.
func (s *Server) autoRebindPrincipal(ctx context.Context, workspace, id string) (authz.Principal, error) {
	var p authz.Principal
	if id == "" {
		return p, errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	if _, err := s.Store.Get(ctx, "principal", id, &p); err != nil {
		return p, err
	}
	if p.ID != id || p.Revoked {
		return p, errors.New("UNAUTHENTICATED")
	}
	if p.ExpiresAt != "" {
		expiry, err := time.Parse(time.RFC3339Nano, p.ExpiresAt)
		if err != nil || !time.Now().Before(expiry) {
			return p, errors.New("CREDENTIAL_EXPIRED")
		}
	}
	if p.ParentID != "" {
		var parent authz.Principal
		if _, err := s.Store.Get(ctx, "principal", p.ParentID, &parent); err != nil || parent.Revoked {
			return p, errors.New("UNAUTHENTICATED")
		}
	}
	return p, p.Require("network.manual", workspace, false)
}
