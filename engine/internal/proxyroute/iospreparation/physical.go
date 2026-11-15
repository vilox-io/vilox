package iospreparation

import (
	"bytes"
	"crypto/x509"
	"errors"
	"net"
	"strconv"
	"strings"
	"time"
)

var ErrPhysicalUnavailable = errors.New("IOS_PHYSICAL_SETTINGS_DRIVER_UNAVAILABLE")

func NewPhysicalPlan(req Request) (Plan, error) {
	b := req.Binding
	for _, value := range []string{b.EngineInstance, b.WorkspaceID, b.SessionID, b.ListenerID, b.HostAddress, b.SessionGeneration, b.NetworkBindingID, b.RouteID, b.DeviceID, b.PlatformIdentity, b.DebugTarget, b.BootIdentity, b.ConnectionGeneration} {
		if strings.TrimSpace(value) == "" {
			return Plan{}, ErrInvalid
		}
	}
	if b.RuntimeKind != "physical" || len(req.ServiceIDs) != 0 {
		return Plan{}, ErrInvalid
	}
	desired, err := PhysicalEndpoint(b.ProxyAddress, "")
	if err != nil {
		return Plan{}, err
	}
	cert, err := x509.ParseCertificate(req.CADER)
	if err != nil || !bytes.Equal(cert.Raw, req.CADER) || !cert.IsCA || !cert.BasicConstraintsValid || cert.KeyUsage&x509.KeyUsageCertSign == 0 || cert.CheckSignatureFrom(cert) != nil || time.Now().Before(cert.NotBefore) || !time.Now().Before(cert.NotAfter) || hashBytes(req.CADER) != b.CASHA256 {
		return Plan{}, ErrInvalid
	}
	p := Plan{ID: randomID(), CreatedAt: now(), Binding: b, BindingHash: BindingHash(b), Scope: PhysicalSettingsScope, Changes: []Change{}, CADER: append([]byte(nil), req.CADER...), Physical: &PhysicalPlan{Desired: desired}, Limitations: []string{
		"The selected Wi-Fi HTTP proxy affects other Apps on that network; traffic is connection-scoped, not App process attribution.",
		"Settings readback proves saved proxy configuration, not CA trust or target-App TLS acceptance.",
		"The original Off or Manual configuration and its unauthenticated manual fields must be readable; opaque or authenticated original settings are rejected before saving.",
	}}
	p.Hash = PlanHash(p)
	return p, nil
}

func PhysicalEndpoint(address, network string) (PhysicalWiFiSnapshot, error) {
	host, port, err := net.SplitHostPort(address)
	ip := net.ParseIP(host)
	number, portErr := strconv.Atoi(port)
	if err != nil || portErr != nil || number < 1 || number > 65535 || ip == nil || ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() {
		return PhysicalWiFiSnapshot{}, ErrInvalid
	}
	authentication := false
	return PhysicalWiFiSnapshot{NetworkName: network, Proxy: PhysicalProxyConfiguration{Mode: "manual", Server: &host, Port: &port, Authentication: &authentication}, ObservationRefs: []string{}}, nil
}

func ValidatePhysicalOriginal(snapshot *PhysicalWiFiSnapshot) error {
	if snapshot == nil || snapshot.NetworkName == "" || len(snapshot.ObservationRefs) == 0 || (snapshot.Proxy.Mode != "off" && snapshot.Proxy.Mode != "manual") || snapshot.Proxy.Server == nil || snapshot.Proxy.Port == nil || snapshot.Proxy.Authentication == nil || *snapshot.Proxy.Authentication || snapshot.Proxy.PACURL != nil {
		return errors.New("IOS_PHYSICAL_PROXY_ORIGINAL_CONFIGURATION_UNSUPPORTED")
	}
	if snapshot.Proxy.Mode == "manual" {
		port, err := strconv.Atoi(*snapshot.Proxy.Port)
		if strings.TrimSpace(*snapshot.Proxy.Server) == "" || err != nil || port < 1 || port > 65535 {
			return errors.New("IOS_PHYSICAL_PROXY_ORIGINAL_CONFIGURATION_UNSUPPORTED")
		}
	}
	return nil
}

// Compare the observable configuration delta only. Unchanged opaque PAC data
// is not invented as empty, while every field we write must be read back.
func PhysicalSnapshotMatches(actual, expected *PhysicalWiFiSnapshot) bool {
	if actual == nil || expected == nil || expected.NetworkName == "" || actual.NetworkName != expected.NetworkName || actual.Proxy.Mode != expected.Proxy.Mode {
		return false
	}
	stringMatches := func(a, e *string) bool { return e == nil || a != nil && *a == *e }
	boolMatches := func(a, e *bool) bool { return e == nil || a != nil && *a == *e }
	return stringMatches(actual.Proxy.Server, expected.Proxy.Server) && stringMatches(actual.Proxy.Port, expected.Proxy.Port) && boolMatches(actual.Proxy.Authentication, expected.Proxy.Authentication) && stringMatches(actual.Proxy.PACURL, expected.Proxy.PACURL)
}
