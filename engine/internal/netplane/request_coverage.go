package netplane

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"net/url"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/vpntunnel"
)

type requestCoverage struct {
	Gap          bool
	GapReasons   []string
	EvidenceRefs []string
}

const tcpHostStreamProducer = "go_transparent_tcp_source"

type tcpHostReceipt struct {
	store.NetworkTransportIdentity
	DialLifecycle       *transparentDialLifecycle `json:"dialLifecycle,omitempty"`
	FailedDial          *hostFailedDialRetirement `json:"failedDial,omitempty"`
	Version             int                       `json:"version"`
	Protocol            string                    `json:"protocol"`
	ApplicationEndpoint string                    `json:"applicationEndpoint,omitempty"`
	OriginalDestination string                    `json:"originalDestination,omitempty"`
	Wire                *vpntunnel.TCPStreamFacts `json:"wire"`
	// V2 counts the original Read errors without changing Wire.ReadError.
	// Ownership is matched to actual errors in this same H1 retirement.
	WireReadErrors               int64                      `json:"wireReadErrors"`
	HTTP1ReadInterruptWireErrors int64                      `json:"http1ReadInterruptWireErrors"`
	TLSHandshakeComplete         bool                       `json:"tlsHandshakeComplete"`
	TLSHandshakeError            string                     `json:"tlsHandshakeError,omitempty"`
	TLSRecordBoundaries          bool                       `json:"tlsRecordBoundaries"`
	HTTPRetirement               json.RawMessage            `json:"httpRetirement,omitempty"`
	DecodedRequests              int64                      `json:"decodedRequests"`
	Cancelled                    bool                       `json:"cancelled"`
	Terminal                     string                     `json:"terminal,omitempty"`
	CloseError                   string                     `json:"closeError,omitempty"`
	Connect                      *httpConnectRequestFacts   `json:"connect,omitempty"`
	RetiredInput                 *retiredProtocolInputFacts `json:"retiredInput,omitempty"`
	RetiredInputWireErrorsOwned  bool                       `json:"retiredInputWireErrorsOwned"`
	HTTP2PeerGoAwayDrained       bool                       `json:"http2PeerGoAwayDrained,omitempty"`

	// Set only at the original evidence boundary; zero-valued fields cannot be
	// inferred from a historical object which omitted the current contract.
	emptyTLSFieldsPresent bool
}

func (t *transparentIngress) publishTCPHostReceipt(terminal string, cancelled bool, closeErr error) error {
	publisher := newOpaqueCapture(t)
	receipt := tcpHostReceipt{NetworkTransportIdentity: publisher.identity, Version: 2, Protocol: t.protocol,
		OriginalDestination: t.originalDestination(), ApplicationEndpoint: t.applicationEndpoint, Wire: t.wire.Snapshot(), DecodedRequests: t.requests.Load(),
		Cancelled: cancelled, Terminal: terminal}
	t.mu.Lock()
	receipt.WireReadErrors = int64(len(t.wireReadErrors))
	receipt.TLSHandshakeComplete, receipt.TLSRecordBoundaries = t.tlsHandshakeComplete, t.tlsRecordBoundaries
	receipt.TLSHandshakeError = t.tlsHandshakeError
	var err error
	if t.httpRetirement != nil {
		for _, readErr := range t.wireReadErrors {
			if errors.Is(t.httpRetirement.http1ReadInterruptErr, readErr) {
				receipt.HTTP1ReadInterruptWireErrors++
			}
		}
		receipt.HTTP2PeerGoAwayDrained = t.httpRetirement.drainedHTTP2PeerGoAway(t.wireReadErrors)
		receipt.HTTPRetirement, err = json.Marshal(t.httpRetirement.facts())
		receipt.RetiredInput = t.httpRetirement.retiredInput
		if receipt.RetiredInput != nil {
			receipt.RetiredInputWireErrorsOwned = receipt.RetiredInput.ownsWireErrors(t.wireReadErrors)
			if !receipt.RetiredInputWireErrorsOwned {
				receipt.RetiredInput = nil
			}
		}
	}
	t.mu.Unlock()
	if err != nil {
		return err
	}
	if closeErr != nil {
		receipt.CloseError = closeErr.Error()
	}
	lifecycle := t.dialLifecycleSnapshot()
	receipt.DialLifecycle = &lifecycle
	receipt.FailedDial = t.failedDialSnapshot(&receipt)
	return t.n.publishTCPHostReceipt(t.c.binding.Info, receipt)
}

// Both source owners publish through the same immutable/indexed host receipt
// chain. Ordinary CONNECT carries its own authority and Flow references, never
// a fabricated native destination or application-proxy endpoint.
func (n *Netplane) publishTCPHostReceipt(binding contracts.Binding, receipt tcpHostReceipt) error {
	raw, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	if !receipt.NetworkTransportIdentity.MatchesBinding(receipt.WorkspaceID, binding) {
		return errors.New("NETWORK_TRANSPORT_OWNER_CHANGED: request_coverage.publishTCPHostReceipt.1")
	}
	record := store.NetworkTransportEvidenceRecord{NetworkTransportIdentity: receipt.NetworkTransportIdentity,
		Kind: "tcp_host_retirement", StreamLayer: transportLayerTCP, MetadataHash: digest.Hash(raw)}
	_, release, err := n.Evidence.PutStagePinned(context.Background(), receipt.WorkspaceID,
		[]evidence.StageWrite{{Kind: "network_tcp_host_retirement", Body: raw}},
		func(items []contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
			record.EvidenceRefs, record.ExpiresAt = []string{items[0].EvidenceID}, items[0].ExpiresAt
			guard := store.Doc{Kind: "binding", ID: binding.BindingID, Workspace: receipt.WorkspaceID, ReadOnly: true,
				Check: func(raw json.RawMessage) error {
					var current contracts.Binding
					if contracts.DecodeJSON(raw, &current) != nil || !record.MatchesBinding(receipt.WorkspaceID, current) ||
						current.State != "active" && current.State != "draining" && current.State != "unresolved" {
						return errors.New("NETWORK_TRANSPORT_OWNER_CHANGED: request_coverage.publishTCPHostReceipt.2")
					}
					return nil
				}}
			return []store.Doc{guard}, []store.EventData{{Workspace: receipt.WorkspaceID, Kind: store.NetworkTCPHostRetiredEvent, Subject: binding.BindingID, Data: record}}, nil
		})
	if err == nil {
		release()
	}
	return err
}

func (n *Netplane) verifyTCPHostReceipt(ctx context.Context, workspace string, record store.NetworkTransportEvidenceRecord) (*tcpHostReceipt, error) {
	body, item, release, err := n.Evidence.ReadOwned(ctx, record.EvidenceRefs[0], workspace)
	if err != nil {
		return nil, err
	}
	defer release()
	return validateTCPHostReceipt(body, item, workspace, record)
}

func validateTCPHostReceipt(body []byte, item contracts.EvidenceItem, workspace string, record store.NetworkTransportEvidenceRecord) (*tcpHostReceipt, error) {
	var receipt tcpHostReceipt
	if contracts.DecodeJSON(body, &receipt) != nil {
		return nil, errors.New("NETWORK_TCP_HOST_REFERENCE_INVALID")
	}
	if !requiredJSONFields(body, "wireReadErrors", "http1ReadInterruptWireErrors", "tlsHandshakeComplete", "tlsRecordBoundaries", "decodedRequests", "cancelled") {
		return nil, errors.New("NETWORK_TCP_HOST_REFERENCE_INVALID")
	}
	wireProducer := tcpHostStreamProducer
	endpointValid := validStreamEndpoint(receipt.OriginalDestination, receipt.ApplicationEndpoint)
	if connect := receipt.Connect; connect != nil {
		var envelope struct {
			Connect map[string]json.RawMessage `json:"connect"`
		}
		if json.Unmarshal(body, &envelope) != nil {
			return nil, errors.New("NETWORK_TCP_HOST_REFERENCE_INVALID")
		}
		for _, name := range []string{"producer", "authority", "requestFlowIds", "acknowledgedSha256", "error", "wireReadErrors", "ownedWireReadErrors"} {
			if len(envelope.Connect[name]) == 0 || bytes.Equal(envelope.Connect[name], []byte("null")) {
				return nil, errors.New("NETWORK_TCP_HOST_REFERENCE_INVALID")
			}
		}
		if connect.WireReadErrors != receipt.WireReadErrors || connect.OwnedWireReadErrors < receipt.HTTP1ReadInterruptWireErrors {
			return nil, errors.New("NETWORK_TCP_HOST_REFERENCE_INVALID")
		}
		wireProducer = httpConnectWireProducer
		host, port, err := net.SplitHostPort(connect.Authority)
		endpointValid = err == nil && host != "" && port != "" && (connect.Producer == "go_http_connect_requests_v1" || connect.Producer == "go_http_connect_http2_requests_v2") &&
			receipt.NativeConnectionID == "" && receipt.OriginalDestination == "" && receipt.ApplicationEndpoint == ""
	}
	if item.Kind != "network_tcp_host_retirement" || item.Hash != record.MetadataHash || digest.Hash(body) != item.Hash ||
		receipt.Version != 2 || receipt.NetworkTransportIdentity != record.NetworkTransportIdentity ||
		!receipt.Wire.Valid(wireProducer) || !endpointValid || receipt.WireReadErrors < 0 ||
		receipt.HTTP1ReadInterruptWireErrors < 0 || receipt.HTTP1ReadInterruptWireErrors > receipt.WireReadErrors ||
		(receipt.Wire.ReadError == "") != (receipt.WireReadErrors == 0) {
		return nil, errors.New("NETWORK_TCP_HOST_REFERENCE_INVALID")
	}
	if receipt.FailedDial != nil && (!failedDialFieldsPresent(body) || !validFailedDialHost(&receipt)) {
		return nil, errors.New("NETWORK_TCP_HOST_FAILED_DIAL_REFERENCE_INVALID")
	}
	if receipt.RetiredInput != nil && (!receipt.RetiredInputWireErrorsOwned || !requiredJSONFields(body, "retiredInput", "retiredInputWireErrorsOwned") || !retiredInputFieldsPresent(body) || !verifyRetiredProtocolInput(receipt.RetiredInput, receipt.TunnelID) || receipt.RetiredInput.DomainID != receipt.TunnelID || receipt.RetiredInput.Wire != (inputCheckpointPrefix{Bytes: receipt.Wire.ReadBytes, SHA256: receipt.Wire.ReadSHA256})) {
		return nil, errors.New("NETWORK_TCP_HOST_RETIRED_INPUT_REFERENCE_INVALID")
	}
	if hasRetiredReadInterrupts(receipt.RetiredInput) {
		count, text := retiredReadInterruptErrorText(receipt.RetiredInput)
		if count != receipt.WireReadErrors || text != receipt.Wire.ReadError {
			return nil, errors.New("NETWORK_TCP_HOST_RETIRED_READ_ERROR_PARTITION_INVALID")
		}
	}
	if p := receipt.RetiredInput; p != nil {
		if p.Connect != nil && p.Connect.PhysicalSource != receipt.NetworkTransportIdentity {
			return nil, errors.New("NETWORK_TCP_HOST_RETIRED_INPUT_OWNER_CHANGED")
		}
		for _, pub := range p.Publications {
			if pub.Source.WorkspaceID != workspace || pub.Source.SessionID != receipt.SessionID || pub.Source.DeviceID != receipt.DeviceID || pub.Source.NativeConnectionID != receipt.NativeConnectionID {
				return nil, errors.New("NETWORK_TCP_HOST_RETIRED_PUBLICATION_OWNER_CHANGED")
			}
		}
	}
	receipt.emptyTLSFieldsPresent = requiredJSONFields(body, "version", "protocol", "wire", "tlsHandshakeComplete", "tlsRecordBoundaries", "httpRetirement", "decodedRequests", "cancelled", "terminal")
	return &receipt, nil
}

// Ordinary CONNECT's source owns the ordered association, because no kernel
// destination/native ID exists to put in public NativeStreamTransportFacts.
func (n *Netplane) verifyConnectRequestDomain(ctx context.Context, workspace string, binding contracts.Binding, receipt *tcpHostReceipt, plan *rulePlan) (bool, []string, error) {
	if plan == nil {
		var err error
		plan, err = compileRequestPlan(ctx, n.ruleMemory, workspace, contracts.NetworkRequestMatch{})
		if err != nil {
			return false, nil, err
		}
		defer plan.close()
	}
	connect := receipt.Connect
	if connect == nil || connect.Error != "" || len(connect.RequestFlowIDs) == 0 {
		return false, nil, nil
	}
	h2 := connect.Producer == "go_http_connect_http2_requests_v2"
	var admitted int64
	if h2 {
		prefix := receipt.connectHTTP2RequestPrefix()
		if prefix == nil {
			return false, nil, nil
		}
		admitted = prefix.AdmittedRequestStreams
	} else {
		prefix := receipt.http1RequestPrefix()
		if prefix == nil || connect.Producer != "go_http_connect_requests_v1" || connect.AcknowledgedSHA256 != prefix.AcknowledgedSHA256 {
			return false, nil, nil
		}
		admitted = prefix.AdmittedRequests
	}
	if int64(len(connect.RequestFlowIDs)) != admitted {
		return false, nil, nil
	}
	positions := map[string]int{}
	for index, id := range connect.RequestFlowIDs {
		if id == "" {
			return false, nil, nil
		}
		if _, duplicate := positions[id]; duplicate {
			return false, nil, nil
		}
		positions[id] = index
	}
	sequences := make([]int64, len(connect.RequestFlowIDs))
	metadataAcknowledgments := make([][]byte, len(connect.RequestFlowIDs))
	refs := []string{}
	bindings, err := n.receiptRuleBindings(ctx, workspace, binding, receipt.TunnelID, "")
	if err != nil {
		return false, nil, err
	}
	if len(bindings) == 0 {
		return false, nil, nil
	}
	birth := binding
	count := 0
	for _, binding := range bindings {
		var cursor int64
		for {
			changes, next, more, err := n.DB.NetworkFlowChanges(ctx, workspace, binding.BindingID, cursor, 100)
			if err != nil {
				return false, nil, err
			}
			for _, change := range changes {
				var flow contracts.Flow
				if err := contracts.DecodeJSON(change.Body, &flow); err != nil {
					return false, nil, err
				}
				position, linked := positions[flow.FlowID]
				if !linked {
					continue
				}
				if flow.SessionID != binding.SessionID || flow.BindingID != binding.BindingID || flow.DeviceID != binding.DeviceID ||
					flow.Generation != binding.Revision || flow.TransportFacts != nil || sequences[position] != 0 || change.StartedSequence <= 0 {
					return false, nil, errors.New("NETWORK_TRANSPORT_OWNER_CHANGED: request_coverage.verifyConnectRequestDomain.1")
				}
				linked, err := n.verifyFlowSource(ctx, workspace, flow, birth, receipt.TunnelID, "")
				if err != nil || !linked {
					return false, nil, err
				}
				if h2 {
					raw, complete, release, readErr := n.recordingEvidence(ctx, workspace, flow.ExchangeRef)
					if readErr != nil || !complete {
						return false, nil, readErr
					}
					var exchange contracts.NetworkExchange
					decodeErr := contracts.DecodeJSON(raw, &exchange)
					release()
					if decodeErr != nil || exchange.FlowID != flow.FlowID || exchange.Request.Method != flow.Method || exchange.Request.URL != flow.URL {
						return false, nil, errors.New("NETWORK_FACT_EXCHANGE_MISMATCH")
					}
					acknowledgment, ackErr := httpConnectHTTP2Acknowledgment(exchange.Request)
					if ackErr != nil {
						return false, nil, ackErr
					}
					metadataAcknowledgments[position] = acknowledgment
					refs = append(refs, flow.ExchangeRef)
				}
				value, err := n.evaluateRequest(ctx, workspace, flow, plan, &contracts.NetworkCaptureDecode{Format: "base64"}, true)
				if err != nil || value.pending {
					return false, nil, err
				}
				// The H2 reader proved END_STREAM for every admitted request.
				// A reset of another response on this connection cannot erase
				// an independently complete matching exchange.
				if h2 && value.matched && (flow.Lifecycle != "closed" || !flow.RequestComplete ||
					flow.Incomplete || flow.Truncated || flow.Error != "") {
					return false, nil, nil
				}
				sequences[position] = change.StartedSequence
				count++
				refs = append(refs, value.request.EvidenceRefs...)
			}
			cursor = next
			if !more {
				break
			}
		}
	}
	acknowledgments := sha256.New()
	for index, sequence := range sequences {
		if sequence == 0 || !h2 && index > 0 && sequence <= sequences[index-1] {
			return false, nil, nil
		}
		if h2 {
			if len(metadataAcknowledgments[index]) != sha256.Size {
				return false, nil, nil
			}
			_, _ = acknowledgments.Write(metadataAcknowledgments[index])
		}
	}
	// H2 handlers may publish concurrently. Retain the owner's original
	// FlowID/metadata order, without inventing stream IDs or sorting by the
	// later publication sequence. H1 keeps its existing sequential check.
	if h2 && hex.EncodeToString(acknowledgments.Sum(nil)) != connect.AcknowledgedSHA256 {
		return false, nil, nil
	}
	return count == len(connect.RequestFlowIDs), refs, nil
}

// Ordinary CONNECT has no native TCP identity. Its own reader must prove
// natural source EOF before local close, while the original H2 producer proves
// every request ended. verifyConnectRequestDomain still rejects incomplete
// matching exchanges and retains the original response failures.
func (r *tcpHostReceipt) connectHTTP2RequestPrefix() *http2RequestPrefixFacts {
	if r.Connect == nil || r.Connect.Producer != "go_http_connect_http2_requests_v2" || r.Connect.Error != "" ||
		r.Connect.WireReadErrors != 0 || r.Connect.OwnedWireReadErrors != 0 || r.WireReadErrors != 0 || r.Wire.ReadError != "" ||
		r.NativeConnectionID != "" || r.OriginalDestination != "" || r.ApplicationEndpoint != "" || r.Protocol != "tls" ||
		!r.TLSHandshakeComplete || !r.TLSRecordBoundaries || r.CloseError != "" || !r.Wire.ReadEOF || !r.Wire.ReadEOFBeforeLocalClose {
		return nil
	}
	if !requiredJSONFields(r.HTTPRetirement, "sourceIOFenced", "sourceCloseAttempted", "sourceCloseCompleted", "sourceCancellationRetired", "sourceHandlersRetired") {
		return nil
	}
	var joined struct {
		IOFenced            bool `json:"sourceIOFenced"`
		CloseAttempted      bool `json:"sourceCloseAttempted"`
		CloseCompleted      bool `json:"sourceCloseCompleted"`
		CancellationRetired bool `json:"sourceCancellationRetired"`
		HandlersRetired     bool `json:"sourceHandlersRetired"`
	}
	if contracts.DecodeJSON(r.HTTPRetirement, &joined) != nil || !joined.IOFenced || !joined.CloseAttempted || !joined.CloseCompleted || !joined.CancellationRetired || !joined.HandlersRetired {
		return nil
	}
	prefix := r.requestScope().http2RequestPrefix(true)
	if prefix == nil || prefix.http1Requests != 0 {
		return nil
	}
	return prefix
}

// Every byte observed in this finite native prefix must have reached the same
// host reader. The source's read failure is a transport fact, not byte loss:
// a different carrier-copy error or unequal source/host bytes remains unknown.
func (r *tcpHostReceipt) nativeClientPrefixDelivered(native vpntunnel.Event) bool {
	s, relay := native.ClientStream, native.Relay
	return r != nil && r.ApplicationEndpoint == "" && r.OriginalDestination != "" && native.RetainableClientStream() && relay != nil &&
		(native.Kind == "tcp_retired" || native.Kind == "tcp_failed") &&
		r.NativeConnectionID == native.Destination.NativeConnectionID && r.OriginalDestination == native.Destination.OriginalDestination &&
		r.Protocol == native.Destination.Protocol && !relay.Cancelled && relay.RetirementReason == "none" &&
		relay.DeviceToCarrier.Direction == "device_to_carrier" && relay.DeviceToCarrier.CopyCompletionBeforeRetirement &&
		relay.DeviceToCarrier.CopyError == s.ReadError && relay.DeviceToCarrier.Bytes == s.ReadBytes &&
		s.ReadBytes == r.Wire.ReadBytes && s.ReadSHA256 == r.Wire.ReadSHA256 && bytes.Equal(s.Prefix, r.Wire.Prefix)
}

// Packet capture keeps an unclassified transport marker until the host
// decodes TLS. Once the host has completed and retired that same byte stream,
// exact bytes, endpoints and relay accounting prove the two views are one
// connection without weakening direct host receipts whose protocol is known.
func (r *tcpHostReceipt) packetNativeClientPrefixDelivered(native vpntunnel.Event) bool {
	if r == nil || r.Protocol != "tls" || !r.TLSHandshakeComplete || !r.TLSRecordBoundaries ||
		native.Destination.Protocol != "unclassified" {
		return false
	}
	decoded := native
	decoded.Destination.Protocol = r.Protocol
	return r.nativeClientPrefixDelivered(decoded)
}

// A failed response write can leave a native retirement gap even when this
// finite original prefix is fully consumed. Exact native/carrier/host bytes and
// the host's independently drained empty TLS application stream prove absence
// in that prefix, without asserting future source EOF or transport success.
func (r *tcpHostReceipt) excludes(native vpntunnel.Event) bool {
	if !r.nativeClientPrefixDelivered(native) || r.Protocol != "tls" ||
		!r.TLSHandshakeComplete || !r.TLSRecordBoundaries || r.DecodedRequests != 0 || r.Cancelled || r.CloseError != "" || r.Terminal != "" ||
		!native.ClientStream.PrefixComplete || !r.Wire.PrefixComplete || !r.Wire.ReadEOF || r.Wire.ReadError != "" {
		return false
	}
	return r.emptyTLSApplicationDomain()
}

// This predicate describes only the fully drained TLS application domain.
// Each frontend must independently prove its original source byte frontier.
func (r *tcpHostReceipt) emptyTLSApplicationDomain() bool {
	var http struct {
		ApplicationReadBytes      int64  `json:"applicationReadBytes"`
		ApplicationReadEOF        bool   `json:"applicationReadEOF"`
		ApplicationReadError      string `json:"applicationReadError"`
		ApplicationTailBytes      int64  `json:"applicationTailBytes"`
		ApplicationHandoffBytes   int64  `json:"applicationHandoffBytes"`
		ApplicationDrainAttempted bool   `json:"applicationDrainAttempted"`
		ApplicationDrainEOF       bool   `json:"applicationDrainEOF"`
		RawTailBytes              int64  `json:"rawTailBytes"`
		RawDrainAttempted         bool   `json:"rawDrainAttempted"`
		RawDrainEOF               bool   `json:"rawDrainEOF"`
		DrainError                string `json:"drainError"`
		ActualCloseError          string `json:"actualCloseError"`
		CloseContextError         string `json:"closeContextError"`
		CarrierRetirementError    string `json:"carrierRetirementError"`
	}
	return contracts.DecodeJSON(r.HTTPRetirement, &http) == nil &&
		http.ApplicationReadBytes == 0 && http.ApplicationReadEOF && http.ApplicationReadError == "" &&
		http.ApplicationTailBytes == 0 && http.ApplicationHandoffBytes == 0 &&
		http.ApplicationDrainAttempted && http.ApplicationDrainEOF && http.RawDrainAttempted && http.RawDrainEOF && http.RawTailBytes == 0 &&
		http.DrainError == "" && http.ActualCloseError == "" && http.CloseContextError == "" && http.CarrierRetirementError == ""
}

// Called only after the Mac source journal and hostWireMatches have proved
// natural original EOF, complete delivery and the exact physical source tuple.
// Cancellation remains the original transport outcome; it supplies no EOF.
func (r *tcpHostReceipt) tlsHostTerminalHasNoRequests() bool {
	if !r.emptyTLSFieldsPresent || r.Connect != nil || r.Protocol != "tls" || r.ApplicationEndpoint == "" || r.OriginalDestination != "" ||
		!r.TLSHandshakeComplete || !r.TLSRecordBoundaries || r.DecodedRequests != 0 || !r.Cancelled || r.Terminal != "tunnel_cancelled" || r.CloseError != "" ||
		!r.Wire.ReadEOF || r.Wire.ReadError != "" {
		return false
	}
	if !requiredJSONFields(r.HTTPRetirement,
		"sourceIOFenced", "sourceCloseAttempted", "sourceCloseCompleted", "sourceCancellationRetired", "sourceHandlersRetired",
		"applicationReadBytes", "applicationReadEOF", "protocolReadBytes", "protocolReadEOF", "protocolReadEOFBeforeLocalClose",
		"applicationHandoffBytes", "applicationDrainBytes", "applicationDrainAttempted", "applicationDrainEOF", "applicationTailBytes", "rawTailBytes", "rawDrainAttempted", "rawDrainEOF") {
		return false
	}
	var source struct {
		IOFenced                        bool            `json:"sourceIOFenced"`
		CloseAttempted                  bool            `json:"sourceCloseAttempted"`
		CloseCompleted                  bool            `json:"sourceCloseCompleted"`
		CancellationRetired             bool            `json:"sourceCancellationRetired"`
		HandlersRetired                 bool            `json:"sourceHandlersRetired"`
		ProtocolReadBytes               int64           `json:"protocolReadBytes"`
		ProtocolReadEOF                 bool            `json:"protocolReadEOF"`
		ProtocolReadEOFBeforeLocalClose bool            `json:"protocolReadEOFBeforeLocalClose"`
		ApplicationDrainBytes           int64           `json:"applicationDrainBytes"`
		ApplicationDrainAttempted       bool            `json:"applicationDrainAttempted"`
		ApplicationDrainEOF             bool            `json:"applicationDrainEOF"`
		RawDrainAttempted               bool            `json:"rawDrainAttempted"`
		RawDrainEOF                     bool            `json:"rawDrainEOF"`
		DrainError                      string          `json:"drainError"`
		ApplicationHandoffError         string          `json:"applicationHandoffError"`
		ConnectProtocol                 json.RawMessage `json:"httpConnectRetirement"`
	}
	if contracts.DecodeJSON(r.HTTPRetirement, &source) != nil || len(source.ConnectProtocol) != 0 ||
		!source.IOFenced || !source.CloseAttempted || !source.CloseCompleted || !source.CancellationRetired || !source.HandlersRetired ||
		!source.ProtocolReadEOF || !source.ProtocolReadEOFBeforeLocalClose || source.ApplicationDrainBytes != 0 ||
		!source.ApplicationDrainAttempted || !source.ApplicationDrainEOF || !source.RawDrainAttempted || !source.RawDrainEOF ||
		source.DrainError != "" || source.ApplicationHandoffError != "" {
		return false
	}
	if source.ProtocolReadBytes == 0 {
		return r.emptyTLSApplicationDomain()
	}
	return r.requestScope().verifiedHTTP2RequestPrefix(true, true, "") != nil
}

// Resolve only explicit capture-root associations of this source's original
// binding. Native journal generation is independent of an HTTP rules revision.
func (n *Netplane) nativeTCPRetirementForHost(ctx context.Context, workspace string, binding contracts.Binding, host *tcpHostReceipt, knowledge int64) (*vpntunnel.Event, []string, error) {
	if n.AndroidCapture == nil || host == nil || !nativeCaptureConnectionIDValid(host.NativeConnectionID) {
		return nil, nil, nil
	}
	roots, err := n.DB.NetworkBindingSources(ctx, workspace, binding.BindingID)
	if err != nil {
		return nil, nil, err
	}
	var result *vpntunnel.Event
	refs := []string{}
	for _, root := range roots {
		if root.SourceKind != store.NetworkSourceAndroidNative || root.CaptureID == "" || root.TunnelID != "" || root.NativeConnectionID != "" {
			continue
		}
		if root.SessionID != binding.SessionID || root.DeviceID != binding.DeviceID || root.RulesGeneration != binding.Revision ||
			root.OwnerScope != binding.OwnerScope || root.OwnerID != binding.OwnerID || root.AttemptID != binding.AttemptID ||
			root.SourceID != captureRootSourceID(root.CaptureID, root.SourceGeneration) {
			return nil, nil, errors.New("NETWORK_TRANSPORT_OWNER_CHANGED: request_coverage.nativeTCPRetirementForHost.1")
		}
		record, err := n.DB.NetworkTCPNativeReceipt(ctx, workspace, root.SourceBindingID, root.CaptureID, host.NativeConnectionID, knowledge)
		if err != nil {
			return nil, nil, err
		}
		if record == nil {
			continue
		}
		if result != nil {
			return nil, nil, errors.New("NETWORK_NATIVE_TCP_REFERENCE_CONFLICT")
		}
		var birth contracts.Binding
		if _, err := n.DB.GetInWorkspace(ctx, "binding", root.SourceBindingID, workspace, &birth); err != nil {
			return nil, nil, err
		}
		if !record.MatchesBinding(workspace, birth) || birth.Revision != root.SourceRulesGeneration ||
			birth.SessionID != binding.SessionID || birth.DeviceID != binding.DeviceID || birth.OwnerScope != binding.OwnerScope || birth.OwnerID != binding.OwnerID || birth.AttemptID != binding.AttemptID ||
			record.CaptureGeneration != root.SourceGeneration {
			return nil, nil, errors.New("NETWORK_TRANSPORT_OWNER_CHANGED: request_coverage.nativeTCPRetirementForHost.2")
		}
		native, err := n.verifyNativeTCPRetirement(ctx, workspace, birth, *record)
		if err != nil {
			return nil, nil, err
		}
		result = &native
		refs = append(refs, record.EvidenceRefs...)
	}
	return result, refs, nil
}

func (n *Netplane) verifyNativeTCPRetirement(ctx context.Context, workspace string, binding contracts.Binding, record store.NetworkTransportEvidenceRecord) (vpntunnel.Event, error) {
	invalid := errors.New("NETWORK_NATIVE_TCP_REFERENCE_INVALID")
	capture, _, err := n.AndroidCapture.record(ctx, workspace, record.CaptureID)
	if err != nil {
		return vpntunnel.Event{}, err
	}
	c, o := capture.Capture, capture.Ownership
	if c.BindingID != binding.BindingID || c.SessionID != binding.SessionID || c.Owner.Generation != record.CaptureGeneration || c.Owner.DeviceID != binding.DeviceID ||
		binding.OwnerScope == "run" && (o.Kind != "attempt" || o.RunID != binding.OwnerID || o.AttemptID != binding.AttemptID) ||
		binding.OwnerScope == "manual" && o.Kind != "manual" {
		return vpntunnel.Event{}, invalid
	}
	body, item, release, err := n.Evidence.ReadOwned(ctx, record.EvidenceRefs[0], workspace)
	if err != nil {
		return vpntunnel.Event{}, err
	}
	defer release()
	var original nativeTCPRetirementEvidence
	if item.Kind != "network_native_tcp_retirement" || item.Hash != record.MetadataHash || digest.Hash(body) != item.Hash ||
		contracts.DecodeJSON(body, &original) != nil || !original.MatchesBinding(workspace, binding) || original.TunnelID != "" || original.NativeConnectionID != "" ||
		original.Owner != c.Owner || !reflect.DeepEqual(original.Ownership, capture.Ownership) || original.PlanHash == "" || original.PlanHash != capture.Plan.PlanHash {
		return vpntunnel.Event{}, invalid
	}
	seen, connections := map[string]bool{}, map[string]bool{}
	var result vpntunnel.Event
	found := false
	after, err := captureSequence(c.EventAfter)
	if err != nil {
		return result, err
	}
	for _, raw := range original.NativeEvents {
		sequence, err := captureSequence(raw.Sequence)
		var native vpntunnel.Event
		if err != nil || sequence <= 0 || sequence > after || seen[raw.Sequence] || digest.Hash([]byte(raw.EventJson)) != raw.Sha256 ||
			contracts.DecodeJSON([]byte(raw.EventJson), &native) != nil || !nativeNaturalTCPRetirement(native) || connections[native.Destination.NativeConnectionID] {
			return result, invalid
		}
		seen[raw.Sequence], connections[native.Destination.NativeConnectionID] = true, true
		if raw.Sequence != record.NativeEventSequence {
			continue
		}
		if native.Destination.NativeConnectionID != record.NativeConnectionID {
			return result, invalid
		}
		var stored contracts.NativeNetworkCaptureEvent
		if _, err := n.DB.GetInWorkspace(ctx, "android_capture_event", record.CaptureID+":"+raw.Sequence, workspace, &stored); err != nil {
			return result, err
		}
		if stored != raw {
			return result, invalid
		}
		result, found = native, true
	}
	if !found {
		return result, invalid
	}
	return result, nil
}

func preapplicationBindingGuard(workspace string, binding contracts.Binding) store.Doc {
	return store.Doc{Kind: "binding", ID: binding.BindingID, Workspace: workspace, ReadOnly: true,
		Check: func(raw json.RawMessage) error {
			var actual contracts.Binding
			if contracts.DecodeJSON(raw, &actual) != nil || actual.BindingID != binding.BindingID || actual.SessionID != binding.SessionID ||
				actual.DeviceID != binding.DeviceID || actual.Revision != binding.Revision || actual.OwnerScope != binding.OwnerScope ||
				actual.OwnerID != binding.OwnerID || actual.AttemptID != binding.AttemptID {
				return errors.New("NETWORK_PREAPPLICATION_OWNER_CHANGED")
			}
			return nil
		}}
}

// This host-authored fact is published only by the initial TLS handshake owner,
// before it exposes the connection to any HTTP or application protocol reader.
// It does not assert that the peer intended no request or that TLS was captured.
type tlsPreapplicationFailure struct {
	Producer           string                  `json:"producer"`
	CaptureSourceID    string                  `json:"captureSourceId"`
	AlertOperation     string                  `json:"alertOperation"`
	ApplicationIngress string                  `json:"applicationIngress"`
	InitialEOF         *tlsInitialHandshakeEOF `json:"initialEOF,omitempty"`
}

// Call only on a fresh tls.Server connection with no concurrent application
// reader. Go's TCP TLS server rejects 0-RTT, rejects application records before
// handshake completion, and returns zero bytes from Read after handshake failure.
// Its local/remote alert operations identify protocol failure; socket IO, EOF,
// deadlines and cancellation do not establish this exclusion.
func handshakeTLSBeforeHTTP(ctx context.Context, conn *tls.Conn, sourceID string) (*tlsPreapplicationFailure, error) {
	err := conn.HandshakeContext(ctx)
	if err == nil || ctx.Err() != nil || conn.ConnectionState().HandshakeComplete {
		return nil, err
	}
	var alert *net.OpError
	if !errors.As(err, &alert) || alert.Op != "local error" && alert.Op != "remote error" {
		return nil, err
	}
	return &tlsPreapplicationFailure{Producer: "go_tls_tcp_server_initial_handshake", CaptureSourceID: sourceID,
		AlertOperation: alert.Op, ApplicationIngress: "not_started"}, err
}

func (f *tlsPreapplicationFailure) matches(source requestSourceGap) bool {
	if f == nil || f.Producer != "go_tls_tcp_server_initial_handshake" || f.CaptureSourceID == "" || f.CaptureSourceID != source.CaptureSourceID || f.ApplicationIngress != "not_started" {
		return false
	}
	if f.InitialEOF != nil {
		return f.AlertOperation == "" && f.InitialEOF.DomainID == f.CaptureSourceID && verifyTLSInitialHandshakeEOF(f.InitialEOF)
	}
	return f.AlertOperation == "local error" || f.AlertOperation == "remote error"
}

func (t *transparentIngress) initialTLSHandshakeEOF(conn *tls.Conn, err error) *tlsPreapplicationFailure {
	if t.ctx.Err() != nil || t.wire == nil {
		return nil
	}
	t.mu.Lock()
	closed := t.closed
	t.mu.Unlock()
	if closed {
		return nil
	}
	return initialTLSHandshakeEOFFromWire(conn, err, t.id, t.wire, tcpHostStreamProducer)
}

func initialTLSHandshakeEOFFromWire(conn *tls.Conn, err error, sourceID string, stream *vpntunnel.TCPStreamObserver, producer string) *tlsPreapplicationFailure {
	if conn.ConnectionState().HandshakeComplete {
		return nil
	}
	owner := tlsCheckpointOwner(conn.NetConn())
	if owner == nil || owner.sourceID != sourceID {
		return nil
	}
	p := owner.initialHandshakeEOF(err)
	if p == nil {
		return nil
	}
	wire := stream.Snapshot()
	if !wire.Valid(producer) || !wire.PrefixComplete || !wire.ReadEOF || wire.ReadError != "" || p.Wire != (inputCheckpointPrefix{Bytes: wire.ReadBytes, SHA256: wire.ReadSHA256}) {
		return nil
	}
	p.Input = wire.Prefix
	if !verifyTLSInitialHandshakeEOF(p) {
		return nil
	}
	return &tlsPreapplicationFailure{Producer: "go_tls_tcp_server_initial_handshake", CaptureSourceID: sourceID, ApplicationIngress: "not_started", InitialEOF: p}
}

func verifyTLSInitialHandshakeEOF(p *tlsInitialHandshakeEOF) bool {
	return p != nil && p.Contract == "go_tls_initial_client_hello_eof_v1" && p.DomainID != "" && p.Toolchain == tlsApplicationCheckpointToolchain &&
		p.HandshakeReturned && p.AtRecordHeader && p.RecordSequence == 1 && p.Read.Ticket != 0 && p.Read.Bytes == 0 && p.Read.Error == io.EOF.Error() &&
		p.ApplicationReads == 0 && p.ApplicationBytes == 0 && p.Wire.Bytes == int64(len(p.Input)) && p.Wire.SHA256 == digest.Hash(p.Input) && tlsClientHelloOnly(p.Input)
}

// The original retained input must be exactly one complete handshake record
// containing one ClientHello. The public Go parser independently validates it;
// no application record, early-data offer, trailing byte or real IO is allowed.
func tlsClientHelloOnly(raw []byte) bool {
	if len(raw) < 9 || raw[0] != 22 || int(binary.BigEndian.Uint16(raw[3:5])) != len(raw)-5 || raw[5] != 1 || int(raw[6])<<16|int(raw[7])<<8|int(raw[8]) != len(raw)-9 {
		return false
	}
	b, offset := raw[9:], 34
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
	parsed := errors.New("TLS_INITIAL_CLIENT_HELLO_VALIDATED")
	probe := tls.Server(&transparentHelloProbe{reader: bytes.NewReader(raw)}, &tls.Config{GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) { return nil, parsed }})
	return errors.Is(probe.Handshake(), parsed)
}

func tlsClientHelloServerName(raw []byte) (string, bool) {
	if !tlsClientHelloOnly(raw) {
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

// The immutable object and its raw gap reference commit together. A failed
// evidence publication still records the original, unqualified capture loss.
func (n *Netplane) publishTLSPreapplicationGap(workspace string, binding contracts.Binding, data map[string]any) error {
	body, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, release, err := n.Evidence.PutStagePinned(context.Background(), workspace,
		[]evidence.StageWrite{{Kind: "network_tls_preapplication_gap", Body: body}},
		func(items []contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
			gap := maps.Clone(data)
			gap["tlsPreapplicationEvidenceRef"], gap["tlsPreapplicationSha256"] = items[0].EvidenceID, items[0].Hash
			guard := preapplicationBindingGuard(workspace, binding)
			return []store.Doc{guard}, []store.EventData{{Workspace: workspace, Kind: "network.capture_gap", Subject: binding.BindingID, Data: gap}}, nil
		})
	if err == nil {
		release()
		return nil
	}
	gap := maps.Clone(data)
	delete(gap, "tlsPreapplication")
	gap["tlsPreapplicationPublicationError"] = err.Error()
	return errors.Join(err, n.DB.Append(context.Background(), workspace, "network.capture_gap", binding.BindingID, gap))
}

type nativePreapplicationEvidence struct {
	Gap          json.RawMessage                       `json:"gap"`
	NativeEvents []contracts.NativeNetworkCaptureEvent `json:"nativeEvents,omitempty"`
}

// Native journal rows, the original gap, and independently retained source
// bytes commit together. This retains original TUN packets as well as initial
// empty TCP reads; protocol exclusion is evaluated separately from retention.
func (n *Netplane) publishNativePreapplicationGap(ctx context.Context, workspace, bindingID string, docs []store.Doc, data map[string]any, nativeEvents []contracts.NativeNetworkCaptureEvent) error {
	failure := func(cause error) error {
		gap := maps.Clone(data)
		gap["nativePreapplicationPublicationError"] = cause.Error()
		return errors.Join(cause, n.DB.Batch(ctx, docs, "network.capture_gap", bindingID, gap))
	}
	var binding contracts.Binding
	if _, err := n.DB.GetInWorkspace(ctx, "binding", bindingID, workspace, &binding); err != nil {
		return failure(err)
	}
	if binding.BindingID != bindingID || data["sessionId"] != binding.SessionID || data["deviceId"] != binding.DeviceID || data["bindingId"] != bindingID {
		return failure(errors.New("NETWORK_PREAPPLICATION_OWNER_CHANGED"))
	}
	gap := maps.Clone(data)
	// Native capture generation and the HTTP binding revision are distinct.
	gap["bindingRevision"] = binding.Revision
	raw, err := json.Marshal(gap)
	if err != nil {
		return failure(err)
	}
	body, err := json.Marshal(nativePreapplicationEvidence{Gap: raw, NativeEvents: nativeEvents})
	if err != nil {
		return failure(err)
	}
	_, release, err := n.Evidence.PutStagePinned(ctx, workspace,
		[]evidence.StageWrite{{Kind: "network_native_preapplication_gap", Body: body}},
		func(items []contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
			published := maps.Clone(gap)
			published["nativePreapplicationEvidenceRef"], published["nativePreapplicationSha256"] = items[0].EvidenceID, items[0].Hash
			return append(docs, preapplicationBindingGuard(workspace, binding)),
				[]store.EventData{{Workspace: workspace, Kind: "network.capture_gap", Subject: bindingID, Data: published}}, nil
		})
	if err != nil {
		return failure(err)
	}
	release()
	return nil
}

type requestNativeGap struct {
	Sequence           string `json:"nativeEventSequence"`
	Sha256             string `json:"sha256"`
	Reason             string `json:"reason"`
	Kind               string `json:"kind"`
	NativeConnectionID string `json:"nativeConnectionId"`
}

// The native receipt is retained in the same final cursor transaction as the
// host source retirement. Resource retirement is independent of UDP byte loss.
type nativeSourceRetirement struct {
	Owner        contracts.NativeNetworkCaptureOwner  `json:"owner"`
	Ownership    androidCaptureOwnership              `json:"ownership"`
	PlanHash     string                               `json:"planHash"`
	StopIntent   contracts.AndroidCaptureStopIntent   `json:"stopIntent"`
	NativeResult contracts.NativeNetworkCaptureResult `json:"nativeResult"`
	EventAfter   string                               `json:"eventAfter"`
}

type requestSourceGap struct {
	ParentTunnelID                  string                    `json:"parentTunnelId"`
	ProtocolLayer                   string                    `json:"protocolLayer"`
	CaptureSourceRetired            bool                      `json:"captureSourceRetired,omitempty"`
	ProofRef                        string                    `json:"proofRef,omitempty"`
	NativeSourceRetirement          *nativeSourceRetirement   `json:"nativeSourceRetirement,omitempty"`
	Reason                          string                    `json:"reason"`
	CaptureSourceID                 string                    `json:"captureSourceId"`
	CaptureID                       string                    `json:"captureId"`
	TunnelID                        string                    `json:"tunnelId"`
	NativeConnectionID              string                    `json:"nativeConnectionId"`
	OriginalDestination             string                    `json:"originalDestination,omitempty"`
	SessionID                       string                    `json:"sessionId"`
	BindingID                       string                    `json:"bindingId"`
	DeviceID                        string                    `json:"deviceId"`
	Generation                      string                    `json:"generation"`
	BindingRevision                 string                    `json:"bindingRevision"`
	CarrierID                       string                    `json:"carrierId"`
	Transport                       *vpntunnel.Event          `json:"transport,omitempty"`
	NativeEventGaps                 []requestNativeGap        `json:"nativeEventGaps"`
	Protocol                        string                    `json:"protocol"`
	ConnectAuthority                string                    `json:"connectAuthority"`
	TLSPreapplication               *tlsPreapplicationFailure `json:"tlsPreapplication,omitempty"`
	TLSPreapplicationEvidenceRef    string                    `json:"tlsPreapplicationEvidenceRef,omitempty"`
	TLSPreapplicationSha256         string                    `json:"tlsPreapplicationSha256,omitempty"`
	NativePreapplicationEvidenceRef string                    `json:"nativePreapplicationEvidenceRef,omitempty"`
	NativePreapplicationSha256      string                    `json:"nativePreapplicationSha256,omitempty"`
}

// The packet gateway classifies the stream only on the host. Its native relay
// still calls it unclassified. A natural retired relay with exactly the host's
// complete ClientHello proves there were no later application bytes in this
// connection.
func initialTLSClientHelloRetired(source requestSourceGap, event vpntunnel.Event) bool {
	if source.TLSPreapplication == nil {
		return false
	}
	hello := source.TLSPreapplication.InitialEOF
	stream, relay := event.ClientStream, event.Relay
	return hello != nil && source.OriginalDestination != "" &&
		source.OriginalDestination == event.Destination.OriginalDestination &&
		event.Destination.Protocol == "unclassified" && nativeNaturalTCPRetirement(event) && stream.PrefixComplete &&
		relay.DeviceToCarrier.Bytes == stream.ReadBytes &&
		stream.ReadBytes == hello.Wire.Bytes && stream.ReadSHA256 == hello.Wire.SHA256 && bytes.Equal(stream.Prefix, hello.Input)
}

func (n *Netplane) originalTLSFailure(ctx context.Context, workspace string, binding contracts.Binding, connection string, knowledge int64) (requestSourceGap, bool, error) {
	var prior requestSourceGap
	raw, err := n.DB.NetworkInitialTLSFailure(ctx, workspace, binding.BindingID, connection, knowledge)
	if err != nil || raw == nil {
		return prior, false, err
	}
	if err := contracts.DecodeJSON(raw, &prior); err != nil {
		return prior, false, err
	}
	if prior.SessionID != binding.SessionID || prior.BindingID != binding.BindingID || prior.DeviceID != binding.DeviceID ||
		prior.Generation != binding.Revision || prior.NativeConnectionID != connection || prior.TunnelID == "" ||
		prior.CaptureSourceID != prior.TunnelID || prior.ParentTunnelID != "" || prior.ProtocolLayer != "" || prior.Protocol != "tls" {
		return prior, false, nil
	}
	valid, err := n.verifyTLSPreapplicationGap(ctx, workspace, prior)
	return prior, valid, err
}

type iosPacketTCPRetirement struct {
	CaptureSourceID         string                   `json:"captureSourceId"`
	CaptureID               string                   `json:"captureId"`
	SessionID               string                   `json:"sessionId"`
	BindingID               string                   `json:"bindingId"`
	DeviceID                string                   `json:"deviceId"`
	Generation              string                   `json:"generation"`
	CarrierID               string                   `json:"carrierId"`
	NativePlanHash          string                   `json:"nativePlanHash"`
	AuthorizationPolicyHash string                   `json:"authorizationPolicyHash"`
	PlanDerivation          *iosPacketPlanDerivation `json:"planDerivation"`
	Transport               *vpntunnel.Event         `json:"transport"`
}

// The packet carrier owns the TCP retirement for both preapplication TLS
// and cancelled HTTP responses. Only the same frozen capture and attempt
// window can establish its original client byte frontier.
func (n *Netplane) readIOSPacketTCPRetirement(ctx context.Context, workspace string, binding contracts.Binding, connection, destination string, knowledge int64) (*vpntunnel.Event, error) {
	if n.IOSPacketCapture == nil {
		return nil, nil
	}
	raw, err := n.DB.NetworkPacketTCPRetirement(ctx, workspace, binding.BindingID, connection, destination, knowledge)
	if err != nil || raw == nil {
		return nil, err
	}
	var retirement iosPacketTCPRetirement
	if err := contracts.DecodeJSON(raw, &retirement); err != nil {
		return nil, err
	}
	if !strings.HasPrefix(retirement.CaptureID, "ios_packet_capture_") ||
		retirement.CaptureSourceID != retirement.CaptureID ||
		retirement.Transport == nil || retirement.PlanDerivation == nil ||
		retirement.Transport.Destination.NativeConnectionID != connection ||
		retirement.Transport.Destination.OriginalDestination != destination ||
		!nativeNaturalTCPRetirement(*retirement.Transport) {
		return nil, nil
	}
	r, _, err := n.IOSPacketCapture.record(ctx, workspace, retirement.CaptureID)
	if err != nil {
		return nil, err
	}
	sourceBindingID, attemptID := r.BindingID, r.AttemptID
	if r.runScoped() {
		window, _, err := n.iosPacketWindow(ctx, binding)
		if err != nil {
			return nil, err
		}
		if window.CaptureID != r.Plan.Owner.CaptureID || window.CarrierID != r.CarrierID {
			return nil, errors.New("IOS_PACKET_CAPTURE_WINDOW_OWNER_CHANGED")
		}
		sourceBindingID, attemptID = window.BindingID, window.AttemptID
	}
	if sourceBindingID != binding.BindingID || r.Plan.Owner.NetworkSessionID != binding.SessionID || r.Plan.Owner.DeviceID != binding.DeviceID ||
		r.Plan.IOSPacketTunnelPlan == nil || r.Plan.Owner.CaptureID != retirement.CaptureID ||
		retirement.CaptureSourceID != retirement.CaptureID || retirement.SessionID != r.Plan.Owner.NetworkSessionID ||
		retirement.BindingID != sourceBindingID || retirement.DeviceID != r.Device.DeviceID ||
		retirement.Generation != r.Plan.Owner.Generation || retirement.CarrierID != r.CarrierID ||
		retirement.NativePlanHash != r.Plan.PlanHash ||
		retirement.AuthorizationPolicyHash != r.Plan.IOSPacketTunnelPlan.AuthorizationPolicyHash ||
		!reflect.DeepEqual(retirement.PlanDerivation, r.Derivation) ||
		binding.OwnerScope == "run" && (r.RunID != binding.OwnerID || attemptID != binding.AttemptID) ||
		binding.OwnerScope == "manual" && r.RunID != "" {
		return nil, nil
	}
	return retirement.Transport, nil
}

func (n *Netplane) nativeInitialTLSClientHelloRetirement(ctx context.Context, workspace string, binding contracts.Binding, failure requestSourceGap, knowledge int64) (*vpntunnel.Event, bool, error) {
	retirement, err := n.readIOSPacketTCPRetirement(ctx, workspace, binding, failure.NativeConnectionID, failure.OriginalDestination, knowledge)
	return retirement, retirement != nil && initialTLSClientHelloRetired(failure, *retirement), err
}

// HTTP queries consume request-domain coverage, not raw transport completeness.
// Exclusion requires immutable offset-zero evidence at the identified TCP or
// completed-TLS application layer, a host-owned initial TLS handshake fact,
// the native initial read's positively proved zero-byte natural EOF, or each
// independently retained complete UDP packet carrying a valid STUN Binding or
// original DNS service message. A finite prefix says nothing about future IO.
// Without proof the original
// gap remains effective. The consumer's DB snapshot gives gaps and their proof
// the same knowledge boundary.
func (n *Netplane) requestCaptureCoverage(ctx context.Context, workspace, bindingID string, after, through int64) (requestCoverage, error) {
	return n.requestCaptureWindowCoverage(ctx, workspace, bindingID, after, through, through, nil)
}

// Window applicability and proof knowledge have separate bounds. Later facts
// may resolve an original source interval; they cannot add a complete packet
// from a later finite native prefix to this window. Unbounded stream and loss
// facts remain effective until their own request-domain proof resolves them.
func (n *Netplane) requestCaptureWindowCoverage(ctx context.Context, workspace, bindingID string, after, through, knowledgeThrough int64, plan *rulePlan) (requestCoverage, error) {
	var target contracts.Binding
	if _, err := n.DB.GetInWorkspace(ctx, "binding", bindingID, workspace, &target); err != nil {
		return requestCoverage{}, err
	}
	return n.requestSourceCoverage(ctx, workspace, target, after, through, knowledgeThrough, plan, nil)
}
func (n *Netplane) requestCaptureSourceWindowCoverage(ctx context.Context, workspace, bindingID string, after, through, knowledgeThrough int64, plan *rulePlan, association []store.NetworkBindingSource, recording *recordingPrefixWindow) (requestCoverage, error) {
	result := requestCoverage{}
	gap, err := n.DB.NetworkCaptureGap(ctx, workspace, bindingID, after, knowledgeThrough)
	if err != nil || !gap {
		return result, err
	}
	var binding contracts.Binding
	if _, err := n.DB.GetInWorkspace(ctx, "binding", bindingID, workspace, &binding); err != nil {
		return result, err
	}
	if binding.BindingID != bindingID {
		return result, errors.New("NETWORK_FACT_BINDING_MISMATCH")
	}
	markGap := func(reason string) {
		result.Gap = true
		if !slices.Contains(result.GapReasons, reason) {
			result.GapReasons = append(result.GapReasons, reason)
		}
	}
	type proofSource struct{ connection, tunnel string }
	proofs := map[proofSource]bool{}
	refs := map[string]bool{}
	hostReceipts := map[string]*tcpHostReceipt{}
	hostRecords := map[string]*store.NetworkTransportEvidenceRecord{}
	hostReceipt := func(connection string) (*tcpHostReceipt, error) {
		receipt, known := hostReceipts[connection]
		if known {
			return receipt, nil
		}
		owner, err := n.transportSourceBinding(ctx, workspace, binding, connection, "")
		if err != nil {
			return nil, err
		}
		r, err := n.DB.NetworkTCPHostReceipt(ctx, workspace, owner.BindingID, connection, knowledgeThrough)
		if err != nil {
			return nil, err
		}
		if r != nil {
			if !r.MatchesBinding(workspace, owner) {
				return nil, errors.New("NETWORK_TRANSPORT_OWNER_CHANGED: request_coverage.requestCaptureSourceWindowCoverage.1")
			}
			receipt, err = n.verifyTCPHostReceipt(ctx, workspace, *r)
			if err != nil {
				return nil, err
			}
			hostRecords[connection] = r
		}
		hostReceipts[connection] = receipt
		return receipt, nil
	}
	hostCaptureTerminal := func(receipt *tcpHostReceipt) (*hostCaptureTCPTerminal, bool, error) {
		if receipt == nil {
			return nil, false, nil
		}
		captureID, hostSource, err := n.hostCaptureSourceForTransport(ctx, workspace, binding, association, receipt.TunnelID, receipt.NativeConnectionID)
		if err != nil || !hostSource {
			return nil, hostSource, err
		}
		terminal, err := n.hostCaptureTCPTerminalForBinding(ctx, workspace, binding, captureID, receipt.NativeConnectionID)
		if err != nil || terminal == nil || !terminal.hostWireMatches(receipt) {
			return nil, true, err
		}
		return terminal, true, nil
	}
	// Both the host cancellation gap and its original native journal gap
	// consume this same verified directional frontier. Cancellation never
	// becomes source EOF; the independently indexed natural native receipt
	// supplies that fact at this read's existing knowledge boundary.
	cancelledNativeDomain := func(receipt *tcpHostReceipt, observed *vpntunnel.Event) (bool, []string, error) {
		native, nativeRefs, err := n.nativeTCPRetirementForHost(ctx, workspace, binding, receipt, knowledgeThrough)
		if err != nil {
			return false, nil, err
		}
		if native == nil {
			packet, err := n.readIOSPacketTCPRetirement(ctx, workspace, binding, receipt.NativeConnectionID, receipt.OriginalDestination, knowledgeThrough)
			if err != nil || packet == nil {
				return false, nil, err
			}
			if observed != nil && !reflect.DeepEqual(*observed, *packet) {
				return false, nil, nil
			}
			// A joined HTTP parser can prove its entire request domain even
			// when the recording cancelled the response side. Join its wire
			// receipt to the original packet source before considering any
			// of its published requests outside the recording filter.
			if retired := receipt.RetiredInput; retired != nil && receipt.Connect == nil && receipt.CloseError == "" &&
				receipt.RetiredInputWireErrorsOwned && retired.DomainID == receipt.TunnelID &&
				int64(len(retired.Publications)) == receipt.DecodedRequests {
				delivered := receipt.packetNativeClientPrefixDelivered(*packet)
				if receipt.Protocol == "http" && packet.Destination.Protocol == "unclassified" {
					decoded := *packet
					decoded.Destination.Protocol = receipt.Protocol
					delivered = receipt.nativeClientPrefixDelivered(decoded)
				}
				if delivered {
					var birth contracts.Binding
					if _, err := n.DB.GetInWorkspace(ctx, "binding", receipt.BindingID, workspace, &birth); err != nil {
						return false, nil, err
					}
					return n.verifyPublishedRequestDomain(ctx, workspace, birth, receipt, receipt.DecodedRequests, plan, true)
				}
			}
			if !receipt.packetNativeClientPrefixDelivered(*packet) {
				return false, nil, nil
			}
			return n.verifyHostCaptureCancelledRequestDomain(ctx, workspace, receipt, plan)
		}
		if observed != nil && !reflect.DeepEqual(*observed, *native) {
			return false, nil, nil
		}
		var admitted int64
		if !receipt.emptyTLSRequestDomainWithNative(native) {
			// A cancelled response does not cancel the request side. HTTP/2
			// retirement can still prove every admitted request ended at a
			// frame boundary while preserving the response/protocol errors.
			if prefix := receipt.http2RequestPrefixForRecordingTerminal(); prefix != nil {
				admitted = prefix.http1Requests + prefix.AdmittedRequestStreams
			} else if prefix := receipt.http1RequestPrefixWithNative(native); prefix != nil {
				admitted = prefix.AdmittedRequests
			} else {
				return false, nil, nil
			}
		}
		var birth contracts.Binding
		if _, err := n.DB.GetInWorkspace(ctx, "binding", receipt.BindingID, workspace, &birth); err != nil {
			return false, nil, err
		}
		valid, requestRefs, err := n.verifyPublishedRequestDomain(ctx, workspace, birth, receipt, admitted, plan, true)
		return valid, append(requestRefs, nativeRefs...), err
	}
	emptyTLS := func(native vpntunnel.Event) (bool, error) {
		if !native.RetainableClientStream() || native.Relay == nil {
			return false, nil
		}
		connection := native.Destination.NativeConnectionID
		receipt, err := hostReceipt(connection)
		if err != nil || !receipt.excludes(native) {
			return false, err
		}
		for _, ref := range hostRecords[connection].EvidenceRefs {
			refs[ref] = true
		}
		return true, nil
	}
	// CONNECT's physical source and its protocol child seal together. Resolve
	// them as one typed envelope; an absent current contract stays unknown.
	connectRequestPrefix := func(receipt *tcpHostReceipt, source requestSourceGap) (handled, valid bool, err error) {
		var envelope map[string]json.RawMessage
		if json.Unmarshal(receipt.HTTPRetirement, &envelope) != nil {
			return false, false, nil
		}
		_, embedded := envelope["httpConnectRetirement"]
		if !embedded && source.ParentTunnelID == "" && source.ProtocolLayer == "" {
			return false, false, nil
		}
		terminal, hostSource, err := hostCaptureTerminal(receipt)
		if err != nil {
			return true, false, err
		}
		if !hostSource || terminal == nil {
			return true, false, nil
		}
		var owner contracts.Binding
		if _, err = n.DB.GetInWorkspace(ctx, "binding", receipt.BindingID, workspace, &owner); err != nil {
			return true, false, err
		}
		valid, requestRefs, err := n.verifyConnectProtocolRequestDomain(ctx, workspace, owner, receipt, source, receipt.connectProtocol(), plan)
		if err != nil || !valid {
			return true, false, err
		}
		for _, ref := range append(append(requestRefs, hostCaptureTCPTerminalEvidenceRefs(terminal)...), hostRecords[source.NativeConnectionID].EvidenceRefs...) {
			refs[ref] = true
		}
		return true, true, nil
	}
	httpRequests := map[string]bool{}
	httpRequestPrefix := func(connection string, source *requestSourceGap, native *vpntunnel.Event) (bool, error) {
		if !nativeCaptureConnectionIDValid(connection) {
			return false, nil
		}
		receipt, err := hostReceipt(connection)
		if err != nil || receipt == nil {
			return false, err
		}
		if source != nil && (source.Generation != binding.Revision || source.CaptureSourceID != receipt.TunnelID || source.TunnelID != receipt.TunnelID || source.Protocol != receipt.Protocol) ||
			native != nil && !receipt.nativeClientPrefixDelivered(*native) {
			return false, nil
		}
		terminal, hostSource, err := hostCaptureTerminal(receipt)
		if err != nil {
			return false, err
		}
		if hostSource && terminal == nil {
			return false, nil
		}
		if receipt.Cancelled && !hostSource {
			valid, requestRefs, err := cancelledNativeDomain(receipt, native)
			if err != nil {
				return false, err
			}
			if valid {
				for _, ref := range append(requestRefs, hostRecords[connection].EvidenceRefs...) {
					refs[ref] = true
				}
			}
			return valid, nil
		}
		if valid, known := httpRequests[connection]; known {
			return valid, nil
		}
		// Pure H1/H2 and explicit H1-to-H2 handoff receipts prove their
		// respective byte domains; Flow counts cannot replace framing proof.
		var admitted int64
		if prefix := receipt.http2RequestPrefix(); prefix != nil {
			admitted = prefix.http1Requests + prefix.AdmittedRequestStreams
		} else if prefix := receipt.http1RequestPrefix(); prefix != nil {
			admitted = prefix.AdmittedRequests
		} else {
			httpRequests[connection] = false
			return false, nil
		}
		var receiptBinding contracts.Binding
		if _, err = n.DB.GetInWorkspace(ctx, "binding", receipt.BindingID, workspace, &receiptBinding); err != nil {
			return false, err
		}
		valid, requestRefs, err := n.verifyPublishedRequestDomain(ctx, workspace, receiptBinding, receipt, admitted, plan, false)
		if err != nil {
			return false, err
		}
		httpRequests[connection] = valid
		if valid {
			for _, ref := range append(requestRefs, hostRecords[connection].EvidenceRefs...) {
				refs[ref] = true
			}
			for _, ref := range hostCaptureTCPTerminalEvidenceRefs(terminal) {
				refs[ref] = true
			}
		}
		return valid, nil
	}
	// An old relay error can be published separately from its host tunnel's
	// closure. If both sides had already joined before this recording began,
	// the error remains relevant to earlier windows but cannot extend into
	// this one. Match the entire client byte frontier, not the peer address.
	nativeStreamRetiredBeforeWindow := func(sequence int64, native vpntunnel.Event) (bool, error) {
		if sequence > after || !native.RetainableClientStream() || native.Relay == nil ||
			native.Relay.CarrierToDevice.Direction != "carrier_to_device" {
			return false, nil
		}
		record, err := n.DB.NetworkTCPHostReceipt(ctx, workspace, bindingID, native.Destination.NativeConnectionID, after)
		if err != nil || record == nil {
			return false, err
		}
		if !record.MatchesBinding(workspace, binding) {
			return false, errors.New("NETWORK_NATIVE_TCP_WINDOW_OWNER_CHANGED")
		}
		receipt, err := n.verifyTCPHostReceipt(ctx, workspace, *record)
		if err != nil {
			return false, err
		}
		if !receipt.nativeClientPrefixDelivered(native) || receipt.CloseError != "" ||
			!receipt.RetiredInputWireErrorsOwned || !verifyRetiredProtocolInput(receipt.RetiredInput, receipt.TunnelID) ||
			receipt.RetiredInput.DomainID != receipt.TunnelID ||
			receipt.RetiredInput.Wire != (inputCheckpointPrefix{Bytes: receipt.Wire.ReadBytes, SHA256: receipt.Wire.ReadSHA256}) {
			return false, nil
		}
		for _, ref := range record.EvidenceRefs {
			refs[ref] = true
		}
		return true, nil
	}
	var nativePrefixes map[string][]string
	proof := func(connection, tunnel string) (bool, error) {
		if !nativeCaptureConnectionIDValid(connection) {
			return false, nil
		}
		key := proofSource{connection, tunnel}
		if excluded, ok := proofs[key]; ok {
			return excluded, nil
		}
		owner, err := n.transportSourceBinding(ctx, workspace, binding, connection, tunnel)
		if err != nil {
			return false, err
		}
		r, err := n.DB.NetworkTransportInitialChunk(ctx, workspace, owner.BindingID, connection, knowledgeThrough)
		if err != nil {
			return false, err
		}
		if r != nil {
			if !r.MatchesBinding(workspace, owner) {
				return false, errors.New("NETWORK_TRANSPORT_OWNER_CHANGED: request_coverage.requestCaptureSourceWindowCoverage.2")
			}
			valid, err := n.verifyRequestDomainExclusion(ctx, workspace, *r)
			if err != nil {
				return false, err
			}
			if valid {
				if tunnel != "" && r.TunnelID != tunnel {
					return false, nil
				}
				for _, ref := range r.EvidenceRefs {
					refs[ref] = true
				}
				proofs[key] = true
				return true, nil
			}
		}
		if tunnel != "" {
			// Native bytes identify the App stream, not its host tunnel. Keep
			// the same exact host admission relation required by host chunks.
			rows, err := n.DB.NetworkBindingSources(ctx, workspace, bindingID)
			if err != nil {
				return false, err
			}
			matched := false
			for _, row := range rows {
				if row.NativeConnectionID != connection || row.TunnelID != tunnel {
					continue
				}
				if row.SessionID != binding.SessionID || row.DeviceID != binding.DeviceID || row.RulesGeneration != binding.Revision ||
					row.OwnerScope != binding.OwnerScope || row.OwnerID != binding.OwnerID || row.AttemptID != binding.AttemptID ||
					row.SourceBindingID != owner.BindingID || row.SourceRulesGeneration != owner.Revision {
					return false, errors.New("NETWORK_TRANSPORT_OWNER_CHANGED: request_coverage.requestCaptureSourceWindowCoverage.6")
				}
				matched = true
			}
			if !matched {
				return false, nil
			}
		}
		// A host gap can precede its native prefix evidence in journal order.
		// Resolve the same bounded source facts before deciding
		// that an unread host stream leaves its request domain unknown.
		if nativePrefixes == nil {
			nativePrefixes, err = n.nativeRequestDomainPrefixExclusions(ctx, workspace, binding, after, knowledgeThrough, association)
			if err != nil {
				return false, err
			}
		}
		for _, ref := range nativePrefixes[connection] {
			refs[ref] = true
		}
		excluded := len(nativePrefixes[connection]) != 0
		proofs[key] = excluded
		return excluded, nil
	}
	var cursor int64
	initialTLS := map[string]requestSourceGap{}
	packetRetiredBeforeWindow := map[string]vpntunnel.Event{}
	for {
		page, err := n.DB.NetworkCaptureGapPage(ctx, workspace, bindingID, after, knowledgeThrough, cursor)
		if err != nil {
			return result, err
		}
		for _, event := range page {
			cursor = event.Sequence
			var source requestSourceGap
			if err := contracts.DecodeJSON(event.Body, &source); err != nil {
				return result, err
			}
			if association != nil && !sourceGapAssociated(source, association) {
				continue
			}
			if source.SessionID != binding.SessionID || source.BindingID != bindingID || source.DeviceID != binding.DeviceID {
				markGap("source_owner_mismatch")
				return result, nil
			}
			if event.Sequence > through && source.Generation == binding.Revision {
				// Keep knowledgeThrough for delayed evidence from older sources.
				// Only the canonical admission of this exact host source can prove
				// that a late gap belongs wholly after the closed journal window.
				admittedAfter, err := n.DB.NetworkTunnelSourceAdmittedAfter(ctx, workspace, bindingID, through, event.Sequence, store.NetworkTunnelSourceAdmission{
					CaptureSourceID: source.CaptureSourceID, TunnelID: source.TunnelID, NativeConnectionID: source.NativeConnectionID,
					SessionID: source.SessionID, DeviceID: source.DeviceID, Generation: source.Generation,
				})
				if err != nil {
					return result, err
				}
				if admittedAfter {
					continue
				}
			}
			handled, valid, recordingRefs, err := n.recordingSourceRequestCoverage(ctx, workspace, binding, source, after, through, plan, recording)
			if err != nil {
				return result, err
			}
			if handled {
				if !valid {
					markGap("recording_source_coverage")
					return result, nil
				}
				for _, ref := range recordingRefs {
					refs[ref] = true
				}
				continue
			}
			switch source.Reason {
			case "http_tunnel_drain_failed":
				if source.Generation != binding.Revision || source.CaptureSourceID == "" || source.TunnelID != source.CaptureSourceID || source.NativeConnectionID != "" {
					markGap("http_tunnel_drain_source")
					return result, nil
				}
				record, err := n.DB.NetworkTCPHostTunnelReceipt(ctx, workspace, bindingID, source.TunnelID, knowledgeThrough)
				if err != nil {
					return result, err
				}
				if record == nil {
					markGap("http_tunnel_drain_receipt")
					return result, nil
				}
				if !record.MatchesBinding(workspace, binding) {
					return result, errors.New("NETWORK_TRANSPORT_OWNER_CHANGED: request_coverage.requestCaptureSourceWindowCoverage.3")
				}
				receipt, err := n.verifyTCPHostReceipt(ctx, workspace, *record)
				if err != nil {
					return result, err
				}
				if receipt.Connect == nil || receipt.Protocol != source.Protocol || receipt.Connect.Authority != source.ConnectAuthority {
					markGap("http_tunnel_drain_protocol")
					return result, nil
				}
				// Both standard CONNECT handlers publish the URL after replacing its
				// authority with the outer CONNECT authority. An opaque HTTP/1 target
				// publishes no URL host; the recording matcher does not use the inner
				// Host header for host matching. Keep the gap for same-host and
				// unfiltered queries, including queries using only a path.
				if receipt.Connect.Producer == "go_http_connect_requests_v1" || receipt.Connect.Producer == "go_http_connect_http2_requests_v2" {
					authority := receipt.Connect.Authority
					endpoint, parseErr := url.Parse("https://" + authority)
					if parseErr == nil && endpoint.Host == authority && requestPlanExcludesHost(plan, endpoint.Hostname()) {
						for _, ref := range record.EvidenceRefs {
							refs[ref] = true
						}
						continue
					}
				}
				valid, requestRefs, err := n.verifyConnectRequestDomain(ctx, workspace, binding, receipt, plan)
				if err != nil {
					return result, err
				}
				if !valid {
					markGap("http_tunnel_drain_connect_coverage")
					return result, nil
				}
				for _, ref := range append(requestRefs, record.EvidenceRefs...) {
					refs[ref] = true
				}
			case "transparent_tunnel_cancelled":
				// A failed handshake never starts this host tunnel's HTTP reader.
				// Its later cancellation cannot add a request. The host ClientHello
				// EOF joins only with the same iOS native connection's exact,
				// naturally completed retirement; publication order alone is not
				// a byte-stream proof.
				prior, found := initialTLS[source.NativeConnectionID]
				if !found {
					prior, found, err = n.originalTLSFailure(ctx, workspace, binding, source.NativeConnectionID, knowledgeThrough)
					if err != nil {
						return result, err
					}
					if found {
						initialTLS[source.NativeConnectionID] = prior
					}
				}
				if found &&
					prior.TunnelID == source.TunnelID && source.CaptureSourceID == source.TunnelID &&
					source.Generation == binding.Revision && source.Protocol == "tls" &&
					prior.OriginalDestination == source.OriginalDestination &&
					source.ParentTunnelID == "" && source.ProtocolLayer == "" {
					retirement, valid, err := n.nativeInitialTLSClientHelloRetirement(ctx, workspace, binding, prior, knowledgeThrough)
					if err != nil {
						return result, err
					}
					if valid && retirement != nil {
						refs[prior.TLSPreapplicationEvidenceRef] = true
						continue
					}
					markGap("transparent_canceled_initial_tls")
					return result, nil
				}
				receipt, err := hostReceipt(source.NativeConnectionID)
				if err != nil {
					return result, err
				}
				if receipt == nil || source.Generation != binding.Revision {
					markGap("transparent_canceled_receipt")
					return result, nil
				}
				handled, valid, err := connectRequestPrefix(receipt, source)
				if err != nil {
					return result, err
				}
				if handled {
					if !valid {
						markGap("transparent_canceled_connect_prefix")
						return result, nil
					}
					continue
				}
				if source.CaptureSourceID != receipt.TunnelID || source.TunnelID != receipt.TunnelID || source.Protocol != receipt.Protocol {
					markGap("transparent_canceled_protocol")
					return result, nil
				}
				terminal, hostSource, err := hostCaptureTerminal(receipt)
				if err != nil {
					return result, err
				}
				if hostSource {
					valid, requestRefs, err := n.verifyHostCaptureCancelledRequestDomain(ctx, workspace, receipt, plan)
					if err != nil {
						return result, err
					}
					if !valid {
						markGap("host_capture_canceled_domain")
						return result, nil
					}
					refsToAdd := append([]string{}, requestRefs...)
					if terminal != nil {
						refsToAdd = append(refsToAdd, hostCaptureTCPTerminalEvidenceRefs(terminal)...)
					}
					refsToAdd = append(refsToAdd, hostRecords[source.NativeConnectionID].EvidenceRefs...)
					for _, ref := range refsToAdd {
						refs[ref] = true
					}
					continue
				}
				valid, requestRefs, err := cancelledNativeDomain(receipt, nil)
				if err != nil {
					return result, err
				}
				if !valid {
					markGap("native_canceled_domain")
					return result, nil
				}
				for _, ref := range append(requestRefs, hostRecords[source.NativeConnectionID].EvidenceRefs...) {
					refs[ref] = true
				}
			case "http_tunnel_tls_handshake_failed", "transparent_http_capture_incomplete":
				if source.Reason == "transparent_http_capture_incomplete" {
					receipt, err := hostReceipt(source.NativeConnectionID)
					if err != nil {
						return result, err
					}
					if receipt != nil {
						handled, valid, err := connectRequestPrefix(receipt, source)
						if err != nil {
							return result, err
						}
						if handled {
							if !valid {
								markGap("incomplete_connect_domain")
								return result, nil
							}
							continue
						}
					}
					valid, err := httpRequestPrefix(source.NativeConnectionID, &source, nil)
					if err != nil {
						return result, err
					}
					if valid {
						continue
					}
				}
				if source.Generation != binding.Revision || !source.TLSPreapplication.matches(source) ||
					source.Reason == "transparent_http_capture_incomplete" && (source.Protocol != "tls" || source.TunnelID != source.CaptureSourceID) {
					markGap("tls_preapplication_owner")
					return result, nil
				}
				valid, err := n.verifyTLSPreapplicationGap(ctx, workspace, source)
				if err != nil {
					return result, err
				}
				if !valid {
					markGap("tls_preapplication")
					return result, nil
				}
				refs[source.TLSPreapplicationEvidenceRef] = true
				if source.Reason == "transparent_http_capture_incomplete" && source.TLSPreapplication.InitialEOF != nil &&
					source.ParentTunnelID == "" && source.ProtocolLayer == "" && nativeCaptureConnectionIDValid(source.NativeConnectionID) {
					if prior, exists := initialTLS[source.NativeConnectionID]; exists && prior.TunnelID != source.TunnelID {
						markGap("initial_tls_tunnel_conflict")
						return result, nil
					}
					initialTLS[source.NativeConnectionID] = source
				}
			case "transparent_opaque_undecoded":
				excluded, err := proof(source.NativeConnectionID, source.TunnelID)
				if err != nil {
					return result, err
				}
				if !excluded || source.Generation != binding.Revision || source.TunnelID == "" || source.CaptureSourceID != source.TunnelID {
					markGap("opaque_undecoded")
					return result, nil
				}
			case "harmony_transport_undecoded", "ios_packet_transport_undecoded":
				if source.CaptureID == "" || source.CaptureSourceID != source.CaptureID || source.Transport == nil {
					markGap("native_transport_owner")
					return result, nil
				}
				var owner contracts.NativeNetworkCaptureOwner
				var carrierID, sourceBindingID, runID, attemptID string
				if source.Reason == "harmony_transport_undecoded" {
					if n.HarmonyCapture == nil {
						markGap("harmony_capture_unavailable")
						return result, nil
					}
					r, _, err := n.HarmonyCapture.record(ctx, workspace, source.CaptureID)
					if err != nil {
						return result, err
					}
					owner, carrierID, sourceBindingID, runID, attemptID = r.Plan.Owner, r.CarrierID, r.BindingID, r.RunID, r.AttemptID
				} else {
					if n.IOSPacketCapture == nil {
						markGap("ios_capture_unavailable")
						return result, nil
					}
					r, _, err := n.IOSPacketCapture.record(ctx, workspace, source.CaptureID)
					if err != nil {
						return result, err
					}
					owner, carrierID, sourceBindingID, runID, attemptID = r.Plan.Owner, r.CarrierID, r.BindingID, r.RunID, r.AttemptID
					if r.runScoped() {
						window, _, err := n.iosPacketWindow(ctx, binding)
						if err != nil {
							return result, err
						}
						if window.CaptureID != r.Plan.Owner.CaptureID || window.CarrierID != r.CarrierID {
							return result, errors.New("IOS_PACKET_CAPTURE_WINDOW_OWNER_CHANGED")
						}
						sourceBindingID, attemptID = window.BindingID, window.AttemptID
					}
				}
				if owner.NetworkSessionID != binding.SessionID || owner.DeviceID != binding.DeviceID || owner.Generation != source.Generation || carrierID != source.CarrierID ||
					binding.OwnerScope == "run" && (sourceBindingID != bindingID || runID != binding.OwnerID || attemptID != binding.AttemptID) ||
					binding.OwnerScope == "manual" && attemptID != "" {
					return result, errors.New("NETWORK_TRANSPORT_OWNER_CHANGED: request_coverage.requestCaptureSourceWindowCoverage.4")
				}
				valid, _, err := n.verifyNativePreapplicationGap(ctx, workspace, binding, source)
				if err != nil {
					return result, err
				}
				if !valid {
					markGap("native_preapplication")
					return result, nil
				}
				if source.Reason == "ios_packet_transport_undecoded" && event.Sequence <= after {
					native := *source.Transport
					connection := native.Destination.NativeConnectionID
					switch native.Kind {
					case "tcp_retired":
						record, err := n.iosPacketHostRetiredBeforeWindow(ctx, workspace, binding, native, after)
						if err != nil {
							return result, err
						}
						if record != nil {
							packetRetiredBeforeWindow[connection] = native
							refs[source.NativePreapplicationEvidenceRef] = true
							for _, ref := range record.EvidenceRefs {
								refs[ref] = true
							}
							continue
						}
					case "tcp_failed":
						// The producer may report the joined relay error again
						// after publishing its terminal event. A failure alone
						// cannot stand in for that original terminal evidence.
						if retired, ok := packetRetiredBeforeWindow[connection]; ok &&
							reflect.DeepEqual(retired.Destination, native.Destination) &&
							reflect.DeepEqual(retired.ClientStream, native.ClientStream) &&
							reflect.DeepEqual(retired.Relay, native.Relay) {
							refs[source.NativePreapplicationEvidenceRef] = true
							continue
						}
					}
				}
				if source.Reason == "ios_packet_transport_undecoded" && sourceBindingID == bindingID &&
					source.Transport.RetainableClientStream() && source.Transport.Relay != nil {
					connection := source.Transport.Destination.NativeConnectionID
					receipt, err := hostReceipt(connection)
					if err != nil {
						return result, err
					}
					if receipt != nil && receipt.packetNativeClientPrefixDelivered(*source.Transport) {
						valid, requestRefs, err := n.verifyHostCaptureCancelledRequestDomain(ctx, workspace, receipt, plan)
						if err != nil {
							return result, err
						}
						if valid {
							refs[source.NativePreapplicationEvidenceRef] = true
							for _, ref := range append(requestRefs, hostRecords[connection].EvidenceRefs...) {
								refs[ref] = true
							}
							continue
						}
					}
					prior, found := initialTLS[connection]
					if !found {
						prior, found, err = n.originalTLSFailure(ctx, workspace, binding, connection, knowledgeThrough)
						if err != nil {
							return result, err
						}
						if found {
							initialTLS[connection] = prior
						}
					}
					if found && initialTLSClientHelloRetired(prior, *source.Transport) {
						refs[prior.TLSPreapplicationEvidenceRef] = true
						refs[source.NativePreapplicationEvidenceRef] = true
						continue
					}
				}
				if !(nativeOutsideHTTPRequestDomain(*source.Transport) || nativePacketOutsideWindow(*source.Transport, event.Sequence, after, through)) {
					markGap("native_transport_undecoded")
					return result, nil
				}
				refs[source.NativePreapplicationEvidenceRef] = true
			case "android_native_transport_undecoded", "android_native_tcp_retirement_unconfirmed":
				if n.AndroidCapture == nil || source.CaptureID == "" || source.CaptureSourceID != source.CaptureID || len(source.NativeEventGaps) == 0 {
					markGap("android_capture_unavailable")
					return result, nil
				}
				capture, _, err := n.AndroidCapture.record(ctx, workspace, source.CaptureID)
				if err != nil {
					return result, err
				}
				c, o := capture.Capture, capture.Ownership
				if c.BindingID != bindingID || c.SessionID != binding.SessionID || c.Owner.DeviceID != binding.DeviceID || c.Owner.Generation != source.Generation ||
					binding.OwnerScope == "run" && (o.Kind != "attempt" || o.RunID != binding.OwnerID || o.AttemptID != binding.AttemptID) ||
					binding.OwnerScope == "manual" && o.Kind != "manual" {
					return result, errors.New("NETWORK_TRANSPORT_OWNER_CHANGED: request_coverage.requestCaptureSourceWindowCoverage.5")
				}
				if retirement := source.NativeSourceRetirement; retirement != nil {
					// Validate the immutable receipt against this exact capture owner. The
					// receipt is not permission to infer an empty UDP queue or natural EOF.
					raw := retirement.NativeResult
					expectedProof := "android-vpn-retired:" + c.CaptureID + ":" + captureHash([]any{retirement.Owner, retirement.PlanHash, raw, retirement.EventAfter})
					if !source.CaptureSourceRetired || source.ProofRef != expectedProof ||
						retirement.Owner != c.Owner || !reflect.DeepEqual(retirement.Ownership, capture.Ownership) ||
						retirement.PlanHash != capture.Plan.PlanHash || retirement.StopIntent.RequestID == "" ||
						retirement.StopIntent != c.StopIntent || retirement.EventAfter != raw.EventHighWatermark ||
						contracts.Validate("NativeNetworkCaptureResult", raw) != nil ||
						!reflect.DeepEqual(raw, c.NativeResult) || raw.State != "closed" || !raw.TunClosed || !raw.ProducersRetired ||
						raw.Operation.RequestID != retirement.StopIntent.RequestID || raw.Operation.Kind != "stop" || raw.Operation.State != "completed" {
						return result, errors.New("NETWORK_NATIVE_PREAPPLICATION_REFERENCE_INVALID")
					}
				}
				_, nativeProofs, err := n.verifyNativePreapplicationGap(ctx, workspace, binding, source)
				if err != nil {
					return result, err
				}
				for _, fact := range source.NativeEventGaps {
					if fact.Kind != "tcp_observed" && fact.Kind != "tcp_retired" && fact.Kind != "tcp_failed" && fact.Kind != "tun_packet" && fact.Kind != "udp_failed" {
						markGap("android_native_event_kind")
						return result, nil
					}
					var raw contracts.NativeNetworkCaptureEvent
					if _, err := n.DB.GetInWorkspace(ctx, "android_capture_event", source.CaptureID+":"+fact.Sequence, workspace, &raw); err != nil {
						return result, err
					}
					var native vpntunnel.Event
					if raw.Sequence != fact.Sequence || raw.Sha256 != fact.Sha256 || digest.Hash([]byte(raw.EventJson)) != fact.Sha256 ||
						contracts.DecodeJSON([]byte(raw.EventJson), &native) != nil || native.Kind != fact.Kind || native.Destination.NativeConnectionID != fact.NativeConnectionID || captureNativeGap(raw.EventJson) != fact.Reason {
						return result, errors.New("NETWORK_TRANSPORT_REFERENCE_INVALID")
					}
					// Only the immutable complete packet is bounded by this host
					// publication. IO/journal loss and stream facts remain source
					// intervals until their existing closure proof establishes more.
					if original, ok := nativeProofs[fact.Sequence]; ok && original == raw &&
						(nativeOutsideHTTPRequestDomain(native) || nativePacketOutsideWindow(native, event.Sequence, after, through)) {
						refs[source.NativePreapplicationEvidenceRef] = true
						continue
					}
					if original, ok := nativeProofs[fact.Sequence]; ok && original == raw {
						// A fully retired pre-payload carrier cannot extend
						// its earlier connection failure into this window.
						if nativeUDPRelayControlOutsideRequestDomain(native) ||
							event.Sequence <= after && native.CarrierClosedBeforePayload() {
							refs[source.NativePreapplicationEvidenceRef] = true
							continue
						}
						excluded, err := nativeStreamRetiredBeforeWindow(event.Sequence, native)
						if err != nil {
							return result, err
						}
						if excluded {
							refs[source.NativePreapplicationEvidenceRef] = true
							continue
						}
						excluded, err = emptyTLS(native)
						if err != nil {
							return result, err
						}
						if excluded {
							refs[source.NativePreapplicationEvidenceRef] = true
							continue
						}
						excluded, err = httpRequestPrefix(fact.NativeConnectionID, nil, &native)
						if err != nil {
							return result, err
						}
						if excluded {
							refs[source.NativePreapplicationEvidenceRef] = true
							continue
						}
					}
					if native.Kind == "udp_failed" {
						// Missing current producer/progress proof, payload loss and
						// non-control failures keep their original source gap.
						markGap("android_udp_failed")
						return result, nil
					}
					if native.Kind == "tcp_retired" {
						// A connection fact cannot cancel capture-wide IO/journal loss.
						if native.Relay == nil || native.Relay.RetirementReason != "none" && native.Relay.RetirementReason != "external_stop" && native.Relay.RetirementReason != "parent_cancelled" {
							markGap("android_tcp_retirement")
							return result, nil
						}
					}
					excluded, err := proof(fact.NativeConnectionID, "")
					if err != nil {
						return result, err
					}
					if !excluded {
						markGap("android_native_stream_unproven")
						return result, nil
					}
				}
			default:
				markGap("unknown_gap_reason:" + source.Reason)
				return result, nil
			}
		}
		if len(page) < 100 {
			break
		}
	}
	for ref := range refs {
		result.EvidenceRefs = append(result.EvidenceRefs, ref)
	}
	sort.Strings(result.EvidenceRefs)
	return result, nil
}

// Native inspection owns the original TCP offset-zero bytes even when an
// upstream dial fails before the host reads them. Reuse the request grammar's
// exclusion proof; neither a prefix nor a local-close EOF proves transport
// completeness. All candidates share the caller's birth binding and snapshot.
func (n *Netplane) nativeRequestDomainPrefixExclusions(ctx context.Context, workspace string, binding contracts.Binding, after, knowledgeThrough int64, association []store.NetworkBindingSource) (map[string][]string, error) {
	result := map[string][]string{}
	if n.AndroidCapture == nil {
		return result, nil
	}
	var cursor int64
	for {
		page, err := n.DB.NetworkCaptureGapPage(ctx, workspace, binding.BindingID, after, knowledgeThrough, cursor)
		if err != nil {
			return nil, err
		}
		for _, event := range page {
			cursor = event.Sequence
			var source requestSourceGap
			if err := contracts.DecodeJSON(event.Body, &source); err != nil {
				return nil, err
			}
			if association != nil && !sourceGapAssociated(source, association) ||
				source.Reason != "android_native_transport_undecoded" && source.Reason != "android_native_tcp_retirement_unconfirmed" ||
				source.SessionID != binding.SessionID || source.BindingID != binding.BindingID || source.DeviceID != binding.DeviceID ||
				source.CaptureID == "" || source.CaptureSourceID != source.CaptureID || len(source.NativeEventGaps) == 0 {
				continue
			}
			capture, _, err := n.AndroidCapture.record(ctx, workspace, source.CaptureID)
			if err != nil {
				return nil, err
			}
			c, o := capture.Capture, capture.Ownership
			if c.BindingID != binding.BindingID || c.SessionID != binding.SessionID || c.Owner.DeviceID != binding.DeviceID || c.Owner.Generation != source.Generation ||
				binding.OwnerScope == "run" && (o.Kind != "attempt" || o.RunID != binding.OwnerID || o.AttemptID != binding.AttemptID) ||
				binding.OwnerScope == "manual" && o.Kind != "manual" {
				return nil, errors.New("NETWORK_TRANSPORT_OWNER_CHANGED: request_coverage.nativeRequestDomainPrefixExclusions.1")
			}
			valid, originals, err := n.verifyNativePreapplicationGap(ctx, workspace, binding, source)
			if err != nil {
				return nil, err
			}
			if !valid {
				continue
			}
			for _, fact := range source.NativeEventGaps {
				if fact.Kind != "tcp_observed" && fact.Kind != "tcp_retired" && fact.Kind != "tcp_failed" {
					continue
				}
				original, ok := originals[fact.Sequence]
				if !ok {
					continue
				}
				var raw contracts.NativeNetworkCaptureEvent
				if _, err := n.DB.GetInWorkspace(ctx, "android_capture_event", source.CaptureID+":"+fact.Sequence, workspace, &raw); err != nil {
					return nil, err
				}
				var native vpntunnel.Event
				if raw != original || raw.Sequence != fact.Sequence || raw.Sha256 != fact.Sha256 || digest.Hash([]byte(raw.EventJson)) != fact.Sha256 ||
					contracts.DecodeJSON([]byte(raw.EventJson), &native) != nil || native.Kind != fact.Kind || native.Destination.NativeConnectionID != fact.NativeConnectionID || captureNativeGap(raw.EventJson) != fact.Reason {
					return nil, errors.New("NETWORK_TRANSPORT_REFERENCE_INVALID")
				}
				if native.RetainableClientStream() && requestDomainExclusionForLayerPrefix(native.ClientStream.Prefix, transportLayerTCP) != nil {
					result[fact.NativeConnectionID] = append(result[fact.NativeConnectionID], source.NativePreapplicationEvidenceRef)
				}
			}
		}
		if len(page) < 100 {
			return result, nil
		}
	}
}

func (n *Netplane) verifyHostCaptureCancelledRequestDomain(ctx context.Context, workspace string, receipt *tcpHostReceipt, plan *rulePlan) (bool, []string, error) {
	var admitted int64
	if receipt.tlsHostTerminalHasNoRequests() {
		// Zero publication is a consistency check after the independent empty
		// application proof, never a substitute for that positive byte/EOF proof.
		admitted = 0
	} else if prefix := receipt.http2RequestPrefixForRecordingTerminal(); prefix != nil {
		admitted = prefix.http1Requests + prefix.AdmittedRequestStreams
	} else if prefix := receipt.http2RequestPrefixForHostTerminal(); prefix != nil {
		admitted = prefix.http1Requests + prefix.AdmittedRequestStreams
	} else if prefix := receipt.http1RequestPrefixForHostTerminal(); prefix != nil {
		admitted = prefix.AdmittedRequests
	} else {
		return false, nil, nil
	}
	var receiptBinding contracts.Binding
	if _, err := n.DB.GetInWorkspace(ctx, "binding", receipt.BindingID, workspace, &receiptBinding); err != nil {
		return false, nil, err
	}
	return n.verifyPublishedRequestDomain(ctx, workspace, receiptBinding, receipt, admitted, plan, true)
}

// The existing attempt finalizer hands these immutable producer facts to its
// report manifest, including observations that did not create a recording.
func (n *Netplane) preapplicationGapEvidenceRefs(ctx context.Context, workspace string, binding contracts.Binding) ([]string, error) {
	sequence, err := n.DB.Seq(ctx)
	if err != nil {
		return nil, err
	}
	through, err := strconv.ParseInt(sequence, 10, 64)
	if err != nil {
		return nil, err
	}
	refs := []string{}
	var cursor int64
	for {
		page, err := n.DB.NetworkCaptureGapPage(ctx, workspace, binding.BindingID, 0, through, cursor)
		if err != nil {
			return refs, err
		}
		for _, event := range page {
			cursor = event.Sequence
			var source requestSourceGap
			if err := contracts.DecodeJSON(event.Body, &source); err != nil {
				return refs, err
			}
			if source.TLSPreapplicationEvidenceRef == "" && source.NativePreapplicationEvidenceRef == "" {
				continue
			}
			if source.SessionID != binding.SessionID || source.BindingID != binding.BindingID || source.DeviceID != binding.DeviceID {
				return refs, errors.New("NETWORK_TRANSPORT_OWNER_CHANGED: request_coverage.preapplicationGapEvidenceRefs.1")
			}
			if source.TLSPreapplicationEvidenceRef != "" {
				if source.Generation != binding.Revision || !source.TLSPreapplication.matches(source) {
					return refs, errors.New("NETWORK_TLS_PREAPPLICATION_REFERENCE_INVALID")
				}
				valid, err := n.verifyTLSPreapplicationGap(ctx, workspace, source)
				if err != nil {
					return refs, err
				}
				if valid {
					refs = append(refs, source.TLSPreapplicationEvidenceRef)
				}
			}
			if source.NativePreapplicationEvidenceRef != "" {
				valid, _, err := n.verifyNativePreapplicationGap(ctx, workspace, binding, source)
				if err != nil {
					return refs, err
				}
				if valid {
					refs = append(refs, source.NativePreapplicationEvidenceRef)
				}
			}
		}
		if len(page) < 100 {
			return refs, nil
		}
	}
}

// Only time relevance is decided here. Both ends had finished before this
// window and agree on the bytes they handled. A reset can still leave a gap
// in a window that overlaps the connection.
func (n *Netplane) iosPacketHostRetiredBeforeWindow(ctx context.Context, workspace string, binding contracts.Binding, native vpntunnel.Event, after int64) (*store.NetworkTransportEvidenceRecord, error) {
	if native.Destination.Protocol != "unclassified" || !native.RetainableClientStream() || native.Relay == nil ||
		native.Relay.CarrierToDevice.Direction != "carrier_to_device" || !native.Relay.CarrierToDevice.CopyCompletionBeforeRetirement {
		return nil, nil
	}
	record, err := n.DB.NetworkTCPHostReceipt(ctx, workspace, binding.BindingID, native.Destination.NativeConnectionID, after)
	if err != nil || record == nil {
		return nil, err
	}
	if !record.MatchesBinding(workspace, binding) {
		return nil, errors.New("NETWORK_NATIVE_TCP_WINDOW_OWNER_CHANGED")
	}
	receipt, err := n.verifyTCPHostReceipt(ctx, workspace, *record)
	if err != nil {
		return nil, err
	}
	if receipt.CloseError != "" || receipt.Connect != nil || (receipt.Protocol != "http" && receipt.Protocol != "tls") {
		return nil, nil
	}
	// The iOS gateway leaves protocol classification to the host. At this
	// temporal boundary even a partial TLS handshake can have retired.
	native.Destination.Protocol = receipt.Protocol
	if !receipt.nativeClientPrefixDelivered(native) {
		return nil, nil
	}
	return record, nil
}

func (n *Netplane) verifyNativePreapplicationGap(ctx context.Context, workspace string, binding contracts.Binding, source requestSourceGap) (bool, map[string]contracts.NativeNetworkCaptureEvent, error) {
	if source.NativePreapplicationEvidenceRef == "" || source.NativePreapplicationSha256 == "" {
		return false, nil, nil
	}
	body, item, release, err := n.Evidence.ReadOwned(ctx, source.NativePreapplicationEvidenceRef, workspace)
	if err != nil {
		return false, nil, err
	}
	defer release()
	var original nativePreapplicationEvidence
	var gap requestSourceGap
	if item.Kind != "network_native_preapplication_gap" || item.Hash != source.NativePreapplicationSha256 || digest.Hash(body) != item.Hash ||
		source.BindingRevision != binding.Revision || contracts.DecodeJSON(body, &original) != nil || contracts.DecodeJSON(original.Gap, &gap) != nil {
		return false, nil, errors.New("NETWORK_NATIVE_PREAPPLICATION_REFERENCE_INVALID")
	}
	gap.NativePreapplicationEvidenceRef, gap.NativePreapplicationSha256 = source.NativePreapplicationEvidenceRef, source.NativePreapplicationSha256
	if !reflect.DeepEqual(gap, source) {
		return false, nil, errors.New("NETWORK_NATIVE_PREAPPLICATION_REFERENCE_INVALID")
	}
	events := map[string]contracts.NativeNetworkCaptureEvent{}
	for _, raw := range original.NativeEvents {
		var event vpntunnel.Event
		if _, duplicate := events[raw.Sequence]; duplicate || raw.Sequence == "" || raw.Sha256 != digest.Hash([]byte(raw.EventJson)) ||
			contracts.DecodeJSON([]byte(raw.EventJson), &event) != nil || !nativePreapplicationRetainable(event) {
			return false, nil, errors.New("NETWORK_NATIVE_PREAPPLICATION_REFERENCE_INVALID")
		}
		events[raw.Sequence] = raw
	}
	if len(events) == 0 && (source.Transport == nil || !nativePreapplicationRetainable(*source.Transport)) {
		return false, nil, errors.New("NETWORK_NATIVE_PREAPPLICATION_REFERENCE_INVALID")
	}
	return true, events, nil
}

func (n *Netplane) verifyTLSPreapplicationGap(ctx context.Context, workspace string, source requestSourceGap) (bool, error) {
	if source.TLSPreapplicationEvidenceRef == "" || source.TLSPreapplicationSha256 == "" {
		return false, nil
	}
	body, item, release, err := n.Evidence.ReadOwned(ctx, source.TLSPreapplicationEvidenceRef, workspace)
	if err != nil {
		return false, err
	}
	defer release()
	var original requestSourceGap
	if item.Kind != "network_tls_preapplication_gap" || item.Hash != source.TLSPreapplicationSha256 || digest.Hash(body) != item.Hash ||
		contracts.DecodeJSON(body, &original) != nil || original.Reason != source.Reason || original.CaptureSourceID != source.CaptureSourceID ||
		original.CaptureID != source.CaptureID || original.TunnelID != source.TunnelID || original.NativeConnectionID != source.NativeConnectionID ||
		original.SessionID != source.SessionID || original.BindingID != source.BindingID || original.DeviceID != source.DeviceID ||
		original.OriginalDestination != source.OriginalDestination ||
		original.Generation != source.Generation || original.Protocol != source.Protocol || len(original.NativeEventGaps) != 0 || len(source.NativeEventGaps) != 0 ||
		original.TLSPreapplication == nil || !reflect.DeepEqual(original.TLSPreapplication, source.TLSPreapplication) || !original.TLSPreapplication.matches(original) {
		return false, errors.New("NETWORK_TLS_PREAPPLICATION_REFERENCE_INVALID")
	}
	if original.TLSPreapplication.InitialEOF != nil {
		var envelope, proof, eof map[string]json.RawMessage
		if json.Unmarshal(body, &envelope) != nil || json.Unmarshal(envelope["tlsPreapplication"], &proof) != nil || json.Unmarshal(proof["initialEOF"], &eof) != nil ||
			!requiredJSONFields(proof["initialEOF"], "contract", "domainId", "toolchain", "wire", "read", "recordSequence", "atRecordHeader", "handshakeReturned", "applicationReads", "applicationBytes", "input") ||
			!requiredJSONFields(eof["wire"], "bytes", "sha256") || !requiredJSONFields(eof["read"], "ticket", "bytes", "error") {
			return false, errors.New("NETWORK_TLS_PREAPPLICATION_REFERENCE_INVALID")
		}
	}
	return true, nil
}

func (n *Netplane) verifyRequestDomainExclusion(ctx context.Context, workspace string, r store.NetworkTransportEvidenceRecord) (bool, error) {
	proof := r.RequestDomainExclusion
	if proof == nil || proof.Layer != r.StreamLayer ||
		!(proof.Layer == transportLayerTCP && proof.Domain == requestDomainDirectHTTP && proof.Parser == requestDomainPrefixParser ||
			proof.Layer == transportLayerTLSApplication && proof.Domain == requestDomainApplicationHTTP && proof.Parser == requestDomainApplicationParser) {
		return false, nil
	}
	bytes, item, release, err := n.Evidence.ReadOwned(ctx, r.EvidenceRefs[0], workspace)
	if err != nil {
		return false, err
	}
	defer release()
	if item.Kind != "network_transport_bytes" || item.Hash != r.PayloadHash || int64(len(bytes)) != r.Size {
		return false, errors.New("NETWORK_TRANSPORT_REFERENCE_INVALID")
	}
	metadata, item, releaseMeta, err := n.Evidence.ReadOwned(ctx, r.EvidenceRefs[1], workspace)
	if err != nil {
		return false, err
	}
	defer releaseMeta()
	var original opaqueChunkMetadata
	if item.Kind != "network_transport_chunk" || item.Hash != r.MetadataHash || contracts.DecodeJSON(metadata, &original) != nil ||
		original.Version != 1 || original.NetworkTransportIdentity != r.NetworkTransportIdentity || original.Direction != r.Direction ||
		original.StreamLayer != r.StreamLayer || original.StreamLayer == transportLayerTCP && original.TLSApplication != nil ||
		original.StreamLayer == transportLayerTLSApplication && !original.TLSApplication.valid() ||
		original.Sequence != 1 || original.Offset != 0 || original.Size != r.Size || original.PayloadHash != r.PayloadHash || original.PreviousHash != "" ||
		original.RequestDomainExclusion == nil || *original.RequestDomainExclusion != *proof {
		return false, errors.New("NETWORK_TRANSPORT_REFERENCE_INVALID")
	}
	actual := requestDomainExclusionForLayerPrefix(bytes, original.StreamLayer)
	if actual == nil || *actual != *proof {
		return false, errors.New("NETWORK_TRANSPORT_REFERENCE_INVALID")
	}
	return true, nil
}

func retiredInputFieldsPresent(body []byte) bool {
	var envelope map[string]json.RawMessage
	if json.Unmarshal(body, &envelope) != nil {
		return false
	}
	var verify func(json.RawMessage) bool
	verify = func(raw json.RawMessage) bool {
		if !requiredJSONFields(raw, "contract", "domainId", "wire", "client", "read", "readEnd", "ownedReadInterrupt", "ioJoined", "handlersJoined", "sourceClosed", "cancellationJoined", "publications") {
			return false
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil {
			return false
		}
		if !retiredReadInterruptFieldsPresent(fields) {
			return false
		}
		if idle := fields["idleRead"]; len(idle) != 0 {
			if !requiredJSONFields(idle, "contract", "domainId", "read", "client", "deadlineUnixNano", "observedUnixNano", "readJoined", "deadlineRestored", "sourceDrained") {
				return false
			}
			var q map[string]json.RawMessage
			if json.Unmarshal(idle, &q) != nil || !requiredJSONFields(q["read"], "ticket", "bytes", "error") || !requiredJSONFields(q["client"], "bytes", "sha256") {
				return false
			}
		}
		if !requiredJSONFields(fields["wire"], "bytes", "sha256") || !requiredJSONFields(fields["client"], "bytes", "sha256") || !requiredJSONFields(fields["read"], "ticket", "bytes") {
			return false
		}
		if tls := fields["tls"]; len(tls) != 0 {
			if !requiredJSONFields(tls, "contract", "domainId", "toolchain", "handshakeVerified", "wire", "application", "wireRead", "applicationRead", "parserReadTicket", "applicationReader", "recordSequence", "wireAtRecordHeader", "applicationReturned", "readEnd", "ownedReadInterrupt", "priorReadErrorsAbsent") {
				return false
			}
			var t map[string]json.RawMessage
			if json.Unmarshal(tls, &t) != nil || !requiredJSONFields(t["wireRead"], "ticket", "bytes", "error") || !requiredJSONFields(t["applicationRead"], "ticket", "bytes", "error") || !requiredJSONFields(t["wire"], "bytes", "sha256") || !requiredJSONFields(t["application"], "bytes", "sha256") {
				return false
			}
			if record := t["applicationEofRecord"]; len(record) != 0 && !requiredJSONFields(record, "ticket", "bytes") {
				return false
			}
		}
		if h1 := fields["http1"]; len(h1) != 0 && !requiredJSONFields(h1, "producer", "clientBytes", "clientSha256", "parserConsumedBytes", "requestBoundary", "parserAcknowledged", "admittedRequests", "returnedRequests", "abortedRequests", "upgradedRequests", "parsedRequests", "acknowledgedSha256", "parsedSha256", "retainedComplete", "error") {
			return false
		}
		if h2 := fields["http2"]; len(h2) != 0 && !requiredJSONFields(h2, "contract", "domainId", "client", "frames", "retainedComplete", "prefaceUnstarted", "parsedSha256", "acknowledgedSha256", "streams") {
			return false
		}
		if child := fields["connect"]; len(child) != 0 {
			if !requiredJSONFields(child, "physicalSource", "parentTunnelId", "tunnelId", "authority", "status", "handoff", "input", "headerPublications", "child") {
				return false
			}
			var c map[string]json.RawMessage
			if json.Unmarshal(child, &c) != nil || !verify(c["child"]) {
				return false
			}
		}
		return true
	}
	return verify(envelope["retiredInput"])
}
