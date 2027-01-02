// Package flowmatch classifies captured traffic flows against an authored
// network match. It is pure computation: callers supply flow summaries and,
// when a match needs request-head or body facts, an explicit detail lookup
// callback. It holds no scheduler, capture controller, device or storage
// state.
package flowmatch

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/netplane"
)

// Certainty is the evidence conclusion for one flow after every authored
// match dimension has been evaluated.
type Certainty int

const (
	// Nonmatch is definite negative evidence: a complete head fact or body
	// shape excluded the flow.
	Nonmatch Certainty = iota
	// Match is a definite positive match on complete request evidence.
	Match
	// Uncertain means the flow may match but the available evidence cannot
	// decide it: a pending capture, truncated or unreadable detail, or a body
	// matcher error.
	Uncertain
)

// Scan is the classification of a window of terminal flow summaries. Verified
// holds flows whose every authored dimension was evaluated against complete
// request evidence; Unverifiable holds flows that could still be matches but
// whose evidence is incomplete or unreadable. WindowIncomplete records
// evidence loss in the capture range itself, distinct from one flow's
// Incomplete or Truncated state: the current capture plane exposes that loss
// when a published flow summary can no longer be reread as its immutable
// detail; unknown raw transports are outside the facts available to this
// layer.
type Scan struct {
	Verified         []netplane.FlowSummary
	Unverifiable     []netplane.FlowSummary
	WindowIncomplete bool
}

// ScanNetworkFlows classifies summary-matched terminal flows before any
// assertion counts them. A flow is verified only when every authored match
// dimension could be evaluated against complete request evidence. Truncated
// or interrupted captures, and flows whose archived detail cannot be read,
// remain candidates: they are neither positive evidence nor definite
// nonmatches, so absence and exact-count assertions must treat them as an
// evidence gap instead of silently dropping them.
func ScanNetworkFlows(ctx context.Context, flows []netplane.FlowSummary, match map[string]any, detail func(string) (netplane.Flow, error)) Scan {
	return ScanNetworkFlowsTraced(ctx, flows, match, detail, nil, nil)
}

// ScanNetworkFlowsTraced is ScanNetworkFlows plus an optional decision
// recorder. The trace only observes the branch each flow actually took; it
// adds no reads, decodes, or retries, and changes no outcome.
func ScanNetworkFlowsTraced(ctx context.Context, flows []netplane.FlowSummary, match map[string]any, detail func(string) (netplane.Flow, error), trace *Tracer, collect func(netplane.FlowSummary, netplane.Flow)) Scan {
	scan := Scan{Verified: []netplane.FlowSummary{}, Unverifiable: []netplane.FlowSummary{}}
	for _, flow := range flows {
		captured, certainty, dimension := InspectFlow(ctx, flow, match, detail)
		switch certainty {
		case Nonmatch:
			trace.Decide(flow, "rejected", dimension)
			continue
		case Uncertain:
			scan.WindowIncomplete = scan.WindowIncomplete || dimension == "detail"
			scan.Unverifiable = append(scan.Unverifiable, flow)
			trace.Decide(flow, "uncertain", dimension)
			continue
		}
		if flow.Incomplete || flow.Truncated {
			scan.Unverifiable = append(scan.Unverifiable, flow)
			trace.Decide(flow, "uncertain", "capture")
			continue
		}
		scan.Verified = append(scan.Verified, flow)
		trace.Decide(flow, "matched", "")
		if collect != nil {
			collect(flow, captured)
		}
	}
	return scan
}

// InspectFlow classifies one flow summary against the authored match. It
// returns the captured detail when the callback supplied one, the certainty,
// and the dimension that decided a nonmatch or left the flow uncertain ("" for
// a definite match). The detail callback is consulted only after the summary
// head dimensions pass and the flow is no longer open; a nil callback means
// detail is unavailable, which only matters when the match needs request
// headers or body evidence.
func InspectFlow(ctx context.Context, flow netplane.FlowSummary, match map[string]any, detail func(string) (netplane.Flow, error)) (netplane.Flow, Certainty, string) {
	captured, certainty, dimension, _ := InspectCapture(ctx, flow, match, detail)
	return captured, certainty, dimension
}

// InspectCapture also returns the cause of a failed body match. A capture
// needs that error immediately. Counting a window still needs all candidates,
// including flows whose bodies could not be evaluated.
func InspectCapture(ctx context.Context, flow netplane.FlowSummary, match map[string]any, detail func(string) (netplane.Flow, error)) (netplane.Flow, Certainty, string, error) {
	if dimension := RejectDimension(flow, match); dimension != "" {
		return netplane.Flow{}, Nonmatch, dimension, nil
	}
	if flow.Lifecycle == "open" {
		return netplane.Flow{}, Uncertain, "capture", nil
	}
	if detail == nil {
		if needsFlowDetail(match) {
			return netplane.Flow{}, Uncertain, "detail", nil
		}
		return netplane.Flow{}, Match, "", nil
	}
	captured, err := detail(flow.FlowID)
	if err != nil {
		return netplane.Flow{}, Uncertain, "detail", nil
	}
	certainty, dimension, err := classifyFlowDetail(ctx, captured, match)
	return captured, certainty, dimension, err
}

// ClassifyFlowDetail preserves definite negative evidence while keeping
// unreadable body evidence distinct. Query and header fields are complete
// request-head facts even when a response body was later truncated, so their
// mismatch still excludes the flow. A body shape can only decide on complete,
// decodable request bytes; truncation, interruption, decode failure or a body
// matcher error leaves the flow as a possible match rather than absent
// evidence. The returned string names the dimension that decided a nonmatch
// or left the flow uncertain; it is "" for a definite match.
func ClassifyFlowDetail(ctx context.Context, flow netplane.Flow, match map[string]any) (Certainty, string) {
	certainty, dimension, _ := classifyFlowDetail(ctx, flow, match)
	return certainty, dimension
}

func classifyFlowDetail(ctx context.Context, flow netplane.Flow, match map[string]any) (Certainty, string, error) {
	if dimension := flowHeadRejectDimension(flow, match); dimension != "" {
		return Nonmatch, dimension, nil
	}
	if body, ok := match["body"].(map[string]any); ok {
		if flow.Truncated || flow.Incomplete {
			return Uncertain, "body", nil
		}
		matched, err := requestBodyMatchEvidence(ctx, flow, body, match)
		if err != nil {
			return Uncertain, "body", err
		}
		if !matched {
			return Nonmatch, "body", nil
		}
	}
	return Match, "", nil
}

// RejectDimension returns the summary dimension that definitely excludes the
// flow, or "" when the head dimensions available on the summary pass. The
// exact URL is available on first publication, so a query mismatch can
// exclude even a still pending request. Only the dimension name is returned;
// no declared or captured values belong in a trace.
func RejectDimension(flow netplane.FlowSummary, match map[string]any) string {
	if host := getString(match, "host"); host != "" && !MatchesHost(flow.URL, host) {
		return "host"
	}
	if hosts, ok := match["hosts"].([]any); ok && len(hosts) > 0 {
		allowed := false
		for _, raw := range hosts {
			host, _ := raw.(string)
			if host != "" && MatchesHost(flow.URL, host) {
				allowed = true
				break
			}
		}
		if !allowed {
			return "hosts"
		}
	}
	if method := getString(match, "method"); method != "" && !strings.EqualFold(flow.Method, method) {
		return "method"
	}
	parsed, err := url.Parse(flow.URL)
	if err != nil {
		return "url"
	}
	if path := getString(match, "path"); path != "" && parsed.Path != path {
		return "path"
	}
	if pattern := getString(match, "pathRegex"); pattern != "" {
		compiled, err := regexp.Compile(pattern)
		if err != nil || !compiled.MatchString(parsed.Path) {
			return "pathRegex"
		}
	}
	if query, ok := match["query"].(map[string]any); ok {
		values := parsed.Query()
		for key, raw := range query {
			want, _ := raw.(string)
			if !slices.Contains(values[key], want) {
				return "query"
			}
		}
	}
	return ""
}

// MatchesHost reports whether the URL hostname equals host, ignoring case.
func MatchesHost(raw, host string) bool {
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return strings.EqualFold(parsed.Hostname(), host)
}

// CapturedBodyBytes returns the raw bytes of a captured body field, decoding
// base64 when the capture plane marked the string as encoded.
func CapturedBodyBytes(body string, encoded bool) ([]byte, error) {
	if body == "" {
		return nil, nil
	}
	if !encoded {
		return []byte(body), nil
	}
	return base64.StdEncoding.DecodeString(body)
}

// LoadProto compiles the proto schema declared by the schemaSources,
// schemaRoots and schemaDescriptorBase64 fields of an authored match or field
// query params object.
func LoadProto(ctx context.Context, fields map[string]any) (*netplane.Schemas, error) {
	sources, roots, descriptor := schemaSelection(fields)
	return netplane.LoadProto(ctx, sources, roots, descriptor)
}

func schemaSelection(fields map[string]any) (map[string]string, []string, string) {
	descriptor, _ := fields["schemaDescriptorBase64"].(string)
	return stringMap(fields["schemaSources"]), stringList(fields["schemaRoots"]), descriptor
}

func needsFlowDetail(match map[string]any) bool {
	return match["headers"] != nil || match["body"] != nil
}

func flowHeadRejectDimension(flow netplane.Flow, match map[string]any) string {
	if headers, ok := match["headers"].(map[string]any); ok {
		for key, raw := range headers {
			want, _ := raw.(string)
			matched := false
			for name, value := range flow.RequestHeaders {
				if strings.EqualFold(name, key) && value == want {
					matched = true
					break
				}
			}
			if !matched {
				return "headers"
			}
		}
	}
	return ""
}

// requestBodyMatchEvidence applies one authored body shape to a captured request.
// Match the same HTTP content or unary payload the proxy used for mocks.
func requestBodyMatchEvidence(ctx context.Context, flow netplane.Flow, shape map[string]any, match map[string]any) (bool, error) {
	if flow.RequestBody == "" {
		return false, nil
	}
	encoded, err := json.Marshal(shape)
	if err != nil {
		return false, err
	}
	var spec contracts.RequestBodyMatch
	if err := json.Unmarshal(encoded, &spec); err != nil {
		return false, err
	}
	if flow.Grpc && flow.RequestDecoded {
		return decodedRequestBodyMatches(ctx, flow.RequestBody, &spec, match)
	}
	content, err := CapturedBodyBytes(flow.RequestBody, flow.RequestBodyBase64)
	if err != nil {
		return false, &netplane.RequestBodyError{Cause: err}
	}
	payload, err := flow.RequestPayload(content, nil)
	if err != nil {
		return false, &netplane.RequestBodyError{Cause: err}
	}
	sources, roots, descriptor := schemaSelection(match)
	return netplane.MatchBodyShape(ctx, &spec, sources, roots, descriptor, payload)
}

// decodedRequestBodyMatches matches a proto shape against a request body the
// capture plane already decoded into its protojson frame array. Those bytes
// are not wire data, so the unary wire reduction cannot apply; the single
// frame is converted back to its proto payload through the declared schema and
// matched with the exact same MatchBodyShape semantics as a wire capture.
func decodedRequestBodyMatches(ctx context.Context, body string, spec *contracts.RequestBodyMatch, match map[string]any) (bool, error) {
	var frames []json.RawMessage
	if err := json.Unmarshal([]byte(body), &frames); err != nil {
		return false, &netplane.RequestBodyError{Cause: err}
	}
	if len(frames) != 1 {
		return false, nil
	}
	schemas, err := LoadProto(ctx, match)
	if err != nil {
		return false, err
	}
	payload, err := schemas.FromJSON(spec.MessageType, frames[0])
	if err != nil {
		return false, err
	}
	sources, roots, descriptor := schemaSelection(match)
	return netplane.MatchBodyShape(ctx, spec, sources, roots, descriptor, payload)
}

func getString(params map[string]any, key string) string {
	value, _ := params[key].(string)
	return value
}

func stringMap(raw any) map[string]string {
	object, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	values := make(map[string]string, len(object))
	for key, value := range object {
		text, _ := value.(string)
		values[key] = text
	}
	return values
}

func stringList(raw any) []string {
	items, ok := raw.([]any)
	if !ok {
		return nil
	}
	values := make([]string, 0, len(items))
	for _, item := range items {
		text, _ := item.(string)
		values = append(values, text)
	}
	return values
}
