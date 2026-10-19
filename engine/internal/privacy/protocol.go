package privacy

import (
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"reflect"
	"strings"
)

// Only concrete protocol DTOs get identity preservation. A backend map with
// keys such as inputId/hash/epoch is ordinary data and gets no exemption.
var protocolFields = map[string]string{
	"Observation":     "obsId captureSeq deviceId epoch providerInstance appContext studioStart studioEnd studioMonotonicStart studioMonotonicEnd deviceTime afterInput afterSettled contentHash mask screenshotRef treeRef studioInstanceId",
	"UINode":          "nodeId bounds sensitive enabled clickable checked",
	"Flow":            "flowId bindingId deviceId method status sourceLevel appIdentity requestBodyRef responseBodyRef requestHash responseHash requestSize responseSize truncated incomplete at protocol requestDecodedBodyRef responseDecodedBodyRef",
	"NativeInput":     "inputId ownerId deviceId attemptId epoch providerInstance journalInstanceId payloadHash operation studioState settlement partial createdAt certaintyMode releaseProofRef",
	"Receipt":         "inputId payloadHash epoch providerInstance journalInstanceId seq outcome source partial activeContact at",
	"ResourceClosure": "resourceId kind ownerScope ownerId critical requiredForVerdict status proofRef deviceId",
	"CheckResult":     "obligationId required source method sourceStrength evidenceRefs status notRunReason afterUnknownInput",
	"Obligation":      "obligationId required source sourceStrength",
	"Verdict":         "headline exitCode flags",
	"Attempt":         "attemptId runId testId deviceId index holdId epochAtStart bindingId lifecycle evidenceRefs evidenceComplete sealedAt startedAt finishedAt resetReceipt workerHash definitionHash",
	"Run":             "runId workspaceId definitionHash deviceIds kind lifecycle attemptIds createdAt sealedAt cancelRequested allowFlaky cancelledDeviceIds",
	"Device":          "deviceId platformIdentityRef platform osVersion epoch fenced holdId activeInputId controllerBinding providerInstance journalInstanceId bootIdentity debugTarget connectionGeneration preparationId",
	"Readiness":       "status checkedAt evidenceRef",
	"Capability":      "operation status protocolVersion certaintyMode probedAt evidenceRef supportedKeys",
	"EvidenceItem":    "evidenceId workspaceId kind hash size sensitive encrypted mask truncated captureSeq afterInput bindingId flowId obligationId studioStart studioEnd createdAt expiresAt availability redactedFrom appContext modelAllowed",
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
		maskText = node.Sensitive || c.HasSecret(node.Text) || c.HasSecret(node.ID)
		for _, selector := range c.sensitive {
			if matchNode(node, selector) {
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
		if t.Name() == "UINode" && name == "text" && maskText {
			result[name] = "[masked]"
			continue
		}
		if t.Name() == "UINode" && name == "sensitive" && maskText {
			result[name] = true
			continue
		}
		if t.Name() == "Flow" && (name == "requestHeaders" || name == "responseHeaders") {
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
				if key == "orientation" && (value == "portrait" || value == "landscape") {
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
			out[key] = c.reportSchemaPaths(value, []string{"definitionHash", "runtime.nodeVersion", "runtime.bootstrapHash", "runtime.sdkHash", "runtime.protocolVersion", "manifest.*.testId", "manifest.*.lineHash", "manifest.*.hash"})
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
	return err == nil && json.Unmarshal(raw, out) == nil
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
