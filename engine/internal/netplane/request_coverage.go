package netplane

import (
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

type requestSourceGap struct {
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
	result := requestCoverage{}
	gap, err := n.DB.NetworkCaptureGap(ctx, workspace, bindingID, after, through)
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
	proof := func(connection string) (*store.NetworkTransportEvidenceRecord, error) {
		if !nativeCaptureConnectionIDValid(connection) {
			return nil, nil
		}
		if r, ok := proofs[connection]; ok {
			return r, nil
		}
		r, err := n.DB.NetworkTransportInitialChunk(ctx, workspace, bindingID, connection, through)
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
		page, err := n.DB.NetworkCaptureGapPage(ctx, workspace, bindingID, after, through, cursor)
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
			switch source.Reason {
			case "http_tunnel_tls_handshake_failed", "transparent_http_capture_incomplete":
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
				if !valid || !(nativeOutsideHTTPRequestDomain(*source.Transport) || event.Sequence <= after && nativePacketComplete(*source.Transport)) {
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
				_, nativeProofs, err := n.verifyNativePreapplicationGap(ctx, workspace, binding, source)
				if err != nil {
					return result, err
				}
				for _, fact := range source.NativeEventGaps {
					if fact.Kind != "tcp_observed" && fact.Kind != "tcp_retired" && fact.Kind != "tcp_failed" && fact.Kind != "tun_packet" {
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
						(nativeOutsideHTTPRequestDomain(native) || event.Sequence <= after && nativePacketComplete(native)) {
						refs[source.NativePreapplicationEvidenceRef] = true
						continue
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
			contracts.DecodeJSON([]byte(raw.EventJson), &event) != nil || !(event.EmptyBeforeApplication() || nativePacketRetainable(event)) {
			return false, nil, errors.New("NETWORK_NATIVE_PREAPPLICATION_REFERENCE_INVALID")
		}
		events[raw.Sequence] = raw
	}
	if len(events) == 0 && (source.Transport == nil || !(source.Transport.EmptyBeforeApplication() || nativePacketRetainable(*source.Transport))) {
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
