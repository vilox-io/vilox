package agentloop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

const (
	ScopeUnclassified   = "unclassified"
	ScopeResettableTest = "resettableTest"

	scopeReasonUnclassified   = "data_scope_unclassified"
	scopeReasonResettableTest = "data_scope_resettable_test"
	scopeReasonUnavailable    = "data_scope_resolution_unavailable"
)

// ScopeRequest carries the facts one mutating in-app action depends on. The
// workspace-side resolver answers from the operator-declared data scope; the
// agent loop never reads workspace policy itself. Document and frame URLs are
// the raw binding values so the resolver can classify exact origins; they stay
// inside the internal pending record and never enter the public approval view.
type ScopeRequest struct {
	WorkspaceID       string   `json:"workspaceId"`
	DeviceID          string   `json:"deviceId,omitempty"`
	AppID             string   `json:"appId,omitempty"`
	Package           string   `json:"package,omitempty"`
	ForegroundPackage string   `json:"foregroundPackage,omitempty"`
	Method            string   `json:"method"`
	Primitive         string   `json:"primitive"`
	DocumentURL       string   `json:"documentUrl,omitempty"`
	FrameURLs         []string `json:"frameUrls,omitempty"`
}

// ScopeResolution is the resolver verdict for one request. Fingerprint must
// cover every workspace fact the verdict consumed: the declared scope entry,
// the resolved package mapping, backend origins and the network environment
// digest. Any later change to those inputs must yield a different fingerprint
// so a pending approval taken before the change can never dispatch.
// Reason is a stable machine token such as data_scope_unclassified, never a
// diagnostic sentence; both fields join the approval binding hash, so they
// must be deterministic for identical inputs. An empty fingerprint declares
// that the verdict consumed no workspace facts at all.
type ScopeResolution struct {
	Scope       string `json:"scope"`
	Reason      string `json:"reason,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

// DataScopeResolver resolves workspace data scope facts for one action. The
// owning injection lives in the api layer next to ValidateApplication. A nil
// resolver or an error fails closed: the action stays unclassified and stops
// at the approval card instead of guessing data ownership.
type DataScopeResolver func(ctx context.Context, req ScopeRequest) (ScopeResolution, error)

// appActionPrimitive classifies model tool calls by their input primitive.
// Observation, screenshots and scrolling never change application data, so
// they stay direct. Every other device.act action and every web click or fill
// is a possible state mutation and passes through the data scope gate. The
// classification never reads control captions or keywords.
func appActionPrimitive(method string, params map[string]any) (primitive string, gated bool) {
	switch method {
	case "web.click", "web.fill":
		return method, true
	case "device.act":
		action := stringValue(params["action"])
		if action == "scroll" {
			return action, false
		}
		if action == "" {
			action = "act"
		}
		return action, true
	}
	return "", false
}

// scopeRequestFor builds the deterministic fact set for one normalized action.
// At approval time the stored facts are re-resolved, so this projection must
// only use fields already frozen in the session record.
func scopeRequestFor(session Session, method string, params map[string]any, primitive string) ScopeRequest {
	req := ScopeRequest{
		WorkspaceID: session.WorkspaceID,
		DeviceID:    firstNonEmpty(session.Target.DeviceID, stringValue(params["deviceId"])),
		AppID:       session.Target.AppID,
		Method:      method,
		Primitive:   primitive,
	}
	if app, ok := session.Target.App.(string); ok {
		req.Package = app
	}
	if method == "device.act" {
		if session.Screen != nil {
			req.ForegroundPackage = session.Screen.AppID
		}
		return req
	}
	if session.Web != nil {
		req.ForegroundPackage = req.Package
		req.DocumentURL = session.Web.Binding.URL
		frames := []string{}
		seen := map[string]bool{}
		add := func(value string) {
			if value != "" && !seen[value] {
				seen[value] = true
				frames = append(frames, value)
			}
		}
		for _, root := range session.Web.Binding.RootPath {
			add(root.ExpectedURL)
		}
		if ref := intParam(params["nodeRef"]); ref >= 1 && ref <= len(session.Web.Nodes) {
			add(session.Web.Nodes[ref-1].FrameURL)
		}
		req.FrameURLs = frames
	}
	return req
}

// resolveScope answers the scope verdict for one request, failing closed on a
// missing resolver, a resolver error or an unknown verdict.
func (s *Service) resolveScope(ctx context.Context, req ScopeRequest) ScopeResolution {
	if s.ResolveDataScope == nil {
		return ScopeResolution{Scope: ScopeUnclassified, Reason: scopeReasonUnavailable}
	}
	resolution, err := s.ResolveDataScope(ctx, req)
	if err != nil {
		return ScopeResolution{Scope: ScopeUnclassified, Reason: scopeReasonUnavailable}
	}
	switch resolution.Scope {
	case ScopeResettableTest:
		if resolution.Reason == "" {
			resolution.Reason = scopeReasonResettableTest
		}
		return resolution
	case ScopeUnclassified:
		if resolution.Reason == "" {
			resolution.Reason = scopeReasonUnclassified
		}
		return resolution
	}
	return ScopeResolution{Scope: ScopeUnclassified, Reason: scopeReasonUnavailable}
}

// scopeCheckHash binds a pending approval to the exact facts and verdict it
// was created under. Only the request facts and the resolution output enter
// the hash; the approval is invalid as soon as either side changes.
func scopeCheckHash(req ScopeRequest, resolution ScopeResolution) string {
	type hashInput struct {
		WorkspaceID       string   `json:"workspaceId"`
		DeviceID          string   `json:"deviceId"`
		AppID             string   `json:"appId"`
		Package           string   `json:"package"`
		ForegroundPackage string   `json:"foregroundPackage"`
		Method            string   `json:"method"`
		Primitive         string   `json:"primitive"`
		DocumentURL       string   `json:"documentUrl"`
		FrameURLs         []string `json:"frameUrls"`
		Scope             string   `json:"scope"`
		Reason            string   `json:"reason"`
		Fingerprint       string   `json:"fingerprint"`
	}
	frames := req.FrameURLs
	if frames == nil {
		frames = []string{}
	}
	raw, err := json.Marshal(hashInput{
		WorkspaceID:       req.WorkspaceID,
		DeviceID:          req.DeviceID,
		AppID:             req.AppID,
		Package:           req.Package,
		ForegroundPackage: req.ForegroundPackage,
		Method:            req.Method,
		Primitive:         req.Primitive,
		DocumentURL:       req.DocumentURL,
		FrameURLs:         frames,
		Scope:             resolution.Scope,
		Reason:            resolution.Reason,
		Fingerprint:       resolution.Fingerprint,
	})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

const (
	approvalInternalScopeFacts = "scopeFacts"
	approvalInternalScope      = "scope"
	approvalInternalCheck      = "scopeCheck"
	approvalInternalResolution = "scopeFingerprint"
)

// scopeInternal stores everything the approved re-validation needs inside the
// internal pending record. Public projections strip both Params and Internal,
// so raw document URLs and exact input values never leave the engine.
func scopeInternal(req ScopeRequest, resolution ScopeResolution) map[string]any {
	facts := map[string]any{
		"workspaceId":       req.WorkspaceID,
		"deviceId":          req.DeviceID,
		"appId":             req.AppID,
		"package":           req.Package,
		"foregroundPackage": req.ForegroundPackage,
		"method":            req.Method,
		"primitive":         req.Primitive,
		"documentUrl":       req.DocumentURL,
		"frameUrls":         append([]string{}, req.FrameURLs...),
	}
	return map[string]any{
		approvalInternalScopeFacts: facts,
		approvalInternalScope:      resolution.Scope,
		approvalInternalResolution: resolution.Fingerprint,
		approvalInternalCheck:      scopeCheckHash(req, resolution),
	}
}

func scopeRequestFromInternal(internal map[string]any) (ScopeRequest, bool) {
	facts, ok := internal[approvalInternalScopeFacts].(map[string]any)
	if !ok {
		return ScopeRequest{}, false
	}
	req := ScopeRequest{
		WorkspaceID:       stringValue(facts["workspaceId"]),
		DeviceID:          stringValue(facts["deviceId"]),
		AppID:             stringValue(facts["appId"]),
		Package:           stringValue(facts["package"]),
		ForegroundPackage: stringValue(facts["foregroundPackage"]),
		Method:            stringValue(facts["method"]),
		Primitive:         stringValue(facts["primitive"]),
		DocumentURL:       stringValue(facts["documentUrl"]),
	}
	for _, raw := range stringSlice(facts["frameUrls"]) {
		if raw != "" {
			req.FrameURLs = append(req.FrameURLs, raw)
		}
	}
	return req, req.Method != "" && req.Primitive != ""
}

// revalidateScope re-runs the resolver against the facts frozen at approval
// creation. The verdict and its workspace fingerprint must match exactly;
// any data scope, package mapping, backend origin or environment change since
// the operator saw the card voids the approval before dispatch.
func (s *Service) revalidateScope(ctx context.Context, pending Approval) error {
	req, ok := scopeRequestFromInternal(pending.Internal)
	if !ok {
		return errApprovalStale
	}
	resolution := s.resolveScope(ctx, req)
	if scopeCheckHash(req, resolution) != stringValue(pending.Internal[approvalInternalCheck]) {
		return errApprovalStale
	}
	return nil
}

// buildApprovalPreview describes the exact object and effect of a pending
// in-app action. It is the only action detail the public approval surface
// ever exposes. Visible captions are facts; the impact text states the input
// primitive and that the engine makes no business semantic judgment.
func buildApprovalPreview(session Session, method string, params map[string]any, primitive string, resolution ScopeResolution) map[string]any {
	preview := map[string]any{
		"action":    method,
		"primitive": primitive,
		"scope":     resolution.Scope,
		"reason":    resolution.Reason,
		"deviceId":  firstNonEmpty(session.Target.DeviceID, stringValue(params["deviceId"])),
		"appId":     session.Target.AppID,
	}
	if app, ok := session.Target.App.(string); ok {
		preview["package"] = app
	}
	impact := ""
	if method == "device.act" {
		surface := map[string]any{"kind": "native"}
		if session.Screen != nil {
			surface["appId"] = session.Screen.AppID
		}
		preview["surface"] = surface
		switch primitive {
		case "tap", "longPress", "type", "scroll":
			if target := nativePreviewTarget(session, params); target != nil {
				preview["target"] = target
			}
		}
		impact = nativeImpactText(primitive, params)
	} else {
		surface := map[string]any{"kind": "web"}
		if session.Web != nil {
			surface["title"] = screenText(session.Web.Title)
			if address := displayWebURL(session.Web.Binding.URL); address != "" {
				surface["url"] = address
			}
		}
		preview["surface"] = surface
		if target := webPreviewTarget(session, params); target != nil {
			preview["target"] = target
		}
		impact = webImpactText(primitive)
	}
	preview["impact"] = impact
	addInputPreview(preview, method, params, primitive)
	return preview
}

func addInputPreview(preview map[string]any, method string, params map[string]any, primitive string) {
	if primitive == "longPress" {
		preview["durationMs"] = params["durationMs"]
	}
	if input := inputPreview(method, params, primitive); input != nil {
		preview["input"] = input
	}
}

func nativePreviewTarget(session Session, params map[string]any) map[string]any {
	if session.Screen == nil {
		return nil
	}
	ref := intParam(params["nodeRef"])
	if ref < 1 || ref > len(session.Screen.Nodes) {
		return nil
	}
	node := session.Screen.Nodes[ref-1]
	target := map[string]any{}
	if node.Role != "" {
		target["role"] = node.Role
	}
	if node.ID != "" {
		target["id"] = node.ID
	}
	if node.Text != "" && !node.Protected {
		target["text"] = node.Text
	}
	if node.Label != "" && !node.Protected {
		target["label"] = node.Label
	}
	if selector, ok := sanitizeResult(params["selector"]).(map[string]any); ok {
		target["selector"] = selector
	}
	if len(target) == 0 {
		return nil
	}
	return target
}

func webPreviewTarget(session Session, params map[string]any) map[string]any {
	if session.Web == nil {
		return nil
	}
	ref := intParam(params["nodeRef"])
	if ref < 1 || ref > len(session.Web.Nodes) {
		return nil
	}
	node := session.Web.Nodes[ref-1]
	target := map[string]any{}
	if node.Tag != "" {
		target["tag"] = node.Tag
	}
	if node.ID != "" {
		target["id"] = node.ID
	}
	if node.Text != "" && !node.Protected && !node.Editable {
		target["text"] = node.Text
	}
	if selector, ok := sanitizeResult(params["selector"]).(map[string]any); ok {
		target["selector"] = selector
	}
	if len(target) == 0 {
		return nil
	}
	return target
}

// inputPreview summarizes an input value without leaking it. Sensitive or
// protected content collapses to its length; ordinary text shows a bounded
// preview. The full value stays inside the internal pending params only.
func inputPreview(method string, params map[string]any, primitive string) map[string]any {
	var text string
	switch {
	case method == "web.fill":
		text, _ = params["text"].(string)
	case method == "device.act" && primitive == "type":
		text = nativeInputText(params)
	default:
		return nil
	}
	if text == "" && method != "device.act" {
		return nil
	}
	input := map[string]any{"present": true, "length": len([]rune(text))}
	if method == "device.act" {
		input["replace"] = params["replace"] == true
	}
	if sensitiveText(text) || sensitiveText(stringValue(params["text"])) || params["sensitive"] == true {
		input["redacted"] = true
		return input
	}
	runes := []rune(redactSensitiveText(text))
	if len(runes) > 80 {
		input["preview"] = string(runes[:80]) + "…"
	} else {
		input["preview"] = string(runes)
	}
	return input
}

func nativeImpactText(primitive string, params map[string]any) string {
	suffix := "该操作可能修改、删除、提交或发送应用数据。Vilox 未做业务语义判断，不能确认其可撤销。"
	switch primitive {
	case "tap":
		return "将在该应用当前页面点击目标控件。" + suffix
	case "longPress":
		return fmt.Sprintf("将在该应用当前页面长按目标控件 %d 毫秒。", intParam(params["durationMs"])) + suffix
	case "type":
		if params["replace"] == true {
			return "将覆盖该应用当前字段的内容。" + suffix
		}
		return "将在该应用当前字段末尾追加内容。" + suffix
	case "key":
		return "将向该应用发送按键 " + keyLabel(params["key"]) + "。" + suffix
	case "back":
		return "将在该应用执行返回操作。" + suffix
	case "home":
		return "将离开该应用回到设备主屏。" + suffix
	}
	return "将在该应用当前界面执行一次输入操作。" + suffix
}

func webImpactText(primitive string) string {
	suffix := "该操作可能修改、删除、提交、发送或产生付款。Vilox 未做业务语义判断，不能确认其可撤销。"
	if primitive == "web.fill" {
		return "将向该网页字段写入内容。" + suffix
	}
	return "将在该网页激活目标控件。" + suffix
}

func keyLabel(value any) string {
	if text := strings.TrimSpace(stringValue(value)); text != "" {
		return "`" + text + "`"
	}
	return "按键"
}

// publicApproval is the approval shape every public surface may see. For
// in-app actions the exact dispatch params and the internal scope facts stay
// inside the engine; the card, events, session reads and history only carry
// the structured preview.
func publicApproval(approval Approval) *Approval {
	if approval.Kind != ApprovalAppAction {
		return &approval
	}
	// Pending actions from previous versions have only the unit length or
	// omit the press duration. Rebuild those facts from the private action.
	if approval.Method == "device.act" && len(approval.Params) != 0 {
		preview, _ := approval.Data["preview"].(map[string]any)
		input, _ := preview["input"].(map[string]any)
		primitive := stringValue(preview["primitive"])
		if primitive == "type" && input["replace"] == nil || primitive == "longPress" && preview["durationMs"] == nil {
			params := decode(approval.Params)
			if normalizeNativeAction(params, "") == nil {
				preview = cloneMap(preview)
				addInputPreview(preview, approval.Method, params, primitive)
				approval.Reason = nativeImpactText(primitive, params)
				preview["impact"] = approval.Reason
				approval.Data = map[string]any{"preview": preview}
			}
		}
	}
	return &Approval{
		ID:        approval.ID,
		Kind:      approval.Kind,
		Risk:      approval.Risk,
		Reason:    approval.Reason,
		Method:    approval.Method,
		Data:      approval.Data,
		CreatedAt: approval.CreatedAt,
	}
}

// projectSession strips internal approval execution state from a session
// copy leaving the engine. The stored record keeps exact pending params for
// the single approved dispatch; nothing reading a session can reach them.
func projectSession(session Session) Session {
	session.Title = redactSensitiveText(session.Title)
	session.Web = session.Web.modelView()
	session.WebOwner = ""
	session.WebPort = 0
	// Stored calls can predate the public projection. Drafts read this same
	// copy, while approval and fill readback still use the private binding.
	session.Calls = slices.Clone(session.Calls)
	for i := range session.Calls {
		call := &session.Calls[i]
		if call.Method == "web.observe" || isWebInput(call.Method) {
			call.Params = publicWebFields(call.Params)
			call.Result = publicWebFields(call.Result)
		}
	}
	if session.Pending != nil && session.Pending.Kind == ApprovalAppAction {
		session.Pending = publicApproval(*session.Pending)
	}
	// Keep the caller’s ID mapping local to the stored session.
	session.LocalInputFields = nil
	return session
}

// dispatchSettlement carries the approval identity and data scope verdict of
// one mutating dispatch. It is passed explicitly through executeTool so the
// recorded ToolCall can prove which approval authorized it and under which
// scope it ran. It never travels through context: the execution path must
// show the settlement facts in its signature.
type dispatchSettlement struct {
	approvalID string
	scope      string
}

// Only dispatcher facts can establish that a write may have reached the device.
func errorOutcomeData(err error) map[string]any {
	var carrier interface{ OutcomeData() any }
	if !errors.As(err, &carrier) {
		return nil
	}
	data, _ := carrier.OutcomeData().(map[string]any)
	return data
}

// actionOutcome reads the structured settlement fact once the device and
// webview dispatchers surface one. A missing field is a legacy success, not
// evidence of application; the agent loop never infers outcome from prose.
func actionOutcome(result any) string {
	object, ok := result.(map[string]any)
	if !ok {
		return ""
	}
	switch outcome := stringValue(object["outcome"]); outcome {
	case OutcomeUnknown, OutcomeApplied, OutcomeRejectedBeforeEffect:
		return outcome
	}
	if object["written"] == true || object["sent"] == true || object["partial"] == true {
		return OutcomeUnknown
	}
	if object["written"] == false || object["sent"] == false {
		return OutcomeRejectedBeforeEffect
	}
	return ""
}

// Draft can read the session while the writer is still awaiting a receipt.
// A previously completed step must not make that partial draft replayable.
func (session Session) unresolvedMutation() bool {
	if session.OutcomeBlocked {
		return true
	}
	for _, call := range session.Calls {
		if (call.Status == "running" || call.Outcome == OutcomeUnknown) && mutatingInterruptedCall(call) {
			return true
		}
	}
	return false
}

func mutatingInterruptedCall(call ToolCall) bool {
	if call.Method == "agent.localInput" {
		return true
	}
	_, mutating := appActionPrimitive(call.Method, decode(call.Params))
	return mutating
}

var errApprovalStale = errorString("AGENT_APPROVAL_STALE")

type errorString string

func (e errorString) Error() string { return string(e) }
