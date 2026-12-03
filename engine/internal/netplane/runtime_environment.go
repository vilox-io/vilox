package netplane

import (
	"context"
	"errors"
	"regexp"
	"strings"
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

func (n *Netplane) SetCaptureHosts(ctx context.Context, workspace string, hosts []string) error {
	if err := ValidateCaptureHosts(hosts); err != nil {
		return err
	}
	if n == nil || n.capture == nil {
		return nil
	}
	if err := n.SetWorkspace(ctx, workspace); err != nil {
		return err
	}
	n.capture.mu.Lock()
	if n.capture.workspaceID == workspace {
		n.capture.hosts = captureHosts(hosts)
	}
	n.capture.mu.Unlock()
	return nil
}

func (n *Netplane) ApplyEnvironment(ctx context.Context, workspace string) ([]string, error) {
	if n == nil || n.capture == nil {
		return []string{}, nil
	}
	if err := n.SetWorkspace(ctx, workspace); err != nil {
		return nil, err
	}
	if err := n.ReloadScene(); err != nil {
		return nil, err
	}
	return []string{workspace}, nil
}
