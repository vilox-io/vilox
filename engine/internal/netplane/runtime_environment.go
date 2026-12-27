package netplane

import (
	"context"
	"errors"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var captureHostPattern = regexp.MustCompile(`^(?:\*\.)?(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)*[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

func ValidateCaptureHosts(hosts []string) error {
	if len(hosts) > 256 {
		return errors.New("NETWORK_CAPTURE_HOSTS_TOO_MANY")
	}
	seen := map[string]bool{}
	for _, host := range hosts {
		if strings.Contains(host, "://") {
			target, err := url.Parse(host)
			if err != nil || target.User != nil || target.Fragment != "" ||
				(target.Scheme != "http" && target.Scheme != "https") ||
				!captureHostPattern.MatchString(strings.ToLower(target.Hostname())) ||
				strings.Contains(target.Path, "*") && (!strings.HasSuffix(target.Path, "*") || strings.Count(target.Path, "*") != 1) ||
				strings.Contains(target.RawQuery, "*") {
				return errors.New("NETWORK_CAPTURE_HOST_INVALID")
			}
			if port := target.Port(); port != "" {
				number, err := strconv.Atoi(port)
				if err != nil || number < 1 || number > 65535 {
					return errors.New("NETWORK_CAPTURE_HOST_INVALID")
				}
			}
			if _, err := url.ParseQuery(target.RawQuery); err != nil || len(host) > 2048 || host != strings.TrimSpace(host) || seen[host] {
				return errors.New("NETWORK_CAPTURE_HOST_INVALID")
			}
			seen[host] = true
			continue
		}
		normalized := strings.TrimSuffix(host, ".")
		valid := captureHostPattern.MatchString(strings.ToLower(normalized))
		if !valid {
			if name, port, err := net.SplitHostPort(normalized); err == nil {
				number, portErr := strconv.Atoi(port)
				valid = portErr == nil && number >= 1 && number <= 65535 && captureHostPattern.MatchString(strings.ToLower(name))
			}
		}
		if normalized == "" || host != normalized || host != strings.TrimSpace(host) || len(host) > 253 || !valid || seen[strings.ToLower(host)] {
			return errors.New("NETWORK_CAPTURE_HOST_INVALID")
		}
		seen[strings.ToLower(host)] = true
	}
	return nil
}

// Reload committed hosts before updating the proxy. Another writer may have
// committed newer targets since the caller released the workspace lock.
func (n *Netplane) ApplyCaptureHosts(ctx context.Context, workspace string) error {
	if n == nil || n.capture == nil {
		return nil
	}
	if err := n.RefreshWorkspace(ctx, workspace); err != nil {
		return err
	}
	return n.prepareMacBypass(ctx, "", workspace, nil)
}
