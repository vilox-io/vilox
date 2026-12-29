package orchestrator

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/casepkg"
	"github.com/vilox-io/vilox/engine/internal/extensions"
	"github.com/vilox-io/vilox/engine/internal/netplane"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	"github.com/vilox-io/vilox/engine/internal/store"
	"github.com/vilox-io/vilox/sdk/stream"
)

type networkRecordingState struct {
	mu         sync.Mutex
	id         string
	afterSeq   int64
	throughSeq int64
	startedAt  string
	stoppedAt  string
	state      string
	match      map[string]any
	count      int64
	members    []netplane.FlowSummary
	trace      *contracts.NetworkTrace
}

func (c *cellRun) recording(id string) *networkRecordingState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.recordings[id]
}

func (c *cellRun) rawAttemptFlow(id string) (netplane.Flow, error) {
	return c.o.Net.AttemptFlow(c.workspaceID, c.device.DeviceID, c.attemptID, id, c.cell.ReadFlowArtifact)
}

func (c *cellRun) flowDetail(id string) (netplane.Flow, error) {
	flow, err := c.rawAttemptFlow(id)
	if err != nil {
		return netplane.Flow{}, err
	}
	return c.o.Net.PresentFlow(c.workspaceID, flow), nil
}

// ensureNetworkCapture enters the batch-owned capture path for an operation
// whose network semantics require interception. The recording-prefix entry has
// no batch closure because it already owns an explicit capture session; there
// the existing device proxy is enough and this helper preserves that legacy
// entry point. Traffic before the first lazy operation cannot be reconstructed
// and is not backfilled into the attempt window.
func (c *cellRun) ensureNetworkCapture(ctx context.Context) (string, error) {
	if c.ensureCapture == nil {
		proxy := c.o.Net.DeviceProxy(c.device.DeviceID)
		if proxy == "" {
			return "", errors.New("CAPTURE_UNAVAILABLE")
		}
		return proxy, nil
	}
	return c.ensureCapture(ctx)
}

func (o *Orchestrator) networkRecordStart(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	if o.Net == nil {
		return stepOutcome{Err: errors.New("CAPTURE_UNAVAILABLE")}
	}
	if _, err := c.ensureNetworkCapture(ctx); err != nil {
		return stepOutcome{Err: err}
	}
	recording := &networkRecordingState{
		id:        store.ID("recording"),
		afterSeq:  o.Net.FlowCursor(c.workspaceID),
		startedAt: time.Now().UTC().Format(time.RFC3339Nano),
		state:     "recording",
		match:     object(params, "match"),
	}
	value := networkRecordingValue(c, recording)
	c.mu.Lock()
	c.recordings[recording.id] = recording
	c.mu.Unlock()
	return stepOutcome{Value: value}
}

func (o *Orchestrator) networkRecordStop(c *cellRun, params map[string]any) stepOutcome {
	if o.Net == nil {
		return stepOutcome{Err: errors.New("CAPTURE_UNAVAILABLE")}
	}
	id := getString(params, "recordingId")
	if id == "" {
		return stepOutcome{Err: errors.New("RECORDING_ID_REQUIRED")}
	}
	recording := c.recording(id)
	if recording == nil {
		return stepOutcome{Err: errors.New("NETWORK_RECORDING_NOT_FOUND")}
	}
	recording.mu.Lock()
	defer recording.mu.Unlock()
	if recording.state == "recording" {
		terminal, pending := o.Net.AttemptFlows(c.device.DeviceID, recording.afterSeq)
		recording.throughSeq = max(recording.afterSeq, lastFlowSeq(terminal), lastFlowSeq(pending))
		recording.stoppedAt = time.Now().UTC().Format(time.RFC3339Nano)
		// A late finish cannot admit a pre-window request or resolve one
		// that was still pending at stop. Only retain summaries, never bodies.
		window := slices.DeleteFunc(pending, func(flow netplane.FlowSummary) bool {
			return flow.FirstSeq <= recording.afterSeq
		})
		for _, flow := range terminal {
			if flow.FirstSeq > recording.afterSeq {
				window = append(window, flow)
			}
		}
		trace := newNetworkTracer(recording.match)
		scan := scanNetworkFlowsTraced(context.Background(), window, recording.match, c.rawAttemptFlow, trace, nil)
		recording.members = scan.verified
		recording.count = int64(len(scan.verified))
		recording.state = "complete"
		if len(scan.unverifiable) != 0 || scan.windowIncomplete {
			recording.state = "incomplete"
			for _, flow := range scan.unverifiable {
				flow.Incomplete = true
				recording.members = append(recording.members, flow)
			}
		}
		slices.SortFunc(recording.members, func(a, b netplane.FlowSummary) int {
			return cmp.Compare(a.FirstSeq, b.FirstSeq)
		})
		recording.trace = trace.finalize(recording.afterSeq, recording.throughSeq, recording.state == "complete", recording.startedAt, recording.stoppedAt)
	}
	return stepOutcome{Value: networkRecordingValue(c, recording), Network: recording.trace}
}

type networkFlowScan struct {
	verified     []netplane.FlowSummary
	unverifiable []netplane.FlowSummary
	// windowIncomplete records evidence loss in the capture range itself,
	// distinct from one flow's Incomplete or Truncated state. The current
	// capture plane exposes that loss when a published flow summary can no
	// longer be reread as its immutable detail; unknown raw transports are
	// outside the facts available to this layer.
	windowIncomplete bool
}

// scanNetworkFlows classifies summary-matched terminal flows before any
// assertion counts them. A flow is verified only when every authored match
// dimension could be evaluated against complete request evidence. Truncated
// or interrupted captures, and flows whose archived detail cannot be read,
// remain candidates: they are neither positive evidence nor definite
// nonmatches, so absence and exact-count assertions must treat them as an
// evidence gap instead of silently dropping them.
func scanNetworkFlows(ctx context.Context, flows []netplane.FlowSummary, match map[string]any, detail func(string) (netplane.Flow, error)) networkFlowScan {
	return scanNetworkFlowsTraced(ctx, flows, match, detail, nil, nil)
}

// scanNetworkFlowsTraced is scanNetworkFlows plus an optional decision
// recorder. The trace only observes the branch each flow actually took; it
// adds no reads, decodes, or retries, and changes no outcome.
func scanNetworkFlowsTraced(ctx context.Context, flows []netplane.FlowSummary, match map[string]any, detail func(string) (netplane.Flow, error), trace *networkTracer, collect func(netplane.FlowSummary, netplane.Flow)) networkFlowScan {
	scan := networkFlowScan{verified: []netplane.FlowSummary{}, unverifiable: []netplane.FlowSummary{}}
	for _, flow := range flows {
		captured, certainty, dimension := inspectFlow(ctx, flow, match, detail)
		switch certainty {
		case flowDetailNonmatch:
			trace.decide(flow, "rejected", dimension)
			continue
		case flowDetailUncertain:
			scan.windowIncomplete = scan.windowIncomplete || dimension == "detail"
			scan.unverifiable = append(scan.unverifiable, flow)
			trace.decide(flow, "uncertain", dimension)
			continue
		}
		if flow.Incomplete || flow.Truncated {
			scan.unverifiable = append(scan.unverifiable, flow)
			trace.decide(flow, "uncertain", "capture")
			continue
		}
		scan.verified = append(scan.verified, flow)
		trace.decide(flow, "matched", "")
		if collect != nil {
			collect(flow, captured)
		}
	}
	return scan
}

func inspectFlow(ctx context.Context, flow netplane.FlowSummary, match map[string]any, detail func(string) (netplane.Flow, error)) (netplane.Flow, flowDetailCertainty, string) {
	if dimension := flowRejectDimension(flow, match); dimension != "" {
		return netplane.Flow{}, flowDetailNonmatch, dimension
	}
	if flow.Lifecycle == "open" {
		return netplane.Flow{}, flowDetailUncertain, "capture"
	}
	if detail == nil {
		if needsFlowDetail(match) {
			return netplane.Flow{}, flowDetailUncertain, "detail"
		}
		return netplane.Flow{}, flowDetailMatch, ""
	}
	captured, err := detail(flow.FlowID)
	if err != nil {
		return netplane.Flow{}, flowDetailUncertain, "detail"
	}
	certainty, dimension := classifyFlowDetail(ctx, captured, match)
	return captured, certainty, dimension
}

// networkPositiveOutcome implements the live minimum-count assertion. The
// positive count is established by independently complete matches only; once
// enough of those exist, extra unverifiable candidates cannot retract that
// proof. Before the threshold they matter because one of them may be the
// missing request, so a timeout is unverified rather than a false absence.
func networkPositiveOutcome(assertion *rundir.Assertion, result map[string]any, scan networkFlowScan, times int) stepOutcome {
	assertion.Expected = fmt.Sprintf("at least %d matching request(s)", times)
	assertion.Actual = fmt.Sprintf("%d matching request(s)", len(scan.verified))
	if len(scan.verified) >= times {
		result["check"] = networkRequestCheck(assertion, "pass")
		return stepOutcome{Assertion: assertion, Value: result}
	}
	if len(scan.unverifiable) != 0 || scan.windowIncomplete {
		result["check"] = networkRequestCheck(assertion, "unverified")
		return stepOutcome{Assertion: assertion, Value: result, Unverified: "ASSERTION_UNVERIFIED: capture window captured incomplete matching request(s)"}
	}
	result["check"] = networkRequestCheck(assertion, "fail")
	return stepOutcome{Assertion: assertion, Value: result, Err: errors.New("ASSERTION_FAILED: matching request did not arrive")}
}

// networkRecordingOutcome implements exact-count and absence assertions over
// one closed recording. Unlike a live minimum count, extra unverifiable
// candidates always change what the exact count could be, including the zero
// count used for absence, so they must be decided before any pass/fail.
func networkRecordingOutcome(assertion *rundir.Assertion, result map[string]any, scan networkFlowScan, times int) stepOutcome {
	assertion.Expected = fmt.Sprintf("exactly %d matching request(s) in recording", times)
	assertion.Actual = fmt.Sprintf("%d matching request(s)", len(scan.verified))
	if len(scan.unverifiable) != 0 || scan.windowIncomplete {
		result["check"] = networkRequestCheck(assertion, "unverified")
		return stepOutcome{Assertion: assertion, Value: result, Unverified: "ASSERTION_UNVERIFIED: recording window captured incomplete matching request(s)"}
	}
	if len(scan.verified) != times {
		result["check"] = networkRequestCheck(assertion, "fail")
		return stepOutcome{Assertion: assertion, Value: result, Err: fmt.Errorf("ASSERTION_FAILED: expected exactly %d matching request(s), got %d", times, len(scan.verified))}
	}
	result["check"] = networkRequestCheck(assertion, "pass")
	return stepOutcome{Assertion: assertion, Value: result}
}

func networkRecordingValue(c *cellRun, recording *networkRecordingState) contracts.NetworkRecording {
	value := contracts.NetworkRecording{
		RecordingID:  recording.id,
		AttemptID:    c.attemptID,
		State:        recording.state,
		StartedAt:    recording.startedAt,
		AfterSeq:     recording.afterSeq,
		Count:        recording.count,
		EvidenceRefs: []string{},
	}
	if recording.stoppedAt != "" {
		value.StoppedAt = recording.stoppedAt
		through := recording.throughSeq
		value.ThroughSeq = &through
	}
	return value
}

func (o *Orchestrator) networkFlows(c *cellRun, params map[string]any) stepOutcome {
	if o.Net == nil {
		return stepOutcome{Err: errors.New("CAPTURE_UNAVAILABLE")}
	}
	flows, pending := o.Net.AttemptFlows(c.device.DeviceID, c.flowStart())
	host, path := getString(params, "host"), getString(params, "path")
	method := strings.ToUpper(getString(params, "method"))
	limit := 100
	if value, ok := contracts.JSONInteger(params["limit"]); ok && value > 0 {
		limit = int(value)
	}
	facts := []contracts.NetworkFlowFact{}
	matches := func(flow netplane.FlowSummary) bool {
		return (host == "" || flowMatchesHost(flow.URL, host)) &&
			(path == "" || strings.Contains(flow.URL, path)) &&
			(method == "" || flow.Method == method)
	}
	complete := !slices.ContainsFunc(pending, matches)
	hasMore := false
	for _, flow := range flows {
		if !matches(flow) {
			continue
		}
		if len(facts) >= limit {
			hasMore = true
			break
		}
		complete = complete && !flow.Incomplete && !flow.Truncated
		facts = append(facts, flowFact(flow))
	}
	raw, _ := json.Marshal(facts)
	evidenceID := ""
	if o.Evidence != nil {
		if item, err := c.putEvidence("network_flow", raw); err == nil {
			evidenceID = item.EvidenceID
		}
	}
	return stepOutcome{Value: map[string]any{
		"evidenceId": evidenceID,
		"facts": map[string]any{
			"readAt":   time.Now().UTC().Format(time.RFC3339Nano),
			"complete": complete && !hasMore,
			"hasMore":  hasMore,
			"flows":    facts,
		},
	}}
}

func (o *Orchestrator) networkFields(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	if o.Net == nil {
		return stepOutcome{Err: errors.New("CAPTURE_UNAVAILABLE")}
	}
	flowID := getString(params, "flowId")
	flow, err := c.flowDetail(flowID)
	if err != nil {
		return stepOutcome{Err: err}
	}
	part := getString(params, "part")
	var body string
	grpcDecoded := false
	switch part {
	case "request":
		body = flow.RequestBody
		grpcDecoded = flow.Grpc && flow.RequestDecoded
	case "response", "deliveredResponse":
		body = flow.ResponseBody
		grpcDecoded = flow.Grpc && flow.ResponseDecoded
	case "requestHeaders":
		body = headersJSON(flow.RequestHeaders)
	case "responseHeaders":
		body = headersJSON(flow.ResponseHeaders)
	case "query":
		body = queryJSON(flow.URL)
	default:
		return stepOutcome{Err: errors.New("NETWORK_FIELD_PART_INVALID")}
	}
	document, err := networkFieldDocument(ctx, flow, part, body, grpcDecoded, params)
	if err != nil {
		return stepOutcome{Err: err}
	}
	paths, _ := params["paths"].([]any)
	values := map[string]any{}
	for _, rawPath := range paths {
		path, _ := rawPath.(string)
		value := lookupJSONPathValue(document, path)
		encoded := ""
		if value != nil {
			if raw, err := json.Marshal(value); err == nil {
				encoded = string(raw)
			}
		}
		values[path] = map[string]any{"present": value != nil, "json": encoded}
	}
	facts := map[string]any{
		"flowId":       flowID,
		"part":         part,
		"readAt":       time.Now().UTC().Format(time.RFC3339Nano),
		"evidenceRefs": []string{},
		"values":       values,
	}
	evidenceID := ""
	if o.Evidence != nil {
		raw, _ := json.Marshal(facts)
		if item, err := c.putEvidence("network_flow", raw); err == nil {
			evidenceID = item.EvidenceID
			facts["evidenceRefs"] = []string{evidenceID}
		}
	}
	return stepOutcome{Value: map[string]any{"evidenceId": evidenceID, "facts": facts}}
}

func (o *Orchestrator) networkRequest(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	if o.Net == nil {
		return stepOutcome{Err: errors.New("CAPTURE_UNAVAILABLE")}
	}
	if recordingID := getString(params, "recordingId"); recordingID != "" {
		return o.networkRequestRecording(ctx, c, params, recordingID)
	}
	match := object(params, "match")
	obligationID := getString(params, "obligationId")
	times := 1
	if value, ok := contracts.JSONInteger(params["times"]); ok {
		times = int(value)
	}
	timeout := durationParam(params, 10*time.Second)
	deadline := time.Now().Add(timeout)
	after := c.flowStart()
	trace := newNetworkTracer(match)
	var scan networkFlowScan
	requests := []contracts.NetworkCapturedRequest{}
	collect := c.collectRequests(&requests)
	for {
		fresh, pending := o.Net.AttemptFlows(c.device.DeviceID, after)
		batch := scanNetworkFlowsTraced(ctx, fresh, match, c.rawAttemptFlow, trace, collect)
		scan.verified = append(scan.verified, batch.verified...)
		scan.unverifiable = append(scan.unverifiable, batch.unverifiable...)
		scan.windowIncomplete = scan.windowIncomplete || batch.windowIncomplete
		if len(scan.verified) >= times || time.Now().After(deadline) {
			open := scanNetworkFlowsTraced(ctx, pending, match, c.rawAttemptFlow, trace, nil)
			scan.unverifiable = append(scan.unverifiable, open.unverifiable...)
			break
		}
		after = max(after, lastFlowSeq(fresh))
		select {
		case <-ctx.Done():
			return stepOutcome{Err: ctx.Err()}
		case <-time.After(150 * time.Millisecond):
		}
	}
	complete := len(scan.unverifiable) == 0 && !scan.windowIncomplete
	outcomeNetwork := trace.finalize(c.flowStart(), -1, complete, "", "")
	result := map[string]any{
		"readAt":   time.Now().UTC().Format(time.RFC3339Nano),
		"requests": requests,
		"count":    len(scan.verified),
		"complete": complete,
	}
	if obligationID == "" {
		return stepOutcome{Value: result, Network: outcomeNetwork}
	}
	assertion := &rundir.Assertion{ID: obligationID, Kind: "network", AfterUnknownInput: c.unsettledInput.Load()}
	outcome := networkPositiveOutcome(assertion, result, scan, times)
	outcome.Network = outcomeNetwork
	return outcome
}

func (o *Orchestrator) networkRequestRecording(ctx context.Context, c *cellRun, params map[string]any, recordingID string) stepOutcome {
	recording := c.recording(recordingID)
	if recording == nil {
		return stepOutcome{Err: errors.New("NETWORK_RECORDING_NOT_FOUND")}
	}
	recording.mu.Lock()
	closed := recording.state != "recording"
	recording.mu.Unlock()
	if !closed {
		return stepOutcome{Err: errors.New("NETWORK_RECORDING_NOT_STOPPED")}
	}
	match := object(params, "match")
	times := 1
	if value, ok := contracts.JSONInteger(params["times"]); ok {
		times = int(value)
	}
	trace := newNetworkTracer(match)
	requests := []contracts.NetworkCapturedRequest{}
	scan := scanNetworkFlowsTraced(ctx, recording.members, match, c.rawAttemptFlow, trace, c.collectRequests(&requests))
	evidenceRefs := []string{}
	seenEvidence := map[string]bool{}
	for _, request := range requests {
		for _, ref := range request.EvidenceRefs {
			if ref == "" || seenEvidence[ref] {
				continue
			}
			seenEvidence[ref] = true
			evidenceRefs = append(evidenceRefs, ref)
		}
	}
	complete := len(scan.unverifiable) == 0 && !scan.windowIncomplete
	result := map[string]any{
		"readAt":   time.Now().UTC().Format(time.RFC3339Nano),
		"requests": requests,
		"count":    len(scan.verified),
		"complete": complete,
		"window": map[string]any{
			"recordingId":  recording.id,
			"afterSeq":     recording.afterSeq,
			"throughSeq":   recording.throughSeq,
			"match":        match,
			"evidenceRefs": evidenceRefs,
		},
	}
	outcomeNetwork := trace.finalize(recording.afterSeq, recording.throughSeq, complete, recording.startedAt, recording.stoppedAt)
	obligationID := getString(params, "obligationId")
	if obligationID == "" {
		return stepOutcome{Value: result, Network: outcomeNetwork}
	}
	assertion := &rundir.Assertion{ID: obligationID, Kind: "network", AfterUnknownInput: c.unsettledInput.Load()}
	outcome := networkRecordingOutcome(assertion, result, scan, times)
	outcome.Network = outcomeNetwork
	return outcome
}

func networkRequestCheck(assertion *rundir.Assertion, status string) contracts.CheckResult {
	return contracts.CheckResult{
		ObligationID:      assertion.ID,
		Required:          true,
		Source:            "network",
		Method:            "deterministic",
		Status:            status,
		AfterUnknownInput: assertion.AfterUnknownInput,
	}
}

// Open and terminal publications use separate sequence numbers. A consumer
// can advance past a pending request without missing its later resolution.
func (o *Orchestrator) networkObserve(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	if o.Net == nil {
		return stepOutcome{Err: errors.New("CAPTURE_UNAVAILABLE")}
	}
	after := c.flowStart()
	if value, ok := contracts.JSONInteger(params["afterSeq"]); ok {
		after = value
	}
	match := object(params, "match")
	deadline, wait := operationDeadline(params)
	for {
		batch, trace := o.readNetworkObservation(ctx, c, after, match)
		if len(batch.Requests) != 0 || !wait || time.Now().After(deadline) {
			return stepOutcome{Value: batch, Network: trace.finalize(after, batch.AfterSeq, batch.Complete, "", "")}
		}
		select {
		case <-ctx.Done():
			return stepOutcome{Err: ctx.Err()}
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func operationDeadline(params map[string]any) (time.Time, bool) {
	value, ok := contracts.JSONInteger(params["timeoutMs"])
	if !ok {
		return time.Time{}, false
	}
	return time.Now().Add(time.Duration(value) * time.Millisecond), true
}

func (o *Orchestrator) readNetworkObservation(ctx context.Context, c *cellRun, after int64, match map[string]any) (contracts.NetworkRequestObservation, *networkTracer) {
	terminal, pending := o.Net.AttemptFlows(c.device.DeviceID, after)
	batch := contracts.NetworkRequestObservation{
		ReadAt:          time.Now().UTC().Format(time.RFC3339Nano),
		AfterSeq:        max(after, lastFlowSeq(terminal), lastFlowSeq(pending)),
		Requests:        []contracts.NetworkCapturedRequest{},
		Complete:        true,
		PendingFlowIDs:  []string{},
		ResolvedFlowIDs: flowIDs(terminal),
	}
	trace := newNetworkTracer(match)
	for _, flow := range pending {
		if flow.Seq > after && flowRejectDimension(flow, match) == "" {
			batch.PendingFlowIDs = append(batch.PendingFlowIDs, flow.FlowID)
		}
	}
	for _, flow := range terminal {
		detail, certainty, dimension := inspectFlow(ctx, flow, match, c.rawAttemptFlow)
		switch certainty {
		case flowDetailNonmatch:
			trace.decide(flow, "rejected", dimension)
		case flowDetailUncertain:
			trace.decide(flow, "uncertain", dimension)
			batch.Complete = false
		case flowDetailMatch:
			trace.decide(flow, "matched", "")
			batch.Requests = append(batch.Requests, c.capturedRequest(flow, detail, nil))
			if flow.Incomplete || flow.Truncated {
				batch.Complete = false
			}
		}
	}
	return batch, trace
}

func (o *Orchestrator) networkMock(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	if o.Net == nil {
		return stepOutcome{Err: errors.New("CAPTURE_UNAVAILABLE")}
	}
	rules := []netplane.Rule{}
	if raw, ok := params["rules"]; ok {
		encoded, _ := json.Marshal(raw)
		var declared []netplane.Rule
		if err := json.Unmarshal(encoded, &declared); err != nil {
			return stepOutcome{Err: errors.New("MOCK_RULES_INVALID")}
		}
		rules = append(rules, declared...)
	}
	if raw, ok := params["selections"]; ok {
		encoded, _ := json.Marshal(raw)
		var selections []contracts.MockSelection
		if err := json.Unmarshal(encoded, &selections); err != nil {
			return stepOutcome{Err: errors.New("MOCK_SELECTIONS_INVALID")}
		}
		named, err := netplane.CompileNamed(c.inputsRoot, selections)
		if err != nil {
			return stepOutcome{Err: err}
		}
		rules = append(rules, named...)
	}
	replace, _ := params["replace"].(bool)
	if len(rules) == 0 {
		if !replace || params["rules"] == nil || params["selections"] != nil {
			return stepOutcome{Err: errors.New("MOCK_RULES_REQUIRED")}
		}
		// Clearing an empty overlay must not open an optional UI route.
		if len(c.mocks) > 0 {
			if _, err := c.applyMocks(ctx, nil); err != nil {
				return stepOutcome{Err: err}
			}
		}
		return stepOutcome{Value: map[string]any{"version": "1"}}
	}
	if err := netplane.ValidateRules(ctx, rules); err != nil {
		return stepOutcome{Err: err}
	}
	return c.registerMocks(ctx, rules, replace)
}

func (c *cellRun) registerMocks(ctx context.Context, rules []netplane.Rule, replace bool) stepOutcome {
	// A runtime mock or replay can introduce the first HTTPS target, even
	// when the frozen route only intercepted plain HTTP.
	if netplane.RulesRequireDeviceCA(rules) {
		if reason := c.checkCaptureCA(ctx); reason != "" {
			return stepOutcome{Err: errors.New(reason)}
		}
	}
	if _, err := c.ensureNetworkCapture(ctx); err != nil {
		return stepOutcome{Err: err}
	}
	registration := mockRegistration{id: store.ID("mock"), rules: rules}
	registrations := c.mocks
	if replace {
		registrations = nil
	}
	total, err := c.applyMocks(ctx, append(registrations, registration))
	if err != nil {
		return stepOutcome{Err: err}
	}
	return stepOutcome{Value: map[string]any{
		"mockId": registration.id, "version": "1", "rules": total,
	}}
}

func (o *Orchestrator) networkUnmock(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	if o.Net == nil {
		return stepOutcome{Err: errors.New("CAPTURE_UNAVAILABLE")}
	}
	id := getString(params, "mockId")
	if id == "" {
		return stepOutcome{Err: errors.New("MOCK_ID_REQUIRED")}
	}
	found := false
	remaining := make([]mockRegistration, 0, len(c.mocks))
	for _, registration := range c.mocks {
		if registration.id == id {
			found = true
			continue
		}
		remaining = append(remaining, registration)
	}
	if !found {
		return stepOutcome{Err: errors.New("MOCK_NOT_FOUND")}
	}
	if _, err := c.applyMocks(ctx, remaining); err != nil {
		return stepOutcome{Err: err}
	}
	return stepOutcome{Value: map[string]any{"mockId": id, "version": "1"}}
}

// applyMocks makes the case's declared rules plus every live registration the
// device's current override, in declaration order.
func (c *cellRun) applyMocks(ctx context.Context, registrations []mockRegistration) (int, error) {
	rules := append([]netplane.Rule{}, c.rules...)
	for _, registration := range registrations {
		rules = append(rules, registration.rules...)
	}
	if err := c.o.Net.SetAttemptMocks(ctx, c.workspaceID, c.device, c.attemptID, rules); err != nil {
		return 0, err
	}
	c.mocks = registrations
	return len(rules), nil
}

// networkReplay compiles a workspace replay archive into the same sequence
// rules an authored Mock rule uses, then registers them through the ordinary
// attempt mock path. Unknown requests fail closed; any App's recorded traffic
// replays identically.
func (o *Orchestrator) networkReplay(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	if o.Net == nil {
		return stepOutcome{Err: errors.New("CAPTURE_UNAVAILABLE")}
	}
	assetPath := getString(params, "assetPath")
	relative, err := workspacePath(c.inputsRoot, assetPath)
	if err != nil {
		return stepOutcome{Err: errors.New("NETWORK_REPLAY_ASSET_REQUIRED")}
	}
	body, err := os.ReadFile(filepath.Join(c.inputsRoot, filepath.FromSlash(relative)))
	if err != nil {
		return stepOutcome{Err: err}
	}
	var archive contracts.NetworkReplayArchive
	if err := contracts.DecodeJSON(body, &archive); err != nil {
		return stepOutcome{Err: err}
	}
	if err := contracts.Validate("NetworkReplayArchive", archive); err != nil {
		return stepOutcome{Err: err}
	}
	rules, err := replayArchiveRules(archive, store.ID("replay"))
	if err != nil {
		return stepOutcome{Err: err}
	}
	if err := netplane.ValidateRules(ctx, rules); err != nil {
		return stepOutcome{Err: err}
	}
	return c.registerMocks(ctx, rules, false)
}

// replayArchiveRules groups entries by wire identity in file order; repeated
// calls to one identity consume its recorded responses in order, and an
// unrecorded request fails closed rather than passing through.
func replayArchiveRules(archive contracts.NetworkReplayArchive, prefix string) ([]netplane.Rule, error) {
	rules := []netplane.Rule{}
	indices := map[string]int{}
	for _, entry := range archive.Entries {
		if err := validateNetworkReplayURL(entry.URL); err != nil {
			return nil, err
		}
		key := entry.Method + "\n" + entry.URL + "\n" + entry.RequestBodySHA256
		index, exists := indices[key]
		if !exists {
			index = len(rules)
			indices[key] = index
			rules = append(rules, netplane.Rule{
				ID: prefix + "_" + strconv.Itoa(index), Action: "mock",
				Method: entry.Method, URL: entry.URL, RequestBodySHA256: entry.RequestBodySHA256,
				State: &contracts.NetworkMockStateSpec{Exhaustion: "failClosed", Sequence: []contracts.NetworkMockStep{}},
			})
		}
		rules[index].State.Sequence = append(rules[index].State.Sequence, contracts.NetworkMockStep{Count: 1, Response: entry.Response})
	}
	rules = append(rules, netplane.Rule{ID: prefix + "_unrecorded", Action: "error"})
	return rules, nil
}

func validateNetworkReplayURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.Scheme != "http" && parsed.Scheme != "https" {
		return errors.New("NETWORK_REPLAY_URL_INVALID")
	}
	return nil
}

func (o *Orchestrator) networkCapture(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	if o.Net == nil {
		return stepOutcome{Err: errors.New("CAPTURE_UNAVAILABLE")}
	}
	match := object(params, "match")
	var decode *contracts.NetworkCaptureDecode
	if raw, exists := params["decode"]; exists {
		encoded, err := json.Marshal(raw)
		if err != nil {
			return stepOutcome{Err: err}
		}
		decode = &contracts.NetworkCaptureDecode{}
		if err := contracts.DecodeJSON(encoded, decode); err != nil {
			return stepOutcome{Err: err}
		}
		if err := contracts.Validate("NetworkCaptureDecode", *decode); err != nil {
			return stepOutcome{Err: errors.New("NETWORK_CAPTURE_DECODE_INVALID")}
		}
	}
	if err := contracts.Validate("NetworkRequestMatch", match); err != nil {
		return stepOutcome{Err: err}
	}
	if _, err := c.ensureNetworkCapture(ctx); err != nil {
		return stepOutcome{Err: err}
	}
	timeout := durationParam(params, 10*time.Second)
	deadline := time.Now().Add(timeout)
	after := c.flowStart()
	trace := newNetworkTracer(match)
	for {
		terminal, pending := o.Net.AttemptFlows(c.device.DeviceID, after)
		for _, flow := range terminal {
			detail, certainty, dimension := inspectFlow(ctx, flow, match, c.rawAttemptFlow)
			after = flow.Seq
			switch certainty {
			case flowDetailNonmatch:
				trace.decide(flow, "rejected", dimension)
				continue
			case flowDetailUncertain:
				trace.decide(flow, "uncertain", dimension)
				continue
			}
			trace.decide(flow, "matched", "")
			complete := trace.uncertain == 0 && !flow.Incomplete && !flow.Truncated
			network := trace.finalize(c.flowStart(), after, complete, "", "")
			var decoded any
			if decode != nil {
				var err error
				decoded, err = decodeCapturedRequestBody(detail, decode)
				if err != nil {
					return stepOutcome{Err: err, Network: network}
				}
			}
			return stepOutcome{Value: c.capturedRequest(flow, detail, decoded), Target: flow.URL, Network: network}
		}
		if time.Now().After(deadline) {
			scanNetworkFlowsTraced(ctx, pending, match, c.rawAttemptFlow, trace, nil)
			return stepOutcome{Err: errors.New("NETWORK_CAPTURE_TIMEOUT"), Network: trace.finalize(c.flowStart(), -1, trace.uncertain == 0, "", "")}
		}
		select {
		case <-ctx.Done():
			return stepOutcome{Err: ctx.Err()}
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func (o *Orchestrator) networkProxy(ctx context.Context, c *cellRun) stepOutcome {
	if o.Net == nil {
		return stepOutcome{Err: errors.New("CAPTURE_UNAVAILABLE")}
	}
	proxy, err := c.ensureNetworkCapture(ctx)
	if err != nil {
		return stepOutcome{Err: err}
	}
	if proxy == "" {
		return stepOutcome{Err: errors.New("CAPTURE_UNAVAILABLE")}
	}
	return stepOutcome{Value: contracts.NetworkProxyEndpoint{
		RouteID:        "route:" + c.device.DeviceID,
		ProxyAddress:   proxy,
		SourceStrength: "route-only",
		EndpointID:     "proxy:" + proxy,
		AttemptID:      c.attemptID,
	}}
}

// pluginVersionCompatible accepts either the exact bound version or a semver
// range constraint (as declared in case.json dependencies) that the bound
// version satisfies. Case code should be able to carry the declared range
// instead of a hardcoded exact version so plugin upgrades do not break cases.
func pluginVersionCompatible(bound, requested string) error {
	if bound == requested {
		return nil
	}
	mismatch := fmt.Errorf("PLUGIN_BINDING_VERSION_MISMATCH: %s bound, requested %s", bound, requested)
	if !strings.ContainsAny(requested, "<>=!^~") {
		return mismatch
	}
	if !(casepkg.Dependency{Version: requested}).Accepts(bound) {
		return mismatch
	}
	return nil
}

// decodePluginVersion returns the installed binding version after the requested
// exact version or semver range is accepted. The extensions manager matches an
// exact registry version, so a compatible range must not be forwarded.
func decodePluginVersion(bound, requested string) (string, error) {
	if err := pluginVersionCompatible(bound, requested); err != nil {
		return "", err
	}
	return bound, nil
}

func (o *Orchestrator) networkDecode(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	if o.Net == nil {
		return stepOutcome{Err: errors.New("CAPTURE_UNAVAILABLE")}
	}
	var query contracts.AttemptNetDecodeParams
	if err := decodeOperationParams(params, &query); err != nil {
		return stepOutcome{Err: err}
	}
	bindings, err := rundir.ReadBindings(c.workspace.Root, c.runID)
	if err != nil {
		return stepOutcome{Err: err}
	}
	manager := extensions.Manager{WorkspaceID: c.workspaceID, Root: o.Store.Root, WorkspaceStore: o.Store, Kind: "cli"}
	bound, found := boundPluginRef(bindings, query.PluginID)
	if !found {
		return stepOutcome{Err: errors.New("PLUGIN_NOT_BOUND")}
	}
	manager.ExpectedPackageDigest = bound.PackageDigest
	pluginVersion, err := decodePluginVersion(bound.Version, query.PluginVersion)
	if err != nil {
		return stepOutcome{Err: err}
	}
	flow, err := c.rawAttemptFlow(query.FlowID)
	if err != nil {
		return stepOutcome{Err: err}
	}
	if !query.Stream {
		flow = o.Net.PresentFlow(c.workspaceID, flow)
	}
	values := c.definition.Env
	manager.Env = func(ctx context.Context) (map[string]string, error) {
		return values, nil
	}
	metadata := decoderMetadata(flow)
	request, err := decoderBody(flow.RequestBody, flow.RequestBodyBase64)
	if err != nil {
		return stepOutcome{Err: err}
	}
	response, err := decoderBody(flow.ResponseBody, flow.ResponseBodyBase64)
	if err != nil {
		return stepOutcome{Err: err}
	}
	var output map[string]any
	if query.Stream {
		header, err := json.Marshal(metadata)
		if err != nil {
			return stepOutcome{Err: err}
		}
		chunks := decoderChunks(flow.FlowID, request, response)
		complete := metadata.Lifecycle == "closed" && !flow.Truncated && flow.Error == ""
		_, output, err = manager.DecodeStream(ctx, query.PluginID, pluginVersion, query.DecoderID, header, chunks, complete, nil)
		if err != nil {
			return stepOutcome{Err: err}
		}
	} else {
		input, err := decoderInput(flow, metadata, request, response)
		if err != nil {
			return stepOutcome{Err: err}
		}
		_, output, err = manager.Decode(ctx, query.PluginID, pluginVersion, query.DecoderID, input, nil)
		if err != nil {
			return stepOutcome{Err: err}
		}
	}
	return stepOutcome{Value: map[string]any{"output": output}}
}

func decoderMetadata(flow netplane.Flow) decoderFlow {
	input := decoderFlow{
		FlowID:              flow.FlowID,
		DeviceID:            flow.DeviceID,
		Method:              flow.Method,
		URL:                 flow.URL,
		Status:              flow.Status,
		RuleID:              flow.RuleID,
		SourceLevel:         flow.SourceLevel,
		RequestHeaders:      flow.RequestHeaders,
		ResponseHeaders:     flow.ResponseHeaders,
		ResponseTrailers:    flow.ResponseTrailers,
		DurationMs:          flow.DurationMs,
		Truncated:           flow.Truncated,
		Incomplete:          flow.Incomplete,
		Error:               flow.Error,
		DecodeError:         flow.DecodeError,
		At:                  flow.At,
		Protocol:            flow.Protocol,
		RequestContentType:  flow.RequestHeaders["Content-Type"],
		ResponseContentType: flow.ResponseHeaders["Content-Type"],
		Grpc:                flow.Grpc,
		GrpcStatus:          flowHeader(flow.ResponseTrailers, flow.ResponseHeaders, "Grpc-Status"),
		GrpcStatusMessage:   flowHeader(flow.ResponseTrailers, flow.ResponseHeaders, "Grpc-Message"),
		RequestComplete:     !flow.Truncated && !flow.Incomplete,
		Lifecycle:           "open",
	}
	if flow.Status != 0 && !flow.Incomplete {
		input.Lifecycle = "closed"
	}
	return input
}

// These offsets describe the archived bodies, not original wire packet boundaries.
func decoderChunks(flowID string, request, response []byte) []stream.DecoderStreamChunk {
	var chunks []stream.DecoderStreamChunk
	appendBody := func(direction string, body []byte) {
		const frameSize = 256 << 10
		for offset := 0; offset < len(body); offset += frameSize {
			start := strconv.Itoa(offset)
			chunks = append(chunks, stream.DecoderStreamChunk{
				FlowID: flowID, Sequence: strconv.Itoa(len(chunks) + 1),
				Direction: direction, Kind: "body", Offset: start,
				EvidenceID: flowID + ":" + direction + ":" + start,
				Body:       body[offset:min(offset+frameSize, len(body))],
			})
		}
	}
	appendBody("request", request)
	appendBody("response", response)
	return chunks
}

func decoderInput(flow netplane.Flow, input decoderFlow, request, response []byte) ([]byte, error) {
	payloads := map[string][]byte{}
	if len(request) != 0 {
		ref := flow.FlowID + ":request"
		payloads[ref] = request
		input.RequestBodyRef = ref
		if flow.RequestDecoded {
			input.RequestDecodedBodyRef = ref
		}
	}
	if len(response) != 0 {
		ref := flow.FlowID + ":response"
		payloads[ref] = response
		input.ResponseBodyRef = ref
		if flow.ResponseDecoded {
			input.ResponseDecodedBodyRef = ref
		}
	}
	return json.Marshal(map[string]any{"flow": input, "payloads": payloads})
}

// decoderFlow is the plugin flow-decode input. It carries the captured
// metadata plus body references into the payload map; it is separate from the
// capture.flow wire result, which returns bodies inline.
type decoderFlow struct {
	FlowID                 string            `json:"flowId"`
	DeviceID               string            `json:"deviceId,omitempty"`
	Method                 string            `json:"method"`
	URL                    string            `json:"url"`
	Status                 int64             `json:"status,omitempty"`
	RuleID                 string            `json:"ruleId,omitempty"`
	SourceLevel            string            `json:"sourceLevel,omitempty"`
	RequestHeaders         map[string]string `json:"requestHeaders,omitempty"`
	ResponseHeaders        map[string]string `json:"responseHeaders,omitempty"`
	RequestTrailers        map[string]string `json:"requestTrailers,omitempty"`
	ResponseTrailers       map[string]string `json:"responseTrailers,omitempty"`
	RequestBodyRef         string            `json:"requestBodyRef,omitempty"`
	ResponseBodyRef        string            `json:"responseBodyRef,omitempty"`
	RequestDecodedBodyRef  string            `json:"requestDecodedBodyRef,omitempty"`
	ResponseDecodedBodyRef string            `json:"responseDecodedBodyRef,omitempty"`
	RequestContentType     string            `json:"requestContentType,omitempty"`
	ResponseContentType    string            `json:"responseContentType,omitempty"`
	DurationMs             int64             `json:"durationMs,omitempty"`
	Truncated              bool              `json:"truncated,omitempty"`
	Incomplete             bool              `json:"incomplete,omitempty"`
	Error                  string            `json:"error,omitempty"`
	DecodeError            string            `json:"decodeError,omitempty"`
	At                     string            `json:"at,omitempty"`
	Protocol               string            `json:"protocol,omitempty"`
	Grpc                   bool              `json:"grpc,omitempty"`
	GrpcStatus             string            `json:"grpcStatus,omitempty"`
	GrpcStatusMessage      string            `json:"grpcStatusMessage,omitempty"`
	RequestComplete        bool              `json:"requestComplete,omitempty"`
	Lifecycle              string            `json:"lifecycle,omitempty"`
}

func decoderBody(body string, encoded bool) ([]byte, error) {
	if body == "" {
		return nil, nil
	}
	if !encoded {
		return []byte(body), nil
	}
	return base64.StdEncoding.DecodeString(body)
}

func flowHeader(trailers, headers map[string]string, name string) string {
	if value := trailers[name]; value != "" {
		return value
	}
	return headers[name]
}

func flowFact(flow netplane.FlowSummary) contracts.NetworkFlowFact {
	status := flow.Lifecycle
	if flow.Error != "" {
		status = "failed"
	}
	ruleID := flow.RuleIDPreview
	if flow.RuleIDTruncated {
		ruleID = ""
	}
	return contracts.NetworkFlowFact{
		FlowID: flow.FlowID, Method: flow.Method, URL: flow.URL, Status: flow.Status,
		RuleID: ruleID, Lifecycle: status, Error: flow.Error, SourceLevel: flow.SourceLevel,
		Incomplete: flow.Incomplete || flow.Error != "", Truncated: flow.Truncated,
		RequestComplete: flow.Lifecycle == "closed" && !flow.Incomplete && !flow.Truncated,
	}
}

func (c *cellRun) collectRequests(requests *[]contracts.NetworkCapturedRequest) func(netplane.FlowSummary, netplane.Flow) {
	return func(summary netplane.FlowSummary, detail netplane.Flow) {
		*requests = append(*requests, c.capturedRequest(summary, detail, nil))
	}
}

func (c *cellRun) capturedRequest(summary netplane.FlowSummary, detail netplane.Flow, decoded any) contracts.NetworkCapturedRequest {
	detail = c.o.Net.PresentFlow(c.workspaceID, detail)
	headers := map[string][]string{}
	for name, value := range detail.RequestHeaders {
		headers[name] = []string{value}
	}
	query := map[string][]string{}
	if parsed, err := url.Parse(detail.URL); err == nil {
		query = parsed.Query()
	}
	body := detail.RequestBody
	if body != "" && !detail.RequestBodyBase64 {
		body = base64.StdEncoding.EncodeToString([]byte(body))
	}
	captured := contracts.NetworkCapturedRequest{
		Flow:              flowFact(summary),
		Headers:           headers,
		Query:             query,
		BodyBase64:        body,
		RequestBodySHA256: detail.RequestBodySHA256,
		Decoded:           decoded,
		EvidenceRefs:      []string{},
	}
	if c.o.Evidence != nil {
		if raw, err := json.Marshal(captured); err == nil {
			if item, err := c.putEvidence("network_flow", raw); err == nil {
				captured.EvidenceRefs = []string{item.EvidenceID}
			}
		}
	}
	return captured
}

// decodeCapturedRequestBody applies net.capture's caller-selected presentation
// decode to the already captured request body. It does not change matching or
// stored evidence; protobuf output uses the same schema loader as body matching.
func decodeCapturedRequestBody(flow netplane.Flow, decode *contracts.NetworkCaptureDecode) (any, error) {
	body, err := capturedBodyBytes(flow.RequestBody, flow.RequestBodyBase64)
	if err != nil {
		return nil, err
	}
	switch decode.Format {
	case "base64":
		return base64.StdEncoding.EncodeToString(body), nil
	case "text":
		return string(body), nil
	case "json":
		var value any
		if err := json.Unmarshal(body, &value); err != nil {
			return nil, errors.New("NETWORK_CAPTURE_DECODE_FAILED: request body is not JSON")
		}
		return value, nil
	case "protobuf":
		if flow.RequestDecoded {
			var frames []json.RawMessage
			if err := json.Unmarshal(body, &frames); err != nil {
				return nil, errors.New("NETWORK_CAPTURE_DECODE_FAILED: decoded gRPC body is not a frame array")
			}
			if len(frames) == 1 {
				var value any
				if err := json.Unmarshal(frames[0], &value); err != nil {
					return nil, err
				}
				return value, nil
			}
			var value any
			if err := json.Unmarshal(body, &value); err != nil {
				return nil, err
			}
			return value, nil
		}
		if decode.Framed == nil {
			return nil, errors.New("NETWORK_CAPTURE_DECODE_FRAMED_REQUIRED")
		}
		payload, err := flow.RequestPayload(body, decode.Framed)
		if err != nil {
			return nil, err
		}
		schemas, err := netplane.LoadProto(context.Background(), decode.SchemaSources, decode.SchemaRoots, decode.SchemaDescriptorBase64)
		if err != nil {
			return nil, err
		}
		decoded, err := schemas.ToJSON(decode.MessageType, payload)
		if err != nil {
			return nil, err
		}
		var value any
		if err := json.Unmarshal(decoded, &value); err != nil {
			return nil, err
		}
		return value, nil
	default:
		return nil, errors.New("NETWORK_CAPTURE_DECODE_FORMAT_INVALID")
	}
}

func flowIDs(flows []netplane.FlowSummary) []string {
	ids := make([]string, 0, len(flows))
	for _, flow := range flows {
		ids = append(ids, flow.FlowID)
	}
	return ids
}

// The exact URL is available on first publication, so a query mismatch
// can exclude even a still pending request. The trace records only names.
func flowRejectDimension(flow netplane.FlowSummary, match map[string]any) string {
	if host := getString(match, "host"); host != "" && !flowMatchesHost(flow.URL, host) {
		return "host"
	}
	if hosts, ok := match["hosts"].([]any); ok && len(hosts) > 0 {
		allowed := false
		for _, raw := range hosts {
			host, _ := raw.(string)
			if host != "" && flowMatchesHost(flow.URL, host) {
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

func needsFlowDetail(match map[string]any) bool {
	return match["headers"] != nil || match["body"] != nil
}

type flowDetailCertainty int

const (
	flowDetailNonmatch flowDetailCertainty = iota
	flowDetailMatch
	flowDetailUncertain
)

// classifyFlowDetail preserves definite negative evidence while keeping
// unreadable body evidence distinct. Query and header fields are complete
// request-head facts even when a response body was later truncated, so their
// mismatch still excludes the flow. A body shape can only decide on complete,
// decodable request bytes; truncation, interruption, decode failure or a body
// matcher error leaves the flow as a possible match rather than absent
// evidence. The returned string names the dimension that decided a nonmatch
// or left the flow uncertain; it is "" for a definite match.
func classifyFlowDetail(ctx context.Context, flow netplane.Flow, match map[string]any) (flowDetailCertainty, string) {
	if dimension := flowHeadRejectDimension(flow, match); dimension != "" {
		return flowDetailNonmatch, dimension
	}
	if body, ok := match["body"].(map[string]any); ok {
		matched, uncertain, err := requestBodyMatchEvidence(ctx, flow, body, match)
		if err != nil || uncertain {
			return flowDetailUncertain, "body"
		}
		if !matched {
			return flowDetailNonmatch, "body"
		}
	}
	return flowDetailMatch, ""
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
func requestBodyMatchEvidence(ctx context.Context, flow netplane.Flow, shape map[string]any, match map[string]any) (bool, bool, error) {
	if flow.RequestBody == "" {
		return false, flow.Truncated || flow.Incomplete, nil
	}
	encoded, err := json.Marshal(shape)
	if err != nil {
		return false, false, err
	}
	var spec contracts.RequestBodyMatch
	if err := json.Unmarshal(encoded, &spec); err != nil {
		return false, false, err
	}
	if flow.Truncated || flow.Incomplete {
		return false, true, nil
	}
	if flow.Grpc && flow.RequestDecoded {
		matched, err := decodedRequestBodyMatches(ctx, flow.RequestBody, &spec, match)
		if err != nil {
			return false, true, err
		}
		return matched, false, nil
	}
	content, err := capturedBodyBytes(flow.RequestBody, flow.RequestBodyBase64)
	if err != nil {
		return false, true, err
	}
	payload, err := flow.RequestPayload(content, nil)
	if err != nil {
		return false, true, err
	}
	matched, err := netplane.MatchBodyShape(ctx, &spec, stringMap(match["schemaSources"]), stringList(match["schemaRoots"]), getString(match, "schemaDescriptorBase64"), payload)
	if err != nil {
		return false, true, err
	}
	return matched, false, nil
}

// decodedRequestBodyMatches matches a proto shape against a request body the
// capture plane already decoded into its protojson frame array. Those bytes
// are not wire data, so the unary wire reduction cannot apply; the single
// frame is converted back to its proto payload through the declared schema and
// matched with the exact same MatchBodyShape semantics as a wire capture.
func decodedRequestBodyMatches(ctx context.Context, body string, spec *contracts.RequestBodyMatch, match map[string]any) (bool, error) {
	var frames []json.RawMessage
	if err := json.Unmarshal([]byte(body), &frames); err != nil || len(frames) != 1 {
		return false, err
	}
	schemas, err := netplane.LoadProto(ctx, stringMap(match["schemaSources"]), stringList(match["schemaRoots"]), getString(match, "schemaDescriptorBase64"))
	if err != nil {
		return false, err
	}
	payload, err := schemas.FromJSON(spec.MessageType, frames[0])
	if err != nil {
		return false, err
	}
	return netplane.MatchBodyShape(ctx, spec, stringMap(match["schemaSources"]), stringList(match["schemaRoots"]), getString(match, "schemaDescriptorBase64"), payload)
}

func capturedBodyBytes(body string, encoded bool) ([]byte, error) {
	if body == "" {
		return nil, nil
	}
	if !encoded {
		return []byte(body), nil
	}
	return base64.StdEncoding.DecodeString(body)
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

// networkFieldDocument builds the document net.fields paths query. Without a
// messageType the captured body parses as before, unboxing a single decoded
// gRPC frame. A declared messageType decodes the unary proto payload against
// the caller's schema — but only when the body is still wire bytes. When the
// capture plane already replaced the body with its decoded protojson frame
// array (grpcDecoded), those bytes are not wire data and must be queried
// directly; decoding them again as a gRPC frame fails wire-format parsing.
func networkFieldDocument(ctx context.Context, flow netplane.Flow, part, body string, grpcDecoded bool, params map[string]any) (any, error) {
	if part == "requestHeaders" || part == "responseHeaders" {
		header := getString(params, "header")
		if header == "" {
			return fieldDocument(body, grpcDecoded), nil
		}
		headers := flow.RequestHeaders
		if part == "responseHeaders" {
			headers = flow.ResponseHeaders
		}
		value := ""
		for name, candidate := range headers {
			if strings.EqualFold(name, header) {
				value = candidate
				break
			}
		}
		if value == "" {
			return nil, nil
		}
		values := strings.Split(value, ", ")
		index := 0
		if raw, ok := contracts.JSONInteger(params["headerIndex"]); ok {
			index = int(raw)
		}
		if index < 0 || index >= len(values) {
			return nil, nil
		}
		selected := strings.TrimSpace(values[index])
		if getString(params, "messageType") == "" {
			return selected, nil
		}
		decoded, err := decodeHeaderProtoValue(ctx, selected, params)
		if err != nil {
			return nil, err
		}
		return fieldDocument(string(decoded), false), nil
	}
	if getString(params, "messageType") == "" || part == "query" {
		return fieldDocument(body, grpcDecoded), nil
	}
	if part != "request" && part != "response" && part != "deliveredResponse" {
		return nil, errors.New("NETWORK_FIELD_PART_INVALID")
	}
	if body == "" {
		return nil, nil
	}
	if grpcDecoded {
		return fieldDocument(body, true), nil
	}
	encodedBody := part == "request" && flow.RequestBodyBase64 || part != "request" && flow.ResponseBodyBase64
	wire, err := capturedBodyBytes(body, encodedBody)
	if err != nil {
		return nil, err
	}
	var payload []byte
	if part == "request" {
		payload, err = flow.RequestPayload(wire, nil)
	} else {
		payload, err = netplane.ContentPayload(wire, flow.ResponseHeaders)
	}
	if err != nil {
		return nil, err
	}
	schemas, err := netplane.LoadProto(ctx, stringMap(params["schemaSources"]), stringList(params["schemaRoots"]), getString(params, "schemaDescriptorBase64"))
	if err != nil {
		return nil, err
	}
	decoded, err := schemas.ToJSON(getString(params, "messageType"), payload)
	if err != nil {
		return nil, err
	}
	return fieldDocument(string(decoded), false), nil
}

// decodeHeaderProtoValue decodes one base64 protobuf header value against the
// caller's schema. Binary metadata headers such as x-bili-metadata-bin carry
// padded or unpadded base64 proto bytes, never wire-format gRPC frames, so the
// payload is decoded directly without unary frame reduction.
func decodeHeaderProtoValue(ctx context.Context, value string, params map[string]any) ([]byte, error) {
	encoding := base64.RawStdEncoding
	if strings.Contains(value, "=") {
		encoding = base64.StdEncoding
	}
	data, err := encoding.DecodeString(value)
	if err != nil {
		return nil, errors.New("NETWORK_HEADER_VALUE_INVALID: header value is not valid base64")
	}
	schemas, err := netplane.LoadProto(ctx, stringMap(params["schemaSources"]), stringList(params["schemaRoots"]), getString(params, "schemaDescriptorBase64"))
	if err != nil {
		return nil, err
	}
	return schemas.ToJSON(getString(params, "messageType"), data)
}

func flowMatchesHost(raw, host string) bool {
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return strings.EqualFold(parsed.Hostname(), host)
}

func queryJSON(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "{}"
	}
	values := map[string][]string(parsed.Query())
	encoded, _ := json.Marshal(values)
	return string(encoded)
}

func headersJSON(headers map[string]string) string {
	encoded, _ := json.Marshal(headers)
	return string(encoded)
}

// fieldDocument parses a captured body into the document net.fields queries.
// gRPC bodies are decoded into a JSON array with one message per frame, so a
// unary response arrives wrapped as `[{...}]`. A single frame is unboxed to its
// message object; multi-frame streams keep the array so numeric path segments
// can index frames. Non-gRPC bodies are parsed as-is.
func fieldDocument(body string, grpcDecoded bool) any {
	if body == "" {
		return nil
	}
	var value any
	if json.Unmarshal([]byte(body), &value) != nil {
		return body
	}
	if grpcDecoded {
		if frames, ok := value.([]any); ok && len(frames) == 1 {
			return frames[0]
		}
	}
	return value
}

func lookupJSONPathValue(value any, path string) any {
	path = strings.TrimPrefix(path, "/")
	if path == "" {
		return value
	}
	for _, part := range strings.Split(path, "/") {
		switch current := value.(type) {
		case map[string]any:
			value = current[part]
		case []any:
			index, err := strconv.Atoi(part)
			if err != nil || index < 0 || index >= len(current) {
				return nil
			}
			value = current[index]
		default:
			return nil
		}
	}
	return value
}
