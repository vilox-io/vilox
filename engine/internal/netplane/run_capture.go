package netplane

import (
	"slices"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
)

// CaptureRoute is copied at request entry. Published targets, rule sets and
// environment are immutable, even when a registration changes during upload.
type CaptureRoute struct {
	hosts             []string
	environment       *networkEnvironment
	rules, sceneRules captureRules
}

func CompileCaptureRoute(hosts []string, environment *contracts.NetworkEnvironment, rules, scene []Rule) (CaptureRoute, error) {
	if err := ValidateCaptureHosts(hosts); err != nil {
		return CaptureRoute{}, err
	}
	route := CaptureRoute{
		hosts:      slices.Clone(hosts),
		rules:      compileCaptureRules(rules),
		sceneRules: compileCaptureRules(scene),
	}
	if environment != nil {
		plan, err := compileNetworkEnvironment(*environment)
		if err != nil {
			return CaptureRoute{}, err
		}
		if len(plan.upstreamCAs) != 0 {
			// Resolve the selected trust files once, before device preparation.
			plan.trust, err = upstreamTLSClientConfig(plan)
			if err != nil {
				return CaptureRoute{}, err
			}
		}
		route.environment = plan
	}
	return route, nil
}

// Only an explicitly HTTP-only target rules out a TLS interception. Bare
// hosts (including host:port) and host-only rules can match either scheme.
func (route CaptureRoute) RequiresDeviceCA() bool {
	for _, targets := range [][]string{route.hosts, route.rules.targets, route.sceneRules.targets} {
		for _, target := range targets {
			if !explicitHTTP(target) {
				return true
			}
		}
	}
	return false
}

func explicitHTTP(target string) bool {
	scheme, _, found := strings.Cut(target, "://")
	return found && strings.EqualFold(scheme, "http")
}

// Dynamic mock and replay registrations use the same rule semantics as a
// frozen route. A path-only rule adds no interception target of its own.
func RulesRequireDeviceCA(rules []Rule) bool {
	for _, rule := range rules {
		if target := ruleTarget(rule); target != "" && !explicitHTTP(target) {
			return true
		}
	}
	return false
}

// A borrowed endpoint follows the run until it is returned. In particular,
// gaps between attempts must not activate the manual scene.
func (c *capturePlane) routeLocked(workspace, deviceID string) requestRoute {
	if attempt := c.deviceAttempts[deviceID]; attempt != nil {
		return requestRoute{CaptureRoute: attempt.route, deviceID: deviceID, attemptID: attempt.id}
	}
	if device := c.devices[deviceID]; device != nil && device.RunID != "" {
		return requestRoute{}
	}
	if state := c.workspaces[workspace]; state != nil {
		return requestRoute{
			deviceID:     deviceID,
			CaptureRoute: CaptureRoute{hosts: state.hosts, environment: state.environment, sceneRules: state.sceneRules},
		}
	}
	return requestRoute{}
}

type requestRoute struct {
	CaptureRoute
	deviceID, attemptID string
}

func (n *Netplane) requestRoute(ep *captureEndpoint) requestRoute {
	n.capture.mu.Lock()
	defer n.capture.mu.Unlock()
	if len(ep.devices) != 1 {
		return requestRoute{}
	}
	for id := range ep.devices {
		return n.capture.routeLocked(ep.workspace, id)
	}
	return requestRoute{}
}
