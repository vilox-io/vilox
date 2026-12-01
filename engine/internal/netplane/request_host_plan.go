package netplane

import (
	"net/netip"
	"strings"
)

func canonicalRecordingPlanHost(host string) string {
	value := strings.TrimSpace(host)
	if address, err := netip.ParseAddr(strings.Trim(value, "[]")); err == nil {
		return address.String()
	}
	return strings.ToLower(strings.TrimSuffix(value, "."))
}

func validRecordingPlanMatchHost(host string) bool {
	value := strings.TrimSpace(host)
	if value == "" {
		return false
	}
	if _, err := netip.ParseAddr(strings.Trim(value, "[]")); err == nil {
		return true
	}
	return validEnvironmentHost(value)
}
