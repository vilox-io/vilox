package netplane

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"net/netip"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/vpntunnel"
)

func newIOSPacketCarrierTLS(engineIdentity string) (*tls.Config, contracts.IOSPacketTunnelCarrierTLS, error) {
	var facts contracts.IOSPacketTunnelCarrierTLS
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, facts, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, facts, err
	}
	now := time.Now()
	template := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: engineIdentity}, NotBefore: now.Add(-time.Minute), NotAfter: now.Add(captureLeafLifetime), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, facts, err
	}
	certificate, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, facts, err
	}
	pin := sha256.Sum256(certificate.RawSubjectPublicKeyInfo)
	facts = contracts.IOSPacketTunnelCarrierTLS{Version: "tls13", ServerSPKISHA256: hex.EncodeToString(pin[:]), Protocol: "vilox-ip-v1"}
	return &tls.Config{MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13, NextProtos: []string{"vilox-ip-v1"}, Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key, Leaf: certificate}}}, facts, nil
}

// Decode to JSON objects before encoding so every nested key is lexical; the
// shared native contract forbids HTML, slash and Unicode escaping.
func iosPacketPlanHash(owner contracts.NativeNetworkCaptureOwner, plan contracts.IOSPacketTunnelPlan) (string, error) {
	return iosPacketCanonicalHash(map[string]any{"owner": owner, "iosPacketTunnelPlan": plan})
}

func iosPacketCanonicalHash(input any) (string, error) {
	raw, err := json.Marshal(input)
	if err != nil {
		return "", err
	}
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err = decoder.Decode(&value); err != nil {
		return "", err
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err = encoder.Encode(value); err != nil {
		return "", err
	}
	canonical := strings.TrimSuffix(buffer.String(), "\n")
	canonical = strings.ReplaceAll(strings.ReplaceAll(canonical, `\u2028`, "\u2028"), `\u2029`, "\u2029")
	h := sha256.Sum256([]byte(canonical))
	return hex.EncodeToString(h[:]), nil
}

func iosPacketSourceKey(identity contracts.IOSPacketTunnelSourceIdentity) string {
	return "ios-packet-source:" + captureHash(identity)
}
func iosPacketPolicyKey(hash string) string { return "ios-packet-policy:" + hash }

func (s *IOSPacketCaptureService) startCarrier(ctx context.Context, r iosPacketCaptureRecord) error {
	plan := r.Plan.IOSPacketTunnelPlan
	if plan == nil {
		return errors.New("IOS_PACKET_CAPTURE_PLAN_REQUIRED")
	}
	currentDNS, err := readIOSPacketDNSPolicy(ctx)
	if err != nil {
		return err
	}
	if currentDNS.Hash != plan.DnsPolicy.Hash {
		return errors.New("IOS_PACKET_CAPTURE_DNS_POLICY_CHANGED")
	}
	return s.n.startPacketCaptureCarrier(ctx, packetCaptureTransport{WorkspaceID: r.WorkspaceID, BindingID: r.BindingID, EndpointID: r.EndpointID, RunID: r.RunID, AttemptID: r.AttemptID, Owner: r.Plan.Owner, PlanHash: r.Plan.PlanHash, CarrierID: r.CarrierID, CarrierToken: r.Plan.CarrierToken, HostProxyAddress: r.HostProxyAddress, DNSAddress: plan.DnsPolicy.ResolverAddress, PacketMTU: int(plan.Mtu), GatewayTCP: true, RequireTLS: true, RunScoped: r.runScoped()}, s.windowEvents(r, r.BindingID))
}

func (s *IOSPacketCaptureService) windowEvents(r iosPacketCaptureRecord, bindingID string) func(vpntunnel.Event) error {
	return func(event vpntunnel.Event) error {
		data := iosPacketCaptureEvent(r)
		data["bindingId"] = bindingID
		data["transport"] = event
		kind := "network.capture_transport"
		pending := event.Kind == "tcp_observed" && event.Destination.Protocol == "unclassified" && event.Error == "" && event.ClientStream.Valid(vpntunnel.TCPClientStreamProducer) && event.ClientStream.ReadBytes == 0
		if !pending && nativeTransportGap(event) != "" {
			kind = "network.capture_gap"
			data["reason"] = "ios_packet_transport_undecoded"
			if nativePreapplicationRetainable(event) {
				return s.n.publishNativePreapplicationGap(context.Background(), r.WorkspaceID, bindingID, nil, data, nil)
			}
		}
		return s.n.DB.Append(context.Background(), r.WorkspaceID, kind, bindingID, data)
	}
}

// No packet source closure is inferred from the cancelled caller, control
// Runner or EOF. All independent host receipts remain available to the closer.
func (s *IOSPacketCaptureService) HostStop(ctx context.Context, workspace, id string) error {
	r, _, err := s.record(ctx, workspace, id)
	if err != nil {
		return err
	}
	if r.CarrierID == "" {
		return nil
	}
	_, err = s.n.retireCaptureCarrier(ctx, workspace, r.CarrierID, r.EngineInstance != s.config.EngineInstance)
	return err
}

// Used by foreground native consent. Approval binds the entire actual plan;
// neither the current target App nor an older apps grant can authorize it.
func (s *IOSPacketCaptureService) authorization(ctx context.Context, r iosPacketCaptureRecord) (*contracts.IOSConnectionAuthorization, error) {
	var session Session
	if _, err := s.n.DB.GetInWorkspace(ctx, "network_session", r.Plan.Owner.NetworkSessionID, r.WorkspaceID, &session); err != nil {
		return nil, err
	}
	c, err := iosPacketEffectiveCapture(session, r.ManualReturn)
	if err != nil {
		return nil, err
	}
	if r.Plan.IOSPacketTunnelPlan == nil || c.Scope.Requested.Kind != "connection" || c.ScopeHash == "" || captureHash(c.Scope) != c.ScopeHash || c.Grant.ScopeHash != c.ScopeHash || captureHash(c.Grant.Scope) != c.ScopeHash || c.Grant.ApprovedBy != r.PrincipalID {
		return nil, errors.New("IOS_PACKET_CAPTURE_CONNECTION_APPROVAL_REQUIRED")
	}
	keys := map[string]bool{}
	for _, key := range c.Scope.ResourceKeys {
		keys[key] = true
	}
	if !keys[iosPacketSourceKey(r.Plan.IOSPacketTunnelPlan.SourceIdentity)] || !keys[iosPacketPolicyKey(r.Plan.IOSPacketTunnelPlan.AuthorizationPolicyHash)] {
		return nil, errors.New("IOS_PACKET_CAPTURE_PLAN_APPROVAL_REQUIRED")
	}
	return &contracts.IOSConnectionAuthorization{PolicyHash: r.Plan.IOSPacketTunnelPlan.AuthorizationPolicyHash, ScopeHash: c.ScopeHash, EvidenceRef: "network-capture-grant:" + session.SessionID + ":" + c.ScopeHash}, nil
}

// Only operation owner, one-time token and system-selected port vary under a
// retained policy. The peer key, numeric host, source, DNS, CA and routing stay
// in the policy projection; no failed validation creates a substitute grant.
func iosPacketPolicyHash(plan contracts.IOSPacketTunnelPlan) (string, error) {
	raw, err := json.Marshal(plan)
	if err != nil {
		return "", err
	}
	var fields map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err = decoder.Decode(&fields); err != nil {
		return "", err
	}
	endpoint, err := netip.ParseAddrPort(plan.CarrierAddress)
	if err != nil || endpoint.Port() == 0 || endpoint.Addr().Zone() != "" {
		return "", errors.New("IOS_PACKET_CAPTURE_LITERAL_ENDPOINT_REQUIRED")
	}
	delete(fields, "authorizationPolicyHash")
	delete(fields, "carrierTokenSHA256")
	fields["carrierAddress"] = endpoint.Addr().String()
	return iosPacketCanonicalHash(fields)
}

type iosPacketSessionIdentity struct {
	security *tls.Config
	facts    contracts.IOSPacketTunnelCarrierTLS
}

func (s *IOSPacketCaptureService) sessionTLS(sessionID string) (*tls.Config, contracts.IOSPacketTunnelCarrierTLS, error) {
	if existing, ok := s.identities.Load(sessionID); ok {
		identity := existing.(*iosPacketSessionIdentity)
		return identity.security, identity.facts, nil
	}
	security, facts, err := newIOSPacketCarrierTLS(s.config.EngineInstance)
	if err != nil {
		return nil, facts, err
	}
	actual, _ := s.identities.LoadOrStore(sessionID, &iosPacketSessionIdentity{security: security, facts: facts})
	identity := actual.(*iosPacketSessionIdentity)
	return identity.security, identity.facts, nil
}

type iosPacketPlanDerivation struct {
	WorkspaceID         string `json:"workspaceId"`
	SessionID           string `json:"sessionId"`
	BindingID           string `json:"bindingId"`
	EndpointID          string `json:"endpointId,omitempty"`
	RunID               string `json:"runId,omitempty"`
	AttemptID           string `json:"attemptId,omitempty"`
	DefinitionHash      string `json:"definitionHash,omitempty"`
	CarrierID           string `json:"carrierId"`
	ApprovedScopeHash   string `json:"approvedScopeHash"`
	ApprovedGrantHash   string `json:"approvedGrantHash"`
	SessionScopeHash    string `json:"sessionScopeHash"`
	SessionApprovalHash string `json:"sessionApprovalHash"`
	PolicyHash          string `json:"policyHash"`
	NativePlanHash      string `json:"nativePlanHash"`
	SourceIdentityHash  string `json:"sourceIdentityHash"`
	ProofRef            string `json:"proofRef"`
}

func iosPacketDerivation(r iosPacketCaptureRecord, session Session, effective contracts.NetworkSessionCapture) *iosPacketPlanDerivation {
	proof := &iosPacketPlanDerivation{WorkspaceID: r.WorkspaceID, SessionID: r.Plan.Owner.NetworkSessionID, BindingID: r.BindingID, EndpointID: r.EndpointID, RunID: r.RunID, AttemptID: r.AttemptID, DefinitionHash: session.Capture.Scope.Authority.DefinitionHash, CarrierID: r.CarrierID, ApprovedScopeHash: effective.Grant.ScopeHash, ApprovedGrantHash: captureHash(effective.Grant), SessionScopeHash: session.Capture.ScopeHash, SessionApprovalHash: captureHash(session.Capture.Grant), PolicyHash: r.Plan.IOSPacketTunnelPlan.AuthorizationPolicyHash, NativePlanHash: r.Plan.PlanHash, SourceIdentityHash: captureHash(r.Plan.IOSPacketTunnelPlan.SourceIdentity)}
	proof.ProofRef = "ios-packet-plan-derivation:" + r.Plan.Owner.CaptureID + ":" + captureHash(proof)
	return proof
}
