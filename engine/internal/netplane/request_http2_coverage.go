package netplane

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"

	"dev.vilox/engine/internal/contracts"
)

// The framing owner's request-side receipt never changes the original
// response/transport retirement result.
func (r *tcpHostReceipt) http2RequestPrefix() *http2RequestPrefixFacts {
	if r == nil || r.Cancelled || r.CloseError != "" || r.Terminal != "transparent_http_drain_failed" ||
		(r.Protocol != "http" && r.Protocol != "tls") || !r.Wire.ReadEOF || r.Wire.ReadError != "" ||
		r.Protocol == "tls" && (!r.TLSHandshakeComplete || !r.TLSRecordBoundaries) {
		return nil
	}
	var http struct {
		ApplicationReadBytes            int64           `json:"applicationReadBytes"`
		ApplicationReadEOF              bool            `json:"applicationReadEOF"`
		ApplicationReadError            string          `json:"applicationReadError"`
		ProtocolReadBytes               int64           `json:"protocolReadBytes"`
		ProtocolReadEOF                 bool            `json:"protocolReadEOF"`
		ProtocolReadEOFBeforeLocalClose bool            `json:"protocolReadEOFBeforeLocalClose"`
		ApplicationTailBytes            int64           `json:"applicationTailBytes"`
		ApplicationHandoffBytes         int64           `json:"applicationHandoffBytes"`
		ApplicationHandoffError         string          `json:"applicationHandoffError"`
		RawTailBytes                    int64           `json:"rawTailBytes"`
		DrainError                      string          `json:"drainError"`
		ActualCloseError                string          `json:"actualCloseError"`
		CloseContextError               string          `json:"closeContextError"`
		CarrierRetirementError          string          `json:"carrierRetirementError"`
		HTTP1RequestPrefix              json.RawMessage `json:"http1RequestPrefix"`
		ProtocolTerminalFacts           struct {
			RequestPrefix json.RawMessage `json:"requestPrefix"`
		} `json:"protocolTerminalFacts"`
	}
	if contracts.DecodeJSON(r.HTTPRetirement, &http) != nil || !http.ProtocolReadEOF || !http.ProtocolReadEOFBeforeLocalClose || !http.ApplicationReadEOF ||
		http.ApplicationReadError != "" || http.ApplicationHandoffError != "" || http.ApplicationHandoffBytes != 0 ||
		http.ApplicationTailBytes != 0 || http.RawTailBytes != 0 || http.ActualCloseError != "" ||
		http.CloseContextError != "" || http.CarrierRetirementError != "" || len(http.HTTP1RequestPrefix) != 0 ||
		// Only the framing owner's merged response-stream condition may differ
		// from request completeness. A joined IO/deadline/parser error cannot.
		http.DrainError != "HTTP2_STREAM_TERMINATION_UNCONFIRMED" {
		return nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(http.ProtocolTerminalFacts.RequestPrefix, &fields) != nil {
		return nil
	}
	for _, name := range []string{"producer", "clientBytes", "clientSha256", "clientPrefaceBytes", "incomingFrames", "clientFrameBoundary", "lastFrameAcknowledged", "admittedRequestStreams", "completedRequestStreams", "unfinishedRequestStreams", "unfinishedResponseStreams", "lastAdmittedStreamId", "streamFactsComplete", "protocolError", "protocolErrors", "unfinishedStreams"} {
		if len(fields[name]) == 0 || bytes.Equal(fields[name], []byte("null")) {
			return nil
		}
	}
	var prefix http2RequestPrefixFacts
	if contracts.DecodeJSON(http.ProtocolTerminalFacts.RequestPrefix, &prefix) != nil || prefix.Producer != "go_http2_client_request_prefix_v1" ||
		prefix.ClientBytes <= 24 || prefix.ClientBytes != http.ProtocolReadBytes || prefix.ClientBytes != http.ApplicationReadBytes ||
		len(prefix.ClientSHA256) != 64 || strings.Trim(prefix.ClientSHA256, "0123456789abcdef") != "" ||
		prefix.ClientPrefaceBytes != 24 || prefix.IncomingFrames <= 0 || !prefix.ClientFrameBoundary || !prefix.LastFrameAcknowledged ||
		!prefix.StreamFactsComplete || prefix.ProtocolError || len(prefix.ProtocolErrors) != 0 ||
		prefix.AdmittedRequestStreams <= 0 || prefix.CompletedRequestStreams < 0 || prefix.CompletedRequestStreams > prefix.AdmittedRequestStreams ||
		prefix.AdmittedRequestStreams != r.DecodedRequests || prefix.UnfinishedRequestStreams < 0 ||
		prefix.AdmittedRequestStreams-prefix.CompletedRequestStreams != int64(prefix.UnfinishedRequestStreams) ||
		prefix.UnfinishedResponseStreams < 0 || len(prefix.UnfinishedStreams) == 0 {
		return nil
	}
	seen := map[uint32]bool{}
	unfinishedRequests, unfinishedResponses := 0, 0
	for _, stream := range prefix.UnfinishedStreams {
		if stream.StreamID == 0 || stream.StreamID%2 != 1 || stream.StreamID > prefix.LastAdmittedStreamID ||
			seen[stream.StreamID] || stream.RequestEndStream && stream.ResponseEndStream {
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
	if unfinishedRequests != prefix.UnfinishedRequestStreams || unfinishedResponses != prefix.UnfinishedResponseStreams {
		return nil
	}
	return &prefix
}

// Handler admission is not durable Flow admission. Every admitted request must
// have a published original Flow. The original matcher may reject known facts;
// every remaining candidate requires its retained complete body and hash.
func (n *Netplane) verifyPublishedRequestDomain(ctx context.Context, workspace string, binding contracts.Binding, receipt *tcpHostReceipt, admitted int64, plan *rulePlan) (bool, []string, error) {
	if plan == nil {
		var err error
		plan, err = compileRulePlan(ctx, n.ruleMemory, workspace, []Rule{requestMatchRule(contracts.NetworkRequestMatch{})})
		if err != nil {
			return false, nil, err
		}
		defer plan.close()
	}
	var cursor, count int64
	refs := []string{}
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
			if facts == nil || facts.TunnelID != receipt.TunnelID || facts.NativeConnectionID != receipt.NativeConnectionID {
				continue
			}
			if flow.SessionID != binding.SessionID || flow.BindingID != binding.BindingID || flow.DeviceID != binding.DeviceID || flow.Generation != binding.Revision || facts.OriginalDestination != receipt.OriginalDestination {
				return false, nil, errors.New("NETWORK_TRANSPORT_OWNER_CHANGED")
			}
			value, err := n.evaluateRequest(ctx, workspace, flow, plan, &contracts.NetworkCaptureDecode{Format: "base64"}, true)
			if err != nil {
				return false, nil, err
			}
			// The shared matcher rejects only predicates proved false by durable
			// original facts. Otherwise it requires the complete original body
			// and hash, even when a background stream's body never ended.
			if value.pending {
				return false, nil, nil
			}
			count++
			refs = append(refs, value.request.EvidenceRefs...)
		}
		cursor = next
		if !more {
			break
		}
	}
	return count == admitted, refs, nil
}
