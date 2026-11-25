package netplane

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/vpntunnel"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
)

const recordingPlanSourceScopeContract = "network_recording_plan_source_scope_v8"
const recordingPlanClientHelloLimit = 256 << 10

const (
	recordingPlanApplicationTLS     = "tls"
	recordingPlanApplicationHTTP1   = "http1"
	recordingPlanApplicationHTTP2   = "http2"
	recordingPlanApplicationCONNECT = "connect"

	recordingPlanSourceScopeLeaseStatus = "network_recording_plan_source_scope_lease_v1"
)

// A complete initial ClientHello, HTTP/1 header block, CONNECT authority, or
// HTTP/2 request header block for an identity outside the frozen recording plan
// classifies the source immediately. Missing or incomplete identity remains
// parser-owned. Any later matching-host publication on the same physical source
// fails closed.
type recordingPlanSourceScope struct {
	Contract           string                         `json:"contract"`
	RecordingID        string                         `json:"recordingId"`
	BindingID          string                         `json:"bindingId"`
	AttemptID          string                         `json:"attemptId"`
	CaptureID          string                         `json:"captureId"`
	CaptureGeneration  string                         `json:"captureGeneration"`
	PlanHash           string                         `json:"planHash"`
	MatchHost          string                         `json:"matchHost"`
	MatchHosts         []string                       `json:"matchHosts,omitempty"`
	Destination        string                         `json:"destination,omitempty"`
	ParentTunnelID     string                         `json:"parentTunnelId,omitempty"`
	TunnelID           string                         `json:"tunnelId,omitempty"`
	Authority          string                         `json:"authority,omitempty"`
	Application        string                         `json:"application"`
	RequestAuthority   string                         `json:"requestAuthority,omitempty"`
	RequestProof       []byte                         `json:"requestProof,omitempty"`
	RequestProofSHA256 string                         `json:"requestProofSha256,omitempty"`
	WireOffset         int64                          `json:"wireOffset"`
	LeaseContract      string                         `json:"leaseContract,omitempty"`
	LeaseWire          inputCheckpointPrefix          `json:"leaseWire,omitempty"`
	PhysicalSource     store.NetworkTransportIdentity `json:"physicalSource"`
	ReservationID      string                         `json:"reservationId"`
	SourceEpoch        uint64                         `json:"sourceEpoch"`
	AdmissionOrdinal   uint64                         `json:"admissionOrdinal"`
	Selected           hostCaptureTCPEventRef         `json:"selected"`
	Connected          hostCaptureTCPEventRef         `json:"connected"`
	ClientHello        []byte                         `json:"clientHello"`
	ClientHelloSHA256  string                         `json:"clientHelloSha256"`
	ServerName         string                         `json:"serverName"`
}

func recordingPlanSourceScopeLease(owner *transparentIngress, cut inputCheckpointCut) *recordingHostInputLease {
	return &recordingHostInputLease{
		owner: owner, root: owner, cut: cut,
		facts: liveInputCheckpointFacts{Status: recordingPlanSourceScopeLeaseStatus, DomainID: cut.SourceID},
	}
}

func recordingPlanSourceScopeLeaseWire(scope *recordingPlanSourceScope, wire *vpntunnel.TCPStreamFacts, sent inputCheckpointPrefix) error {
	if err := recordingPlanSourceScopeFrozenFrontier(wire, sent); err != nil {
		return err
	}
	if scope == nil || !wire.Valid(tcpHostStreamProducer) || len(wire.Prefix) == 0 ||
		digest.Hash(wire.Prefix) != wire.PrefixSHA256 {
		return recordingPrefixError("plan source scope lease wire")
	}
	proof := recordingPlanSourceScopeProof(scope)
	if scope == nil || len(proof) == 0 || scope.WireOffset < 0 ||
		scope.WireOffset+int64(len(proof)) > int64(len(wire.Prefix)) ||
		!bytes.Equal(wire.Prefix[scope.WireOffset:scope.WireOffset+int64(len(proof))], proof) {
		return recordingPrefixError("plan source scope lease proof")
	}
	scope.LeaseContract = recordingPlanSourceScopeLeaseStatus
	scope.LeaseWire = inputCheckpointPrefix{Bytes: int64(len(wire.Prefix)), SHA256: wire.PrefixSHA256}
	return nil
}

func recordingPlanSourceScopeLeaseValid(scope recordingPlanSourceScope, cut inputCheckpointCut) bool {
	proof := recordingPlanSourceScopeProof(&scope)
	lease := scope.LeaseWire
	return scope.LeaseContract == recordingPlanSourceScopeLeaseStatus &&
		lease.Bytes > 0 && validLowerSHA256(lease.SHA256) &&
		cut.Observed == cut.Sent && cut.HostWire.Bytes >= 0 && cut.HostWire.Bytes <= cut.Sent.Bytes &&
		(cut.HostWire.Bytes != cut.Sent.Bytes || cut.HostWire.SHA256 == cut.Sent.SHA256) &&
		lease.Bytes <= cut.HostWire.Bytes && lease.Bytes <= cut.Sent.Bytes &&
		(lease.Bytes != cut.HostWire.Bytes || lease.SHA256 == cut.HostWire.SHA256) &&
		(lease.Bytes != cut.Sent.Bytes || lease.SHA256 == cut.Sent.SHA256) &&
		scope.WireOffset >= 0 && scope.WireOffset+int64(len(proof)) <= lease.Bytes
}

func (input recordingHostInputLease) isRecordingPlanSourceScopeLease() bool {
	return input.lease == nil && input.connectLease == nil &&
		input.facts.Status == recordingPlanSourceScopeLeaseStatus
}

func revalidateRecordingPlanSourceScopeLease(binding contracts.Binding, recording store.NetworkRecordingDocument, prefix recordingHostPrefix, domain recordingHostInputDomain, input recordingHostInputLease) error {
	scope := domain.PlanSourceScope
	root := input.physicalOwner()
	if scope == nil || root == nil || input.owner != root || input.root != root ||
		scope.Contract != recordingPlanSourceScopeContract || recording.WorkspaceID != prefix.Producer.WorkspaceID ||
		recording.RecordingID != scope.RecordingID || recording.BindingID != scope.BindingID ||
		recording.AttemptID != scope.AttemptID || binding.BindingID != scope.BindingID ||
		binding.AttemptID != scope.AttemptID || prefix.Producer.CaptureID != scope.CaptureID ||
		prefix.Producer.Generation != scope.CaptureGeneration ||
		scope.PlanHash != recordingRequestPlanHash(recording.Match) ||
		!scope.matchesPlanHosts(recording.Match) ||
		!scope.PhysicalSource.MatchesBinding(prefix.Producer.WorkspaceID, binding) ||
		domain.Native.ReservationID != scope.ReservationID ||
		domain.Native.SourceEpoch != scope.SourceEpoch ||
		domain.Native.AdmissionOrdinal != scope.AdmissionOrdinal ||
		domain.Native.Selected != scope.Selected || domain.Native.Connected != scope.Connected ||
		domain.Cut != input.cut ||
		domain.Cut.SourceID != scope.PhysicalSource.TunnelID ||
		domain.Native.ConnectionID != scope.PhysicalSource.NativeConnectionID ||
		root.id != scope.PhysicalSource.TunnelID ||
		root.nativeConnectionID != scope.PhysicalSource.NativeConnectionID {
		return recordingPrefixError("plan source scope lease owner")
	}
	if !recordingPlanSourceScopeLeaseValid(*scope, domain.Cut) {
		return recordingPrefixError("plan source scope lease contract")
	}
	root.mu.Lock()
	var wire *vpntunnel.TCPStreamFacts
	if root.wire != nil {
		wire = root.wire.Snapshot()
	}
	root.mu.Unlock()
	proof := recordingPlanSourceScopeProof(scope)
	if wire == nil || len(proof) == 0 ||
		scope.LeaseWire.Bytes > int64(len(wire.Prefix)) || wire.ReadBytes < scope.LeaseWire.Bytes ||
		digest.Hash(wire.Prefix[:scope.LeaseWire.Bytes]) != scope.LeaseWire.SHA256 ||
		scope.WireOffset+int64(len(proof)) > int64(len(wire.Prefix)) ||
		!bytes.Equal(wire.Prefix[scope.WireOffset:scope.WireOffset+int64(len(proof))], proof) {
		return recordingPrefixError("plan source scope lease proof")
	}
	return nil
}

func (n *Netplane) recordingPlanSourceScopeForLive(ctx context.Context, s Session, binding contracts.Binding, recording store.NetworkRecordingDocument, producer hostCaptureCheckpointReceipt, domain recordingHostInputDomain, owner, child *transparentIngress, wire *vpntunnel.TCPStreamFacts) (*recordingPlanSourceScope, error) {
	if owner == nil {
		return nil, nil
	}
	// Classify the physical source's own first request before looking at any
	// CONNECT handoff. A child pointer can become visible before its owner,
	// upstream, or parser is ready; that must not delay an already complete
	// CONNECT, TLS SNI, HTTP/1 Host, or HTTP/2 authority.
	scope, err := n.recordingPlanSourceScopeForRaw(ctx, s, binding, recording, producer, domain,
		newOpaqueCapture(owner).identity, owner.originalDestination(), wire)
	if err != nil || scope != nil {
		return scope, err
	}
	if child == nil {
		return nil, nil
	}
	connect, err := recordingConnectOwners(owner, child)
	if err != nil || connect == nil {
		return nil, nil
	}
	if !wire.Valid(tcpHostStreamProducer) || wire.Offset != 0 {
		return nil, nil
	}
	authorityHost, ok := recordingPlanConnectAuthorityHost(connect.authority)
	if !ok || requestHostsMatch(recordingMatchHosts(recording.Match), authorityHost) {
		return nil, nil
	}
	handoff := connect.handoff
	if !handoff.OwnerTransferred || handoff.Error != "" || handoff.HeaderBytes <= 0 ||
		handoff.ReadAheadBytes < 0 || handoff.ParentReadBytes != handoff.HeaderBytes+handoff.ReadAheadBytes ||
		int64(len(wire.Prefix)) < handoff.HeaderBytes {
		return nil, nil
	}
	header := wire.Prefix[:handoff.HeaderBytes]
	if digest.Hash(header) != handoff.HeaderSHA256 {
		return nil, recordingPrefixError("plan source scope CONNECT header")
	}
	return n.newRecordingPlanSourceScope(ctx, s, binding, recording, producer, domain,
		connect.physical, owner.originalDestination(), owner.id, child.id, connect.authority,
		handoff.HeaderBytes, wire.Prefix[handoff.HeaderBytes:])
}

func (n *Netplane) recordingPlanSourceScopeForRaw(ctx context.Context, s Session, binding contracts.Binding, recording store.NetworkRecordingDocument, producer hostCaptureCheckpointReceipt, domain recordingHostInputDomain, physical store.NetworkTransportIdentity, destination string, wire *vpntunnel.TCPStreamFacts) (*recordingPlanSourceScope, error) {
	if wire == nil || !wire.Valid(tcpHostStreamProducer) || wire.Offset != 0 {
		return nil, nil
	}
	return n.newRecordingPlanSourceScope(ctx, s, binding, recording, producer, domain,
		physical, destination, "", "", "", 0, wire.Prefix)
}

func (n *Netplane) recordingPlanSourceScopeForTerminal(ctx context.Context, s Session, binding contracts.Binding, recording store.NetworkRecordingDocument, producer hostCaptureCheckpointReceipt, domain recordingHostInputDomain, host *tcpHostReceipt) (*recordingPlanSourceScope, error) {
	if host == nil || host.Wire == nil || domain.Native.Terminal == nil {
		return nil, nil
	}
	scope, err := n.recordingPlanSourceScopeForRaw(ctx, s, binding, recording, producer, domain,
		host.NetworkTransportIdentity, host.OriginalDestination, host.Wire)
	if err != nil || scope != nil {
		if err == nil && scope != nil && !recordingPlanSourceScopeMatchesHostMetadata(*scope, host) {
			return nil, recordingPrefixError("plan source scope terminal metadata")
		}
		return scope, err
	}
	parent, tunnel, authority, offset, wirePrefix, ok := recordingPlanHostSource(host)
	if !ok {
		return nil, nil
	}
	return n.newRecordingPlanSourceScope(ctx, s, binding, recording, producer, domain,
		host.NetworkTransportIdentity, host.OriginalDestination, parent, tunnel, authority, offset, wirePrefix)
}

func (n *Netplane) recordingPlanSourceScopeForRetiredHost(ctx context.Context, s Session, binding contracts.Binding, recording store.NetworkRecordingDocument, producer hostCaptureCheckpointReceipt, domain recordingHostInputDomain, retired *recordingRetiredHostDomain) (*recordingPlanSourceScope, error) {
	if retired == nil || retired.Host == nil || retired.Host.Wire == nil {
		return nil, nil
	}
	scope, err := n.recordingPlanSourceScopeForRaw(ctx, s, binding, recording, producer, domain,
		retired.Host.NetworkTransportIdentity, retired.Host.OriginalDestination, retired.Host.Wire)
	if err != nil || scope != nil {
		if err == nil && scope != nil && !recordingPlanSourceScopeMatchesHostMetadata(*scope, retired.Host) {
			return nil, recordingPrefixError("plan source scope retired metadata")
		}
		return scope, err
	}
	parent, tunnel, authority, offset, wirePrefix, ok := recordingPlanHostSource(retired.Host)
	if !ok {
		return nil, nil
	}
	return n.newRecordingPlanSourceScope(ctx, s, binding, recording, producer, domain,
		retired.Host.NetworkTransportIdentity, retired.Host.OriginalDestination, parent, tunnel, authority, offset, wirePrefix)
}

func recordingPlanHostSource(host *tcpHostReceipt) (parent, tunnel, authority string, offset int64, wirePrefix []byte, ok bool) {
	if host == nil || host.Wire == nil {
		return "", "", "", 0, nil, false
	}
	if host.RetiredInput == nil || host.RetiredInput.Connect == nil {
		if host.Connect != nil || host.Protocol != "tls" && host.Protocol != "http" {
			return "", "", "", 0, nil, false
		}
		return "", "", "", 0, host.Wire.Prefix, true
	}
	connect := host.RetiredInput.Connect
	handoff := connect.Handoff
	if connect.Child == nil || connect.PhysicalSource != host.NetworkTransportIdentity ||
		!handoff.OwnerTransferred || handoff.Error != "" || handoff.HeaderBytes <= 0 ||
		handoff.ReadAheadBytes < 0 || handoff.ParentReadBytes != handoff.HeaderBytes+handoff.ReadAheadBytes ||
		int64(len(host.Wire.Prefix)) < handoff.HeaderBytes ||
		connect.Child.DomainID != connect.TunnelID {
		return "", "", "", 0, nil, false
	}
	return connect.ParentTunnelID, connect.TunnelID, connect.Authority, handoff.HeaderBytes, host.Wire.Prefix[handoff.HeaderBytes:], true
}

func recordingPlanSourceScopeMatchesHostMetadata(scope recordingPlanSourceScope, host *tcpHostReceipt) bool {
	if host == nil {
		return false
	}
	switch host.Protocol {
	case "tls":
		if scope.Application != recordingPlanApplicationTLS {
			return false
		}
	case "http":
		if scope.Application == recordingPlanApplicationTLS {
			return false
		}
	default:
		if host.Protocol != "" {
			return false
		}
	}
	checkAuthority := func(authority string) bool {
		return recordingPlanAuthorityHostDifference(scope.Authority, authority) == false
	}
	if host.Connect != nil {
		if scope.Application != recordingPlanApplicationCONNECT || !checkAuthority(host.Connect.Authority) {
			return false
		}
	}
	if host.RetiredInput != nil && host.RetiredInput.Connect != nil {
		if scope.Application != recordingPlanApplicationCONNECT ||
			!checkAuthority(host.RetiredInput.Connect.Authority) {
			return false
		}
	}
	return true
}

func recordingPlanConnectAuthorityHost(authority string) (string, bool) {
	value, err := url.Parse("//" + strings.TrimSpace(authority))
	if err != nil || value.Hostname() == "" {
		return "", false
	}
	return value.Hostname(), true
}

type recordingPlanSourceApplication struct {
	Protocol         string
	RequestAuthority string
	RequestProof     []byte
	ClientHello      []byte
	ServerName       string
}

func (n *Netplane) newRecordingPlanSourceScope(ctx context.Context, s Session, binding contracts.Binding, recording store.NetworkRecordingDocument, producer hostCaptureCheckpointReceipt, domain recordingHostInputDomain, physical store.NetworkTransportIdentity, destination, parentTunnelID, tunnelID, authority string, wireOffset int64, wirePrefix []byte) (*recordingPlanSourceScope, error) {
	if recording.WorkspaceID != s.WorkspaceID || recording.RecordingID == "" ||
		recording.BindingID != binding.BindingID || recording.AttemptID != binding.AttemptID ||
		!validRecordingPlanMatchHosts(recording.Match) ||
		!physical.MatchesBinding(s.WorkspaceID, binding) || physical.NativeConnectionID != domain.Native.ConnectionID ||
		domain.Native.Selected.EventID == "" || domain.Native.Connected.EventID == "" ||
		wireOffset < 0 || len(wirePrefix) == 0 {
		return nil, nil
	}
	application, ok := recordingPlanSourceApplicationForPrefix(wirePrefix, recordingMatchHosts(recording.Match))
	if !ok {
		return nil, nil
	}
	scopeAuthority := authority
	requestAuthority := application.RequestAuthority
	switch application.Protocol {
	case recordingPlanApplicationCONNECT:
		if parentTunnelID != "" || tunnelID != "" || authority != "" || wireOffset != 0 ||
			application.RequestAuthority == "" {
			return nil, nil
		}
		scopeAuthority = application.RequestAuthority
		requestAuthority = ""
	default:
		if parentTunnelID == "" || tunnelID == "" || authority == "" {
			if parentTunnelID != "" || tunnelID != "" || authority != "" || wireOffset != 0 {
				return nil, nil
			}
		} else {
			authorityHost, ok := recordingPlanConnectAuthorityHost(authority)
			if !ok || parentTunnelID != physical.TunnelID || tunnelID == parentTunnelID ||
				requestHostsMatch(recordingMatchHosts(recording.Match), authorityHost) {
				return nil, nil
			}
		}
	}
	// An IP plan host is also the exact destination. A direct TLS connection to
	// that destination may legally use a different or absent SNI, so it cannot
	// be excluded from SNI alone.
	if application.Protocol == recordingPlanApplicationTLS && recordingPlanDestinationMayMatchIP(recordingMatchHosts(recording.Match), destination) {
		return nil, nil
	}
	capture, owned, err := n.hostCaptureSourceForTransport(ctx, s.WorkspaceID, binding, nil, physical.TunnelID, physical.NativeConnectionID)
	if err != nil {
		return nil, err
	}
	if !owned || capture != producer.CaptureID {
		return nil, nil
	}
	scope := &recordingPlanSourceScope{
		Contract: recordingPlanSourceScopeContract, RecordingID: recording.RecordingID,
		BindingID: binding.BindingID, AttemptID: binding.AttemptID,
		CaptureID: producer.CaptureID, CaptureGeneration: producer.Generation,
		PlanHash: recordingRequestPlanHash(recording.Match), MatchHost: recording.Match.Host,
		MatchHosts:  slices.Clone(recording.Match.Hosts),
		Destination: destination, ParentTunnelID: parentTunnelID, TunnelID: tunnelID,
		Authority: scopeAuthority, Application: application.Protocol,
		RequestAuthority: requestAuthority,
		RequestProof:     application.RequestProof,
		WireOffset:       wireOffset,
		PhysicalSource:   physical, ReservationID: domain.Native.ReservationID,
		SourceEpoch: domain.Native.SourceEpoch, AdmissionOrdinal: domain.Native.AdmissionOrdinal,
		Selected: domain.Native.Selected, Connected: domain.Native.Connected,
		ClientHello: bytes.Clone(application.ClientHello), ServerName: application.ServerName,
	}
	if len(scope.ClientHello) != 0 {
		scope.ClientHelloSHA256 = digest.Hash(scope.ClientHello)
	}
	if len(scope.RequestProof) != 0 {
		scope.RequestProofSHA256 = digest.Hash(scope.RequestProof)
	}
	return scope, nil
}

func recordingPlanSourceApplicationForPrefix(raw []byte, matchHosts []string) (recordingPlanSourceApplication, bool) {
	if len(raw) == 0 {
		return recordingPlanSourceApplication{}, false
	}
	if raw[0] == 22 {
		clientHello, serverName, ok := tlsInitialClientHello(raw)
		if !ok || !validEnvironmentHost(serverName) || recordingPlanMatchIsIP(serverName) ||
			requestHostsMatch(matchHosts, serverName) {
			return recordingPlanSourceApplication{}, false
		}
		return recordingPlanSourceApplication{
			Protocol: recordingPlanApplicationTLS, ClientHello: clientHello, ServerName: serverName,
		}, true
	}
	if application, ok := recordingPlanHTTP2Application(raw, matchHosts); ok {
		return application, true
	}
	return recordingPlanHTTP1Application(raw, matchHosts)
}

func recordingPlanHTTP1Application(raw []byte, matchHosts []string) (recordingPlanSourceApplication, bool) {
	end := bytes.Index(raw, []byte("\r\n\r\n"))
	if end < 0 {
		return recordingPlanSourceApplication{}, false
	}
	header := raw[:end+4]
	requestLineEnd := bytes.Index(header, []byte("\r\n"))
	if requestLineEnd < 0 {
		return recordingPlanSourceApplication{}, false
	}
	requestLine := bytes.Fields(header[:requestLineEnd])
	if len(requestLine) != 3 {
		return recordingPlanSourceApplication{}, false
	}
	method, target := string(requestLine[0]), string(requestLine[1])
	requestAuthority, requestAuthorityPresent, requestAuthorityValid := recordingPlanHTTP1RequestLineAuthority(method, target)
	headerAuthority, headerAuthorityPresent, headerAuthorityValid := recordingPlanHTTP1RawHostHeader(header)
	if !requestAuthorityValid || !headerAuthorityValid {
		return recordingPlanSourceApplication{}, false
	}
	if requestAuthorityPresent && headerAuthorityPresent &&
		recordingPlanAuthorityHostDifference(requestAuthority, headerAuthority) {
		return recordingPlanSourceApplication{}, false
	}
	request, err := http.ReadRequest(bufio.NewReader(bytes.NewReader(header)))
	if err != nil || request.URL == nil || request.ProtoMajor != 1 {
		return recordingPlanSourceApplication{}, false
	}
	authority := strings.TrimSpace(request.Host)
	if authority == "" {
		authority = strings.TrimSpace(request.URL.Host)
	}
	if authority == "" && request.Method == http.MethodConnect {
		authority = strings.TrimSpace(request.RequestURI)
	}
	expectedAuthority := requestAuthority
	if expectedAuthority == "" && headerAuthorityPresent {
		expectedAuthority = headerAuthority
	}
	if authority == "" || expectedAuthority == "" ||
		recordingPlanAuthorityHostDifference(authority, expectedAuthority) {
		return recordingPlanSourceApplication{}, false
	}
	if request.Method == http.MethodConnect {
		host, ok := recordingPlanCONNECTAuthorityHost(authority)
		if !ok || requestHostsMatch(matchHosts, host) {
			return recordingPlanSourceApplication{}, false
		}
		return recordingPlanSourceApplication{
			Protocol: recordingPlanApplicationCONNECT, RequestAuthority: authority,
			RequestProof: bytes.Clone(header),
		}, true
	}
	host, ok := recordingPlanRequestAuthorityHost(authority)
	if !ok || requestHostsMatch(matchHosts, host) {
		return recordingPlanSourceApplication{}, false
	}
	return recordingPlanSourceApplication{
		Protocol: recordingPlanApplicationHTTP1, RequestAuthority: authority,
		RequestProof: bytes.Clone(header),
	}, true
}

func recordingPlanHTTP1RequestLineAuthority(method, target string) (authority string, present, valid bool) {
	if method == http.MethodConnect {
		if _, ok := recordingPlanCONNECTAuthorityHost(target); !ok {
			return "", true, false
		}
		return target, true, true
	}
	value, err := url.Parse(target)
	if err != nil {
		return "", false, false
	}
	if !value.IsAbs() {
		return "", false, true
	}
	if value.Host == "" {
		return "", false, false
	}
	if _, ok := recordingPlanRequestAuthorityHost(value.Host); !ok {
		return "", false, false
	}
	return value.Host, true, true
}

func recordingPlanHTTP1RawHostHeader(header []byte) (authority string, present, valid bool) {
	if len(header) < 4 {
		return "", false, false
	}
	lines := bytes.Split(header[:len(header)-4], []byte("\r\n"))
	for _, line := range lines[1:] {
		if len(line) == 0 {
			continue
		}
		if line[0] == ' ' || line[0] == '\t' {
			return "", false, false
		}
		colon := bytes.IndexByte(line, ':')
		if colon <= 0 {
			return "", false, false
		}
		if !strings.EqualFold(string(line[:colon]), "Host") {
			continue
		}
		if present {
			return "", false, false
		}
		value := strings.TrimSpace(string(line[colon+1:]))
		if _, ok := recordingPlanRequestAuthorityHost(value); !ok {
			return "", false, false
		}
		authority, present = value, true
	}
	return authority, present, true
}

func recordingPlanAuthorityHostDifference(a, b string) bool {
	aHost, aOK := recordingPlanRequestAuthorityHost(a)
	bHost, bOK := recordingPlanRequestAuthorityHost(b)
	return !aOK || !bOK || canonicalRecordingPlanHost(aHost) != canonicalRecordingPlanHost(bHost)
}

func recordingPlanCONNECTAuthorityHost(authority string) (string, bool) {
	authority = strings.TrimSpace(authority)
	value, err := url.Parse("//" + authority)
	if err != nil || value.User != nil || value.Hostname() == "" || value.Port() == "" ||
		value.Path != "" || value.RawQuery != "" || value.Fragment != "" {
		return "", false
	}
	return recordingPlanRequestAuthorityHost(authority)
}

func recordingPlanHTTP2Application(raw []byte, matchHosts []string) (recordingPlanSourceApplication, bool) {
	preface := []byte(http2.ClientPreface)
	prefix := min(len(raw), len(preface))
	if prefix == 0 || !bytes.Equal(raw[:prefix], preface[:prefix]) || len(raw) < len(preface) {
		return recordingPlanSourceApplication{}, false
	}
	source := bytes.NewReader(raw[len(preface):])
	framer := http2.NewFramer(nil, source)
	framer.ReadMetaHeaders = hpack.NewDecoder(4096, nil)
	framer.MaxHeaderListSize = 1 << 20
	for {
		frame, err := framer.ReadFrame()
		if err != nil {
			return recordingPlanSourceApplication{}, false
		}
		headers, ok := frame.(*http2.MetaHeadersFrame)
		if !ok {
			continue
		}
		if headers.Truncated || headers.StreamID == 0 || headers.StreamID%2 == 0 {
			return recordingPlanSourceApplication{}, false
		}
		values := map[string]string{}
		counts := map[string]int{}
		for _, field := range headers.Fields {
			if strings.HasPrefix(field.Name, ":") {
				values[field.Name], counts[field.Name] = field.Value, counts[field.Name]+1
			}
		}
		authority := strings.TrimSpace(values[":authority"])
		host, authorityOK := recordingPlanRequestAuthorityHost(authority)
		if counts[":method"] != 1 || counts[":scheme"] != 1 || counts[":path"] != 1 || counts[":authority"] != 1 ||
			values[":method"] == "" || values[":method"] == http.MethodConnect ||
			values[":scheme"] == "" || values[":path"] == "" || !authorityOK ||
			requestHostsMatch(matchHosts, host) {
			return recordingPlanSourceApplication{}, false
		}
		consumed := len(preface) + len(raw[len(preface):]) - source.Len()
		return recordingPlanSourceApplication{
			Protocol: recordingPlanApplicationHTTP2, RequestAuthority: authority,
			RequestProof: bytes.Clone(raw[:consumed]),
		}, true
	}
}

func recordingPlanRequestAuthorityHost(authority string) (string, bool) {
	authority = strings.TrimSpace(authority)
	if authority == "" {
		return "", false
	}
	value, err := url.Parse("//" + authority)
	if err != nil || value.User != nil || value.Hostname() == "" ||
		value.Path != "" || value.RawQuery != "" || value.Fragment != "" {
		return "", false
	}
	host := value.Hostname()
	if address, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		return address.String(), true
	}
	if !validEnvironmentHost(host) {
		return "", false
	}
	return canonicalRecordingPlanHost(host), true
}

func tlsInitialClientHello(raw []byte) ([]byte, string, bool) {
	_, consumed, _, ok := tlsRecordingPlanClientHelloMessage(raw)
	if !ok {
		return nil, "", false
	}
	clientHello := bytes.Clone(raw[:consumed])
	serverName, ok := tlsRecordingPlanClientHelloServerName(clientHello)
	return clientHello, serverName, ok
}

func tlsRecordingPlanClientHelloOnly(raw []byte) bool {
	_, _, _, ok := tlsRecordingPlanClientHelloMessage(raw)
	return ok
}

// tlsRecordingPlanClientHelloMessage returns the first complete ClientHello
// handshake message and the TLS-record prefix that contains it. Records after
// that prefix are deliberately ignored: the SNI is immutable for this
// connection, while any later matching-host publication is audited separately.
func tlsRecordingPlanClientHelloMessage(raw []byte) ([]byte, int, [2]byte, bool) {
	var version [2]byte
	if len(raw) < 9 || raw[0] != 22 {
		return nil, 0, version, false
	}
	version = [2]byte{raw[1], raw[2]}
	message := []byte{}
	for offset := 0; offset < len(raw); {
		if offset > len(raw)-5 || raw[offset] != 22 || raw[offset+1] != version[0] || raw[offset+2] != version[1] {
			return nil, 0, version, false
		}
		length := int(binary.BigEndian.Uint16(raw[offset+3 : offset+5]))
		if length == 0 || length > len(raw)-offset-5 || len(message) > recordingPlanClientHelloLimit-length {
			return nil, 0, version, false
		}
		message = append(message, raw[offset+5:offset+5+length]...)
		offset += 5 + length
		if len(message) < 4 {
			continue
		}
		if message[0] != 1 {
			return nil, 0, version, false
		}
		declared := int(message[1])<<16 | int(message[2])<<8 | int(message[3])
		if declared < 34 || declared > recordingPlanClientHelloLimit {
			return nil, 0, version, false
		}
		if len(message) < 4+declared {
			continue
		}
		clientHello := message[:4+declared]
		if !validRecordingPlanClientHelloMessage(clientHello) {
			return nil, 0, version, false
		}
		return bytes.Clone(clientHello), offset, version, true
	}
	return nil, 0, version, false
}

func validRecordingPlanClientHelloMessage(message []byte) bool {
	if len(message) < 4+34 || message[0] != 1 {
		return false
	}
	declared := int(message[1])<<16 | int(message[2])<<8 | int(message[3])
	if declared < 34 || declared > recordingPlanClientHelloLimit || len(message) < 4+declared {
		return false
	}
	message = message[:4+declared]
	b, offset := message[4:], 34
	take := func(n int) ([]byte, bool) {
		if n < 0 || offset > len(b) || n > len(b)-offset {
			return nil, false
		}
		value := b[offset : offset+n]
		offset += n
		return value, true
	}
	session, ok := take(1)
	if !ok || session[0] > 32 {
		return false
	}
	if _, ok = take(int(session[0])); !ok {
		return false
	}
	ciphers, ok := take(2)
	if !ok || binary.BigEndian.Uint16(ciphers) == 0 || binary.BigEndian.Uint16(ciphers)%2 != 0 {
		return false
	}
	if _, ok = take(int(binary.BigEndian.Uint16(ciphers))); !ok {
		return false
	}
	compression, ok := take(1)
	if !ok || compression[0] == 0 {
		return false
	}
	if _, ok = take(int(compression[0])); !ok {
		return false
	}
	extensions, ok := take(2)
	if !ok || int(binary.BigEndian.Uint16(extensions)) != len(b)-offset {
		return false
	}
	seen := map[uint16]bool{}
	for offset < len(b) {
		header, ok := take(4)
		if !ok {
			return false
		}
		kind := binary.BigEndian.Uint16(header[:2])
		if kind == 42 || seen[kind] {
			return false
		}
		seen[kind] = true
		if _, ok = take(int(binary.BigEndian.Uint16(header[2:]))); !ok {
			return false
		}
	}
	return true
}

func tlsRecordingPlanClientHelloServerName(raw []byte) (string, bool) {
	if !tlsRecordingPlanClientHelloOnly(raw) {
		return "", false
	}
	parsed := errors.New("TLS_INITIAL_CLIENT_HELLO_SERVER_NAME")
	var serverName string
	probe := tls.Server(&transparentHelloProbe{reader: bytes.NewReader(raw)}, &tls.Config{GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		serverName = hello.ServerName
		return nil, parsed
	}})
	return serverName, errors.Is(probe.Handshake(), parsed)
}

// A gap belongs to the exact direct or CONNECT child source only when both its
// physical source and protocol identity match the immutable plan-scope proof.
// A later matching-host publication on either source is checked separately.
func recordingPlanSourceScopeExcludesGap(scope recordingPlanSourceScope, source requestSourceGap) bool {
	physical := scope.PhysicalSource
	if scope.Contract != recordingPlanSourceScopeContract ||
		source.NativeConnectionID != physical.NativeConnectionID ||
		source.BindingID != scope.BindingID ||
		source.SessionID != physical.SessionID || source.DeviceID != physical.DeviceID ||
		source.Generation != physical.Generation ||
		source.CaptureID != "" && source.CaptureID != scope.CaptureID {
		return false
	}
	if scope.Application == recordingPlanApplicationCONNECT {
		authorityHost, ok := recordingPlanCONNECTAuthorityHost(scope.Authority)
		if !ok || scope.ParentTunnelID != "" || scope.TunnelID != "" ||
			scope.matchesHost(authorityHost) {
			return false
		}
		root := source.TunnelID == physical.TunnelID &&
			source.CaptureSourceID == physical.TunnelID && source.Protocol == "http" &&
			source.ParentTunnelID == "" && source.ProtocolLayer == ""
		child := source.ParentTunnelID == physical.TunnelID &&
			source.TunnelID != "" && source.TunnelID != physical.TunnelID &&
			source.CaptureSourceID == source.TunnelID &&
			(source.Protocol == "http" || source.Protocol == "tls") &&
			source.ProtocolLayer == connectProtocolLayer
		return root || child
	}
	protocol := ""
	switch scope.Application {
	case recordingPlanApplicationTLS:
		protocol = "tls"
	case recordingPlanApplicationHTTP1, recordingPlanApplicationHTTP2:
		protocol = "http"
	default:
		return false
	}
	if scope.ParentTunnelID == "" {
		return source.Protocol == protocol &&
			source.TunnelID == physical.TunnelID &&
			source.CaptureSourceID == physical.TunnelID &&
			source.ParentTunnelID == "" && source.ProtocolLayer == "" &&
			scope.TunnelID == "" && scope.Authority == ""
	}
	authorityHost, ok := recordingPlanConnectAuthorityHost(scope.Authority)
	if !ok {
		return false
	}
	if scope.matchesHost(authorityHost) {
		return false
	}
	parent := source.TunnelID == scope.ParentTunnelID && source.CaptureSourceID == source.TunnelID &&
		source.Protocol == "http" && source.ParentTunnelID == "" && source.ProtocolLayer == ""
	child := source.ParentTunnelID == physical.TunnelID &&
		source.ParentTunnelID == scope.ParentTunnelID &&
		source.TunnelID == scope.TunnelID && source.TunnelID != "" &&
		source.CaptureSourceID == source.TunnelID && source.Protocol == protocol &&
		source.ProtocolLayer == connectProtocolLayer
	return parent || child
}

func canonicalRecordingPlanHost(host string) string {
	value := strings.TrimSpace(host)
	if address, err := netip.ParseAddr(strings.Trim(value, "[]")); err == nil {
		return address.String()
	}
	return strings.ToLower(strings.TrimSuffix(value, "."))
}

func recordingRequestPlanHash(match contracts.NetworkRequestMatch) string {
	if len(match.Hosts) != 0 {
		return captureHash(match)
	}
	return captureHash([]Rule{requestMatchRule(match)})
}

func recordingMatchHosts(match contracts.NetworkRequestMatch) []string {
	if match.Host != "" {
		return []string{match.Host}
	}
	return match.Hosts
}

func (scope recordingPlanSourceScope) matchesPlanHosts(match contracts.NetworkRequestMatch) bool {
	return scope.MatchHost == match.Host && slices.Equal(scope.MatchHosts, match.Hosts)
}

func (scope recordingPlanSourceScope) matchesHost(host string) bool {
	return requestHostsMatch(recordingMatchHosts(contracts.NetworkRequestMatch{
		Host: scope.MatchHost, Hosts: scope.MatchHosts,
	}), host)
}

func validRecordingPlanMatchHosts(match contracts.NetworkRequestMatch) bool {
	hosts := recordingMatchHosts(match)
	return len(hosts) > 0 && !slices.ContainsFunc(hosts, func(host string) bool {
		return !validRecordingPlanMatchHost(host)
	})
}

func validRecordingPlanMatchHost(host string) bool {
	value := strings.TrimSpace(host)
	if value == "" {
		return false
	}
	if recordingPlanMatchIsIP(value) {
		return true
	}
	return validEnvironmentHost(value)
}

func recordingPlanDestinationMayMatchIP(hosts []string, destination string) bool {
	host := recordingPlanDestinationHost(destination)
	return slices.ContainsFunc(hosts, func(candidate string) bool {
		return recordingPlanMatchIsIP(candidate) && (host == "" || host == canonicalRecordingPlanHost(candidate))
	})
}

func recordingPlanMatchIsIP(host string) bool {
	_, err := netip.ParseAddr(strings.Trim(strings.TrimSpace(host), "[]"))
	return err == nil
}

func recordingPlanDestinationHost(destination string) string {
	destination = strings.TrimSpace(destination)
	if destination == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(destination); err == nil {
		return canonicalRecordingPlanHost(host)
	}
	if address, err := netip.ParseAddr(strings.Trim(destination, "[]")); err == nil {
		return address.String()
	}
	return canonicalRecordingPlanHost(destination)
}

func (n *Netplane) verifyRecordingPlanSourceScope(ctx context.Context, workspace string, binding contracts.Binding, recording store.NetworkRecordingDocument, cut hostCaptureCheckpointReceipt, domain recordingHostInputDomain, phase string) (bool, error) {
	p, native := domain.PlanSourceScope, domain.Native
	if p == nil || p.Contract != recordingPlanSourceScopeContract || recording.WorkspaceID != workspace ||
		recording.RecordingID != p.RecordingID || recording.BindingID != p.BindingID || recording.AttemptID != p.AttemptID ||
		p.BindingID != binding.BindingID || p.AttemptID != binding.AttemptID ||
		p.CaptureID != cut.CaptureID || p.CaptureGeneration != cut.Generation ||
		!p.PhysicalSource.MatchesBinding(workspace, binding) ||
		p.PhysicalSource.TunnelID == "" || p.PhysicalSource.NativeConnectionID == "" ||
		p.PhysicalSource.NativeConnectionID != native.ConnectionID ||
		!p.matchesPlanHosts(recording.Match) || !validRecordingPlanMatchHosts(recording.Match) ||
		native.ReservationID != p.ReservationID || native.SourceEpoch != p.SourceEpoch ||
		native.AdmissionOrdinal != p.AdmissionOrdinal || native.Selected != p.Selected ||
		native.Connected != p.Connected || p.PlanHash != recordingRequestPlanHash(recording.Match) {
		return false, recordingPrefixError("plan source scope owner")
	}
	if p.WireOffset < 0 {
		return false, recordingPrefixError("plan source scope CONNECT offset")
	}
	if p.Application == recordingPlanApplicationCONNECT {
		authorityHost, ok := recordingPlanCONNECTAuthorityHost(p.Authority)
		if p.ParentTunnelID != "" || p.TunnelID != "" || p.WireOffset != 0 || !ok ||
			p.matchesHost(authorityHost) {
			return false, recordingPrefixError("plan source scope CONNECT owner")
		}
	} else {
		if p.ParentTunnelID == "" || p.TunnelID == "" || p.Authority == "" {
			if p.ParentTunnelID != "" || p.TunnelID != "" || p.Authority != "" || p.WireOffset != 0 {
				return false, recordingPrefixError("plan source scope CONNECT owner")
			}
		} else {
			authorityHost, ok := recordingPlanConnectAuthorityHost(p.Authority)
			if !ok || p.ParentTunnelID != p.PhysicalSource.TunnelID ||
				p.TunnelID == p.ParentTunnelID ||
				p.matchesHost(authorityHost) {
				return false, recordingPrefixError("plan source scope CONNECT owner")
			}
		}
	}
	var proof []byte
	switch p.Application {
	case recordingPlanApplicationTLS:
		if len(p.ClientHello) == 0 || digest.Hash(p.ClientHello) != p.ClientHelloSHA256 ||
			!tlsRecordingPlanClientHelloOnly(p.ClientHello) || p.RequestAuthority != "" ||
			len(p.RequestProof) != 0 || p.RequestProofSHA256 != "" {
			return false, recordingPrefixError("plan source scope ClientHello")
		}
		proof = p.ClientHello
		serverName, ok := tlsRecordingPlanClientHelloServerName(p.ClientHello)
		if !ok || serverName != p.ServerName || !validEnvironmentHost(serverName) ||
			recordingPlanMatchIsIP(serverName) ||
			requestHostsMatch(recordingMatchHosts(recording.Match), serverName) {
			return false, recordingPrefixError("plan source scope SNI")
		}
		if recordingPlanDestinationMayMatchIP(recordingMatchHosts(recording.Match), p.Destination) {
			return false, recordingPrefixError("plan source scope TLS destination")
		}
	case recordingPlanApplicationCONNECT:
		if p.RequestAuthority != "" || p.Authority == "" || len(p.RequestProof) == 0 ||
			digest.Hash(p.RequestProof) != p.RequestProofSHA256 ||
			len(p.ClientHello) != 0 || p.ClientHelloSHA256 != "" || p.ServerName != "" {
			return false, recordingPrefixError("plan source scope request proof")
		}
		application, ok := recordingPlanSourceApplicationForPrefix(p.RequestProof, recordingMatchHosts(recording.Match))
		if !ok || application.Protocol != p.Application ||
			application.RequestAuthority != p.Authority ||
			!bytes.Equal(application.RequestProof, p.RequestProof) {
			return false, recordingPrefixError("plan source scope request authority")
		}
		proof = p.RequestProof
	case recordingPlanApplicationHTTP1, recordingPlanApplicationHTTP2:
		if p.RequestAuthority == "" || p.Authority != "" || len(p.RequestProof) == 0 ||
			digest.Hash(p.RequestProof) != p.RequestProofSHA256 ||
			len(p.ClientHello) != 0 || p.ClientHelloSHA256 != "" || p.ServerName != "" {
			return false, recordingPrefixError("plan source scope request proof")
		}
		application, ok := recordingPlanSourceApplicationForPrefix(p.RequestProof, recordingMatchHosts(recording.Match))
		if !ok || application.Protocol != p.Application ||
			application.RequestAuthority != p.RequestAuthority ||
			!bytes.Equal(application.RequestProof, p.RequestProof) {
			return false, recordingPrefixError("plan source scope request authority")
		}
		proof = p.RequestProof
	default:
		return false, recordingPrefixError("plan source scope application")
	}
	leaseBacked := p.LeaseContract != "" || p.LeaseWire.Bytes != 0 || p.LeaseWire.SHA256 != ""
	if leaseBacked && !recordingPlanSourceScopeLeaseValid(*p, domain.Cut) {
		return false, recordingPrefixError("plan source scope lease")
	}
	if !leaseBacked {
		wirePrefix, wireOffset, err := n.recordingPlanScopeWirePrefix(ctx, workspace, binding, domain, p, phase)
		if err != nil {
			return false, err
		}
		if wireOffset > domain.Cut.HostWire.Bytes ||
			wireOffset+int64(len(proof)) > domain.Cut.HostWire.Bytes ||
			wireOffset > int64(len(wirePrefix)) ||
			wireOffset+int64(len(proof)) > int64(len(wirePrefix)) ||
			!bytes.Equal(wirePrefix[wireOffset:wireOffset+int64(len(proof))], proof) {
			return false, recordingPrefixError("plan source scope wire")
		}
	}
	capture, owned, err := n.hostCaptureSourceForTransport(ctx, workspace, binding, nil, p.PhysicalSource.TunnelID, p.PhysicalSource.NativeConnectionID)
	if err != nil {
		return false, err
	}
	if !owned || capture != p.CaptureID {
		return false, recordingPrefixError("plan source scope capture")
	}
	return true, nil
}

func (n *Netplane) recordingPlanScopeWirePrefix(ctx context.Context, workspace string, binding contracts.Binding, domain recordingHostInputDomain, scope *recordingPlanSourceScope, phase string) ([]byte, int64, error) {
	proof := recordingPlanSourceScopeProof(scope)
	if domain.Terminal != nil {
		if domain.Terminal.Wire == nil ||
			scope.WireOffset+int64(len(proof)) > int64(len(domain.Terminal.Wire.Prefix)) ||
			!bytes.Equal(domain.Terminal.Wire.Prefix[scope.WireOffset:scope.WireOffset+int64(len(proof))], proof) {
			return nil, 0, recordingPrefixError("plan source scope terminal wire")
		}
		return domain.Terminal.Wire.Prefix, scope.WireOffset, nil
	}
	if domain.RetiredHost != nil && domain.RetiredHost.Host != nil {
		host := domain.RetiredHost.Host
		if host.Wire == nil ||
			scope.WireOffset+int64(len(proof)) > int64(len(host.Wire.Prefix)) ||
			!bytes.Equal(host.Wire.Prefix[scope.WireOffset:scope.WireOffset+int64(len(proof))], proof) {
			return nil, 0, recordingPrefixError("plan source scope retired wire")
		}
		return host.Wire.Prefix, scope.WireOffset, nil
	}
	session, err := captureCurrentSession(ctx, n, workspace, binding.SessionID)
	if err != nil {
		return nil, 0, err
	}
	lives, err := n.liveCaptureInputInventory(session, binding)
	if err != nil {
		return nil, 0, err
	}
	for _, source := range lives {
		for _, owner := range source.Owners {
			if owner.id != scope.PhysicalSource.TunnelID || owner.nativeConnectionID != scope.PhysicalSource.NativeConnectionID || owner.wire == nil {
				continue
			}
			wire := owner.wire.Snapshot()
			if scope.WireOffset+int64(len(proof)) > int64(len(wire.Prefix)) ||
				!bytes.Equal(wire.Prefix[scope.WireOffset:scope.WireOffset+int64(len(proof))], proof) {
				return nil, 0, recordingPrefixError("plan source scope live wire")
			}
			return wire.Prefix, scope.WireOffset, nil
		}
	}
	if phase == "start" {
		// The start boundary retains the complete initial application identity
		// after its source retires. The stop boundary must prove that same scope
		// through its durable terminal or retirement receipt.
		return bytes.Clone(proof), 0, nil
	}
	return nil, 0, recordingPrefixError("plan source scope source proof")
}

func recordingPlanSourceScopeProof(scope *recordingPlanSourceScope) []byte {
	if scope.Application == recordingPlanApplicationTLS {
		return scope.ClientHello
	}
	return scope.RequestProof
}

func (n *Netplane) verifyRecordingPlanSourceScopePublications(ctx context.Context, workspace string, recording store.NetworkRecordingDocument, window recordingPrefixWindow, actual []store.NetworkFlowFirstPublication) ([]store.NetworkRequestPublication, error) {
	scopes := map[string]recordingPlanSourceScope{}
	startScopes := map[string]recordingPlanSourceScope{}
	stopScopes := map[string]recordingPlanSourceScope{}
	for _, boundary := range []recordingPrefixBoundary{window.Start, window.Stop} {
		set := stopScopes
		if boundary.Event.Phase == "start" {
			set = startScopes
		}
		for _, domain := range boundary.Prefix.Domains {
			scope := domain.PlanSourceScope
			if scope == nil {
				continue
			}
			if previous, ok := scopes[domain.Native.ConnectionID]; ok && !reflectRecordingPlanSourceScopeEqual(previous, *scope) {
				return nil, recordingPrefixError("plan source scope changed")
			}
			scopes[domain.Native.ConnectionID] = *scope
			set[domain.Native.ConnectionID] = *scope
		}
	}
	for id, start := range startScopes {
		stop, ok := stopScopes[id]
		if !ok || !reflectRecordingPlanSourceScopeEqual(start, stop) {
			return nil, recordingPrefixError("plan source scope stop proof changed")
		}
	}
	if len(scopes) == 0 {
		return nil, nil
	}
	var owned []store.NetworkRequestPublication
	for _, publication := range actual {
		source, err := n.DB.GetNetworkFlowSource(ctx, workspace, publication.FlowID)
		if err != nil {
			return nil, err
		}
		scope, exists := scopes[source.NativeConnectionID]
		if !exists {
			continue
		}
		var flow contracts.Flow
		if _, err = n.DB.GetInWorkspace(ctx, "flow", source.FlowID, workspace, &flow); err != nil {
			return nil, err
		}
		target, err := url.Parse(flow.URL)
		if err != nil || target.Hostname() == "" {
			return nil, recordingPrefixError("plan source scope publication URL")
		}
		if scope.matchesHost(target.Hostname()) {
			return nil, recordingPrefixError("plan source scope published matching host")
		}
		if source.Admission == nil || source.Admission.FlowID != source.FlowID {
			return nil, recordingPrefixError("plan source scope publication admission")
		}
		if err = n.verifyRecordingPlanSourceScopeOwnsPublication(ctx, workspace, window.KnowledgeThrough, flow, *source.Admission, source, scope); err != nil {
			return nil, err
		}
		owned = append(owned, store.NetworkRequestPublication{
			Admission: *source.Admission, Source: source, FirstPublicationSeq: publication.Sequence,
		})
	}
	return owned, nil
}

func recordingPlanSourceScopeMayOwnPhysicalSource(source store.NetworkFlowSource, scope recordingPlanSourceScope) bool {
	physical := scope.PhysicalSource
	return source.BindingID == scope.BindingID && source.AttemptID == scope.AttemptID &&
		source.SessionID == physical.SessionID && source.DeviceID == physical.DeviceID &&
		source.OwnerScope == physical.OwnerScope && source.OwnerID == physical.OwnerID &&
		source.TunnelID == physical.TunnelID &&
		source.NativeConnectionID == physical.NativeConnectionID
}

func (n *Netplane) verifyRecordingPlanSourceScopeOwnsPublication(ctx context.Context, workspace string, through int64, flow contracts.Flow, admission store.NetworkRequestAdmission, source store.NetworkFlowSource, scope recordingPlanSourceScope) error {
	physical := scope.PhysicalSource
	if !recordingPlanSourceScopeMayOwnPhysicalSource(source, scope) {
		return recordingPrefixError("plan source scope publication owner")
	}
	if source.FlowID != admission.FlowID || source.Admission == nil || *source.Admission != admission {
		return recordingPrefixError("plan source scope publication admission")
	}
	if admission.DomainID == physical.TunnelID {
		return verifyRecordingPlanScopedSourceSource(source, workspace, scope)
	}
	if scope.TunnelID == "" && scope.Application != recordingPlanApplicationCONNECT ||
		scope.TunnelID != "" && admission.DomainID != scope.TunnelID {
		return recordingPrefixError("plan source scope publication domain")
	}
	if err := n.verifyRecordingPlanSourceScopeChildPublication(ctx, workspace, flow, admission, source, scope); err != nil {
		return err
	}
	record, err := n.DB.NetworkTCPHostReceipt(ctx, workspace, scope.BindingID, physical.NativeConnectionID, through)
	if err != nil {
		return errors.Join(err, recordingPrefixError("plan source scope parent receipt"))
	}
	if record != nil {
		if !record.MatchesBinding(workspace, contracts.Binding{
			BindingID: scope.BindingID, SessionID: physical.SessionID,
			DeviceID: physical.DeviceID, Revision: physical.Generation,
			OwnerScope: physical.OwnerScope, OwnerID: physical.OwnerID,
			AttemptID: physical.AttemptID,
		}) {
			return recordingPrefixError("plan source scope parent receipt")
		}
		host, err := n.verifyTCPHostReceipt(ctx, workspace, *record)
		if err != nil {
			return errors.Join(err, recordingPrefixError("plan source scope CONNECT child"))
		}
		// The original handoff identifies the published child even when a
		// cancelled exchange has no complete retired parser prefix. The
		// publication's host has already been checked against the plan.
		child := host.connectProtocol()
		if child == nil || child.PhysicalSource != physical || child.ParentTunnelID != physical.TunnelID ||
			child.TunnelID != admission.DomainID || child.Authority != scope.Authority {
			return recordingPrefixError("plan source scope CONNECT owner")
		}
		h := child.Handoff
		if !h.OwnerTransferred || h.Error != "" || host.Wire.Offset != 0 || h.HeaderBytes <= 0 || h.HeaderBytes > int64(len(host.Wire.Prefix)) ||
			digest.Hash(host.Wire.Prefix[:h.HeaderBytes]) != h.HeaderSHA256 {
			return recordingPrefixError("plan source scope CONNECT header")
		}
	}
	return verifyRecordingPlanScopedSourceSource(source, workspace, scope)
}

func (n *Netplane) verifyRecordingPlanSourceScopeChildPublication(ctx context.Context, workspace string, flow contracts.Flow, admission store.NetworkRequestAdmission, source store.NetworkFlowSource, scope recordingPlanSourceScope) error {
	physical := scope.PhysicalSource
	authorityHost, ok := recordingPlanConnectAuthorityHost(scope.Authority)
	if scope.Contract != recordingPlanSourceScopeContract || !ok ||
		scope.matchesHost(authorityHost) {
		return recordingPrefixError("plan source scope CONNECT publication owner")
	}
	validChild := false
	if scope.Application == recordingPlanApplicationCONNECT {
		validChild = scope.ParentTunnelID == "" && scope.TunnelID == "" &&
			admission.DomainID != "" && admission.DomainID != physical.TunnelID
	} else {
		validChild = scope.ParentTunnelID == physical.TunnelID && scope.TunnelID != "" &&
			scope.TunnelID != scope.ParentTunnelID && admission.DomainID == scope.TunnelID
	}
	if !validChild {
		return recordingPrefixError("plan source scope CONNECT publication owner")
	}
	if source.TunnelID != physical.TunnelID ||
		flow.FlowID != admission.FlowID || flow.TransportFacts == nil ||
		flow.TransportFacts.TunnelID != admission.DomainID ||
		flow.TransportFacts.NativeConnectionID != source.NativeConnectionID {
		return recordingPrefixError("plan source scope CONNECT publication relation")
	}
	var birth contracts.Binding
	if _, err := n.DB.GetInWorkspace(ctx, "binding", source.SourceBindingID, workspace, &birth); err != nil {
		return err
	}
	linked, err := n.verifyFlowSource(ctx, workspace, flow, birth, physical.TunnelID, physical.NativeConnectionID)
	if err != nil || !linked {
		return errors.Join(err, recordingPrefixError("plan source scope CONNECT publication source"))
	}
	return nil
}

func verifyRecordingPlanScopedSourceSource(source store.NetworkFlowSource, workspace string, scope recordingPlanSourceScope) error {
	physical := scope.PhysicalSource
	if source.WorkspaceID != workspace || source.SourceKind != store.NetworkSourceIngress ||
		source.CaptureID != scope.CaptureID || source.SourceGeneration != scope.CaptureGeneration ||
		source.RulesGeneration != physical.Generation {
		return recordingPrefixError("plan source scope publication source")
	}
	return nil
}

func reflectRecordingPlanSourceScopeEqual(a, b recordingPlanSourceScope) bool {
	a.ClientHello = bytes.Clone(a.ClientHello)
	b.ClientHello = bytes.Clone(b.ClientHello)
	a.RequestProof = bytes.Clone(a.RequestProof)
	b.RequestProof = bytes.Clone(b.RequestProof)
	// The lease witnesses one boundary's live transport cut. Terminal/retired
	// replay proves the same identity through that receipt rather than the lease.
	return a.Contract == b.Contract && a.RecordingID == b.RecordingID && a.BindingID == b.BindingID &&
		a.AttemptID == b.AttemptID && a.CaptureID == b.CaptureID &&
		a.CaptureGeneration == b.CaptureGeneration && a.PlanHash == b.PlanHash &&
		a.MatchHost == b.MatchHost && slices.Equal(a.MatchHosts, b.MatchHosts) && a.Destination == b.Destination &&
		a.ParentTunnelID == b.ParentTunnelID && a.TunnelID == b.TunnelID &&
		a.Authority == b.Authority && a.Application == b.Application &&
		a.RequestAuthority == b.RequestAuthority && a.WireOffset == b.WireOffset &&
		a.PhysicalSource == b.PhysicalSource &&
		a.ReservationID == b.ReservationID && a.SourceEpoch == b.SourceEpoch &&
		a.AdmissionOrdinal == b.AdmissionOrdinal && a.Selected == b.Selected &&
		a.Connected == b.Connected && a.ClientHelloSHA256 == b.ClientHelloSHA256 &&
		a.ServerName == b.ServerName && a.RequestProofSHA256 == b.RequestProofSHA256 &&
		bytes.Equal(a.ClientHello, b.ClientHello) && bytes.Equal(a.RequestProof, b.RequestProof)
}
