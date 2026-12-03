package bilibili

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"strings"

	"dev.vilox/engine/extensions/bilibili/internal/netplane"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"golang.org/x/net/http/httpguts"
)

type HostSnapshot struct {
	Environment string `json:"environment"`
	HostsText   string `json:"hostsText"`
	SHA256      string `json:"sha256"`
}

type EnvironmentInput struct {
	Environment string            `json:"environment"`
	HostsText   *string           `json:"hostsText,omitempty"`
	Cached      *HostSnapshot     `json:"cached,omitempty"`
	Overrides   map[string]string `json:"overrides,omitempty"`
	Color       string            `json:"color,omitempty"`
}

type EnvironmentPlan struct {
	NetworkEnvironment contracts.NetworkEnvironment `json:"networkEnvironment"`
	Environment        string                       `json:"environment"`
	Source             string                       `json:"source"`
	Hosts              map[string]string            `json:"hosts"`
	RequestHeaders     map[string]string            `json:"requestHeaders"`
	Cache              *HostSnapshot                `json:"cache,omitempty"`
}

// PlanEnvironment is an offline transformation, not an environment switch.
// The caller explicitly chooses fresh exported hosts or a cached snapshot; no
// failed remote request is concealed by a silent fallback. Local overrides win.
func PlanEnvironment(input EnvironmentInput) (EnvironmentPlan, error) {
	if input.Environment != "fat1" && input.Environment != "uat" && input.Environment != "pre" && input.Environment != "prod" {
		return EnvironmentPlan{}, errors.New("BILIBILI_ENVIRONMENT_UNSUPPORTED")
	}
	if input.HostsText != nil && input.Cached != nil {
		return EnvironmentPlan{}, errors.New("BILIBILI_HOST_SOURCE_CONFLICT")
	}
	result := EnvironmentPlan{Environment: input.Environment, Source: "local", Hosts: map[string]string{}, RequestHeaders: map[string]string{}}
	var text *string
	if input.HostsText != nil {
		text, result.Source = input.HostsText, "hostsText"
	}
	if input.Cached != nil {
		if input.Cached.Environment != input.Environment || input.Cached.SHA256 != digest.Hash([]byte(input.Cached.HostsText)) {
			return EnvironmentPlan{}, errors.New("BILIBILI_HOST_CACHE_IDENTITY_MISMATCH")
		}
		text, result.Source = &input.Cached.HostsText, "cache"
	}
	if text != nil {
		var err error
		result.Hosts, err = parseHosts(*text)
		if err != nil {
			return EnvironmentPlan{}, err
		}
		result.Cache = &HostSnapshot{Environment: input.Environment, HostsText: *text, SHA256: digest.Hash([]byte(*text))}
	}
	for host, address := range input.Overrides {
		if !hostName(host) || net.ParseIP(address) == nil {
			return EnvironmentPlan{}, errors.New("BILIBILI_HOST_OVERRIDE_INVALID")
		}
		result.Hosts[strings.ToLower(host)] = address
	}
	if len(result.Hosts) == 0 && input.Environment != "prod" {
		return EnvironmentPlan{}, errors.New("BILIBILI_ENVIRONMENT_HOSTS_REQUIRED")
	}
	if !httpguts.ValidHeaderFieldValue(input.Color) {
		return EnvironmentPlan{}, errors.New("BILIBILI_COLOR_HEADER_INVALID")
	}
	if input.Color != "" {
		result.RequestHeaders["x1-bilispy-color"] = input.Color
	}
	result.NetworkEnvironment = contracts.NetworkEnvironment{HostsOverrides: result.Hosts, RequestHeaderOverrides: map[string][]string{}}
	for name, value := range result.RequestHeaders {
		result.NetworkEnvironment.RequestHeaderOverrides[name] = []string{value}
	}
	if err := netplane.ValidateNetworkEnvironment(result.NetworkEnvironment); err != nil {
		return EnvironmentPlan{}, err
	}
	return result, nil
}

func parseHosts(text string) (map[string]string, error) {
	result := map[string]string{}
	scanner := bufio.NewScanner(strings.NewReader(text))
	for line := 1; scanner.Scan(); line++ {
		content, _, _ := strings.Cut(scanner.Text(), "#")
		parts := strings.Fields(content)
		if len(parts) == 0 {
			continue
		}
		if len(parts) < 2 || net.ParseIP(parts[0]) == nil {
			return nil, fmt.Errorf("BILIBILI_HOSTS_INVALID_LINE: %d", line)
		}
		for _, host := range parts[1:] {
			if !hostName(host) {
				return nil, fmt.Errorf("BILIBILI_HOSTS_INVALID_LINE: %d", line)
			}
			host = strings.ToLower(host)
			if _, exists := result[host]; !exists {
				result[host] = parts[0] // Existing Hassan parser keeps the first entry.
			}
		}
	}
	return result, scanner.Err()
}

func hostName(host string) bool {
	if len(host) == 0 || len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, char := range label {
			if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '-') {
				return false
			}
		}
	}
	return true
}
