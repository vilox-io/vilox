package netplane

import (
	"context"
	"errors"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"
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

// Simulator URLSession treats a bare DNS parent as an exception for its
// subdomains, even when CFNetwork's proxy lookup says otherwise.
func simulatorParentMatches(host, exception string) bool {
	domain := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(exception)), ".")
	return strings.Contains(domain, ".") && strings.HasSuffix(host, "."+domain) &&
		validSystemProxyExceptionSuffix(domain) && net.ParseIP(domain) == nil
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
		domain := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(exception)), ".")
		if net.ParseIP(domain) != nil {
			return false
		}
		for _, host := range hosts {
			if systemProxyExceptionMatches(host, nil, domain) || simulatorParentMatches(host, domain) ||
				(strings.HasPrefix(host, "*.") && systemProxyExceptionMatches(domain, nil, host)) {
				return true
			}
		}
		return false
	})
}

// The empty device ID denotes a manual workspace edit. It must not
// change the exceptions while a run is using this simulator.
func (n *Netplane) prepareMacBypass(ctx context.Context, deviceID, workspace string, replacement *captureRules) error {
	n.capture.proxyMu.RLock()
	defer n.capture.proxyMu.RUnlock()
	n.capture.macProxyMu.Lock()
	defer n.capture.macProxyMu.Unlock()
	n.capture.mu.Lock()
	owner := n.capture.macProxyOwner
	active := owner != nil && owner.Active && (deviceID == "" || owner.Device.DeviceID == deviceID) &&
		owner.Workspace == workspace && (deviceID != "" || owner.RunID == "")
	n.capture.mu.Unlock()
	if !active {
		return nil
	}
	return n.syncMacBypassLocked(ctx, owner, deviceID, replacement)
}

func (n *Netplane) syncMacBypassLocked(ctx context.Context, owner *captureDevice, deviceID string, replacement *captureRules) error {
	owned, err := macProxyPointsAtVilox(ctx, owner.Port)
	if err != nil {
		return err
	}
	if !owned {
		return errors.New("MAC_PROXY_TAKEN_OVER")
	}
	return n.prepareMacBypassLocked(ctx, owner, deviceID, replacement)
}

func (n *Netplane) prepareMacBypassLocked(ctx context.Context, owner *captureDevice, deviceID string, replacement *captureRules) error {
	macProxyOwned.Lock()
	snapshot := macProxyOwned.snapshot
	macProxyOwned.Unlock()
	if snapshot == nil || len(snapshot.Exceptions) == 0 {
		return nil
	}
	n.capture.mu.Lock()
	route := n.capture.routeLocked(owner.Workspace, owner.Device.DeviceID)
	n.capture.mu.Unlock()
	if replacement != nil {
		if deviceID == "" {
			route.sceneRules = *replacement
		} else {
			route.rules = *replacement
		}
	}
	hosts := slices.Concat(route.hosts, route.rules.targets, route.sceneRules.targets)
	current := snapshot.Exceptions
	if snapshot.Bypass != nil {
		current = snapshot.Bypass.Applied
	}
	next := captureBypassDomains(snapshot.Exceptions, hosts)
	if slices.Equal(next, current) {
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
