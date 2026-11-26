package netplane

import (
	"encoding/json"
	"io"
	"reflect"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/vpntunnel"
)

// Called only after the immutable Host receipt and the exact Android natural
// retirement have been verified at the caller's DB knowledge boundary. The
// capture owner/generation and physical source association come from those
// readers, not endpoint/time matching or a later capture-wide stop receipt.
//
// This is a finite empty request domain. It preserves cancellation and the
// original half-close outcome; it cannot prove response success or exclude a
// H2 request streams, CONNECT children, interrupted reads or missing TLS tails.
func (r *tcpHostReceipt) emptyTLSRequestDomainWithNative(native *vpntunnel.Event) bool {
	if r == nil || native == nil || !r.emptyTLSFieldsPresent || !nativeNaturalTCPRetirement(*native) || !r.nativeClientPrefixDelivered(*native) ||
		r.Connect != nil || r.Protocol != "tls" || !r.TLSHandshakeComplete || !r.TLSRecordBoundaries || r.DecodedRequests != 0 || !r.Cancelled || r.Terminal != "tunnel_cancelled" || r.CloseError != "" ||
		!native.ClientStream.PrefixComplete || !r.Wire.PrefixComplete || !r.Wire.ReadEOF || r.Wire.ReadError != "" || r.WireReadErrors != 0 || r.HTTP1ReadInterruptWireErrors != 0 {
		return false
	}
	if !requiredJSONFields(r.HTTPRetirement, "sourceIOFenced", "sourceCloseAttempted", "sourceCloseCompleted", "sourceCancellationRetired", "sourceHandlersRetired",
		"applicationReadBytes", "applicationReadEOF", "protocolReadBytes", "protocolReadEOF", "protocolReadEOFBeforeLocalClose", "applicationHandoffBytes", "applicationDrainBytes", "applicationDrainAttempted", "applicationDrainEOF", "applicationTailBytes", "rawTailBytes", "rawDrainAttempted", "rawDrainEOF", "http1ReadInterruptCount", "httpHijackReadInterrupted", "httpHijackCompleted", "retiredInput") {
		return false
	}
	var http struct {
		IOFenced                        bool                       `json:"sourceIOFenced"`
		CloseAttempted                  bool                       `json:"sourceCloseAttempted"`
		CloseCompleted                  bool                       `json:"sourceCloseCompleted"`
		CancellationRetired             bool                       `json:"sourceCancellationRetired"`
		HandlersRetired                 bool                       `json:"sourceHandlersRetired"`
		ProtocolReadBytes               int64                      `json:"protocolReadBytes"`
		ProtocolReadEOF                 bool                       `json:"protocolReadEOF"`
		ProtocolReadEOFBeforeLocalClose bool                       `json:"protocolReadEOFBeforeLocalClose"`
		ApplicationDrainBytes           int64                      `json:"applicationDrainBytes"`
		ApplicationDrainAttempted       bool                       `json:"applicationDrainAttempted"`
		ApplicationDrainEOF             bool                       `json:"applicationDrainEOF"`
		RawDrainAttempted               bool                       `json:"rawDrainAttempted"`
		RawDrainEOF                     bool                       `json:"rawDrainEOF"`
		DrainError                      string                     `json:"drainError"`
		HTTP1ReadInterruptCount         int64                      `json:"http1ReadInterruptCount"`
		HTTPHijackReadInterrupted       bool                       `json:"httpHijackReadInterrupted"`
		HTTPHijackCompleted             bool                       `json:"httpHijackCompleted"`
		HTTP1RequestPrefix              json.RawMessage            `json:"http1RequestPrefix"`
		H2CUpgrade                      json.RawMessage            `json:"h2cUpgrade"`
		Connect                         json.RawMessage            `json:"httpConnectRetirement"`
		RetiredInput                    *retiredProtocolInputFacts `json:"retiredInput"`
		ProtocolTerminalFacts           json.RawMessage            `json:"protocolTerminalFacts"`
	}
	if contracts.DecodeJSON(r.HTTPRetirement, &http) != nil || !http.IOFenced || !http.CloseAttempted || !http.CloseCompleted || !http.CancellationRetired || !http.HandlersRetired || !http.ProtocolReadEOF || !http.ProtocolReadEOFBeforeLocalClose || http.HTTP1ReadInterruptCount != 0 || http.HTTPHijackReadInterrupted || http.HTTPHijackCompleted || len(http.H2CUpgrade) != 0 || len(http.Connect) != 0 {
		return false
	}
	p := r.RetiredInput
	if p == nil || !r.RetiredInputWireErrorsOwned || !verifyRetiredProtocolInput(p, r.TunnelID) || !reflect.DeepEqual(http.RetiredInput, p) || p.DomainID != r.TunnelID || p.Connect != nil || p.Wire != (inputCheckpointPrefix{Bytes: r.Wire.ReadBytes, SHA256: r.Wire.ReadSHA256}) || p.ReadEnd != "eof" || p.OwnedReadInterrupt || p.Read.Error != io.EOF.Error() || len(p.Publications) != 0 || p.TLS == nil || p.TLS.OwnedReadInterrupt || !p.TLS.PriorReadErrorsAbsent || p.TLS.HTTP1Interrupts != nil {
		return false
	}
	if http.ProtocolReadBytes > 0 {
		if p.HTTP2 == nil || p.HTTP2.PrefaceUnstarted ||
			!requiredJSONFields(r.HTTPRetirement, "applicationDrainBytes") ||
			http.ApplicationDrainBytes != 0 || !http.ApplicationDrainAttempted || !http.ApplicationDrainEOF ||
			!http.RawDrainAttempted || !http.RawDrainEOF || http.DrainError != "" {
			return false
		}
		// The framing owner's final snapshot and its joined reader must
		// describe the same complete control-only plaintext prefix.
		prefix := r.requestScope().verifiedHTTP2RequestPrefix(true, true, "")
		return prefix != nil && p.Client == (inputCheckpointPrefix{Bytes: prefix.ClientBytes, SHA256: prefix.ClientSHA256}) &&
			p.HTTP2.Frames.IncomingFrames == prefix.IncomingFrames
	}
	empty := inputCheckpointPrefix{Bytes: 0, SHA256: digest.Hash(nil)}
	if p.Client != empty || !r.emptyTLSApplicationDomain() {
		return false
	}
	// verifyRetiredProtocolInput joins the original parser/application/wire
	// tickets, record boundary and TLS EOF. Zero counters alone never suffice.
	if h1 := p.HTTP1; h1 != nil {
		return len(http.ProtocolTerminalFacts) == 0 && h1.ClientBytes == 0 && h1.ClientSHA256 == empty.SHA256 && h1.ParserConsumedBytes == 0 && h1.AdmittedRequests == 0 && h1.ReturnedRequests == 0 && h1.AbortedRequests == 0 && h1.UpgradedRequests == 0 && h1.ParsedRequests == 0
	}
	h2 := p.HTTP2
	if h2 == nil || !h2.PrefaceUnstarted || len(http.HTTP1RequestPrefix) != 0 || h2.ParsedSHA256 != "" || h2.AcknowledgedSHA256 != "" {
		return false
	}
	// The retired framing snapshot precedes the final IO error join. Its nil
	// RequestSourceError is not authority; the final terminal below must explicitly
	// report the joined empty source error and the same all-zero request inventory.
	if h2.Frames.RequestSourceError != nil && *h2.Frames.RequestSourceError != "" || h2.Frames.ProtocolError || len(h2.Frames.ProtocolErrors) != 0 || len(h2.Frames.ResponseProtocolErrors) != 0 || h2.Frames.ClientFrameBoundary || h2.Frames.LastFrameAcknowledged {
		return false
	}
	if !requiredJSONFields(http.ProtocolTerminalFacts, "clientPrefaceBytes", "clientPrefaceUnstarted", "frameBoundary", "goAwayLastStreamId", "incomingFrames", "lastFrameAcknowledged", "localGoAway", "outgoingFrames", "peerGoAway", "protocolError", "protocolErrors", "unfinishedStreams", "requestPrefix") {
		return false
	}
	var terminal struct {
		ClientPrefaceBytes     int             `json:"clientPrefaceBytes"`
		ClientPrefaceUnstarted bool            `json:"clientPrefaceUnstarted"`
		FrameBoundary          bool            `json:"frameBoundary"`
		GoAwayLastStreamID     uint32          `json:"goAwayLastStreamId"`
		IncomingFrames         int64           `json:"incomingFrames"`
		LastFrameAcknowledged  bool            `json:"lastFrameAcknowledged"`
		LocalGoAway            bool            `json:"localGoAway"`
		OutgoingFrames         int64           `json:"outgoingFrames"`
		PeerGoAway             bool            `json:"peerGoAway"`
		ProtocolError          bool            `json:"protocolError"`
		ProtocolErrors         map[string]int  `json:"protocolErrors"`
		UnfinishedStreams      int             `json:"unfinishedStreams"`
		RequestPrefix          json.RawMessage `json:"requestPrefix"`
	}
	if json.Unmarshal(http.ProtocolTerminalFacts, &terminal) != nil || terminal.ClientPrefaceBytes != 0 || !terminal.ClientPrefaceUnstarted || terminal.FrameBoundary || terminal.GoAwayLastStreamID != 0 || terminal.IncomingFrames != 0 || terminal.LastFrameAcknowledged || terminal.LocalGoAway || terminal.OutgoingFrames != 0 || terminal.PeerGoAway || terminal.ProtocolError || len(terminal.ProtocolErrors) != 0 || terminal.UnfinishedStreams != 0 || !requiredJSONFields(terminal.RequestPrefix,
		"producer", "clientBytes", "clientSha256", "clientPrefaceBytes", "incomingFrames", "clientFrameBoundary", "lastFrameAcknowledged", "admittedRequestStreams", "completedRequestStreams", "unfinishedRequestStreams", "unfinishedResponseStreams", "lastAdmittedStreamId", "streamFactsComplete", "unfinishedStreams", "protocolError", "protocolErrors", "requestProtocolErrors", "responseProtocolErrors", "requestSourceError") {
		return false
	}
	var frames http2RequestPrefixFacts
	if contracts.DecodeJSON(terminal.RequestPrefix, &frames) != nil || frames.RequestSourceError == nil || *frames.RequestSourceError != "" || frames.Producer != h2.Frames.Producer || frames.ClientBytes != 0 || frames.ClientSHA256 != empty.SHA256 || frames.ClientPrefaceBytes != 0 || frames.IncomingFrames != 0 || frames.ClientFrameBoundary || frames.LastFrameAcknowledged || frames.AdmittedRequestStreams != 0 || frames.CompletedRequestStreams != 0 || frames.UnfinishedRequestStreams != 0 || frames.UnfinishedResponseStreams != 0 || frames.LastAdmittedStreamID != 0 || !frames.StreamFactsComplete || len(frames.UnfinishedStreams) != 0 || frames.ProtocolError || len(frames.ProtocolErrors) != 0 || len(frames.RequestProtocolErrors) != 0 || len(frames.ResponseProtocolErrors) != 0 || frames.UpgradeRequest != nil {
		return false
	}
	return true
}
