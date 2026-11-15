package netplane

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/proxyroute/iospreparation"
)

// The snapshot precedes the system write. Consulting the current system proxy
// after applying our endpoint would route the Engine back into its own listener.
type hostProxyUpstream struct {
	planID string
	http   *url.URL
	https  *url.URL
}

func proxyPreferenceEnabled(props map[string]json.RawMessage, key string) (bool, error) {
	raw, exists := props[key]
	if !exists {
		return false, nil
	}
	var value int
	if json.Unmarshal(raw, &value) != nil || value != 0 && value != 1 {
		return false, errors.New("IOS_HOST_PROXY_PREFERENCE_INVALID")
	}
	return value == 1, nil
}

func originalProxyEndpoint(props map[string]json.RawMessage, scheme string, listener string) (*url.URL, error) {
	prefix := strings.ToUpper(scheme)
	enabled, err := proxyPreferenceEnabled(props, prefix+"Enable")
	if err != nil || !enabled {
		return nil, err
	}
	var host string
	var port int
	if json.Unmarshal(props[prefix+"Proxy"], &host) != nil || json.Unmarshal(props[prefix+"Port"], &port) != nil || host == "" || strings.TrimSpace(host) != host || strings.ContainsAny(host, "/@?#\\") || port < 1 || port > 65535 {
		return nil, errors.New("IOS_HOST_PROXY_UPSTREAM_INVALID")
	}
	address := net.JoinHostPort(host, strconv.Itoa(port))
	if address == listener {
		return nil, errors.New("IOS_HOST_PROXY_UPSTREAM_LOOP")
	}
	// macOS HTTPProxy and HTTPSProxy both designate ordinary HTTP forward
	// proxies. HTTPS destinations use CONNECT; HTTPSProxy does not mean a
	// TLS connection to the proxy itself.
	return &url.URL{Scheme: "http", Host: address}, nil
}

func compileHostProxyUpstream(plan iospreparation.Plan) (*hostProxyUpstream, error) {
	if plan.Scope != "shared-mac-host" || len(plan.Changes) == 0 {
		return nil, errors.New("IOS_HOST_PROXY_PLAN_REQUIRED")
	}
	var selected *hostProxyUpstream
	for _, change := range plan.Changes {
		var props map[string]json.RawMessage
		if json.Unmarshal(change.Before, &props) != nil {
			return nil, errors.New("IOS_HOST_PROXY_PREFERENCE_INVALID")
		}
		for _, key := range []string{"ProxyAutoConfigEnable", "ProxyAutoDiscoveryEnable"} {
			enabled, err := proxyPreferenceEnabled(props, key)
			if err != nil {
				return nil, err
			}
			if enabled {
				return nil, errors.New("IOS_HOST_PROXY_AUTOMATIC_UPSTREAM_UNSUPPORTED")
			}
		}
		socks, err := proxyPreferenceEnabled(props, "SOCKSEnable")
		if err != nil {
			return nil, err
		}
		ftp, err := proxyPreferenceEnabled(props, "FTPEnable")
		if err != nil {
			return nil, err
		}
		if !change.BeforeEnabled && (socks || ftp) {
			return nil, errors.New("IOS_HOST_PROXY_DORMANT_SETTINGS_UNSUPPORTED")
		}
		policy := &hostProxyUpstream{planID: plan.ID}
		if change.BeforeEnabled {
			policy.http, err = originalProxyEndpoint(props, "http", plan.Binding.ProxyAddress)
			if err != nil {
				return nil, err
			}
			policy.https, err = originalProxyEndpoint(props, "https", plan.Binding.ProxyAddress)
			if err != nil {
				return nil, err
			}
			if socks && (policy.http == nil || policy.https == nil) {
				return nil, errors.New("IOS_HOST_PROXY_SOCKS_UPSTREAM_UNSUPPORTED")
			}
		}
		if selected != nil && (proxyEndpoint(selected.http) != proxyEndpoint(policy.http) || proxyEndpoint(selected.https) != proxyEndpoint(policy.https)) {
			return nil, errors.New("IOS_HOST_PROXY_PRIMARY_UPSTREAM_AMBIGUOUS")
		}
		selected = policy
	}
	return selected, nil
}

func proxyEndpoint(value *url.URL) string {
	if value == nil {
		return ""
	}
	return value.String()
}

func (b *runtimeBinding) proxyForRequest(request *http.Request) (*url.URL, error) {
	policy := b.hostProxy.Load()
	if policy == nil {
		return nil, nil
	}
	switch request.URL.Scheme {
	case "http":
		return policy.http, nil
	case "https":
		return policy.https, nil
	default:
		return nil, errors.New("IOS_HOST_PROXY_REQUEST_SCHEME_UNSUPPORTED")
	}
}

func (s *IOSPreparationService) prepareHostProxy(ctx context.Context, plan iospreparation.Plan) error {
	policy, err := compileHostProxyUpstream(plan)
	if err != nil {
		return err
	}
	s.n.mu.Lock()
	l := s.n.listeners[plan.Binding.SessionID]
	if l == nil || l.CA == nil || !bytes.Equal(l.CA.Cert.Raw, plan.CADER) {
		s.n.mu.Unlock()
		return errors.New("IOS_PREPARATION_LISTENER_CA_CHANGED")
	}
	ca := l.CA
	s.n.mu.Unlock()
	// Verify a server leaf rather than treating a CA as an SSL leaf. This
	// uses only the existing listener's in-memory certificate cache, performs
	// no request and never adds a custom trust anchor or changes system trust.
	const trustProbeName = "vilox-proxy-preflight.invalid"
	leaf, err := ca.Leaf(trustProbeName)
	if err != nil {
		return err
	}
	certificate, err := x509.ParseCertificate(leaf.Certificate[0])
	if err != nil {
		return err
	}
	intermediates := x509.NewCertPool()
	intermediates.AddCert(ca.Cert)
	if _, err = certificate.Verify(x509.VerifyOptions{DNSName: trustProbeName, Intermediates: intermediates, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err != nil {
		return fmt.Errorf("IOS_HOST_PROXY_MAC_CA_NOT_TRUSTED: %w", err)
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	s.n.mu.Lock()
	defer s.n.mu.Unlock()
	l = s.n.listeners[plan.Binding.SessionID]
	if !listenerLive(l) || l.CA != ca || l.iosLifetimeID != plan.Binding.ListenerID || l.current == nil || l.current.Info.OwnerScope != "manual" || l.current.Info.OwnerID != plan.Binding.SessionID || l.current.Info.State != "active" || !l.current.Info.Ready {
		return errors.New("IOS_HOST_PROXY_LISTENER_CHANGED")
	}
	l.hostProxy = policy
	l.current.hostProxy.Store(policy)
	l.current.Transport.CloseIdleConnections()
	return nil
}

func (s *IOSPreparationService) releaseHostProxy(record iospreparation.Record) {
	if record.Plan.Scope != "shared-mac-host" || record.State != "closed" || !record.RestoreVerified {
		return
	}
	s.n.mu.Lock()
	defer s.n.mu.Unlock()
	l := s.n.listeners[record.Plan.Binding.SessionID]
	if l == nil || l.hostProxy == nil || l.hostProxy.planID != record.Plan.ID {
		return
	}
	l.hostProxy = nil
	// Restoring preferences does not close already accepted proxy sockets.
	// Their binding keeps its original upstream until real socket retirement.
}

func hostProxyConfiguration(record iospreparation.Record) (*contracts.IOSProxyPreparation, error) {
	if record.Plan.Scope != "shared-mac-host" {
		return nil, nil
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return nil, err
	}
	var result contracts.IOSProxyPreparation
	if err = json.Unmarshal(raw, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func hostProxySnapshot(snapshot iospreparation.Snapshot) (contracts.IOSProxySnapshot, error) {
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return contracts.IOSProxySnapshot{}, err
	}
	var result contracts.IOSProxySnapshot
	if err = json.Unmarshal(raw, &result); err != nil {
		return result, err
	}
	return result, nil
}
