package netplane

import (
	"context"
	"errors"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
)

// A proxy slot can point at Vilox while CFNetwork still routes a declared
// host directly. Preserve the original exception policy for upstream routing.
// Previous records the last owned list if a later write is interrupted.
type macBypassChange struct {
	Applied  []string `json:"applied"`
	Previous []string `json:"previous,omitempty"`
}

func readBypassDomains(ctx context.Context, service string) ([]string, error) {
	output, err := runMacCommand(ctx, "/usr/sbin/networksetup", "-getproxybypassdomains", service)
	if err != nil {
		return nil, err
	}
	body := strings.TrimSpace(string(output))
	if body == "There aren't any bypass domains set on "+service+"." {
		return nil, nil
	}
	domains := strings.Split(body, "\n")
	for _, value := range domains {
		if !validSystemProxyException(value) {
			return nil, errors.New("MAC_PROXY_BYPASS_UNREADABLE")
		}
	}
	return domains, nil
}

func writeBypassDomains(ctx context.Context, service string, domains []string) error {
	args := []string{"-setproxybypassdomains", service}
	if len(domains) == 0 {
		args = append(args, "Empty")
	} else {
		args = append(args, domains...)
	}
	_, err := runMacCommand(ctx, "/usr/sbin/networksetup", args...)
	return err
}

func captureBypassDomains(current, targets []string) []string {
	var hosts []string
	for _, target := range targets {
		if strings.Contains(target, "://") {
			u, err := url.Parse(target)
			if err != nil {
				continue
			}
			target = u.Hostname()
		} else if host, _, err := net.SplitHostPort(target); err == nil {
			target = host
		}
		host := strings.TrimSuffix(strings.ToLower(target), ".")
		if captureHostPattern.MatchString(host) && strings.Contains(host, ".") && net.ParseIP(host) == nil {
			hosts = append(hosts, host)
		}
	}
	return slices.DeleteFunc(slices.Clone(current), func(exception string) bool {
		for _, host := range hosts {
			if systemProxyExceptionMatches(host, nil, exception) ||
				(strings.HasPrefix(host, "*.") && systemProxyExceptionMatches(strings.ToLower(exception), nil, host)) {
				return true
			}
		}
		return false
	})
}

// PrepareIOSCaptureRules runs before publishing a dynamic registration. Only
// the active simulator can change the list, under the same lock as stop.
func (n *Netplane) PrepareIOSCaptureRules(ctx context.Context, workspace string, device contracts.Device, rules []Rule) error {
	if device.Platform != "ios" || device.Kind != "simulator" || n.capture == nil {
		return nil
	}
	return n.prepareMacBypass(ctx, device.DeviceID, workspace, rules)
}

func (n *Netplane) prepareMacBypass(ctx context.Context, deviceID, workspace string, rules []Rule) error {
	n.capture.proxyMu.RLock()
	defer n.capture.proxyMu.RUnlock()
	n.capture.macProxyMu.Lock()
	defer n.capture.macProxyMu.Unlock()
	n.capture.mu.Lock()
	owner := n.capture.macProxyOwner
	active := owner != nil && owner.Active && (deviceID == "" || owner.Device.DeviceID == deviceID) &&
		owner.Workspace == workspace
	n.capture.mu.Unlock()
	if !active {
		return nil
	}
	owned, err := macProxyPointsAtVilox(ctx, owner.Port)
	if err != nil {
		return err
	}
	if !owned {
		return errors.New("MAC_PROXY_TAKEN_OVER")
	}
	return n.prepareMacBypassLocked(ctx, owner, rules)
}

func (n *Netplane) prepareMacBypassLocked(ctx context.Context, owner *captureDevice, rules []Rule) error {
	macProxyOwned.Lock()
	snapshot := macProxyOwned.snapshot
	macProxyOwned.Unlock()
	if snapshot == nil || len(snapshot.Exceptions) == 0 {
		return nil
	}
	n.capture.mu.Lock()
	hosts := mockHostsForDevices(n.capture, owner.Workspace, []string{owner.Device.DeviceID})
	if state := n.capture.workspaces[owner.Workspace]; state != nil {
		hosts = append(hosts, state.hosts...)
	}
	n.capture.mu.Unlock()
	for _, rule := range rules {
		_, _, host := ruleHost(rule)
		hosts = append(hosts, host)
	}
	current := snapshot.Exceptions
	if snapshot.Bypass != nil {
		current = snapshot.Bypass.Applied
	}
	next := captureBypassDomains(current, hosts)
	if len(next) == len(current) {
		return nil
	}
	live, err := readBypassDomains(ctx, snapshot.Service)
	if err != nil {
		return err
	}
	if !slices.Equal(live, current) {
		return errors.New("MAC_PROXY_TAKEN_OVER")
	}
	// Persist both possible values before mutating the service. A restart
	// must restore only our own write, never a later external edit.
	pending := *snapshot
	pending.Bypass = &macBypassChange{Applied: next}
	if snapshot.Bypass != nil {
		pending.Bypass.Previous = current
	}
	if err := n.saveMacProxySnapshot(&pending); err != nil {
		return err
	}
	if err := writeBypassDomains(ctx, snapshot.Service, next); err != nil {
		// A failed command can still have changed the preference. Only
		// discard the pending change when the old list is confirmed live.
		check, cancel := context.WithTimeout(context.WithoutCancel(ctx), macProxyPropagationTimeout)
		defer cancel()
		actual, readErr := readBypassDomains(check, snapshot.Service)
		if readErr == nil && slices.Equal(actual, current) {
			return errors.Join(err, n.saveMacProxySnapshot(snapshot))
		}
		return errors.Join(err, readErr)
	}
	deadline := time.Now().Add(macProxyPropagationTimeout)
	for {
		owned, err := macProxyPointsAtVilox(ctx, snapshot.Port)
		if err != nil {
			return err
		}
		if owned {
			break
		}
		if time.Now().After(deadline) {
			return errors.New("MAC_PROXY_BYPASS_NOT_PROPAGATED")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(macProxyPropagationPoll):
		}
	}
	if pending.Bypass.Previous != nil {
		// The earlier value is no longer ours once the new list is live.
		confirmed := pending
		confirmed.Bypass = &macBypassChange{Applied: next}
		return n.saveMacProxySnapshot(&confirmed)
	}
	return nil
}

func (s *macProxySnapshot) restoreBypass(ctx context.Context) error {
	change := s.Bypass
	if change == nil {
		return nil
	}
	current, err := readBypassDomains(ctx, s.Service)
	if err != nil {
		return err
	}
	if !slices.Equal(current, change.Applied) &&
		(change.Previous == nil || !slices.Equal(current, change.Previous)) {
		return nil
	}
	if err := writeBypassDomains(ctx, s.Service, s.Exceptions); err != nil {
		return err
	}
	current, err = readBypassDomains(ctx, s.Service)
	if err != nil {
		return err
	}
	if !slices.Equal(current, s.Exceptions) {
		return errors.New("MAC_PROXY_BYPASS_RESTORE_FAILED")
	}
	return nil
}
