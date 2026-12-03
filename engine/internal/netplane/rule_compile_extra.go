package netplane

import (
	"errors"
	"net/url"

	"dev.vilox/engine/internal/contracts"
)

func validateReplayURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.Scheme != "http" && parsed.Scheme != "https" {
		return errors.New("NETWORK_REPLAY_URL_INVALID")
	}
	return nil
}

func compileRequestHeaderRewrite(rule Rule) (*networkEnvironment, error) {
	if len(rule.RequestHeaderOverrides) == 0 {
		return nil, nil
	}
	return compileNetworkEnvironment(contracts.NetworkEnvironment{
		HostsOverrides:         map[string]string{},
		RequestHeaderOverrides: rule.RequestHeaderOverrides,
	})
}
