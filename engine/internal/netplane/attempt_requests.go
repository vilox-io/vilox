package netplane

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/store"
)

type requestEvaluation struct {
	request contracts.NetworkCapturedRequest
	matched bool
	pending bool
	// Only original method/URL/query/headers predicates can establish this;
	// a body-derived nonmatch cannot exclude an unfinished recording stream.
	metadataNonmatch bool
	order            int64
	bytes            int
}

func requestMatchRule(match contracts.NetworkRequestMatch) Rule {
	rule := Rule{ID: "request-query", Action: "pass", Host: match.Host, Path: match.Path, PathRegex: match.PathRegex, Method: match.Method, Query: match.Query, RequestHeaders: match.Headers, SchemaSources: match.SchemaSources, SchemaRoots: match.SchemaRoots, SchemaDescriptorBase64: match.SchemaDescriptorBase64}
	if len(match.Body.Fields) != 0 || len(match.Body.Arrays) != 0 {
		rule.RequestBody = &match.Body
	}
	return rule
}

func compileRequestPlan(ctx context.Context, pool *captureMemory, workspace string, match contracts.NetworkRequestMatch) (*rulePlan, error) {
	if len(match.Hosts) > 0 {
		if match.Host != "" || len(match.Hosts) > 16 {
			return nil, errors.New("NETWORK_REQUEST_HOSTS_INVALID")
		}
		seen := map[string]bool{}
		for _, host := range match.Hosts {
			key := canonicalRecordingPlanHost(host)
			if !validRecordingPlanMatchHost(host) || seen[key] {
				return nil, errors.New("NETWORK_REQUEST_HOSTS_INVALID")
			}
			seen[key] = true
		}
	}
	plan, err := compileRulePlan(ctx, pool, workspace, []Rule{requestMatchRule(match)})
	if err == nil {
		plan.requestHosts = slices.Clone(match.Hosts)
	}
	return plan, err
}

func requestHostsMatch(hosts []string, host string) bool {
	key := canonicalRecordingPlanHost(host)
	return slices.ContainsFunc(hosts, func(candidate string) bool {
		return canonicalRecordingPlanHost(candidate) == key
	})
}

func requestPlanExcludesHost(plan *rulePlan, host string) bool {
	if plan == nil || len(plan.rules) != 1 || host == "" {
		return false
	}
	if len(plan.requestHosts) != 0 {
		return !requestHostsMatch(plan.requestHosts, host)
	}
	return plan.rules[0].Host != "" && !strings.EqualFold(plan.rules[0].Host, host)
}

func flowFact(flow contracts.Flow) contracts.NetworkFlowFact {
	return contracts.NetworkFlowFact{FlowID: flow.FlowID, Method: flow.Method, URL: flow.URL, Status: flow.Status, RuleID: flow.RuleID, Lifecycle: flow.Lifecycle, Incomplete: flow.Incomplete, Truncated: flow.Truncated, Error: flow.Error, RuleRevision: flow.RuleRevision, RuleSnapshotID: flow.RuleSnapshotID, RulesHash: flow.RulesHash, RequestComplete: flow.RequestComplete, AppIdentity: flow.AppIdentity, SourceLevel: flow.SourceLevel}
}

func (n *Netplane) evaluateRequest(ctx context.Context, workspace string, flow contracts.Flow, plan *rulePlan, decode *contracts.NetworkCaptureDecode, requireBody bool) (requestEvaluation, error) {
	result := requestEvaluation{request: contracts.NetworkCapturedRequest{Flow: flowFact(flow), Headers: map[string][]string{}, Query: map[string][]string{}, EvidenceRefs: []string{}}}
	request, err := http.NewRequest(flow.Method, flow.URL, nil)
	if err != nil {
		return result, err
	}
	if len(plan.requestHosts) != 0 && !requestHostsMatch(plan.requestHosts, request.URL.Hostname()) {
		result.metadataNonmatch = true
		return result, nil
	}
	match := &requestMatch{request: request, patterns: plan.patterns}
	// Reject only metadata predicates whose original facts are already durable.
	metadataRule := plan.rules[0]
	metadataRule.RequestHeaders = nil
	if matched, _ := ruleMatch(metadataRule, match); !matched {
		result.metadataNonmatch = true
		return result, nil
	}
	if flow.ExchangeRef == "" {
		result.pending = true
		return result, nil
	}
	raw, _, release, err := n.Evidence.ReadOwned(ctx, flow.ExchangeRef, workspace)
	if err != nil {
		return result, err
	}
	defer release()
	var exchange contracts.NetworkExchange
	if err := contracts.DecodeJSON(raw, &exchange); err != nil {
		return result, err
	}
	if exchange.FlowID != flow.FlowID || exchange.Request.Method != flow.Method || exchange.Request.URL != flow.URL {
		return result, errors.New("NETWORK_FACT_EXCHANGE_MISMATCH")
	}
	request.Header = http.Header(exchange.Request.Headers)
	if matched, _ := ruleMatch(plan.rules[0], match); !matched {
		result.metadataNonmatch = true
		result.request.EvidenceRefs = append(result.request.EvidenceRefs, flow.ExchangeRef)
		return result, nil
	}
	u, err := url.Parse(flow.URL)
	if err != nil {
		return result, err
	}
	result.request.Headers, result.request.Query = exchange.Request.Headers, u.Query()
	result.request.EvidenceRefs = append(result.request.EvidenceRefs, flow.ExchangeRef)
	// Retain the committed stream prefix from this same flow publication.
	result.request.EvidenceRefs = append(result.request.EvidenceRefs, flow.StreamEvidenceRefs...)
	complete := flow.RequestComplete
	var body []byte
	if flow.RequestBodyRef != "" {
		body, _, releaseBody, e := n.Evidence.ReadOwned(ctx, flow.RequestBodyRef, workspace)
		if e != nil {
			return result, e
		}
		defer releaseBody()
		complete = complete && flow.RequestSize == strconv.Itoa(len(body)) && flow.RequestHash == digest.Hash(body)
		result.request.BodyBase64 = base64.StdEncoding.EncodeToString(body)
		result.request.EvidenceRefs = append(result.request.EvidenceRefs, flow.RequestBodyRef)
		if complete {
			return n.evaluateRequestBody(ctx, workspace, result, request, plan, body, decode, requireBody)
		}
	} else if flow.RequestSize != "0" && exchange.Request.ContentLength != "0" {
		complete = false
	}
	if plan.requestBody || requireBody {
		if !complete {
			result.pending = true
			return result, nil
		}
		return n.evaluateRequestBody(ctx, workspace, result, request, plan, body, decode, requireBody)
	}
	result.matched = true
	return result, nil
}

func (n *Netplane) evaluateRequestBody(ctx context.Context, workspace string, result requestEvaluation, request *http.Request, plan *rulePlan, body []byte, decode *contracts.NetworkCaptureDecode, requireBody bool) (requestEvaluation, error) {
	scope := &rewriteScope{pool: n.captureMemory, workspace: workspace}
	defer scope.close()
	if plan.requestBody {
		selected, err := plan.selectBody(ctx, &requestMatch{request: request, patterns: plan.patterns}, scope, body)
		if err != nil {
			return result, err
		}
		if selected == nil {
			return result, nil
		}
	}
	result.matched = true
	if !requireBody {
		return result, nil
	}
	decoded, err := n.decodeCapturedRequest(ctx, scope, body, request.Header, decode)
	if err != nil {
		return result, err
	}
	result.request.Decoded = decoded
	return result, nil
}

func (n *Netplane) decodeCapturedRequest(ctx context.Context, scope *rewriteScope, wire []byte, headers http.Header, options *contracts.NetworkCaptureDecode) (any, error) {
	format := "base64"
	if options != nil {
		format = options.Format
	} else if jsonMediaType(headers.Get("Content-Type")) {
		format = "json"
	} else if strings.HasPrefix(strings.ToLower(headers.Get("Content-Type")), "text/") {
		format = "text"
	}
	if format == "base64" {
		return nil, nil
	}
	body, err := scope.decode(ctx, wire, headers.Get("Content-Encoding"))
	if err != nil {
		return nil, err
	}
	if format == "text" {
		if !utf8.Valid(body) {
			return nil, errors.New("NETWORK_CAPTURE_TEXT_INVALID")
		}
		return string(body), nil
	}
	if format == "json" {
		if len(body) == 0 {
			return nil, nil
		}
		charge, err := jsonScratchBound(body)
		if err != nil {
			return nil, err
		}
		release, err := scope.scratch(charge)
		if err != nil {
			return nil, err
		}
		defer release()
		value, err := strictJSON(body)
		if err == nil && value == nil {
			return json.RawMessage("null"), nil
		}
		return value, err
	}
	if format != "protobuf" || options == nil || options.MessageType == "" || options.Framed == nil {
		return nil, errors.New("NETWORK_CAPTURE_DECODER_REQUIRED")
	}
	charge, err := protoSchemaCharge(options.SchemaSources, options.SchemaRoots, options.SchemaDescriptorBase64)
	if err != nil {
		return nil, err
	}
	if !n.ruleMemory.acquire(scope.workspace, charge) {
		return nil, errRuleMemory
	}
	defer n.ruleMemory.release(scope.workspace, charge)
	schemas, err := LoadProto(ctx, options.SchemaSources, options.SchemaRoots, options.SchemaDescriptorBase64)
	if err != nil {
		return nil, err
	}
	reservations := []func(){}
	defer func() {
		for _, release := range reservations {
			release()
		}
	}()
	decode := func(raw []byte) (any, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		release, err := scope.scratch(len(raw)*32 + 4096)
		if err != nil {
			return nil, err
		}
		reservations = append(reservations, release)
		encoded, err := schemas.ToJSON(options.MessageType, raw)
		if err != nil {
			return nil, err
		}
		bound, err := jsonScratchBound(encoded)
		if err != nil {
			return nil, err
		}
		release, err = scope.scratch(bound)
		if err != nil {
			return nil, err
		}
		reservations = append(reservations, release)
		return strictJSON(encoded)
	}
	if !*options.Framed {
		return decode(body)
	}
	decoded := []any{}
	decodedBytes := 0
	for len(body) > 0 {
		_, remaining, _, err := splitGRPCFrame(body)
		if err != nil {
			return nil, err
		}
		message, err := scope.decodeUnary(ctx, body[:len(body)-len(remaining)], headers.Get("Grpc-Encoding"))
		if err != nil {
			return nil, err
		}
		decodedBytes += len(message)
		if decodedBytes > maxCapturedBody {
			return nil, errGRPCSize
		}
		value, err := decode(message)
		if err != nil {
			return nil, err
		}
		decoded = append(decoded, value)
		body = remaining
	}
	return decoded, nil
}

func (n *Netplane) RequestAttempt(ctx context.Context, workspace, bindingID string, q contracts.AttemptNetRequestParams) (contracts.NetworkRequestResult, error) {
	if q.RecordingID != "" {
		return n.requestAttemptRecording(ctx, workspace, bindingID, q.RecordingID, q.Match)
	}
	times := int64(1)
	if q.Times != nil {
		times = *q.Times
	}
	return n.requestAttempt(ctx, workspace, bindingID, q.Match, times, q.TimeoutMs, nil, false)
}

func (n *Netplane) CaptureAttempt(ctx context.Context, workspace, bindingID string, q contracts.AttemptNetCaptureParams) (contracts.NetworkCapturedRequest, error) {
	result, err := n.requestAttempt(ctx, workspace, bindingID, q.Match, 1, q.TimeoutMs, q.Decode, true)
	if err != nil {
		return contracts.NetworkCapturedRequest{}, err
	}
	if len(result.Requests) == 0 {
		return contracts.NetworkCapturedRequest{}, errors.New("NETWORK_CAPTURE_TIMEOUT")
	}
	return result.Requests[0], nil
}

// Catch-up and each later read advance a durable event cursor. Wake is captured
// before querying, so publication between the read and wait cannot be lost.
func (n *Netplane) requestAttempt(ctx context.Context, workspace, bindingID string, match contracts.NetworkRequestMatch, times int64, timeout *int64, decode *contracts.NetworkCaptureDecode, capture bool) (contracts.NetworkRequestResult, error) {
	result := contracts.NetworkRequestResult{BindingID: bindingID, Requests: []contracts.NetworkCapturedRequest{}, Complete: true}
	readOnly := timeout != nil && *timeout == 0
	if decode != nil && decode.Format == "protobuf" && (decode.MessageType == "" || decode.Framed == nil) {
		return result, errors.New("NETWORK_CAPTURE_DECODER_REQUIRED")
	}
	if timeout != nil && *timeout > int64((1<<63-1)/time.Millisecond) {
		return result, errors.New("NETWORK_REQUEST_TIMEOUT_UNREPRESENTABLE")
	}
	plan, err := compileRequestPlan(ctx, n.ruleMemory, workspace, match)
	if err != nil {
		return result, err
	}
	defer plan.close()
	binding, _, err := n.lockAttemptBinding(ctx, workspace, bindingID)
	if err != nil {
		return result, err
	}
	binding.admission.Unlock()
	readCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(binding.ctx, cancel)
	defer stop()
	var nativeCapture bool
	if !readOnly {
		nativeCapture, err = n.AttemptCaptureRequired(readCtx, workspace, bindingID)
		if err != nil {
			result.Complete = false
			return result, err
		}
	}
	queryCtx := readCtx
	if timeout != nil && *timeout > 0 {
		var stopBudget context.CancelFunc
		queryCtx, stopBudget = context.WithTimeout(readCtx, time.Duration(*timeout)*time.Millisecond)
		defer stopBudget()
	}
	queryError := func(err error) (contracts.NetworkRequestResult, error) {
		if nativeCapture {
			result.Complete = false
		}
		if readCtx.Err() != nil {
			return result, readCtx.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) && errors.Is(queryCtx.Err(), context.DeadlineExceeded) {
			// A deadline during catch-up cannot prove that the current range
			// was completely evaluated. Retain the last finished facts only.
			result.Complete = false
			if result.ReadAt == "" {
				result.ReadAt = store.Now()
			}
			return result, nil
		}
		return result, err
	}
	evaluated := map[string]requestEvaluation{}
	var after int64
	retainedBytes := 0
	for {
		wake := n.DB.Wake()
		hostChangedDuringSync := false
		_, _, err := n.DB.Snapshot(queryCtx, func(read context.Context) (any, error) {
			guards, err := n.attemptScopeGuards(read, workspace, binding)
			if err != nil {
				return nil, err
			}
			if readOnly {
				// The ordinary native barrier checks these owners through its
				// carrier. A committed-only read checks the same DB guards here.
				for _, guard := range guards {
					var raw json.RawMessage
					var revision int64
					if guard.Workspace == "" {
						revision, err = n.DB.Get(read, guard.Kind, guard.ID, &raw)
					} else {
						revision, err = n.DB.GetInWorkspace(read, guard.Kind, guard.ID, guard.Workspace, &raw)
					}
					if err != nil {
						return nil, err
					}
					if guard.Expected != nil && revision != *guard.Expected {
						return nil, store.ErrConflict
					}
					if guard.Check != nil {
						if err := guard.Check(raw); err != nil {
							return nil, err
						}
					}
				}
				nativeCapture, err = n.AttemptCaptureRequired(read, workspace, bindingID)
				if err != nil {
					result.Complete = false
					return nil, err
				}
			}
			for {
				changes, cursor, more, err := n.DB.NetworkFlowChanges(read, workspace, bindingID, after, 100)
				if err != nil {
					return nil, err
				}
				for _, change := range changes {
					var flow contracts.Flow
					if err := contracts.DecodeJSON(change.Body, &flow); err != nil {
						return nil, err
					}
					if flow.BindingID != bindingID {
						return nil, errors.New("NETWORK_FACT_BINDING_MISMATCH")
					}
					value, err := n.evaluateRequest(read, workspace, flow, plan, decode, capture)
					if err != nil {
						return nil, err
					}
					if previous, ok := evaluated[flow.FlowID]; ok {
						retainedBytes -= previous.bytes
						value.order = previous.order
					} else {
						value.order = change.Order
					}
					if value.matched {
						encoded, err := json.Marshal(value.request)
						if err != nil {
							return nil, err
						}
						value.bytes = len(encoded)
						retainedBytes += value.bytes
						if retainedBytes > contracts.RPCResponseBytes {
							return nil, errors.New("NETWORK_REQUEST_RESULT_TOO_LARGE")
						}
					}
					if value.matched || value.pending {
						evaluated[flow.FlowID] = value
					} else {
						delete(evaluated, flow.FlowID)
					}
				}
				after = cursor
				if !more {
					result.ReadAt = store.Now()
					return nil, nil
				}
			}
		})
		if err != nil {
			return queryError(err)
		}
		result.Requests, result.Count, result.Complete = []contracts.NetworkCapturedRequest{}, 0, true
		ordered := []requestEvaluation{}
		for _, value := range evaluated {
			result.Complete = result.Complete && !value.pending
			if value.matched {
				ordered = append(ordered, value)
			}
		}
		sort.Slice(ordered, func(i, j int) bool { return ordered[i].order < ordered[j].order })
		for _, value := range ordered {
			result.Requests = append(result.Requests, value.request)
		}
		result.Count = int64(len(result.Requests))
		if nativeCapture {
			if readOnly {
				// A zero-wait read returns only committed facts from this
				// snapshot; it has not synchronized the native producer.
				result.Complete = false
			} else {
				wake, hostChangedDuringSync, err = n.syncAttemptCaptureFacts(queryCtx, workspace, binding, after)
				if err != nil {
					return queryError(err)
				}
			}
		}
		encoded, err := json.Marshal(result)
		if err != nil {
			return queryError(err)
		}
		if len(encoded) > contracts.RPCResponseBytes {
			return queryError(errors.New("NETWORK_REQUEST_RESULT_TOO_LARGE"))
		}
		if err := queryCtx.Err(); err != nil {
			return queryError(err)
		}
		// Count includes only proven matches, never pending candidates.
		if capture && (result.Count > 0 || readOnly) || !capture && (times == 0 || readOnly || result.Count >= times) {
			return result, nil
		}
		if hostChangedDuringSync {
			continue
		}
		select {
		case <-queryCtx.Done():
			// Only this query's expired budget can return partial facts. The
			// owner cancellation and native producer errors still propagate;
			// an expired context cannot synchronize another journal prefix.
			return queryError(queryCtx.Err())
		case <-wake:
		}
	}
}

// Freeze host facts first, then synchronize the native producer's finite
// journal prefix. Newer host facts belong to the next read. Capturing Wake
// after synchronization closes the corresponding lost-wake window.
func (n *Netplane) syncAttemptCaptureFacts(ctx context.Context, workspace string, binding *runtimeBinding, cursor int64) (wake <-chan struct{}, hostChanged bool, err error) {
	err = n.SyncAttemptCapture(ctx, workspace, binding.Info.BindingID)
	if err != nil {
		return nil, false, err
	}
	wake = n.DB.Wake()
	live, _, err := n.lockAttemptBinding(ctx, workspace, binding.Info.BindingID)
	if err != nil {
		return wake, false, err
	}
	live.admission.Unlock()
	if live != binding {
		return wake, false, errors.New("NETWORK_FACT_BINDING_MISMATCH")
	}
	_, _, err = n.DB.Snapshot(ctx, func(read context.Context) (any, error) {
		if _, err := n.attemptScopeGuards(read, workspace, binding); err != nil {
			return nil, err
		}
		changes, _, _, err := n.DB.NetworkFlowChanges(read, workspace, binding.Info.BindingID, cursor, 1)
		if err != nil {
			return nil, err
		}
		hostChanged = len(changes) != 0
		return nil, nil
	})
	return wake, hostChanged, err
}
