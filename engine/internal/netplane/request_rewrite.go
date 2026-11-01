package netplane

import (
	"errors"

	"dev.vilox/engine/internal/contracts"
)

// Header rewriting is a single selected action. Matching and immutable source
// evidence use the incoming request; only the outgoing clone receives this plan.
func compileRequestHeaderRewrite(rule Rule) (*networkEnvironment, error) {
	if rule.Action != "requestHeaders" {
		if len(rule.RequestHeaderOverrides) != 0 {
			return nil, errors.New("NETWORK_REQUEST_HEADER_ACTION_REQUIRED")
		}
		return nil, nil
	}
	if len(rule.RequestHeaderOverrides) == 0 {
		return nil, errors.New("NETWORK_REQUEST_HEADER_OVERRIDES_REQUIRED")
	}
	return compileNetworkEnvironment(contracts.NetworkEnvironment{RequestHeaderOverrides: rule.RequestHeaderOverrides})
}
