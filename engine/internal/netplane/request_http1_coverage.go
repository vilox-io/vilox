package netplane

import (
	"bytes"
	"encoding/json"
	"strings"

	"dev.vilox/engine/internal/contracts"
)

// The HTTP/1 owner parses only its retained original reader bytes, then compares
// that complete framing and metadata sequence with the actual handler receipts.
// A Flow count or an empty post-close drain alone cannot provide this proof.
func (r *tcpHostReceipt) http1RequestPrefix() *http1RequestPrefixFacts {
	if r == nil || r.Cancelled || r.CloseError != "" || r.Terminal != "" ||
		(r.Protocol != "http" && r.Protocol != "tls") || !r.Wire.ReadEOF || r.Wire.ReadError != "" ||
		r.Protocol == "tls" && (!r.TLSHandshakeComplete || !r.TLSRecordBoundaries) {
		return nil
	}
	var http struct {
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
		RequestPrefix             json.RawMessage `json:"http1RequestPrefix"`
		ProtocolTerminalFacts     struct {
			RequestPrefix json.RawMessage `json:"requestPrefix"`
		} `json:"protocolTerminalFacts"`
	}
	if contracts.DecodeJSON(r.HTTPRetirement, &http) != nil || !http.ApplicationReadEOF || !http.ApplicationDrainAttempted || !http.ApplicationDrainEOF ||
		r.Protocol == "tls" && (!http.RawDrainAttempted || !http.RawDrainEOF) ||
		http.ApplicationReadError != "" || http.ApplicationHandoffError != "" || http.ApplicationHandoffBytes != 0 ||
		http.ApplicationTailBytes != 0 || http.RawTailBytes != 0 || http.DrainError != "" || http.ActualCloseError != "" ||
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
	var prefix http1RequestPrefixFacts
	if contracts.DecodeJSON(http.RequestPrefix, &prefix) != nil || prefix.Producer != "go_http1_client_request_prefix_v1" ||
		!prefix.RetainedComplete || prefix.Error != "" || !prefix.RequestBoundary || !prefix.ParserAcknowledged ||
		prefix.ClientBytes <= 0 || prefix.ClientBytes != prefix.ParserConsumedBytes ||
		prefix.ClientBytes != http.ProtocolReadBytes || prefix.ClientBytes != http.ApplicationReadBytes ||
		len(prefix.ClientSHA256) != 64 || strings.Trim(prefix.ClientSHA256, "0123456789abcdef") != "" ||
		prefix.AdmittedRequests <= 0 || prefix.AdmittedRequests != prefix.ReturnedRequests ||
		prefix.AdmittedRequests != prefix.ParsedRequests || prefix.AdmittedRequests != r.DecodedRequests ||
		len(prefix.AcknowledgedSHA256) != 64 || strings.Trim(prefix.AcknowledgedSHA256, "0123456789abcdef") != "" ||
		prefix.AcknowledgedSHA256 != prefix.ParsedSHA256 {
		return nil
	}
	return &prefix
}
