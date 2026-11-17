package netplane

import (
	"bytes"
	"encoding/json"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/vpntunnel"
)

// The HTTP/1 owner parses only its retained original reader bytes, then compares
// that complete framing and metadata sequence with the actual handler receipts.
// A Flow count or an empty post-close drain alone cannot provide this proof.
func (r *tcpHostReceipt) http1RequestPrefix() *http1RequestPrefixFacts {
	return r.http1RequestPrefixBounded(nil, false)
}

// A cancelled response owner cannot prove transport success. A separate
// natural native terminal may, however, bound every original plaintext client
// byte. The caller additionally requires every parsed request to be a known
// nonmatch; this proof never excuses a missing matching request or response.
func (r *tcpHostReceipt) http1RequestPrefixWithNative(native *vpntunnel.Event) *http1RequestPrefixFacts {
	return r.http1RequestPrefixBounded(native, native != nil)
}

// A Mac host terminal can bound the request direction while the response owner
// was cancelled. Its caller must separately prove the complete native send
// frontier; this only qualifies the original HTTP parser's request domain.
func (r *tcpHostReceipt) http1RequestPrefixForHostTerminal() *http1RequestPrefixFacts {
	return r.http1RequestPrefixBounded(nil, true)
}

func (r *tcpHostReceipt) http1RequestPrefixBounded(native *vpntunnel.Event, requestBounded bool) *http1RequestPrefixFacts {
	nativeBound := native != nil
	// This is a finite request-domain proof, independently bounded by the
	// caller's natural Native or host direction. The idle error stays real.
	if requestBounded && r != nil && r.RetiredInput != nil && r.RetiredInput.IdleRead != nil {
		if nativeBound && (!nativeNaturalTCPRetirement(*native) || !r.nativeClientPrefixDelivered(*native)) {
			return nil
		}
		return r.http1IdleRetiredRequestPrefix()
	}
	if nativeBound && (r == nil || r.Connect != nil || r.Protocol != "http" || !r.Cancelled || r.Terminal != "tunnel_cancelled" ||
		!nativeNaturalTCPRetirement(*native) || !r.nativeClientPrefixDelivered(*native)) {
		return nil
	}
	if r == nil || native == nil && requestBounded && r.Connect != nil ||
		!requestBounded && (r.Cancelled || r.Terminal != "") ||
		requestBounded && (!r.Cancelled || r.Terminal != "tunnel_cancelled") || r.CloseError != "" ||
		(r.Protocol != "http" && r.Protocol != "tls") || !r.Wire.ReadEOF ||
		!requestBounded && r.Connect == nil && r.Wire.ReadError != "" ||
		requestBounded && native == nil && !r.http1HostReadErrorsOwned() ||
		r.Protocol == "tls" && (!r.TLSHandshakeComplete || !r.TLSRecordBoundaries) {
		return nil
	}
	if connect := r.Connect; connect != nil && (connect.Error != "" || !r.Wire.ReadEOFBeforeLocalClose ||
		connect.WireReadErrors < 0 || connect.WireReadErrors != connect.OwnedWireReadErrors ||
		(r.Wire.ReadError == "") != (connect.WireReadErrors == 0)) {
		return nil
	}
	scope := r.requestScope()
	if requestBounded && scope.Protocol == "tls" {
		// The host wire is encrypted and was bounded by the native carrier.
		// HTTP framing must use the original decrypted application observer,
		// not that wire's byte count or digest.
		var application struct {
			Bytes      int64                       `json:"applicationReadBytes"`
			SHA256     string                      `json:"http1ApplicationReadSha256"`
			NaturalEOF bool                        `json:"protocolReadEOFBeforeLocalClose"`
			Interrupts *tlsHTTP1InterruptInventory `json:"http1TLSInterrupts"`
		}
		if contracts.DecodeJSON(scope.HTTPRetirement, &application) != nil || application.Bytes <= 0 || !validLowerSHA256(application.SHA256) || !application.NaturalEOF {
			return nil
		}
		if r.WireReadErrors != 0 {
			joined := application.Interrupts
			if joined == nil || joined.DomainID != r.TunnelID || joined.WireErrors != uint64(r.WireReadErrors) ||
				!verifyTLSHTTP1InterruptInventory(joined, inputCheckpointPrefix{Bytes: r.Wire.ReadBytes, SHA256: r.Wire.ReadSHA256},
					inputCheckpointPrefix{Bytes: application.Bytes, SHA256: application.SHA256}) {
				return nil
			}
			errors := make([]string, 0, len(joined.Entries))
			for _, entry := range joined.Entries {
				errors = append(errors, entry.WireRead.Error)
			}
			if strings.Join(errors, "\n") != r.Wire.ReadError {
				return nil
			}
		}
		scope.Input.ReadBytes, scope.Input.ReadSHA256 = application.Bytes, application.SHA256
	}
	return scope.http1RequestPrefix(requestBounded, r.Connect)
}

// Only the original retired-input producer can qualify an idle timeout.
// Diagnostic text and the old idle-reader receipt cannot create this proof.
func (r *tcpHostReceipt) http1IdleRetiredRequestPrefix() *http1RequestPrefixFacts {
	if r == nil || r.Connect != nil || r.Protocol != "http" || !r.Cancelled || r.Terminal != "transparent_http_drain_failed" ||
		r.CloseError != "" || r.Wire == nil || !r.Wire.ReadEOF || !r.RetiredInputWireErrorsOwned {
		return nil
	}
	p := r.RetiredInput
	if p == nil || p.IdleRead == nil || !verifyRetiredProtocolInput(p, r.TunnelID) || p.DomainID != r.TunnelID ||
		p.Wire != (inputCheckpointPrefix{Bytes: r.Wire.ReadBytes, SHA256: r.Wire.ReadSHA256}) ||
		r.HTTP1ReadInterruptWireErrors != int64(len(p.ReadInterrupts)) {
		return nil
	}
	count, text := retiredReadInterruptErrorText(p)
	h := p.HTTP1
	if count != r.WireReadErrors || text != r.Wire.ReadError || h.AdmittedRequests != r.DecodedRequests ||
		h.ReturnedRequests < 0 || h.AbortedRequests < 0 || h.ReturnedRequests+h.AbortedRequests != h.AdmittedRequests {
		return nil
	}
	return h
}

// The original source counts every actual error. Only the same retirement's
// confirmed net/http background abort may explain all of them for a host
// request frontier; the full framing and retirement proof is still required.
func (r *tcpHostReceipt) http1HostReadErrorsOwned() bool {
	if r.WireReadErrors < 0 || r.WireReadErrors != r.HTTP1ReadInterruptWireErrors ||
		(r.Wire.ReadError == "") != (r.WireReadErrors == 0) ||
		!requiredJSONFields(r.HTTPRetirement, "http1ReadInterruptCount") {
		return false
	}
	var owner struct {
		HTTP1ReadInterruptCount int64 `json:"http1ReadInterruptCount"`
	}
	return contracts.DecodeJSON(r.HTTPRetirement, &owner) == nil && owner.HTTP1ReadInterruptCount == r.HTTP1ReadInterruptWireErrors
}

// A CONNECT child supplies its independently observed application input
// frontier to this same framing check.
func (scope requestProtocolScope) http1RequestPrefix(requestBounded bool, connect *httpConnectRequestFacts) *http1RequestPrefixFacts {
	var http struct {
		SourceIOFenced            bool            `json:"sourceIOFenced"`
		SourceCloseAttempted      bool            `json:"sourceCloseAttempted"`
		SourceCloseCompleted      bool            `json:"sourceCloseCompleted"`
		SourceCancellationRetired bool            `json:"sourceCancellationRetired"`
		SourceHandlersRetired     bool            `json:"sourceHandlersRetired"`
		ApplicationReadBytes      int64           `json:"applicationReadBytes"`
		ApplicationReadEOF        bool            `json:"applicationReadEOF"`
		ApplicationReadError      string          `json:"applicationReadError"`
		ProtocolReadBytes         int64           `json:"protocolReadBytes"`
		ApplicationDrainAttempted bool            `json:"applicationDrainAttempted"`
		ApplicationDrainEOF       bool            `json:"applicationDrainEOF"`
		ApplicationTailBytes      int64           `json:"applicationTailBytes"`
		ApplicationHandoffBytes   int64           `json:"applicationHandoffBytes"`
		ApplicationHandoffError   string          `json:"applicationHandoffError"`
		RawTailBytes              int64           `json:"rawTailBytes"`
		RawDrainAttempted         bool            `json:"rawDrainAttempted"`
		RawDrainEOF               bool            `json:"rawDrainEOF"`
		DrainError                string          `json:"drainError"`
		ActualCloseError          string          `json:"actualCloseError"`
		CloseContextError         string          `json:"closeContextError"`
		CarrierRetirementError    string          `json:"carrierRetirementError"`
		HTTP1ReadInterruptCount   int64           `json:"http1ReadInterruptCount"`
		HTTP1ReadInterruptError   string          `json:"http1ReadInterruptError"`
		HTTP1IdleRead             json.RawMessage `json:"http1IdleRead"`
		RequestPrefix             json.RawMessage `json:"http1RequestPrefix"`
		ProtocolTerminalFacts     struct {
			RequestPrefix json.RawMessage `json:"requestPrefix"`
		} `json:"protocolTerminalFacts"`
	}
	if contracts.DecodeJSON(scope.HTTPRetirement, &http) != nil {
		return nil
	}
	if (connect != nil || requestBounded) && (!http.SourceIOFenced || !http.SourceCloseAttempted || !http.SourceCloseCompleted ||
		!http.SourceCancellationRetired || !http.SourceHandlersRetired) {
		return nil
	}
	if requestBounded {
		var fields map[string]json.RawMessage
		if json.Unmarshal(scope.HTTPRetirement, &fields) != nil {
			return nil
		}
		for _, name := range []string{"sourceIOFenced", "sourceCloseAttempted", "sourceCloseCompleted", "sourceCancellationRetired", "sourceHandlersRetired", "http1ReadInterruptCount"} {
			if len(fields[name]) == 0 || bytes.Equal(fields[name], []byte("null")) {
				return nil
			}
		}
		// Only the exact net/http-owned abort diagnostic may accompany the native
		// natural frontier. A timeout itself never supplies that frontier.
		if http.HTTP1ReadInterruptCount < 0 ||
			scope.Input.ReadError != "" && (http.HTTP1ReadInterruptCount == 0 || scope.Input.ReadError != http.HTTP1ReadInterruptError) ||
			scope.Input.ReadError == "" && (http.HTTP1ReadInterruptCount != 0 || http.HTTP1ReadInterruptError != "") {
			return nil
		}
	}
	// An idle timeout remains a real transport diagnostic. Only its exact
	// server-owned proof plus a subsequently drained original source may
	// explain that error for request-domain coverage; other errors stay gaps.
	idleOwned := false
	if connect != nil && len(http.HTTP1IdleRead) != 0 {
		var idle http1IdleReadFacts
		var fields map[string]json.RawMessage
		if json.Unmarshal(http.HTTP1IdleRead, &fields) != nil {
			return nil
		}
		for _, name := range []string{"producer", "protocolBytes", "error"} {
			if len(fields[name]) == 0 || bytes.Equal(fields[name], []byte("null")) {
				return nil
			}
		}
		idleOwned = contracts.DecodeJSON(http.HTTP1IdleRead, &idle) == nil && idle.Producer == "go_http1_idle_reader_v1" &&
			idle.ProtocolBytes == http.ProtocolReadBytes && idle.Error != "" &&
			http.ApplicationReadError == idle.Error && http.DrainError == idle.Error
		if !idleOwned {
			return nil
		}
	}
	if !http.ApplicationReadEOF || !http.ApplicationDrainAttempted || !http.ApplicationDrainEOF ||
		scope.Protocol == "tls" && (!http.RawDrainAttempted || !http.RawDrainEOF) ||
		!idleOwned && http.ApplicationReadError != "" || http.ApplicationHandoffError != "" || http.ApplicationHandoffBytes != 0 ||
		http.ApplicationTailBytes != 0 || http.RawTailBytes != 0 || !idleOwned && http.DrainError != "" || http.ActualCloseError != "" ||
		http.CloseContextError != "" || http.CarrierRetirementError != "" || len(http.ProtocolTerminalFacts.RequestPrefix) != 0 {
		return nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(http.RequestPrefix, &fields) != nil {
		return nil
	}
	for _, name := range []string{"producer", "clientBytes", "clientSha256", "parserConsumedBytes", "requestBoundary", "parserAcknowledged", "admittedRequests", "returnedRequests", "parsedRequests", "acknowledgedSha256", "parsedSha256", "retainedComplete", "error"} {
		if len(fields[name]) == 0 || bytes.Equal(fields[name], []byte("null")) {
			return nil
		}
	}
	if connect != nil || requestBounded {
		for _, name := range []string{"abortedRequests", "upgradedRequests"} {
			if len(fields[name]) == 0 || bytes.Equal(fields[name], []byte("null")) {
				return nil
			}
		}
	}
	var prefix http1RequestPrefixFacts
	if contracts.DecodeJSON(http.RequestPrefix, &prefix) != nil || prefix.Producer != "go_http1_client_request_prefix_v1" ||
		!prefix.RetainedComplete || prefix.Error != "" || !prefix.RequestBoundary || !prefix.ParserAcknowledged ||
		connect != nil && (prefix.AbortedRequests != 0 || prefix.UpgradedRequests != 0) ||
		prefix.ClientBytes <= 0 || prefix.ClientBytes != prefix.ParserConsumedBytes ||
		prefix.ClientBytes != http.ProtocolReadBytes || prefix.ClientBytes != http.ApplicationReadBytes ||
		len(prefix.ClientSHA256) != 64 || strings.Trim(prefix.ClientSHA256, "0123456789abcdef") != "" ||
		prefix.AdmittedRequests <= 0 || !requestBounded && prefix.AdmittedRequests != prefix.ReturnedRequests ||
		prefix.AdmittedRequests != prefix.ParsedRequests || prefix.AdmittedRequests != scope.DecodedRequests ||
		len(prefix.AcknowledgedSHA256) != 64 || strings.Trim(prefix.AcknowledgedSHA256, "0123456789abcdef") != "" ||
		prefix.AcknowledgedSHA256 != prefix.ParsedSHA256 {
		return nil
	}
	if requestBounded && (prefix.ReturnedRequests < 0 || prefix.AbortedRequests < 0 || prefix.UpgradedRequests != 0 ||
		prefix.ReturnedRequests > prefix.AdmittedRequests || prefix.AbortedRequests != prefix.AdmittedRequests-prefix.ReturnedRequests ||
		prefix.ClientBytes != scope.Input.ReadBytes || prefix.ClientSHA256 != scope.Input.ReadSHA256) {
		return nil
	}
	return &prefix
}
