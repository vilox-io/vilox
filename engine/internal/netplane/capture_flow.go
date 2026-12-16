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
)

const captureFlowLimit = 5000

type FlowSummary = contracts.NetworkFlowSummary

type Flow struct {
	FlowID               string            `json:"flowId"`
	Seq                  int64             `json:"seq"`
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
	RequestBodySHA256    string            `json:"-"`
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
	appCommit            string
	attemptID            string
	flowEpoch            int64
	deviceEpoch          int64
}

func (n *Netplane) FlowsSince(deviceID string, seq int64) []FlowSummary {
	if n == nil || n.capture == nil {
		return []FlowSummary{}
	}
	n.capture.mu.Lock()
	device := n.capture.devices[deviceID]
	attempt := n.capture.deviceAttempts[deviceID]
	n.capture.mu.Unlock()
	if device == nil || attempt == nil {
		return []FlowSummary{}
	}
	return n.captureFlows(device.Workspace, deviceID, attempt.id, "", seq)
}

func (n *Netplane) CaptureFlows(workspace, deviceID, query string, seq int64) []FlowSummary {
	if n == nil || n.capture == nil {
		return []FlowSummary{}
	}
	return n.captureFlows(workspace, deviceID, "", query, seq)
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
	return int64(len(state.flowsByID))
}

// ClearCapture drops live flows for one device, or the whole workspace when
// deviceID is empty. Flow ordering remains monotonic. Epochs discard requests
// that were already in flight when the user cleared, so they cannot reappear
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
		state.flowEpoch++
		state.flows = map[string][]*Flow{}
		state.flowsByID = map[string]*Flow{}
		state.openFlows = map[string]FlowSummary{}
		return nil
	}
	if state.deviceEpoch == nil {
		state.deviceEpoch = map[string]int64{}
	}
	state.deviceEpoch[deviceID]++
	delete(state.flows, deviceID)
	for flowID, flow := range state.flowsByID {
		if flow.DeviceID == deviceID {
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

func (n *Netplane) captureFlows(workspace, deviceID, attemptID, query string, seq int64) []FlowSummary {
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
		if attemptID == "" && seq == 0 {
			for _, flow := range state.openFlows {
				if (deviceID == "" || flow.DeviceID == deviceID) && strings.Contains(strings.ToLower(flow.URL), needle) {
					result = append(result, flow)
				}
			}
		}
	}
	n.capture.mu.Unlock()
	for _, flow := range flows {
		if flow.Seq <= seq || attemptID != "" && flow.attemptID != attemptID {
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

// AttemptFlow restricts plugin input to traffic opened by this attempt.
func (n *Netplane) AttemptFlow(workspace, deviceID, attemptID, id string) (Flow, error) {
	flow, err := n.RawFlow(workspace, id)
	if err != nil {
		return Flow{}, err
	}
	if flow.DeviceID != deviceID || attemptID == "" || flow.attemptID != attemptID {
		return Flow{}, errors.New("FLOW_NOT_IN_ATTEMPT")
	}
	return flow, nil
}

func (n *Netplane) Flow(workspace, id string) (Flow, error) {
	flow, err := n.RawFlow(workspace, id)
	if err != nil {
		return Flow{}, err
	}
	return n.PresentFlow(workspace, flow), nil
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
	if body, ok := flowBody(flow.RequestBody, flow.RequestBodyBase64); ok {
		if messages, decodeErr := flowdecode.DecodeGRPCRequest(descriptor, path, body, flow.RequestHeaders["Grpc-Encoding"]); decodeErr == nil {
			flow.RequestBody, flow.RequestBodyBase64, flow.RequestDecoded = encodeMessages(messages), false, true
		}
	}
	if body, ok := flowBody(flow.ResponseBody, flow.ResponseBodyBase64); ok {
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
	if len(ep.devices) == 1 {
		for deviceID := range ep.devices {
			flow.DeviceID = deviceID
		}
	}
	if attempt := n.capture.deviceAttempts[flow.DeviceID]; attempt != nil {
		flow.attemptID = attempt.id
	}
	flow.flowEpoch = state.flowEpoch
	flow.deviceEpoch = state.deviceEpoch[flow.DeviceID]
	state.openFlows[flow.FlowID] = captureFlowEventSummary(flow, "open")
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
	delete(state.openFlows, flow.FlowID)
	if flow.flowEpoch != state.flowEpoch || flow.deviceEpoch != state.deviceEpoch[flow.DeviceID] {
		n.capture.mu.Unlock()
		return
	}
	state.flowSeq++
	flow.Seq = state.flowSeq
	flows := append(state.flows[flow.DeviceID], flow)
	state.flowsByID[flow.FlowID] = flow
	if len(flows) > captureFlowLimit {
		delete(state.flowsByID, flows[0].FlowID)
		flows[0] = nil
		flows = flows[1:]
	}
	state.flows[flow.DeviceID] = flows
	attempt := n.capture.deviceAttempts[flow.DeviceID]
	if attempt != nil && attempt.id == flow.attemptID {
		attempt.writes.Add(1)
	} else {
		attempt = nil
	}
	n.capture.mu.Unlock()
	if attempt != nil {
		attempt.writeFlow(*flow)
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
		Seq: flow.Seq, Method: flow.Method, URL: flow.URL, RuleID: flow.RuleID,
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
