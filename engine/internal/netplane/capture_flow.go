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

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/flowdecode"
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
}

func (n *Netplane) FlowsSince(deviceID string, seq int64) []FlowSummary {
	if n == nil || n.capture == nil {
		return []FlowSummary{}
	}
	return n.captureFlows("", deviceID, "", seq)
}

func (n *Netplane) CaptureFlows(workspace, deviceID, query string, seq int64) []FlowSummary {
	if n == nil || n.capture == nil {
		return []FlowSummary{}
	}
	return n.captureFlows(workspace, deviceID, query, seq)
}

func (n *Netplane) captureFlows(workspace, deviceID, query string, seq int64) []FlowSummary {
	n.capture.mu.Lock()
	addresses := map[string]bool{}
	if deviceID == "" {
		for address, ep := range n.capture.endpoints {
			if workspace == "" || ep.workspace == workspace {
				addresses[address] = true
			}
		}
	} else if device := n.capture.devices[deviceID]; device != nil {
		if workspace == "" || device.Workspace == workspace {
			addresses[device.Key] = true
		}
	}
	endpoints := make([]*captureEndpoint, 0, len(addresses))
	for address := range addresses {
		if ep := n.capture.endpoints[address]; ep != nil {
			endpoints = append(endpoints, ep)
		}
	}
	n.capture.mu.Unlock()
	result := []FlowSummary{}
	needle := strings.ToLower(query)
	for _, ep := range endpoints {
		ep.mu.RLock()
		for _, flow := range ep.flows {
			if flow.Seq <= seq {
				continue
			}
			if needle != "" && !strings.Contains(strings.ToLower(flow.URL), needle) &&
				!strings.Contains(strings.ToLower(flow.RequestBody), needle) &&
				!strings.Contains(strings.ToLower(flow.ResponseBody), needle) {
				continue
			}
			result = append(result, summarizeFlow(flow))
		}
		ep.mu.RUnlock()
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Seq < result[j].Seq })
	return result
}

func (n *Netplane) Flow(workspace, id string) (Flow, error) {
	if n == nil || n.capture == nil {
		return Flow{}, errors.New("NOT_FOUND")
	}
	n.capture.mu.Lock()
	endpoints := make([]*captureEndpoint, 0, len(n.capture.endpoints))
	for _, ep := range n.capture.endpoints {
		endpoints = append(endpoints, ep)
	}
	n.capture.mu.Unlock()
	for _, ep := range endpoints {
		if ep.workspace != workspace {
			continue
		}
		ep.mu.RLock()
		flow := ep.byID[id]
		if flow != nil {
			copy := *flow
			ep.mu.RUnlock()
			n.decodeCapturedFlow(&copy, ep.workspace)
			return copy, nil
		}
		ep.mu.RUnlock()
	}
	return Flow{}, errors.New("NOT_FOUND")
}

func (n *Netplane) decodeCapturedFlow(flow *Flow, workspace string) {
	if n.Descriptor == nil || flow == nil || !grpcMediaType(flow.ResponseHeaders["Content-Type"]) && !grpcMediaType(flow.RequestHeaders["Content-Type"]) {
		return
	}
	appCommit := ""
	if n.AppCommit != nil {
		appCommit = n.AppCommit(flow.DeviceID)
	}
	descriptor, err := n.captureDescriptor(context.Background(), workspace, appCommit)
	if err != nil {
		flow.DecodeError = err.Error()
		return
	}
	if descriptor == "" {
		return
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

func (n *Netplane) finishFlow(ep *captureEndpoint, flow *Flow, started time.Time, failure string) {
	flow.DurationMs = time.Since(started).Milliseconds()
	if failure != "" {
		flow.Error = failure
	}
	ep.mu.Lock()
	ep.flows = append(ep.flows, flow)
	ep.byID[flow.FlowID] = flow
	for len(ep.flows) > captureFlowLimit {
		delete(ep.byID, ep.flows[0].FlowID)
		ep.flows = ep.flows[1:]
	}
	ep.mu.Unlock()
	lifecycle := "closed"
	if flow.Incomplete {
		lifecycle = "interrupted"
	}
	n.publishFlowEvent(ep, flow, lifecycle)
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

func summarizeFlow(flow *Flow) FlowSummary {
	urlPreview, urlTruncated := previewText(flow.URL, 2048)
	methodPreview, methodTruncated := previewText(flow.Method, 128)
	ruleIDPreview, ruleIDTruncated := previewText(flow.RuleID, 200)
	return FlowSummary{FlowID: flow.FlowID, Seq: flow.Seq, DeviceID: flow.DeviceID, Method: flow.Method,
		URL: flow.URL, Status: flow.Status, At: flow.At, DurationMs: flow.DurationMs,
		SourceLevel: flow.SourceLevel, Truncated: flow.Truncated, Incomplete: flow.Incomplete,
		SizeBytes:  int64(len(flow.RequestBody) + len(flow.ResponseBody)),
		URLPreview: urlPreview, URLTruncated: urlTruncated,
		MethodPreview: methodPreview, MethodTruncated: methodTruncated,
		RuleIDPreview: ruleIDPreview, RuleIDTruncated: ruleIDTruncated,
		Mock: flow.Mock, Patched: flow.Patched, Error: flow.Error}
}
