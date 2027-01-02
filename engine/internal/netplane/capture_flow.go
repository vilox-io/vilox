package netplane

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/flowdecode"
	"github.com/vilox-io/vilox/sdk/network"
)

const captureFlowLimit = 5000

const AttemptEndedWhilePending = "attempt_ended_while_pending"

type FlowSummary = contracts.NetworkFlowSummary

type Flow struct {
	FlowID               string            `json:"flowId"`
	Seq                  int64             `json:"seq"`
	FirstSeq             int64             `json:"firstSeq,omitempty"`
	DeviceID             string            `json:"deviceId,omitempty"`
	SourceLevel          string            `json:"sourceLevel"`
	Method               string            `json:"method"`
	URL                  string            `json:"url"`
	Status               int64             `json:"status,omitempty"`
	Protocol             string            `json:"protocol,omitempty"`
	At                   string            `json:"at"`
	DurationMs           int64             `json:"durationMs,omitempty"`
	RequestHeaders       map[string]string `json:"requestHeaders,omitempty"`
	ResponseHeaders      map[string]string `json:"responseHeaders,omitempty"`
	ResponseTrailers     map[string]string `json:"responseTrailers,omitempty"`
	RequestBody          string            `json:"requestBody,omitempty"`
	RequestBodyBase64    bool              `json:"requestBodyBase64,omitempty"`
	RequestBodySHA256    string            `json:"requestBodySHA256,omitempty"`
	ResponseBody         string            `json:"responseBody,omitempty"`
	ResponseBodyBase64   bool              `json:"responseBodyBase64,omitempty"`
	RequestDecoded       bool              `json:"requestDecoded,omitempty"`
	ResponseDecoded      bool              `json:"responseDecoded,omitempty"`
	OriginalResponseBody string            `json:"originalResponseBody,omitempty"`
	Truncated            bool              `json:"truncated,omitempty"`
	Incomplete           bool              `json:"incomplete,omitempty"`
	Mock                 bool              `json:"mock,omitempty"`
	Patched              bool              `json:"patched,omitempty"`
	RuleID               string            `json:"ruleId,omitempty"`
	Grpc                 bool              `json:"grpc,omitempty"`
	Error                string            `json:"error,omitempty"`
	DecodeError          string            `json:"decodeError,omitempty"`
	requestUnary         []byte
	appCommit            string
	attemptID            string
}

// FlowCursor uses the same publication order as openFlow and finishFlow.
func (n *Netplane) FlowCursor(workspace string) int64 {
	n.capture.mu.Lock()
	defer n.capture.mu.Unlock()
	return n.capture.workspaces[workspace].flowSeq
}

// AttemptFlows returns an immutable terminal tail and all currently pending
// requests in one snapshot. Earlier uploads can still be pending after a
// later request advanced a live wait's terminal cursor.
func (n *Netplane) AttemptFlows(deviceID string, after int64) (terminal, pending []FlowSummary) {
	terminal, pending, _ = n.ReadAttemptFlows(context.Background(), deviceID, "", after, time.Time{})
	return terminal, pending
}

// ReadAttemptFlows waits for a terminal publication beyond the caller's cursor.
// While waiting, only the new terminal tail is returned. A zero or expired
// deadline takes the final atomic snapshot, including a non-nil pending
// slice. Open requests do not satisfy a wait or advance the terminal cursor.
func (n *Netplane) ReadAttemptFlows(ctx context.Context, deviceID, attemptID string, after int64, deadline time.Time) (terminal, pending []FlowSummary, err error) {
	n.capture.mu.Lock()
	attempt := n.capture.deviceAttempts[deviceID]
	if attempt == nil || attemptID != "" && attempt.id != attemptID {
		n.capture.mu.Unlock()
		return nil, nil, errors.New("FLOW_NOT_IN_ATTEMPT")
	}
	// Subscribe under the publication lock. All readers share the next
	// notification, and no channel is allocated when nobody is waiting.
	tail := attempt.terminal
	if (len(tail) == 0 || tail[len(tail)-1].Seq <= after) && time.Now().Before(deadline) {
		if attempt.ready == nil {
			attempt.ready = make(chan struct{})
		}
		ready := attempt.ready
		n.capture.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-attempt.ctx.Done():
			return nil, nil, attempt.ctx.Err()
		case <-ready:
		case <-time.After(time.Until(deadline)):
		}
		n.capture.mu.Lock()
		if n.capture.deviceAttempts[deviceID] != attempt {
			n.capture.mu.Unlock()
			return nil, nil, errors.New("FLOW_NOT_IN_ATTEMPT")
		}
	}
	if err := ctx.Err(); err != nil {
		n.capture.mu.Unlock()
		return nil, nil, err
	}
	// A stopped recording still needs its final snapshot before detachment.
	// Only live waits are governed by the capture lifetime.
	if !deadline.IsZero() && attempt.ctx.Err() != nil {
		n.capture.mu.Unlock()
		return nil, nil, attempt.ctx.Err()
	}
	terminal = attempt.terminal
	if !time.Now().Before(deadline) {
		pending = attempt.pendingSummaries()
	}
	n.capture.mu.Unlock()
	start := sort.Search(len(terminal), func(i int) bool { return terminal[i].Seq > after })
	if len(pending) > 1 {
		sort.Slice(pending, func(i, j int) bool { return pending[i].Seq < pending[j].Seq })
	}
	return terminal[start:len(terminal):len(terminal)], pending, nil
}

// Called with capture.mu on publication and when the attempt detaches.
func (attempt *captureAttempt) notifyReaders() {
	if attempt.ready != nil {
		close(attempt.ready)
		attempt.ready = nil
	}
}

func (attempt *captureAttempt) pendingSummaries() []FlowSummary {
	pending := make([]FlowSummary, 0, len(attempt.pending))
	for _, flow := range attempt.pending {
		pending = append(pending, flow)
	}
	return pending
}

// Only the published metadata is immutable while a response is in flight.
// Keep the original sequence and flow ID without borrowing its live buffers.
func (attempt *captureAttempt) archivePending() bool {
	if len(attempt.pending) == 0 {
		return false
	}
	pending := attempt.pendingSummaries()
	sort.Slice(pending, func(i, j int) bool { return pending[i].Seq < pending[j].Seq })
	for _, open := range pending {
		attempt.writeFlow(Flow{
			FlowID: open.FlowID, FirstSeq: open.FirstSeq, Seq: open.Seq,
			DeviceID: open.DeviceID, attemptID: attempt.id, SourceLevel: open.SourceLevel,
			Method: open.Method, URL: open.URL, At: open.At, Protocol: open.Protocol, Grpc: open.Grpc,
			Incomplete: true, Error: AttemptEndedWhilePending,
		})
	}
	return true
}

// WorkspaceFlowCount reports how many live flows the workspace's capture
// buffer currently retains, including responses still in flight.
func (n *Netplane) WorkspaceFlowCount(workspace string) int64 {
	if n == nil || n.capture == nil || workspace == "" {
		return 0
	}
	n.capture.mu.Lock()
	defer n.capture.mu.Unlock()
	state := n.capture.workspaces[workspace]
	if state == nil {
		return 0
	}
	return int64(len(state.flowsByID) + len(state.openFlows))
}

// ClearCapture drops live flows for one device, or the whole workspace when
// deviceID is empty. Flow ordering remains monotonic. Removing the open
// entries also discards their eventual responses, so they cannot reappear
// when they finish. Run archives are outside this buffer; traffic used by an
// active run is not user-clearable.
func (n *Netplane) ClearCapture(workspace, deviceID string) error {
	if n == nil || n.capture == nil {
		return nil
	}
	n.capture.mu.Lock()
	defer n.capture.mu.Unlock()
	for currentID, device := range n.capture.devices {
		if device.Active && device.Workspace == workspace && device.RunID != "" &&
			(deviceID == "" || currentID == deviceID) {
			return errors.New("CAPTURE_OWNER_CONFLICT: device " + currentID + " " + captureOwnerFact(device))
		}
	}
	state := n.capture.workspaces[workspace]
	if state == nil {
		return nil
	}
	if deviceID == "" {
		state.flows = map[string][]*Flow{}
		state.flowsByID = map[string]*Flow{}
		state.flowBytes = 0
		state.openFlows = map[string]FlowSummary{}
		return nil
	}
	delete(state.flows, deviceID)
	for flowID, flow := range state.flowsByID {
		if flow.DeviceID == deviceID {
			state.flowBytes -= flow.retainedBytes()
			delete(state.flowsByID, flowID)
		}
	}
	for flowID, flow := range state.openFlows {
		if flow.DeviceID == deviceID {
			delete(state.openFlows, flowID)
		}
	}
	return nil
}

func (n *Netplane) CaptureFlows(workspace, deviceID, query string, seq int64) []FlowSummary {
	if n == nil || n.capture == nil {
		return []FlowSummary{}
	}
	n.capture.mu.Lock()
	state := n.capture.workspaces[workspace]
	var flows []*Flow
	result := []FlowSummary{}
	needle := strings.ToLower(query)
	if state != nil {
		if deviceID == "" {
			for _, deviceFlows := range state.flows {
				flows = append(flows, deviceFlows...)
			}
		} else {
			flows = append(flows, state.flows[deviceID]...)
		}
		if seq == 0 {
			for _, flow := range state.openFlows {
				if (deviceID == "" || flow.DeviceID == deviceID) && strings.Contains(strings.ToLower(flow.URL), needle) {
					result = append(result, flow)
				}
			}
		}
	}
	n.capture.mu.Unlock()
	for _, flow := range flows {
		if flow.Seq <= seq {
			continue
		}
		if needle != "" && !strings.Contains(strings.ToLower(flow.URL), needle) &&
			!strings.Contains(strings.ToLower(flow.RequestBody), needle) &&
			!strings.Contains(strings.ToLower(flow.ResponseBody), needle) {
			continue
		}
		result = append(result, flow.Summary())
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Seq == result[j].Seq {
			return result[i].At < result[j].At
		}
		return result[i].Seq < result[j].Seq
	})
	return result
}

// AttemptFlow reads a terminal request from the hot cache, the in-progress
// archive write or this exact attempt's archive. No I/O holds capture.mu.
func (n *Netplane) AttemptFlow(workspace, deviceID, attemptID, id string, read func(string) ([]byte, error)) (Flow, error) {
	n.capture.mu.Lock()
	attempt := n.capture.deviceAttempts[deviceID]
	if attempt == nil || attempt.id != attemptID || attempt.workspace != n.capture.workspaces[workspace] {
		n.capture.mu.Unlock()
		return Flow{}, errors.New("FLOW_NOT_IN_ATTEMPT")
	}
	terminal := attempt.terminal
	flow := attempt.workspace.flowsByID[id]
	if flow == nil {
		flow = attempt.writing[id]
	}
	n.capture.mu.Unlock()
	if flow != nil {
		if flow.DeviceID != deviceID || flow.attemptID != attemptID {
			return Flow{}, errors.New("FLOW_NOT_IN_ATTEMPT")
		}
		return *flow, nil
	}
	raw, err := read(id)
	if err != nil {
		return Flow{}, err
	}
	detail, err := UnmarshalFlowArtifact(raw)
	if err != nil || detail.FlowID != id || detail.DeviceID != deviceID {
		return Flow{}, errors.New("RUN_FLOW_REFERENCE_INVALID")
	}
	index := sort.Search(len(terminal), func(i int) bool { return terminal[i].Seq >= detail.Seq })
	if index == len(terminal) || terminal[index].Seq != detail.Seq || terminal[index].FlowID != id {
		return Flow{}, errors.New("FLOW_NOT_IN_ATTEMPT")
	}
	if detail.Grpc && !detail.RequestDecoded {
		if content, ok := flowBody(detail.RequestBody, detail.RequestBodyBase64); ok {
			detail.prepareUnary(content)
		}
	}
	return detail, nil
}

func (n *Netplane) RawFlow(workspace, id string) (Flow, error) {
	if n == nil || n.capture == nil {
		return Flow{}, errors.New("NOT_FOUND")
	}
	n.capture.mu.Lock()
	state := n.capture.workspaces[workspace]
	var flow *Flow
	if state != nil {
		flow = state.flowsByID[id]
	}
	n.capture.mu.Unlock()
	if flow == nil {
		return Flow{}, errors.New("NOT_FOUND")
	}
	return *flow, nil
}

func (n *Netplane) PresentFlow(workspace string, flow Flow) Flow {
	if n.Descriptor == nil || !grpcMediaType(flow.ResponseHeaders["Content-Type"]) && !grpcMediaType(flow.RequestHeaders["Content-Type"]) {
		return flow
	}
	descriptor, err := n.captureDescriptor(context.Background(), workspace, flow.appCommit)
	if err != nil {
		flow.DecodeError = err.Error()
		return flow
	}
	if descriptor == "" {
		return flow
	}
	path := flow.URL
	if parsed, parseErr := url.Parse(flow.URL); parseErr == nil {
		path = parsed.Path
	}
	if flow.requestUnary != nil {
		if message, err := flowdecode.DecodeUnaryRequest(descriptor, path, flow.requestUnary); err == nil {
			flow.RequestBody, flow.RequestBodyBase64, flow.RequestDecoded = encodeMessages([]json.RawMessage{message}), false, true
		}
	} else if body, ok := flowBody(flow.RequestBody, flow.RequestBodyBase64); ok && !flow.RequestDecoded && !flow.Incomplete && !flow.Truncated {
		if messages, decodeErr := flowdecode.DecodeGRPCRequest(descriptor, path, body, flow.RequestHeaders["Grpc-Encoding"]); decodeErr == nil {
			flow.RequestBody, flow.RequestBodyBase64, flow.RequestDecoded = encodeMessages(messages), false, true
		}
	}
	if body, ok := flowBody(flow.ResponseBody, flow.ResponseBodyBase64); ok && !flow.ResponseDecoded {
		if messages, decodeErr := flowdecode.DecodeGRPC(descriptor, path, body, flow.ResponseHeaders["Grpc-Encoding"]); decodeErr == nil {
			flow.ResponseBody, flow.ResponseBodyBase64, flow.ResponseDecoded = encodeMessages(messages), false, true
		}
	}
	return flow
}

type flowArtifact struct {
	Flow
	AppCommit string `json:"appCommit,omitempty"`
}

func (flow Flow) MarshalArtifact() ([]byte, error) {
	return json.Marshal(flowArtifact{Flow: flow, AppCommit: flow.appCommit})
}

func UnmarshalFlowArtifact(raw []byte) (Flow, error) {
	var artifact flowArtifact
	err := json.Unmarshal(raw, &artifact)
	artifact.Flow.appCommit = artifact.AppCommit
	return artifact.Flow, err
}

// Keep the framed bytes for streams and the archive. Decode a unary request
// once per materialized flow, before it is shared with concurrent readers.
// A valid stream with multiple messages stays on the streaming path.
func (flow *Flow) prepareUnary(content []byte) {
	flow.requestUnary = nil
	if !grpcMediaType(flow.RequestHeaders["Content-Type"]) || flow.Truncated || flow.Incomplete || len(content) == 0 {
		return
	}
	_, rest, _, err := network.SplitGRPCFrame(content)
	if err == nil && len(rest) != 0 {
		return
	}
	if err == nil {
		flow.requestUnary, err = DecodeUnary(content, flow.RequestHeaders["Grpc-Encoding"])
	}
	if len(flow.requestUnary) > captureBodyLimit {
		flow.Truncated = true
		flow.requestUnary = nil
	}
	if err != nil {
		flow.Incomplete = true
		flow.DecodeError = err.Error()
	}
}

// A caller-selected framing applies only to explicit net.capture decodes.
func (flow Flow) RequestPayload(content []byte, framed *bool) ([]byte, error) {
	isGRPC := grpcMediaType(flow.RequestHeaders["Content-Type"])
	if framed != nil {
		isGRPC = *framed
	}
	if !isGRPC {
		return content, nil
	}
	if flow.requestUnary != nil {
		return flow.requestUnary, nil
	}
	if flow.Incomplete || flow.Truncated {
		return nil, errors.New("REQUEST_BODY_UNAVAILABLE")
	}
	return DecodeUnary(content, flow.RequestHeaders["Grpc-Encoding"])
}

func (n *Netplane) captureDescriptor(ctx context.Context, workspace, appCommit string) (string, error) {
	path, err := n.Descriptor(ctx, workspace, appCommit)
	if err != nil || path == "" {
		return "", err
	}
	n.descriptorMu.Lock()
	descriptor := n.descriptorCache[path]
	n.descriptorMu.Unlock()
	if descriptor != "" {
		return descriptor, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	descriptor = base64.StdEncoding.EncodeToString(raw)
	n.descriptorMu.Lock()
	n.descriptorCache[path] = descriptor
	n.descriptorMu.Unlock()
	return descriptor, nil
}

func flowBody(body string, encoded bool) ([]byte, bool) {
	if body == "" {
		return nil, false
	}
	if encoded {
		raw, err := base64.StdEncoding.DecodeString(body)
		return raw, err == nil
	}
	return []byte(body), true
}

func encodeMessages(messages []json.RawMessage) string {
	raw, _ := json.Marshal(messages)
	return string(raw)
}

func (n *Netplane) openFlow(ep *captureEndpoint, flow *Flow) {
	n.capture.mu.Lock()
	state := n.capture.workspaces[ep.workspace]
	if state == nil || !ep.devices[flow.DeviceID] {
		n.capture.mu.Unlock()
		return
	}
	state.flowSeq++
	flow.FirstSeq, flow.Seq = state.flowSeq, state.flowSeq
	summary := captureFlowEventSummary(flow, "open")
	state.openFlows[flow.FlowID] = summary
	if attempt := n.capture.deviceAttempts[flow.DeviceID]; attempt != nil && attempt.workspace == state && attempt.id == flow.attemptID {
		attempt.pending[flow.FlowID] = summary
	}
	n.capture.mu.Unlock()
	if n.AppCommit != nil {
		flow.appCommit = n.AppCommit(flow.DeviceID)
	}
	n.publishFlowEvent(ep, flow, "open")
}

func (n *Netplane) finishFlow(ep *captureEndpoint, flow *Flow, started time.Time, failure string) {
	flow.DurationMs = time.Since(started).Milliseconds()
	if failure != "" {
		flow.Error = failure
	}
	n.capture.mu.Lock()
	state := n.capture.workspaces[ep.workspace]
	// A connection can finish after clear, endpoint teardown or removal and
	// re-creation of a workspace. Only its original open entry can admit it.
	if state == nil {
		n.capture.mu.Unlock()
		return
	}
	if _, open := state.openFlows[flow.FlowID]; !open {
		n.capture.mu.Unlock()
		return
	}
	delete(state.openFlows, flow.FlowID)
	state.flowSeq++
	flow.Seq = state.flowSeq
	n.memory.retainFlow(ep.workspace, flow)
	attempt := n.capture.deviceAttempts[flow.DeviceID]
	if attempt != nil && attempt.workspace == state && attempt.id == flow.attemptID {
		delete(attempt.pending, flow.FlowID)
		attempt.terminal = append(attempt.terminal, flow.Summary())
		attempt.writing[flow.FlowID] = flow
		attempt.writes.Add(1)
		attempt.notifyReaders()
	} else {
		attempt = nil
	}
	n.capture.mu.Unlock()
	if attempt != nil {
		attempt.writeFlow(*flow)
		n.capture.mu.Lock()
		delete(attempt.writing, flow.FlowID)
		n.capture.mu.Unlock()
		attempt.writes.Done()
	}
	n.publishFlowEvent(ep, flow, flowLifecycle(flow))
}

func previewText(value string, limit int) (string, bool) {
	runes := []rune(value)
	if len(runes) <= limit {
		return value, false
	}
	return string(runes[:limit]), true
}

func (n *Netplane) publishFlowEvent(ep *captureEndpoint, flow *Flow, lifecycle string) {
	if err := n.DB.Append(context.Background(), ep.workspace, "capture.flow", flow.FlowID, captureFlowEventSummary(flow, lifecycle)); err != nil {
		slog.Warn("Capture flow event append failed", "workspace", ep.workspace, "flowId", flow.FlowID, "error", err)
	}
}

func captureFlowEventSummary(flow *Flow, lifecycle string) contracts.NetworkFlowSummary {
	urlPreview, urlTruncated := previewText(flow.URL, 2048)
	methodPreview, methodTruncated := previewText(flow.Method, 128)
	ruleIDPreview, ruleIDTruncated := previewText(flow.RuleID, 200)
	return contracts.NetworkFlowSummary{
		FlowID: flow.FlowID, DeviceID: flow.DeviceID,
		Status: flow.Status, SourceLevel: flow.SourceLevel, At: flow.At,
		Protocol: flow.Protocol, Grpc: flow.Grpc, Lifecycle: lifecycle, Incomplete: flow.Incomplete,
		Truncated: flow.Truncated, DurationMs: flow.DurationMs,
		Seq: flow.Seq, FirstSeq: flow.FirstSeq, Method: flow.Method, URL: flow.URL, RuleID: flow.RuleID,
		Mock: flow.Mock, Patched: flow.Patched, Error: flow.Error,
		SizeBytes:  int64(len(flow.RequestBody) + len(flow.ResponseBody)),
		URLPreview: urlPreview, URLTruncated: urlTruncated,
		MethodPreview: methodPreview, MethodTruncated: methodTruncated,
		RuleIDPreview: ruleIDPreview, RuleIDTruncated: ruleIDTruncated,
	}
}

func (flow *Flow) Summary() FlowSummary {
	return captureFlowEventSummary(flow, flowLifecycle(flow))
}

func flowLifecycle(flow *Flow) string {
	if flow.Incomplete {
		return "interrupted"
	}
	return "closed"
}
