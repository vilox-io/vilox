package iospreparation

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"
)

func digest(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return hashBytes(b)
}
func hashBytes(b []byte) string    { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func BindingHash(b Binding) string { return digest(b) }
func PlanHash(p Plan) string       { p.Hash = ""; return digest(p) }

func equalJSON(a, b json.RawMessage) bool {
	var left, right any
	d := json.NewDecoder(bytes.NewReader(a))
	d.UseNumber()
	if d.Decode(&left) != nil {
		return false
	}
	d = json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	return d.Decode(&right) == nil && reflect.DeepEqual(left, right)
}

func newPlan(req Request, snap Snapshot) (Plan, error) {
	b := req.Binding
	for _, v := range []string{b.EngineInstance, b.WorkspaceID, b.SessionID, b.ListenerID, b.HostAddress, b.SessionGeneration, b.NetworkBindingID, b.RouteID, b.DeviceID, b.PlatformIdentity, b.DebugTarget, b.BootIdentity, b.ConnectionGeneration, b.AppID} {
		if strings.TrimSpace(v) == "" {
			return Plan{}, ErrInvalid
		}
	}
	if snap.HostID == "" || snap.SetID == "" || b.RuntimeKind == "simulator" && !primaryRoutesValid(snap) {
		return Plan{}, ErrInvalid
	}
	host, rawPort, err := net.SplitHostPort(b.ProxyAddress)
	port, pe := strconv.Atoi(rawPort)
	ip := net.ParseIP(host)
	if err != nil || pe != nil || ip == nil || ip.IsUnspecified() || ip.IsMulticast() || port < 1 || port > 65535 {
		return Plan{}, ErrInvalid
	}
	if b.RuntimeKind != "simulator" && b.RuntimeKind != "physical" || b.RuntimeKind == "simulator" && !ip.IsLoopback() || b.RuntimeKind == "physical" && ip.IsLoopback() {
		return Plan{}, ErrInvalid
	}
	cert, err := x509.ParseCertificate(req.CADER)
	if err != nil || !bytes.Equal(cert.Raw, req.CADER) || !cert.IsCA || !cert.BasicConstraintsValid || cert.KeyUsage&x509.KeyUsageCertSign == 0 || cert.CheckSignatureFrom(cert) != nil || time.Now().Before(cert.NotBefore) || !time.Now().Before(cert.NotAfter) || hashBytes(req.CADER) != b.CASHA256 {
		return Plan{}, fmt.Errorf("%w: CA", ErrInvalid)
	}
	p := Plan{ID: randomID(), CreatedAt: now(), Binding: b, BindingHash: BindingHash(b), Original: snap, CADER: append([]byte(nil), req.CADER...), DeliveryURL: req.DeliveryURL, Changes: []Change{}, Limitations: []string{
		"Proxy configuration is not target-App TLS acceptance; certificate pinning and custom network stacks may bypass or reject it.",
		"A shared proxy listener does not attribute unrelated traffic to the selected App.",
		"CA installation and trust are not performed by this module.",
	}}
	if p.DeliveryURL != "" {
		u, e := url.Parse(p.DeliveryURL)
		if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
			return Plan{}, ErrInvalid
		}
	}
	if b.RuntimeKind == "physical" {
		if len(req.ServiceIDs) != 0 || p.DeliveryURL == "" {
			return Plan{}, ErrInvalid
		}
		p.Scope = "physical-manual"
		p.Limitations = append(p.Limitations, "Wi-Fi proxy, profile installation and full certificate trust require user action. No public device configuration readback is provided; close remains manual pending.")
	} else {
		p.Scope = "shared-mac-host"
		p.Limitations = append(p.Limitations, "Every selected Mac network service affects other processes and simulators. This is not per-App or per-simulator isolation.", "Apply replaces HTTP/HTTPS endpoints, disables PAC/discovery/SOCKS/FTP and clears bypass rules on selected services; original values remain in this plan.")
		ids := append([]string(nil), req.ServiceIDs...)
		sort.Strings(ids)
		if !reflect.DeepEqual(ids, snap.PrimaryServices) {
			return Plan{}, fmt.Errorf("%w: select exactly the live primary service UUIDs", ErrInvalid)
		}
		for _, id := range ids {
			var s *Service
			for i := range snap.Services {
				if snap.Services[i].ID == id {
					s = &snap.Services[i]
					break
				}
			}
			if s == nil || !s.Enabled {
				return Plan{}, ErrInvalid
			}
			var props map[string]json.RawMessage
			if json.Unmarshal(s.Proxies, &props) != nil {
				return Plan{}, ErrInvalid
			}
			if props == nil {
				props = map[string]json.RawMessage{}
			}
			for k, v := range map[string]any{"HTTPEnable": 1, "HTTPProxy": host, "HTTPPort": port, "HTTPSEnable": 1, "HTTPSProxy": host, "HTTPSPort": port, "ProxyAutoConfigEnable": 0, "ProxyAutoDiscoveryEnable": 0, "SOCKSEnable": 0, "FTPEnable": 0, "ExceptionsList": []string{}, "ExcludeSimpleHostnames": 0} {
				props[k], _ = json.Marshal(v)
			}
			after, _ := json.Marshal(props)
			p.Changes = append(p.Changes, Change{ServiceID: id, BeforeEnabled: s.ProxiesEnabled, Before: append(json.RawMessage(nil), s.Proxies...), AfterEnabled: true, After: after})
		}

	}
	p.Hash = PlanHash(p)
	if p.Hash == "" {
		return Plan{}, ErrInvalid
	}
	return p, nil
}

func configurationEqual(a, b Snapshot) bool {
	if a.HostID != b.HostID || a.UID != b.UID || a.SetID != b.SetID || len(a.Services) != len(b.Services) || !reflect.DeepEqual(a.PrimaryServices, b.PrimaryServices) || !reflect.DeepEqual(a.PrimaryRoutes, b.PrimaryRoutes) {
		return false
	}
	for i, s := range a.Services {
		t := b.Services[i]
		if s.ID != t.ID || s.Name != t.Name || s.Interface != t.Interface || s.Enabled != t.Enabled || s.ProxiesEnabled != t.ProxiesEnabled || !equalJSON(s.Proxies, t.Proxies) {
			return false
		}
	}
	return true
}

func desiredSnapshot(p Plan) Snapshot {
	b, _ := json.Marshal(p.Original)
	var s Snapshot
	_ = json.Unmarshal(b, &s)
	for i := range s.Services {
		for _, c := range p.Changes {
			if s.Services[i].ID == c.ServiceID {
				s.Services[i].ProxiesEnabled = c.AfterEnabled
				s.Services[i].Proxies = c.After
			}
		}
	}
	return s
}

// AppliedProxies is independently read from SystemConfiguration's applied
// Setup service state, not echoed from the write arguments. Disabled/absent
// dictionaries have no effective proxy; enabled ones must match in full.
func appliedEqual(s Snapshot, changes []Change, before bool) bool {
	for _, c := range changes {
		found := false
		for _, svc := range s.Services {
			if svc.ID == c.ServiceID {
				found = true
				wanted, enabled := c.After, c.AfterEnabled
				if before {
					wanted, enabled = c.Before, c.BeforeEnabled
				}
				if !enabled {
					if !equalJSON(svc.AppliedProxies, json.RawMessage(`null`)) && !equalJSON(svc.AppliedProxies, json.RawMessage(`{}`)) {
						return false
					}
				} else if !equalJSON(svc.AppliedProxies, wanted) {
					return false
				}
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func authorized(p Plan, a Authorization) bool {
	if a.PlanHash != p.Hash || p.BindingHash != BindingHash(p.Binding) || a.BindingHash != p.BindingHash {
		return false
	}
	ids := append([]string(nil), a.ServiceIDs...)
	sort.Strings(ids)
	if p.Scope == "shared-mac-host" && !a.SharedHostApproved || len(ids) != len(p.Changes) {
		return false
	}
	for i, c := range p.Changes {
		if ids[i] != c.ServiceID {
			return false
		}
	}
	return true
}

func frozenEqual(a, b Snapshot) bool {
	if !configurationEqual(a, b) || !equalJSON(a.EffectiveProxies, b.EffectiveProxies) {
		return false
	}
	for i, s := range a.Services {
		if !equalJSON(s.AppliedProxies, b.Services[i].AppliedProxies) {
			return false
		}
	}
	return true
}

// The UUID index and per-family routes are separate facts. No interface is
// inferred from the configured BSD name or from the first scoped dictionary.
func primaryRoutesValid(s Snapshot) bool {
	if len(s.PrimaryRoutes) == 0 {
		return false
	}
	families, ids := map[string]bool{}, map[string]bool{}
	for _, r := range s.PrimaryRoutes {
		if r.Family != "IPv4" && r.Family != "IPv6" || families[r.Family] || r.ServiceID == "" || r.Interface == "" {
			return false
		}
		families[r.Family] = true
		found := false
		for _, service := range s.Services {
			if service.ID == r.ServiceID && service.Enabled {
				found = true
				break
			}
		}
		if !found {
			return false
		}
		ids[r.ServiceID] = true
	}
	index := make([]string, 0, len(ids))
	for id := range ids {
		index = append(index, id)
	}
	sort.Strings(index)
	return reflect.DeepEqual(index, s.PrimaryServices)
}

func effectiveMatches(s Snapshot, p Plan) bool {
	var effective map[string]json.RawMessage
	if !primaryRoutesValid(s) || json.Unmarshal(s.EffectiveProxies, &effective) != nil || !proxyPolicyMatches(effective, p.Binding.ProxyAddress) {
		return false
	}
	var scoped map[string]json.RawMessage
	if json.Unmarshal(effective["__SCOPED__"], &scoped) != nil || scoped == nil {
		return false
	}
	selected := map[string]bool{}
	for _, change := range p.Changes {
		selected[change.ServiceID] = true
	}
	for _, route := range s.PrimaryRoutes {
		var policy map[string]json.RawMessage
		if !selected[route.ServiceID] || json.Unmarshal(scoped[route.Interface], &policy) != nil || !proxyPolicyMatches(policy, p.Binding.ProxyAddress) {
			return false
		}
	}
	return true
}

func proxyPolicyMatches(v map[string]json.RawMessage, address string) bool {
	if v == nil {
		return false
	}
	host, rawPort, _ := net.SplitHostPort(address)
	port, _ := strconv.Atoi(rawPort)
	for k, w := range map[string]any{"HTTPEnable": 1, "HTTPProxy": host, "HTTPPort": port, "HTTPSEnable": 1, "HTTPSProxy": host, "HTTPSPort": port} {
		b, _ := json.Marshal(w)
		if !equalJSON(v[k], b) {
			return false
		}
	}
	for _, k := range []string{"ProxyAutoConfigEnable", "ProxyAutoDiscoveryEnable", "SOCKSEnable", "FTPEnable", "ExcludeSimpleHostnames"} {
		if b, ok := v[k]; ok && !equalJSON(b, json.RawMessage(`0`)) {
			return false
		}
	}
	if b, ok := v["ExceptionsList"]; ok && !equalJSON(b, json.RawMessage(`[]`)) {
		return false
	}
	// Without a target URL/App routing fact, domain or App-specific policies
	// cannot be resolved into this selected service's capture proof.
	for _, k := range []string{"__SUPPLEMENTAL__", "__SERVICES__", "SupplementalMatchDomains", "SupplementalMatchOrders", "__MATCH_DOMAIN__"} {
		if _, exists := v[k]; exists {
			return false
		}
	}
	return true
}
