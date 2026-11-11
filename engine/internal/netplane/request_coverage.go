package netplane

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"maps"
	"net"
	"reflect"
	"sort"
	"strconv"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/vpntunnel"
)

type requestCoverage struct {
	Gap          bool
	EvidenceRefs []string
}

const tcpHostStreamProducer = "go_transparent_tcp_source"

type tcpHostReceipt struct {
	store.NetworkTransportIdentity
	Version              int                       `json:"version"`
	Protocol             string                    `json:"protocol"`
	OriginalDestination  string                    `json:"originalDestination"`
	Wire                 *vpntunnel.TCPStreamFacts `json:"wire"`
	TLSHandshakeComplete bool                      `json:"tlsHandshakeComplete"`
	TLSRecordBoundaries  bool                      `json:"tlsRecordBoundaries"`
	HTTPRetirement       json.RawMessage           `json:"httpRetirement,omitempty"`
	DecodedRequests      int64                     `json:"decodedRequests"`
	Cancelled            bool                      `json:"cancelled"`
	Terminal             string                    `json:"terminal,omitempty"`
	CloseError           string                    `json:"closeError,omitempty"`
}

func (t *transparentIngress) publishTCPHostReceipt(terminal string, cancelled bool, closeErr error) error {
	publisher := newOpaqueCapture(t)
	receipt := tcpHostReceipt{NetworkTransportIdentity: publisher.identity, Version: 1, Protocol: t.protocol,
		OriginalDestination: t.original.String(), Wire: t.wire.Snapshot(), DecodedRequests: t.requests.Load(),
		Cancelled: cancelled, Terminal: terminal}
	t.mu.Lock()
	receipt.TLSHandshakeComplete, receipt.TLSRecordBoundaries = t.tlsHandshakeComplete, t.tlsRecordBoundaries
	var err error
	if t.httpRetirement != nil {
		receipt.HTTPRetirement, err = json.Marshal(t.httpRetirement.facts())
	}
	t.mu.Unlock()
	if err != nil {
		return err
	}
	if closeErr != nil {
		receipt.CloseError = closeErr.Error()
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	return publisher.publish(store.NetworkTransportEvidenceRecord{NetworkTransportIdentity: publisher.identity,
		Kind: "tcp_host_retirement", StreamLayer: transportLayerTCP, MetadataHash: digest.Hash(raw)},
		store.NetworkTCPHostRetiredEvent, []evidence.StageWrite{{Kind: "network_tcp_host_retirement", Body: raw}})
}

func (n *Netplane) verifyTCPHostReceipt(ctx context.Context, workspace string, record store.NetworkTransportEvidenceRecord) (*tcpHostReceipt, error) {
	body, item, release, err := n.Evidence.ReadOwned(ctx, record.EvidenceRefs[0], workspace)
	if err != nil {
		return nil, err
	}
	defer release()
	var receipt tcpHostReceipt
	if item.Kind != "network_tcp_host_retirement" || item.Hash != record.MetadataHash || digest.Hash(body) != item.Hash ||
		contracts.DecodeJSON(body, &receipt) != nil || receipt.Version != 1 || receipt.NetworkTransportIdentity != record.NetworkTransportIdentity ||
		!receipt.Wire.Valid(tcpHostStreamProducer) {
		return nil, errors.New("NETWORK_TCP_HOST_REFERENCE_INVALID")
	}
	return &receipt, nil
}

// Every byte observed in this finite native prefix must have reached the same
// host reader. The source's read failure is a transport fact, not byte loss:
// a different carrier-copy error or unequal source/host bytes remains unknown.
func (r *tcpHostReceipt) nativeClientPrefixDelivered(native vpntunnel.Event) bool {
	s, relay := native.ClientStream, native.Relay
	return r != nil && native.RetainableClientStream() && relay != nil &&
		(native.Kind == "tcp_retired" || native.Kind == "tcp_failed") &&
		r.NativeConnectionID == native.Destination.NativeConnectionID && r.OriginalDestination == native.Destination.OriginalDestination &&
		r.Protocol == native.Destination.Protocol && !relay.Cancelled && relay.RetirementReason == "none" &&
		relay.DeviceToCarrier.Direction == "device_to_carrier" && relay.DeviceToCarrier.CopyCompletionBeforeRetirement &&
		relay.DeviceToCarrier.CopyError == s.ReadError && relay.DeviceToCarrier.Bytes == s.ReadBytes &&
		s.ReadBytes == r.Wire.ReadBytes && s.ReadSHA256 == r.Wire.ReadSHA256 && bytes.Equal(s.Prefix, r.Wire.Prefix)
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
	Producer           string `json:"producer"`
	CaptureSourceID    string `json:"captureSourceId"`
	AlertOperation     string `json:"alertOperation"`
	ApplicationIngress string `json:"applicationIngress"`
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
	return f != nil && f.Producer == "go_tls_tcp_server_initial_handshake" &&
		f.CaptureSourceID != "" && f.CaptureSourceID == source.CaptureSourceID &&
		(f.AlertOperation == "local error" || f.AlertOperation == "remote error") && f.ApplicationIngress == "not_started"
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
	CaptureSourceRetired            bool                      `json:"captureSourceRetired,omitempty"`
	ProofRef                        string                    `json:"proofRef,omitempty"`
	NativeSourceRetirement          *nativeSourceRetirement   `json:"nativeSourceRetirement,omitempty"`
	Reason                          string                    `json:"reason"`
	CaptureSourceID                 string                    `json:"captureSourceId"`
	CaptureID                       string                    `json:"captureId"`
	TunnelID                        string                    `json:"tunnelId"`
	NativeConnectionID              string                    `json:"nativeConnectionId"`
	SessionID                       string                    `json:"sessionId"`
	BindingID                       string                    `json:"bindingId"`
	DeviceID                        string                    `json:"deviceId"`
	Generation                      string                    `json:"generation"`
	BindingRevision                 string                    `json:"bindingRevision"`
	CarrierID                       string                    `json:"carrierId"`
	Transport                       *vpntunnel.Event          `json:"transport,omitempty"`
	NativeEventGaps                 []requestNativeGap        `json:"nativeEventGaps"`
	Protocol                        string                    `json:"protocol"`
	TLSPreapplication               *tlsPreapplicationFailure `json:"tlsPreapplication,omitempty"`
	TLSPreapplicationEvidenceRef    string                    `json:"tlsPreapplicationEvidenceRef,omitempty"`
	TLSPreapplicationSha256         string                    `json:"tlsPreapplicationSha256,omitempty"`
	NativePreapplicationEvidenceRef string                    `json:"nativePreapplicationEvidenceRef,omitempty"`
	NativePreapplicationSha256      string                    `json:"nativePreapplicationSha256,omitempty"`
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
	proofs := map[string]*store.NetworkTransportEvidenceRecord{}
	refs := map[string]bool{}
	hostReceipts := map[string]*tcpHostReceipt{}
	hostRecords := map[string]*store.NetworkTransportEvidenceRecord{}
	hostReceipt := func(connection string) (*tcpHostReceipt, error) {
		receipt, known := hostReceipts[connection]
		if known {
			return receipt, nil
		}
		r, err := n.DB.NetworkTCPHostReceipt(ctx, workspace, bindingID, connection, knowledgeThrough)
		if err != nil {
			return nil, err
		}
		if r != nil {
			if !r.MatchesBinding(workspace, binding) {
				return nil, errors.New("NETWORK_TRANSPORT_OWNER_CHANGED")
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
		valid, requestRefs, err := n.verifyPublishedRequestDomain(ctx, workspace, binding, receipt, admitted, plan)
		if err != nil {
			return false, err
		}
		httpRequests[connection] = valid
		if valid {
			for _, ref := range append(requestRefs, hostRecords[connection].EvidenceRefs...) {
				refs[ref] = true
			}
		}
		return valid, nil
	}
	proof := func(connection string) (*store.NetworkTransportEvidenceRecord, error) {
		if !nativeCaptureConnectionIDValid(connection) {
			return nil, nil
		}
		if r, ok := proofs[connection]; ok {
			return r, nil
		}
		r, err := n.DB.NetworkTransportInitialChunk(ctx, workspace, bindingID, connection, knowledgeThrough)
		if err != nil {
			return nil, err
		}
		if r != nil {
			if !r.MatchesBinding(workspace, binding) {
				return nil, errors.New("NETWORK_TRANSPORT_OWNER_CHANGED")
			}
			valid, err := n.verifyRequestDomainExclusion(ctx, workspace, *r)
			if err != nil {
				return nil, err
			}
			if !valid {
				r = nil
			}
		}
		proofs[connection] = r
		if r != nil {
			for _, ref := range r.EvidenceRefs {
				refs[ref] = true
			}
		}
		return r, nil
	}
	var cursor int64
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
			if source.SessionID != binding.SessionID || source.BindingID != bindingID || source.DeviceID != binding.DeviceID {
				result.Gap = true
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
			switch source.Reason {
			case "http_tunnel_tls_handshake_failed", "transparent_http_capture_incomplete":
				if source.Reason == "transparent_http_capture_incomplete" {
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
					result.Gap = true
					return result, nil
				}
				valid, err := n.verifyTLSPreapplicationGap(ctx, workspace, source)
				if err != nil {
					return result, err
				}
				if !valid {
					result.Gap = true
					return result, nil
				}
				refs[source.TLSPreapplicationEvidenceRef] = true
			case "transparent_opaque_undecoded":
				r, err := proof(source.NativeConnectionID)
				if err != nil {
					return result, err
				}
				if r == nil || source.Generation != binding.Revision || source.CaptureSourceID != r.TunnelID || source.TunnelID != r.TunnelID {
					result.Gap = true
					return result, nil
				}
			case "harmony_transport_undecoded":
				if n.HarmonyCapture == nil || source.CaptureID == "" || source.CaptureSourceID != source.CaptureID || source.Transport == nil {
					result.Gap = true
					return result, nil
				}
				r, _, err := n.HarmonyCapture.record(ctx, workspace, source.CaptureID)
				if err != nil {
					return result, err
				}
				o := r.Plan.Owner
				if o.NetworkSessionID != binding.SessionID || o.DeviceID != binding.DeviceID || o.Generation != source.Generation || r.CarrierID != source.CarrierID ||
					binding.OwnerScope == "run" && (r.BindingID != bindingID || r.RunID != binding.OwnerID || r.AttemptID != binding.AttemptID) ||
					binding.OwnerScope == "manual" && r.AttemptID != "" {
					return result, errors.New("NETWORK_TRANSPORT_OWNER_CHANGED")
				}
				valid, _, err := n.verifyNativePreapplicationGap(ctx, workspace, binding, source)
				if err != nil {
					return result, err
				}
				if !valid || !(nativeOutsideHTTPRequestDomain(*source.Transport) || nativePacketOutsideWindow(*source.Transport, event.Sequence, after, through)) {
					result.Gap = true
					return result, nil
				}
				refs[source.NativePreapplicationEvidenceRef] = true
			case "android_native_transport_undecoded", "android_native_tcp_retirement_unconfirmed":
				if n.AndroidCapture == nil || source.CaptureID == "" || source.CaptureSourceID != source.CaptureID || len(source.NativeEventGaps) == 0 {
					result.Gap = true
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
					return result, errors.New("NETWORK_TRANSPORT_OWNER_CHANGED")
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
						result.Gap = true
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
						if nativeUDPRelayControlOutsideRequestDomain(native) {
							refs[source.NativePreapplicationEvidenceRef] = true
							continue
						}
						excluded, err := emptyTLS(native)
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
						result.Gap = true
						return result, nil
					}
					if native.Kind == "tcp_retired" {
						// A connection fact cannot cancel capture-wide IO/journal loss.
						if native.Relay == nil || native.Relay.RetirementReason != "none" && native.Relay.RetirementReason != "external_stop" && native.Relay.RetirementReason != "parent_cancelled" {
							result.Gap = true
							return result, nil
						}
					}
					r, err := proof(fact.NativeConnectionID)
					if err != nil {
						return result, err
					}
					if r == nil {
						result.Gap = true
						return result, nil
					}
				}
			default:
				result.Gap = true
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
				return refs, errors.New("NETWORK_TRANSPORT_OWNER_CHANGED")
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
			contracts.DecodeJSON([]byte(raw.EventJson), &event) != nil || !(event.EmptyBeforeApplication() || nativePacketRetainable(event) || event.RetainableClientStream() || event.RetainableUDPRelay() || event.RetainableDNSExchange() || event.RetainableDNSRead()) {
			return false, nil, errors.New("NETWORK_NATIVE_PREAPPLICATION_REFERENCE_INVALID")
		}
		events[raw.Sequence] = raw
	}
	if len(events) == 0 && (source.Transport == nil || !(source.Transport.EmptyBeforeApplication() || nativePacketRetainable(*source.Transport) || source.Transport.RetainableClientStream() || source.Transport.RetainableUDPRelay() || source.Transport.RetainableDNSExchange() || source.Transport.RetainableDNSRead())) {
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
		original.Generation != source.Generation || original.Protocol != source.Protocol || len(original.NativeEventGaps) != 0 || len(source.NativeEventGaps) != 0 ||
		original.TLSPreapplication == nil || *original.TLSPreapplication != *source.TLSPreapplication {
		return false, errors.New("NETWORK_TLS_PREAPPLICATION_REFERENCE_INVALID")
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
