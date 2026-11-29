package netplane

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// The framing owner's request-side receipt never changes the original
// response/transport retirement result.
func (r *tcpHostReceipt) http2RequestPrefix() *http2RequestPrefixFacts {
	return r.http2RequestPrefixBounded(false)
}

// A Mac host terminal proves the request send frontier independently of a
// cancelled response. The caller must first validate hostWireMatches and then
// require every admitted request to be a complete known nonmatch.
func (r *tcpHostReceipt) http2RequestPrefixForHostTerminal() *http2RequestPrefixFacts {
	return r.http2RequestPrefixBounded(true)
}

// A TLS peer can close the HTTP/2 protocol with a complete frame boundary
// without also producing a separate raw TCP FIN before the capture stops.
// The native send frontier separately proves every client byte reached this
// receipt. The HTTP/2 retirement then proves protocol EOF before local close,
// an acknowledged frame boundary, zero unconsumed bytes, and a complete
// request side while preserving any response-stream reset as a real gap.
// A capture stop can also interrupt the background response read and restore
// the original deadline before CloseWrite. That path accepts only response-
// direction protocol errors; request-direction errors still leave the domain
// unconfirmed.
func (r *tcpHostReceipt) http2RequestPrefixForRecordingTerminal() *http2RequestPrefixFacts {
	if r == nil || !r.Cancelled ||
		r.Terminal != "tunnel_cancelled" && r.Terminal != "transparent_http_drain_failed" ||
		r.Connect != nil || r.CloseError != "" || r.Protocol != "tls" ||
		r.Wire == nil || !r.Wire.Valid(tcpHostStreamProducer) || r.HTTP1ReadInterruptWireErrors != 0 ||
		!r.TLSHandshakeComplete || !r.TLSRecordBoundaries {
		return nil
	}
	if r.HTTP2PeerGoAwayDrained && r.Wire.ReadEOF && r.WireReadErrors <= 1 {
		return r.requestScope().verifiedHTTP2RequestDomain(true, false, "", true)
	}
	if r.Wire.ReadError != "" || r.WireReadErrors != 0 {
		return nil
	}
	var retirement struct {
		DrainError        string `json:"drainError"`
		DrainFailureStage string `json:"drainFailureStage"`
	}
	if contracts.DecodeJSON(r.HTTPRetirement, &retirement) != nil ||
		retirement.DrainError == "" {
		return nil
	}
	switch retirement.DrainFailureStage {
	case "tls_close_write":
		return r.requestScope().verifiedHTTP2RequestPrefix(true, false, retirement.DrainError)
	case "restore_read_deadline":
		// Passing no recording-terminal error keeps the normal HTTP/2 request
		// prefix validator in control: the request side must be complete and
		// every protocol error must have positive response-direction provenance.
		// Only a response reset after a complete request admits this bounded
		// terminal. The reset still records a failed response after the stream
		// has left the active roster.
		prefix := r.requestScope().verifiedHTTP2RequestPrefix(true, false, "")
		if prefix == nil || len(prefix.ResponseProtocolErrors) != 1 ||
			prefix.ResponseProtocolErrors[http2ResponseReset] <= 0 {
			return nil
		}
		return prefix
	default:
		return nil
	}
}

func (r *tcpHostReceipt) http2RequestPrefixBounded(requestBounded bool) *http2RequestPrefixFacts {
	if r == nil || !requestBounded && r.Cancelled || requestBounded && (!r.Cancelled || r.Terminal != "tunnel_cancelled" && r.Terminal != "transparent_http_drain_failed") ||
		requestBounded && r.Connect != nil || r.CloseError != "" || !requestBounded && r.Terminal != "transparent_http_drain_failed" ||
		(r.Protocol != "http" && r.Protocol != "tls") || !r.Wire.ReadEOF || r.Wire.ReadError != "" ||
		r.Protocol == "tls" && (!r.TLSHandshakeComplete || !r.TLSRecordBoundaries) {
		return nil
	}
	return r.requestScope().http2RequestPrefix(requestBounded)
}

func (scope requestProtocolScope) http2RequestPrefix(requestBounded bool) *http2RequestPrefixFacts {
	return scope.verifiedHTTP2RequestPrefix(requestBounded, false, "")
}

func (scope requestProtocolScope) verifiedHTTP2RequestPrefix(requestBounded, controlOnly bool, recordingTerminalError string) *http2RequestPrefixFacts {
	return scope.verifiedHTTP2RequestDomain(requestBounded, controlOnly, recordingTerminalError, false)
}

func (scope requestProtocolScope) verifiedHTTP2RequestDomain(requestBounded, controlOnly bool, recordingTerminalError string, peerGoAwayDrained bool) *http2RequestPrefixFacts {
	var http struct {
		ApplicationReadBytes            int64           `json:"applicationReadBytes"`
		ApplicationReadEOF              bool            `json:"applicationReadEOF"`
		ApplicationReadError            string          `json:"applicationReadError"`
		ProtocolReadBytes               int64           `json:"protocolReadBytes"`
		ProtocolReadEOF                 bool            `json:"protocolReadEOF"`
		ProtocolReadEOFBeforeLocalClose bool            `json:"protocolReadEOFBeforeLocalClose"`
		ApplicationTailBytes            int64           `json:"applicationTailBytes"`
		ApplicationTailSHA256           string          `json:"applicationTailSHA256"`
		ApplicationHandoffBytes         int64           `json:"applicationHandoffBytes"`
		ApplicationHandoffError         string          `json:"applicationHandoffError"`
		RawTailBytes                    int64           `json:"rawTailBytes"`
		ActualCloseError                string          `json:"actualCloseError"`
		CloseContextError               string          `json:"closeContextError"`
		CarrierRetirementError          string          `json:"carrierRetirementError"`
		HTTP1RequestPrefix              json.RawMessage `json:"http1RequestPrefix"`
		H2CUpgrade                      json.RawMessage `json:"h2cUpgrade"`
		ProtocolTerminalFacts           struct {
			RequestPrefix json.RawMessage `json:"requestPrefix"`
		} `json:"protocolTerminalFacts"`
	}
	if contracts.DecodeJSON(scope.HTTPRetirement, &http) != nil || !http.ApplicationReadEOF ||
		http.ApplicationReadError != "" || http.ApplicationHandoffBytes != 0 || http.RawTailBytes != 0 ||
		http.ActualCloseError != "" || http.CloseContextError != "" || http.CarrierRetirementError != "" {
		return nil
	}
	applicationRequestBytes := http.ApplicationReadBytes
	if peerGoAwayDrained {
		// This receipt comes from the same joined read owner. Its complete
		// terminal control frame does not enlarge the request stream domain.
		if (inputCheckpointPrefix{Bytes: http.ApplicationTailBytes, SHA256: http.ApplicationTailSHA256}) != http2PeerGoAway ||
			len(http.HTTP1RequestPrefix) != 0 || len(http.H2CUpgrade) != 0 {
			return nil
		}
		applicationRequestBytes -= http.ApplicationTailBytes
	} else if !http.ProtocolReadEOF || !http.ProtocolReadEOFBeforeLocalClose || http.ApplicationHandoffError != "" || http.ApplicationTailBytes != 0 {
		return nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(http.ProtocolTerminalFacts.RequestPrefix, &fields) != nil {
		return nil
	}
	for _, name := range []string{"producer", "clientBytes", "clientSha256", "clientPrefaceBytes", "incomingFrames", "clientFrameBoundary", "lastFrameAcknowledged", "admittedRequestStreams", "completedRequestStreams", "unfinishedRequestStreams", "unfinishedResponseStreams", "lastAdmittedStreamId", "streamFactsComplete", "protocolError", "protocolErrors", "requestProtocolErrors", "responseProtocolErrors", "requestSourceError", "unfinishedStreams"} {
		if len(fields[name]) == 0 || bytes.Equal(fields[name], []byte("null")) {
			return nil
		}
	}
	var prefix http2RequestPrefixFacts
	if contracts.DecodeJSON(http.ProtocolTerminalFacts.RequestPrefix, &prefix) != nil || prefix.Producer != "go_http2_client_request_prefix_v2" ||
		prefix.RequestSourceError == nil ||
		recordingTerminalError == "" && *prefix.RequestSourceError != "" ||
		recordingTerminalError != "" && *prefix.RequestSourceError != recordingTerminalError ||
		len(prefix.RequestProtocolErrors) != 0 ||
		prefix.ClientBytes <= 24 ||
		len(prefix.ClientSHA256) != 64 || strings.Trim(prefix.ClientSHA256, "0123456789abcdef") != "" ||
		prefix.ClientPrefaceBytes != 24 || prefix.IncomingFrames <= 0 || !prefix.ClientFrameBoundary || !prefix.LastFrameAcknowledged ||
		!prefix.StreamFactsComplete || prefix.ProtocolError != (len(prefix.ResponseProtocolErrors) != 0) ||
		prefix.AdmittedRequestStreams < 0 || prefix.CompletedRequestStreams < 0 || prefix.CompletedRequestStreams > prefix.AdmittedRequestStreams ||
		prefix.UnfinishedRequestStreams < 0 || requestBounded && prefix.UnfinishedRequestStreams != 0 ||
		prefix.AdmittedRequestStreams-prefix.CompletedRequestStreams != int64(prefix.UnfinishedRequestStreams) ||
		prefix.UnfinishedResponseStreams < 0 ||
		recordingTerminalError != "" &&
			(prefix.UnfinishedRequestStreams != 0 || prefix.UnfinishedResponseStreams != 0 || len(prefix.UnfinishedStreams) != 0) ||
		peerGoAwayDrained && (len(prefix.UnfinishedStreams) != 0 || prefix.UnfinishedResponseStreams != 0 || prefix.ProtocolError) ||
		recordingTerminalError == "" && !controlOnly && !peerGoAwayDrained && len(prefix.UnfinishedStreams) == 0 &&
			(len(prefix.ResponseProtocolErrors) != 1 || prefix.ResponseProtocolErrors[http2ResponseReset] <= 0) {
		return nil
	}
	// The merged failure is retained. Every reported protocol error must have
	// positive response-direction provenance; unknown CountError stays on the
	// request side. The source owner separately proves no joined IO error.
	for kind, count := range prefix.ProtocolErrors {
		if count <= 0 || prefix.ResponseProtocolErrors[kind] != count {
			return nil
		}
	}
	for _, count := range prefix.ResponseProtocolErrors {
		if count <= 0 {
			return nil
		}
	}
	if controlOnly {
		// The original, fully parsed HTTP/2 prefix may contain settings and
		// other control bytes without ever admitting an HTTP request. Keep
		// this proof separate from excluding an unfinished response stream.
		if len(http.HTTP1RequestPrefix) != 0 || len(http.H2CUpgrade) != 0 || prefix.UpgradeRequest != nil ||
			prefix.ClientBytes != http.ProtocolReadBytes || prefix.ClientBytes != http.ApplicationReadBytes ||
			scope.DecodedRequests != 0 || prefix.AdmittedRequestStreams != 0 || prefix.LastAdmittedStreamID != 0 ||
			prefix.UnfinishedResponseStreams != 0 || len(prefix.UnfinishedStreams) != 0 || prefix.ProtocolError || len(prefix.ProtocolErrors) != 0 {
			return nil
		}
		return &prefix
	}
	if len(http.HTTP1RequestPrefix) == 0 {
		// Keep the pure-H2 domain strict: no synthetic Upgrade stream or H1
		// bytes can be hidden in its original all-H2 receipt.
		if len(http.H2CUpgrade) != 0 || prefix.UpgradeRequest != nil || prefix.AdmittedRequestStreams <= 0 ||
			prefix.ClientBytes != http.ProtocolReadBytes || prefix.ClientBytes != applicationRequestBytes ||
			prefix.AdmittedRequestStreams != scope.DecodedRequests {
			return nil
		}
	} else {
		admitted, valid := h2cUpgradeRequestDomain(http.HTTP1RequestPrefix, http.H2CUpgrade, fields["upgradeRequest"], &prefix,
			http.ProtocolReadBytes, http.ApplicationReadBytes, scope.DecodedRequests)
		if !valid {
			return nil
		}
		prefix.http1Requests = admitted
	}
	seen := map[uint32]bool{}
	unfinishedRequests, unfinishedResponses := 0, 0
	for _, stream := range prefix.UnfinishedStreams {
		if stream.StreamID == 0 || stream.StreamID%2 != 1 || stream.StreamID > prefix.LastAdmittedStreamID ||
			seen[stream.StreamID] || stream.RequestEndStream && stream.ResponseEndStream ||
			prefix.UpgradeRequest != nil && stream.StreamID == 1 && (!stream.RequestEndStream || prefix.UpgradeRequest.ResponseEndStream) {
			return nil
		}
		seen[stream.StreamID] = true
		if !stream.RequestEndStream {
			unfinishedRequests++
		}
		if !stream.ResponseEndStream {
			unfinishedResponses++
		}
	}
	if unfinishedRequests != prefix.UnfinishedRequestStreams || unfinishedResponses != prefix.UnfinishedResponseStreams ||
		prefix.UpgradeRequest != nil && seen[1] == prefix.UpgradeRequest.ResponseEndStream {
		return nil
	}
	return &prefix
}

// A dual receipt proves two disjoint source byte ranges. H1 admitted the
// Upgrade request; the H2 observer admits only subsequent wire HEADERS. Stream
// 1's actual ServeConn handler entry bridges those domains without an invented
// incoming HEADERS frame or parser acknowledgement.
func h2cUpgradeRequestDomain(http1Raw, handoffRaw, stream1Raw json.RawMessage, prefix *http2RequestPrefixFacts, protocolBytes, applicationBytes, decoded int64) (int64, bool) {
	for _, document := range []struct {
		raw    json.RawMessage
		fields []string
	}{
		{http1Raw, []string{"producer", "clientBytes", "clientSha256", "parserConsumedBytes", "requestBoundary", "parserAcknowledged", "admittedRequests", "returnedRequests", "abortedRequests", "upgradedRequests", "upgradeRequestSha256", "parsedRequests", "acknowledgedSha256", "parsedSha256", "retainedComplete", "error"}},
		{handoffRaw, []string{"producer", "readAheadBytes", "readAheadSha256", "replayedBytes", "replayedSha256", "switchingProtocolsWritten"}},
		{stream1Raw, []string{"source", "originalRequestSha256", "streamId", "bodyComplete", "handlerAdmitted", "responseEndStream"}},
	} {
		var fields map[string]json.RawMessage
		if json.Unmarshal(document.raw, &fields) != nil {
			return 0, false
		}
		for _, name := range document.fields {
			if len(fields[name]) == 0 || bytes.Equal(fields[name], []byte("null")) {
				return 0, false
			}
		}
	}
	var h1 http1RequestPrefixFacts
	var handoff httpH2CUpgradeFacts
	if contracts.DecodeJSON(http1Raw, &h1) != nil || contracts.DecodeJSON(handoffRaw, &handoff) != nil {
		return 0, false
	}
	validHash := func(value string) bool { return len(value) == 64 && strings.Trim(value, "0123456789abcdef") == "" }
	upgrade := prefix.UpgradeRequest
	if h1.Producer != "go_http1_client_request_prefix_v1" || !h1.RetainedComplete || h1.Error != "" ||
		!h1.RequestBoundary || !h1.ParserAcknowledged || h1.ClientBytes <= 0 || h1.ClientBytes != h1.ParserConsumedBytes ||
		h1.AdmittedRequests <= 0 || h1.ParsedRequests != h1.AdmittedRequests || h1.AbortedRequests != 0 ||
		h1.UpgradedRequests != 1 || h1.ReturnedRequests+1 != h1.AdmittedRequests ||
		!validHash(h1.ClientSHA256) || !validHash(h1.AcknowledgedSHA256) || h1.ParsedSHA256 != h1.AcknowledgedSHA256 ||
		!validHash(h1.UpgradeRequestSHA256) || handoff.Producer != "go_http_h2c_upgrade_v1" || !handoff.SwitchingProtocolsWritten ||
		handoff.ReadAheadBytes < 0 || handoff.ReadAheadBytes > prefix.ClientBytes || handoff.ReplayedBytes != handoff.ReadAheadBytes ||
		!validHash(handoff.ReadAheadSHA256) || handoff.ReadAheadSHA256 != handoff.ReplayedSHA256 ||
		upgrade == nil || upgrade.Source != "http1_upgrade" || upgrade.StreamID != 1 || !upgrade.BodyComplete || !upgrade.HandlerAdmitted ||
		upgrade.OriginalRequestSHA256 != h1.UpgradeRequestSHA256 || prefix.LastAdmittedStreamID < 1 ||
		h1.ClientBytes+prefix.ClientBytes != protocolBytes || protocolBytes != applicationBytes ||
		h1.AdmittedRequests+prefix.AdmittedRequestStreams != decoded {
		return 0, false
	}
	return h1.AdmittedRequests, true
}

// Handler admission is not durable Flow admission. Every admitted request must
// have a published original Flow. The original matcher may reject known facts;
// every remaining candidate requires its retained complete body and hash.
func (n *Netplane) verifyPublishedRequestDomain(ctx context.Context, workspace string, binding contracts.Binding, receipt *tcpHostReceipt, admitted int64, plan *rulePlan, requireNonmatch bool) (bool, []string, error) {
	return n.verifyPublishedProtocolRequestDomain(ctx, workspace, binding, receipt.NetworkTransportIdentity, receipt.requestScope(), admitted, plan, requireNonmatch)
}

// The durable source row identifies the outer TCP ingress. TransportFacts names
// the actual HTTP protocol tunnel inside it; neither identity substitutes for
// the other during rules edits or request publication verification.
func (n *Netplane) verifyPublishedProtocolRequestDomain(ctx context.Context, workspace string, binding contracts.Binding, physical store.NetworkTransportIdentity, scope requestProtocolScope, admitted int64, plan *rulePlan, requireNonmatch bool) (bool, []string, error) {
	if plan == nil {
		var err error
		plan, err = compileRequestPlan(ctx, n.ruleMemory, workspace, contracts.NetworkRequestMatch{})
		if err != nil {
			return false, nil, err
		}
		defer plan.close()
	}
	bindings, err := n.receiptRuleBindings(ctx, workspace, binding, physical.TunnelID, physical.NativeConnectionID)
	if err != nil {
		return false, nil, err
	}
	if len(bindings) == 0 {
		return false, nil, nil
	}
	birth := binding
	var count int64
	refs := []string{}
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
				facts := flow.TransportFacts
				if facts == nil || facts.TunnelID != scope.TunnelID || facts.NativeConnectionID != physical.NativeConnectionID {
					continue
				}
				if flow.SessionID != binding.SessionID || flow.BindingID != binding.BindingID || flow.DeviceID != binding.DeviceID || flow.Generation != binding.Revision || !sameStreamEndpoint(facts.OriginalDestination, facts.ApplicationEndpoint, scope.OriginalDestination, scope.ApplicationEndpoint) {
					return false, nil, errors.New("NETWORK_TRANSPORT_OWNER_CHANGED: request_http2_coverage.verifyPublishedRequestDomain.1")
				}
				linked, err := n.verifyFlowSource(ctx, workspace, flow, birth, physical.TunnelID, physical.NativeConnectionID)
				if err != nil || !linked {
					return false, nil, err
				}
				if requireNonmatch {
					// A metadata-only nonmatch can return before evaluateRequest opens the
					// exchange. Retain and verify that same original publication as well.
					if flow.ExchangeRef == "" {
						return false, nil, nil
					}
					body, _, release, err := n.Evidence.ReadOwned(ctx, flow.ExchangeRef, workspace)
					if err != nil {
						return false, nil, err
					}
					var exchange contracts.NetworkExchange
					invalid := contracts.DecodeJSON(body, &exchange) != nil || exchange.FlowID != flow.FlowID || exchange.Request.Method != flow.Method || exchange.Request.URL != flow.URL
					release()
					if invalid {
						return false, nil, errors.New("NETWORK_FACT_EXCHANGE_MISMATCH")
					}
				}
				value, err := n.evaluateRequest(ctx, workspace, flow, plan, &contracts.NetworkCaptureDecode{Format: "base64"}, true)
				if err != nil {
					return false, nil, err
				}
				// The shared matcher rejects only predicates proved false by durable
				// original facts. Otherwise it requires the complete original body
				// and hash, even when a background stream's body never ended.
				if value.pending || requireNonmatch && value.matched {
					return false, nil, nil
				}
				count++
				refs = append(refs, value.request.EvidenceRefs...)
				if requireNonmatch {
					refs = append(refs, flow.ExchangeRef)
				}
			}
			cursor = next
			if !more {
				break
			}
		}
	}
	return count == admitted, refs, nil
}
