package netplane

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"strings"

	"dev.vilox/engine/internal/contracts"
)

var captureHostPattern = regexp.MustCompile(`^(?:\*\.)?(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)*[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

func ValidateCaptureHosts(hosts []string) error {
	if len(hosts) > 256 {
		return errors.New("NETWORK_CAPTURE_HOSTS_TOO_MANY")
	}
	seen := map[string]bool{}
	for _, host := range hosts {
		normalized := strings.TrimSuffix(host, ".")
		if normalized == "" || host != normalized || host != strings.TrimSpace(host) || len(host) > 253 || !captureHostPattern.MatchString(strings.ToLower(host)) || seen[strings.ToLower(host)] {
			return errors.New("NETWORK_CAPTURE_HOST_INVALID")
		}
		seen[strings.ToLower(host)] = true
	}
	return nil
}

func captureHosts(hosts []string) []string {
	if len(hosts) == 0 {
		return nil
	}
	return append([]string{}, hosts...)
}

// SetCaptureHosts hot-applies a workspace's decryption list to every live
// listener. An empty list captures every host; otherwise unmatched hosts use
// raw TCP passthrough and produce no flows.
func (n *Netplane) SetCaptureHosts(ctx context.Context, workspace string, hosts []string) error {
	if err := ValidateCaptureHosts(hosts); err != nil {
		return err
	}
	value := captureHosts(hosts)
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, l := range n.listeners {
		if l.workspaceID == workspace {
			l.decryptHosts = value
		}
	}
	return nil
}

func (n *Netplane) workspaceRuntime(ctx context.Context, workspace string) (*networkEnvironment, []string, error) {
	var w contracts.Workspace
	if _, err := n.DB.GetInWorkspace(ctx, "workspace", workspace, workspace, &w); err != nil {
		return nil, nil, err
	}
	value := contracts.NetworkEnvironment{}
	if w.NetworkEnvironment != nil {
		value = *w.NetworkEnvironment
	}
	environment, err := compileNetworkEnvironment(value)
	if err != nil {
		return nil, nil, err
	}
	return environment, w.CaptureHosts, nil
}

// ApplyEnvironment pauses and resumes every active manual session so each new
// binding reads the workspace environment. Run-owned sessions and sessions in
// a manual handover are left to their owner.
func (n *Netplane) ApplyEnvironment(ctx context.Context, workspace string) ([]string, error) {
	sessions, err := n.Sessions(ctx, workspace)
	if err != nil {
		return nil, err
	}
	targets := []Session{}
	n.mu.Lock()
	for _, session := range sessions {
		if l := n.listeners[session.SessionID]; session.State == "active" && session.Owner.Kind == "manual" && l != nil && listenerLive(l) {
			targets = append(targets, session)
		}
	}
	n.mu.Unlock()
	sort.Slice(targets, func(i, j int) bool { return targets[i].SessionID < targets[j].SessionID })
	applied := []string{}
	for _, session := range targets {
		if err := ctx.Err(); err != nil {
			return applied, err
		}
		if _, err := n.edit(ctx, workspace, session.SessionID, session.Generation, session.Rules, session.MockSetID); err != nil {
			return applied, err
		}
		applied = append(applied, session.SessionID)
	}
	return applied, nil
}
