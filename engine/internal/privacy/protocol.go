package privacy

import (
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"math"
	"reflect"
	"strings"
)

// Only concrete protocol DTOs get identity preservation. A backend map with
// keys such as inputId/hash/epoch is ordinary data and gets no exemption.
var protocolFields = map[string]string{
	"ModelAction":              "action evidenceRefs",
	"ModelReview":              "status evidenceRefs",
	"AgentQuery":               "evidenceRefs",
	"ModelVisualSearch":        "status bounds evidenceRefs",
	"ModelVisualGround":        "status bounds evidenceRefs",
	"VisualTargetFrame":        "evidenceId sourceScreenshotRef role sourceWidth sourceHeight sourceBounds width height",
	"VisualTargetResult":       "targetId precision observationId captureSeq deviceId appContext screenshotRef imageHash width height bounds evidenceRefs evidenceId",
	"ScreenTextConfig":         "languages recognitionLevel revision languageCorrection minimumTextHeight",
	"ScreenTextLine":           "confidence bounds",
	"ScreenTextReadResult":     "resultId observationId captureSeq deviceId appContext screenshotRef evidenceId source imageHash width height",
	"PlannedCase":              "",
	"CaseDraftBase":            "caseId revision",
	"ExplorationOrigin":        "runId attemptId deviceId definitionHash recordedRevision evidenceRefs",
	"CaseIterationBaseline":    "caseId revision",
	"CaseIteration":            "baselineVersion baselineHash candidateHash changesHash state error",
	"CaseIterationChange":      "category operation id occurrence",
	"Observation":              "treeStructure treeComplete obsId captureSeq deviceId epoch providerInstance appContext studioStart studioEnd studioMonotonicStart studioMonotonicEnd deviceTime afterInput afterSettled contentHash mask screenshotRef treeRef studioInstanceId inputStateHash privacyFingerprint keyboardVisible",
	"ObservationOrigin":        "holdId connectionHash",
	"UINode":                   "nodeId bounds sensitive enabled clickable checked focused visible",
	"Flow":                     "flowId lifecycle sessionId generation bindingId deviceId method status sourceLevel appIdentity requestBodyRef responseBodyRef requestHash responseHash requestSize responseSize truncated incomplete at protocol requestDecodedBodyRef responseDecodedBodyRef streamChunkCount streamEvidenceRefs mockSetId mockRevision exchangeRef forwardedRequestBodyRef forwardedRequestHash forwardedRequestSize deliveredResponseBodyRef deliveredResponseHash deliveredResponseSize",
	"NetworkFlowPage":          "nextCursor highWatermark",
	"NetworkFlowSummary":       "flowId sessionId bindingId deviceId generation status sourceLevel at protocol grpc lifecycle incomplete truncated exchangeRef streamChunkCount urlTruncated methodTruncated ruleIdTruncated",
	"NetworkFlowRead":          "flowId sessionId bindingId deviceId generation workspaceId sourceKind sourceId revision offset total base64 nextCursor",
	"NetworkSnapshotPage":      "nextCursor highWatermark",
	"NetworkSnapshotSummary":   "snapshotId workspaceId sessionId deviceId bindingId generation reason state createdAt expiresAt borrowedBy revision inFlight flowCount",
	"NetworkStreamChunk":       "chunkId flowId sessionId bindingId deviceId evidenceId at hash sequence kind direction offset size firstFrame lastFrame",
	"NetworkStreamPage":        "nextCursor highWatermark lifecycle truncated",
	"NativeInput":              "inputId ownerId deviceId attemptId epoch providerInstance journalInstanceId payloadHash authoredRequestHash operation studioState settlement partial createdAt certaintyMode releaseProofRef",
	"Receipt":                  "inputId payloadHash epoch providerInstance journalInstanceId seq outcome source partial activeContact at",
	"ResourceClosure":          "resourceId kind ownerScope ownerId critical requiredForVerdict status proofRef deviceId",
	"CheckResult":              "obligationId required source method sourceStrength evidenceRefs status notRunReason afterUnknownInput",
	"ExecutedCheckAssertion":   "state reason privacyFingerprint",
	"ExecutedUIAssertion":      "matcher timeoutMs observationId",
	"ExecutedNetworkAssertion": "timeoutMs sourceStrength",
	"ExecutedBackendAssertion": "",
	"ExecutedValueAssertion":   "",
	"ExecutedVisualAssertion":  "evidenceId hash",
	"ExecutedWebAssertion":     "contextId matcher timeoutMs negated",
	"ExecutedAgentAssertion":   "",
	"Obligation":               "obligationId required source sourceStrength",
	"Verdict":                  "headline exitCode flags",
	"Attempt":                  "attemptId runId testId deviceId index holdId epochAtStart bindingId lifecycle evidenceRefs evidenceComplete sealedAt startedAt finishedAt resetReceipt workerHash definitionHash",
	"AttemptAttachment":        "contentType evidenceId bounds",
	"AuthorFailure":            "stage index code",
	"Run":                      "runId workspaceId definitionHash deviceIds kind lifecycle attemptIds createdAt sealedAt cancelRequested allowFlaky cancelledDeviceIds",
	"Device":                   "deviceId platformIdentityRef platform osVersion epoch fenced holdId activeInputId controllerBinding providerInstance journalInstanceId bootIdentity debugTarget connectionGeneration preparationId",
	"Readiness":                "status checkedAt evidenceRef",
	"Capability":               "operation status protocolVersion certaintyMode probedAt evidenceRef supportedKeys",
	"EvidenceItem":             "evidenceId workspaceId kind hash size sensitive encrypted mask truncated captureSeq afterInput bindingId flowId obligationId studioStart studioEnd createdAt expiresAt availability redactedFrom appContext modelAllowed",
	"WebTarget":                "targetId app",
	"WebRoot":                  "",
	"WebBinding":               "contextId deviceId app targetId documentId epoch providerInstance nativeObservationId",
	"WebSelectorStep":          "index exact includeHidden",
	"WebSelector":              "",
	"WebBox":                   "",
	"WebElement":               "nodeId textComplete valueAvailable sensitive enabled visible editable checked focused",
	"WebInspection":            "captureId complete total evidenceRef",
	"WebBindRequest":           "targetId parentContextId",
	"WebInspectRequest":        "contextId",
	"WebAction":                "app contextId captureId",
}

func (c *Context) protocolValue(value any) (map[string]any, bool) {
	v := reflect.ValueOf(value)
	if !v.IsValid() {
		return nil, false
	}
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return nil, false
		}
		v = v.Elem()
	}
	t := v.Type()
	if v.Kind() != reflect.Struct || t.PkgPath() != reflect.TypeOf(contracts.Observation{}).PkgPath() {
		return nil, false
	}
	fields, ok := protocolFields[t.Name()]
	if !ok {
		return nil, false
	}
	protected := map[string]bool{}
	for _, name := range strings.Fields(fields) {
		protected[name] = true
	}
	maskText := false
	if node, ok := v.Interface().(contracts.UINode); ok {
		return c.redactUINode(node), true
	}
	webElement, isWebElement := v.Interface().(contracts.WebElement)
	if isWebElement {
		maskText = webElement.Sensitive || c.HasSecret(webElement.Text) || c.HasSecret(webElement.ID) || webElement.Value != nil && c.HasSecret(*webElement.Value)
		for _, selector := range c.sensitive {
			if matchNode(contracts.UINode{NodeID: webElement.NodeID, ID: webElement.ID, Text: webElement.Text}, selector) {
				maskText = true
			}
		}
	}
	result := map[string]any{}
	for index := 0; index < t.NumField(); index++ {
		field := t.Field(index)
		if field.PkgPath != "" {
			continue
		}
		tag := field.Tag.Get("json")
		name := strings.Split(tag, ",")[0]
		if name == "-" {
			continue
		}
		if name == "" {
			name = field.Name
		}
		fv := v.Field(index)
		if (strings.Contains(tag, ",omitempty") || strings.Contains(tag, ",omitzero")) && fv.IsZero() {
			continue
		}
		if (t.Name() == "UINode" || isWebElement) && name == "text" && maskText {
			result[name] = "[masked]"
			continue
		}
		if (t.Name() == "UINode" || isWebElement) && name == "sensitive" && maskText {
			result[name] = true
			continue
		}
		if isWebElement && name == "value" && (maskText || !webElement.ValueAvailable) {
			continue
		}
		if isWebElement && name == "valueAvailable" && maskText {
			result[name] = false
			continue
		}
		if t.Name() == "UINode" && name == "inputProtection" && (fv.String() == "unknown" || fv.String() == "protected" || fv.String() == "public") {
			result[name] = fv.String()
			continue
		}
		if name == "kind" && controlWebKind(t.Name(), fv.String()) {
			result[name] = fv.String()
			continue
		}
		if t.Name() == "WebBox" && controlWebGeometry(name, fv.Interface()) {
			result[name] = fv.Interface()
			continue
		}
		if t.Name() == "Flow" && (name == "requestHeaders" || name == "responseHeaders" || name == "forwardedRequestHeaders" || name == "deliveredResponseHeaders") {
			headers := map[string]string{}
			for key, value := range fv.Interface().(map[string]string) {
				headers[key] = c.Header(key, value)
			}
			result[name] = headers
			continue
		}
		if t.Name() == "Observation" && name == "viewport" {
			view := map[string]any{}
			for key, value := range fv.Interface().(map[string]any) {
				if key == "orientation" && (value == "portrait" || value == "landscape") || controlGeometry(key, value) {
					view[key] = value
				} else {
					view[key] = c.RedactValue(value)
				}
			}
			result[name] = view
			continue
		}
		if protected[name] {
			result[name] = fv.Interface()
		} else {
			result[name] = c.RedactValue(fv.Interface())
		}
	}
	return result, true
}

func controlWebKind(protocol, value string) bool {
	switch protocol {
	case "WebRoot":
		return value == "frame" || value == "shadow"
	case "WebSelectorStep":
		return value == "css" || value == "testId" || value == "text" || value == "role" || value == "label" || value == "nth"
	default:
		return false
	}
}

func controlWebGeometry(name string, value any) bool {
	if name != "x" && name != "y" && name != "width" && name != "height" {
		return false
	}
	raw, err := json.Marshal(value)
	var number float64
	if err != nil || contracts.DecodeJSON(raw, &number) != nil || math.IsNaN(number) || math.IsInf(number, 0) {
		return false
	}
	return name == "x" || name == "y" || number >= 0
}

// Geometry is a validated control fact in an Observation, not business data.
// Unknown viewport keys and malformed geometry retain ordinary redaction.
func controlGeometry(key string, value any) bool {
	count := 0
	switch key {
	case "physicalSize", "logicalSize":
		count = 2
	case "transform":
		count = 6
	default:
		return false
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return false
	}
	var numbers []float64
	if contracts.DecodeJSON(raw, &numbers) != nil || len(numbers) != count {
		return false
	}
	for _, number := range numbers {
		if math.IsNaN(number) || math.IsInf(number, 0) {
			return false
		}
	}
	return count == 6 || numbers[0] > 0 && numbers[1] > 0
}

// RedactReport is for the host-owned report envelope only, after its sealed
// payload hash has been verified. Explicit schema paths recover concrete DTOs
// after JSON readback; arbitrary nested business data remains generic data.
func (c *Context) RedactReport(report map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range report {
		switch key {
		case "version", "workspaceId", "sealedAt", "manifestHash", "sourceManifestHash", "exportRedactedAt":
			out[key] = value
		case "run":
			var v contracts.Run
			if decodeProtocol(value, &v) {
				out[key] = c.RedactValue(v)
			} else {
				out[key] = c.RedactValue(value)
			}
		case "attempts":
			var v []contracts.Attempt
			if decodeProtocol(value, &v) {
				out[key] = c.RedactValue(v)
			} else {
				out[key] = c.RedactValue(value)
			}
		case "devices":
			var v []contracts.Device
			if decodeProtocol(value, &v) {
				out[key] = c.RedactValue(v)
			} else {
				out[key] = c.RedactValue(value)
			}
		case "evidenceManifest":
			var v []contracts.EvidenceItem
			if decodeProtocol(value, &v) {
				out[key] = c.RedactValue(v)
			} else {
				out[key] = c.RedactValue(value)
			}
		case "nativeInputs":
			var v []contracts.NativeInput
			if decodeProtocol(value, &v) {
				out[key] = c.RedactValue(v)
			} else {
				out[key] = c.RedactValue(value)
			}
		case "nativeScope":
			out[key] = c.reportSchemaPaths(value, []string{"runId", "workspaceId", "holds.*.holdId", "holds.*.deviceId", "holds.*.epoch"})
		case "nativeInputOrigins":
			out[key] = c.reportSchemaPaths(value, []string{"*.inputId", "*.runId", "*.holdId", "*.deviceId", "*.attemptId", "*.purpose"})
		case "retryLinks":
			out[key] = c.reportSchemaPaths(value, []string{"*.attemptId", "*.previousAttemptId", "*.resetInputId", "*.testId", "*.deviceId"})
		case "matrix":
			out[key] = c.reportSchemaPaths(value, []string{"*.testId", "*.deviceId", "*.applicable", "*.status", "*.verdict.headline", "*.verdict.exitCode", "*.verdict.flags"})
		case "executionPlan":
			out[key] = c.reportSchemaPaths(value, []string{"runId", "workspaceId", "definitionHash", "hash", "cells.*.testId", "cells.*.deviceId", "cells.*.platform", "cells.*.applicable"})
		case "definition":
			out[key] = c.reportSchemaPaths(value, []string{"definitionHash", "runtime.nodeVersion", "runtime.bootstrapHash", "runtime.sdkHash", "runtime.protocolVersion", "manifest.*.testId", "manifest.*.lineHash", "manifest.*.hash", "planningContext.contextDigest", "planningContext.contextRefs.*.sha256"})
		case "evidenceIssues":
			out[key] = c.reportSchemaPaths(value, []string{"*.attemptId", "*.evidenceId", "*.required"})
		case "headers", "requestHeaders", "responseHeaders":
			out[key] = c.RedactValue(map[string]any{key: value}).(map[string]any)[key]
		default:
			out[key] = c.RedactValue(value)
		}
	}
	return out
}
func decodeProtocol(value, out any) bool {
	raw, err := json.Marshal(value)
	return err == nil && contracts.DecodeJSON(raw, out) == nil
}

func (c *Context) reportSchemaPaths(value any, paths []string) any {
	var original any
	if !decodeProtocol(value, &original) {
		return "[unavailable]"
	}
	redacted := c.RedactValue(original)
	var copyPath func(any, any, []string)
	copyPath = func(from, to any, path []string) {
		if len(path) == 0 {
			return
		}
		if path[0] == "*" {
			a, aok := from.([]any)
			b, bok := to.([]any)
			if aok && bok && len(a) == len(b) {
				for i := range a {
					copyPath(a[i], b[i], path[1:])
				}
			}
			return
		}
		a, aok := from.(map[string]any)
		b, bok := to.(map[string]any)
		if !aok || !bok {
			return
		}
		v, ok := a[path[0]]
		if !ok {
			return
		}
		if len(path) == 1 {
			b[path[0]] = v
			return
		}
		copyPath(v, b[path[0]], path[1:])
	}
	for _, path := range paths {
		copyPath(original, redacted, strings.Split(path, "."))
	}
	return redacted
}
