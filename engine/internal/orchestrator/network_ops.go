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
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/casepkg"
	"github.com/vilox-io/vilox/engine/internal/extensions"
	"github.com/vilox-io/vilox/engine/internal/flowmatch"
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

func (c *cellRun) readFlows(ctx context.Context, after int64, deadline time.Time) ([]netplane.FlowSummary, []netplane.FlowSummary, error) {
	return c.o.Net.ReadAttemptFlows(ctx, c.device.DeviceID, c.attemptID, after, deadline)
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

func (o *Orchestrator) networkRecordStart(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	if o.Net == nil {
		return stepOutcome{Err: errors.New("CAPTURE_UNAVAILABLE")}
	}
	if _, err := c.ensureCapture(ctx); err != nil {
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
		terminal, pending, err := c.readFlows(context.Background(), recording.afterSeq, time.Time{})
		if err != nil {
			return stepOutcome{Err: err}
		}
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
		trace := flowmatch.NewTracer(recording.match)
		scan := flowmatch.ScanNetworkFlowsTraced(context.Background(), window, recording.match, c.rawAttemptFlow, trace, nil)
		recording.members = scan.Verified
		recording.count = int64(len(scan.Verified))
		recording.state = "complete"
		if len(scan.Unverifiable) != 0 || scan.WindowIncomplete {
			recording.state = "incomplete"
			for _, flow := range scan.Unverifiable {
				flow.Incomplete = true
				recording.members = append(recording.members, flow)
			}
		}
		slices.SortFunc(recording.members, func(a, b netplane.FlowSummary) int {
			return cmp.Compare(a.FirstSeq, b.FirstSeq)
		})
		recording.trace = trace.Finalize(recording.afterSeq, recording.throughSeq, recording.state == "complete", recording.startedAt, recording.stoppedAt)
	}
	return stepOutcome{Value: networkRecordingValue(c, recording), Network: recording.trace}
}

// networkPositiveOutcome implements the live minimum-count assertion. The
// positive count is established by independently complete matches only; once
// enough of those exist, extra unverifiable candidates cannot retract that
// proof. Before the threshold they matter because one of them may be the
// missing request, so a timeout is unverified rather than a false absence.
func networkPositiveOutcome(assertion *rundir.Assertion, result map[string]any, scan flowmatch.Scan, times int) stepOutcome {
	assertion.Expected = fmt.Sprintf("at least %d matching request(s)", times)
	assertion.Actual = fmt.Sprintf("%d matching request(s)", len(scan.Verified))
	if len(scan.Verified) >= times {
		result["check"] = networkRequestCheck(assertion, "pass")
		return stepOutcome{Assertion: assertion, Value: result}
	}
	if len(scan.Unverifiable) != 0 || scan.WindowIncomplete {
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
func networkRecordingOutcome(assertion *rundir.Assertion, result map[string]any, scan flowmatch.Scan, times int) stepOutcome {
	assertion.Expected = fmt.Sprintf("exactly %d matching request(s) in recording", times)
	assertion.Actual = fmt.Sprintf("%d matching request(s)", len(scan.Verified))
	if len(scan.Unverifiable) != 0 || scan.WindowIncomplete {
		result["check"] = networkRequestCheck(assertion, "unverified")
		return stepOutcome{Assertion: assertion, Value: result, Unverified: "ASSERTION_UNVERIFIED: recording window captured incomplete matching request(s)"}
	}
	if len(scan.Verified) != times {
		result["check"] = networkRequestCheck(assertion, "fail")
		return stepOutcome{Assertion: assertion, Value: result, Err: fmt.Errorf("ASSERTION_FAILED: expected exactly %d matching request(s), got %d", times, len(scan.Verified))}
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
	start, err := c.flowStart()
	if err != nil {
		return stepOutcome{Err: err}
	}
	flows, pending, err := c.readFlows(context.Background(), start, time.Time{})
	if err != nil {
		return stepOutcome{Err: err}
	}
	host, path := getString(params, "host"), getString(params, "path")
	method := strings.ToUpper(getString(params, "method"))
	limit := 100
	if value, ok := contracts.JSONInteger(params["limit"]); ok && value > 0 {
		limit = int(value)
	}
	facts := []contracts.NetworkFlowFact{}
	matches := func(flow netplane.FlowSummary) bool {
		return (host == "" || flowmatch.MatchesHost(flow.URL, host)) &&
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
	start, err := c.flowStart()
	if err != nil {
		return stepOutcome{Err: err}
	}
	after := start
	trace := flowmatch.NewTracer(match)
	var scan flowmatch.Scan
	requests := []contracts.NetworkCapturedRequest{}
	collect := c.collectRequests(&requests)
	if times <= 0 {
		deadline = time.Time{}
	}
	for {
		fresh, pending, err := c.readFlows(ctx, after, deadline)
		if err != nil {
			return stepOutcome{Err: err}
		}
		batch := flowmatch.ScanNetworkFlowsTraced(ctx, fresh, match, c.rawAttemptFlow, trace, collect)
		scan.Verified = append(scan.Verified, batch.Verified...)
		scan.Unverifiable = append(scan.Unverifiable, batch.Unverifiable...)
		scan.WindowIncomplete = scan.WindowIncomplete || batch.WindowIncomplete
		if pending != nil {
			open := flowmatch.ScanNetworkFlowsTraced(ctx, pending, match, c.rawAttemptFlow, trace, nil)
			scan.Unverifiable = append(scan.Unverifiable, open.Unverifiable...)
			break
		}
		after = max(after, lastFlowSeq(fresh))
		if len(scan.Verified) >= times {
			deadline = time.Time{}
		}
	}
	complete := len(scan.Unverifiable) == 0 && !scan.WindowIncomplete
	outcomeNetwork := trace.Finalize(start, -1, complete, "", "")
	result := map[string]any{
		"readAt":   time.Now().UTC().Format(time.RFC3339Nano),
		"requests": requests,
		"count":    len(scan.Verified),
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
	trace := flowmatch.NewTracer(match)
	requests := []contracts.NetworkCapturedRequest{}
	scan := flowmatch.ScanNetworkFlowsTraced(ctx, recording.members, match, c.rawAttemptFlow, trace, c.collectRequests(&requests))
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
	complete := len(scan.Unverifiable) == 0 && !scan.WindowIncomplete
	result := map[string]any{
		"readAt":   time.Now().UTC().Format(time.RFC3339Nano),
		"requests": requests,
		"count":    len(scan.Verified),
		"complete": complete,
		"window": map[string]any{
			"recordingId":  recording.id,
			"afterSeq":     recording.afterSeq,
			"throughSeq":   recording.throughSeq,
			"match":        match,
			"evidenceRefs": evidenceRefs,
		},
	}
	outcomeNetwork := trace.Finalize(recording.afterSeq, recording.throughSeq, complete, recording.startedAt, recording.stoppedAt)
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
	after, err := c.flowStart()
	if err != nil {
		return stepOutcome{Err: err}
	}
	if value, ok := contracts.JSONInteger(params["afterSeq"]); ok {
		after = value
	}
	match := object(params, "match")
	deadline := time.Now().Add(durationParam(params, 0))
	start := after
	trace := flowmatch.NewTracer(match)
	batch := contracts.NetworkRequestObservation{
		Complete:        true,
		Requests:        []contracts.NetworkCapturedRequest{},
		PendingFlowIDs:  make([]string, 0),
		ResolvedFlowIDs: make([]string, 0),
	}
	for {
		terminal, pending, err := c.readFlows(ctx, after, deadline)
		if err != nil {
			return stepOutcome{Err: err}
		}
		batch.ReadAt = time.Now().UTC().Format(time.RFC3339Nano)
		for _, flow := range terminal {
			after = flow.Seq
			batch.ResolvedFlowIDs = append(batch.ResolvedFlowIDs, flow.FlowID)
			detail, certainty, dimension := flowmatch.InspectFlow(ctx, flow, match, c.rawAttemptFlow)
			switch certainty {
			case flowmatch.Nonmatch:
				trace.Decide(flow, "rejected", dimension)
			case flowmatch.Uncertain:
				trace.Decide(flow, "uncertain", dimension)
				batch.Complete = false
			case flowmatch.Match:
				trace.Decide(flow, "matched", "")
				batch.Requests = append(batch.Requests, c.capturedRequest(flow, detail, nil))
				if flow.Incomplete || flow.Truncated {
					batch.Complete = false
				}
			}
		}
		if pending == nil {
			if len(batch.Requests) > 0 {
				deadline = time.Time{}
			}
			continue
		}
		// The terminal cursor advances during a wait. Pending membership still
		// refers to the original observation window, including older uploads.
		batch.AfterSeq = max(after, lastFlowSeq(pending))
		for _, flow := range pending {
			if flow.Seq > start && flowmatch.RejectDimension(flow, match) == "" {
				batch.PendingFlowIDs = append(batch.PendingFlowIDs, flow.FlowID)
			}
		}
		return stepOutcome{Value: batch, Network: trace.Finalize(start, batch.AfterSeq, batch.Complete, "", "")}
	}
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
	// A dynamic registration can introduce the first TLS target. Check the
	// same compiled targets that will be installed on this attempt.
	compiled := netplane.CompileCaptureRules(rules)
	if compiled.RequiresDeviceCA() {
		if reason := c.checkCaptureCA(ctx); reason != "" {
			return 0, errors.New(reason)
		}
	}
	if _, err := c.ensureCapture(ctx); err != nil {
		return 0, err
	}
	if err := c.o.Net.SetAttemptMocks(ctx, c.workspaceID, c.device, c.attemptID, compiled); err != nil {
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
	if _, err := c.ensureCapture(ctx); err != nil {
		return stepOutcome{Err: err}
	}
	timeout := durationParam(params, 10*time.Second)
	deadline := time.Now().Add(timeout)
	start, err := c.flowStart()
	if err != nil {
		return stepOutcome{Err: err}
	}
	after := start
	trace := flowmatch.NewTracer(match)
	// Inspect the backlog first. Once a live wait begins, a corrupt payload
	// cannot settle the wait for a later valid request. Preserve its cause
	// if the window closes without a match.
	var waitUntil time.Time
	var firstBodyErr error
	for {
		terminal, pending, err := c.readFlows(ctx, after, waitUntil)
		if err != nil {
			return stepOutcome{Err: err}
		}
		for _, flow := range terminal {
			detail, certainty, dimension, matchErr := flowmatch.InspectCapture(ctx, flow, match, c.rawAttemptFlow)
			after = flow.Seq
			switch certainty {
			case flowmatch.Nonmatch:
				trace.Decide(flow, "rejected", dimension)
				continue
			case flowmatch.Uncertain:
				trace.Decide(flow, "uncertain", dimension)
				if matchErr != nil {
					var bodyErr *netplane.RequestBodyError
					if !errors.As(matchErr, &bodyErr) {
						return stepOutcome{Err: matchErr, Network: trace.Finalize(start, after, false, "", "")}
					}
					if firstBodyErr == nil {
						firstBodyErr = bodyErr.Cause
					}
				}
				continue
			}
			trace.Decide(flow, "matched", "")
			complete := trace.Certain() && !flow.Incomplete && !flow.Truncated
			network := trace.Finalize(start, after, complete, "", "")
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
		if pending != nil {
			if firstBodyErr != nil {
				return stepOutcome{Err: firstBodyErr, Network: trace.Finalize(start, after, false, "", "")}
			}
			if !time.Now().Before(deadline) {
				flowmatch.ScanNetworkFlowsTraced(ctx, pending, match, c.rawAttemptFlow, trace, nil)
				return stepOutcome{Err: errors.New("NETWORK_CAPTURE_TIMEOUT"), Network: trace.Finalize(start, -1, trace.Certain(), "", "")}
			}
		}
		waitUntil = deadline
	}
}

func (o *Orchestrator) networkProxy(ctx context.Context, c *cellRun) stepOutcome {
	if o.Net == nil {
		return stepOutcome{Err: errors.New("CAPTURE_UNAVAILABLE")}
	}
	proxy, err := c.ensureCapture(ctx)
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
	bindings, err := c.runBindings()
	if err != nil {
		return stepOutcome{Err: err}
	}
	manager := extensions.Executor{WorkspaceID: c.workspaceID, Root: o.Store.Root, WorkspaceStore: o.Store, Kind: "cli"}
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
	body, err := flowmatch.CapturedBodyBytes(flow.RequestBody, flow.RequestBodyBase64)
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
	wire, err := flowmatch.CapturedBodyBytes(body, encodedBody)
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
	schemas, err := flowmatch.LoadProto(ctx, params)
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
	schemas, err := flowmatch.LoadProto(ctx, params)
	if err != nil {
		return nil, err
	}
	return schemas.ToJSON(getString(params, "messageType"), data)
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
