package agentloop

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/store"
)

const webToolPrompt = `Native nodes under role "webview" are a preview of the embedded page. For page controls, inspect the DOM first. Keep using web tools across navigation, including when a new document loads. Use native tools for controls outside that page.
A device.act failure with AGENT_WEBVIEW_NODE_USE_DOM means the target belongs to this page preview. Inspect the DOM with web.observe and act with web.click or web.fill.
Use web.observe without tool arguments for the top document. For web.click, web.scroll and web.fill, set params.nodeRef to the numeric ref of the intended element in the latest web.nodes. Include params.text for web.fill. A ref is local to the current DOM scope and expires after each observation. Never use a native ref, an earlier ref or an element ID as a nodeRef.
For a click that returns to the native app, set readback to "native" to inspect the native screen immediately. For in-page actions and document navigation, omit readback to inspect the DOM.
Choose the exact intended click or fill target even when visible=false. The host first scrolls that target into view and reports web.scroll. Then use the new observation to decide the input. Avoid scrolling intermediate elements.
Use only nodeRef values from the current web observation for these inputs. web.binding.url shows the current document address with query values cleared and local directory paths reduced to the document name. Use its fragment for same-document navigation. The latest web nodes use their own references. On an editable field, matchesLastFill is an exact DOM value comparison against the last web.fill text. Use this and empty to verify the input without a screenshot. Use web.observe history for earlier document addresses, fragments and controls. The controls list reports disabled elements and field state without raw values. Never act on disabled elements. To enter a frame or shadow host, set web.observe params.rootRef to its current numeric ref. To switch from one nested scope to another, first return to the top document. When several pages exist, supply their exact visible title. Never supply scripts or debugger addresses. Use device.observe to return to native controls. Actions cause a new observation; never repeat an input to check its outcome.`

func isWebInput(method string) bool {
	return method == "web.click" || method == "web.fill" || method == "web.scroll"
}

func (s *liveScreen) hasWebBoundary() bool {
	return s != nil && s.WebViewBoundary
}

// Web tools are admitted only after the current frame proves a native
// WebView boundary or any earlier frame in this session proved one, or while
// the host already owns a live WebView binding. The per-frame proof flickers
// while a document loads, so the committed frame evidence is remembered as
// session state. A session that never saw a boundary must never make the
// agent open a debugger.
func (session Session) webToolsAllowed() bool {
	return session.Web != nil || session.WebBoundarySeen || session.Screen.hasWebBoundary()
}

func (session Session) webParams(method string, requested map[string]any) (map[string]any, error) {
	if session.Target.DeviceID == "" || stringValue(session.Target.App) == "" {
		return nil, errors.New("AGENT_LIVE_TARGET_REQUIRED")
	}
	if !session.webToolsAllowed() {
		return nil, errors.New("AGENT_WEBVIEW_NOT_BOUNDARY")
	}
	params := map[string]any{"deviceId": session.Target.DeviceID}
	if method == "web.observe" && requested["rootRef"] == nil {
		if title := stringValue(requested["title"]); title != "" {
			params["title"] = title
		}
		return params, nil
	}
	screen := session.Web
	if screen == nil || (requested["observationId"] != nil && requested["observationId"] != screen.ObservationID) {
		return nil, errors.New("AGENT_WEB_OBSERVATION_REQUIRED")
	}
	key := "nodeRef"
	if method == "web.observe" {
		key = "rootRef"
	}
	number, ok := contracts.JSONInteger(requested[key])
	if !ok || number < 1 || number > int64(len(screen.Nodes)) {
		return nil, errNodeNotObserved
	}
	ref := int(number)
	node := screen.Nodes[ref-1]
	if node.Protected || (method == "web.fill" && (requested["sensitive"] == true || requested["protected"] == true)) {
		return nil, errors.New("AGENT_PROTECTED_INPUT")
	}
	selector, err := screen.selector(ref)
	if err != nil {
		return nil, err
	}
	params["observationId"] = screen.ObservationID
	params["title"] = screen.Title
	setWebAddress(params, screen.Binding.URL)
	params["rootPath"] = screen.Binding.RootPath
	if method == "web.observe" {
		step := selector.Steps[0]
		if step.Kind != "css" {
			return nil, errors.New("AGENT_WEB_ROOT_SELECTOR_REQUIRED")
		}
		root := contracts.WebRoot{Selector: step.Value}
		switch {
		case node.FrameURL != "":
			root.Kind = "frame"
			root.ExpectedURL = node.FrameURL
		case node.ShadowHost:
			root.Kind = "shadow"
		default:
			return nil, errors.New("AGENT_WEB_ROOT_REQUIRED")
		}
		params["rootPath"] = append(append([]contracts.WebRoot{}, screen.Binding.RootPath...), root)
		return params, nil
	}
	if !node.Enabled {
		return nil, errors.New("AGENT_WEB_NODE_NOT_ACTIONABLE")
	}
	if method == "web.click" && node.Visible && requested["readback"] == "native" {
		params["readback"] = "native"
	}
	if method == "web.fill" {
		text, present := requested["text"].(string)
		if !node.Editable || !present {
			return nil, errors.New("AGENT_WEB_INPUT_REQUIRED")
		}
		params["text"] = text
	}
	params["selector"] = selector
	params["nodeRef"] = ref
	return params, nil
}

func (s *Service) webOperation(ctx context.Context, session *Session, method string, params map[string]any, id string) (any, error) {
	if s.WebCall == nil {
		return nil, errors.New("WEBVIEW_UNAVAILABLE")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	device, app := session.Target.DeviceID, stringValue(session.Target.App)
	invoke := func(operation string, args map[string]any) (any, error) {
		if session.WebPort != 0 {
			args["debugPort"] = session.WebPort
		}
		if err := s.RequireAgentEnabled(ctx, session.WorkspaceID); err != nil {
			return map[string]any{"outcome": OutcomeRejectedBeforeEffect}, err
		}
		return s.WebCall(ctx, session.WorkspaceID, session.WebOwner, device, app, operation, args)
	}
	if isWebInput(method) {
		frame := session.Web
		if frame == nil || params["observationId"] != frame.ObservationID {
			return nil, errors.New("AGENT_WEB_OBSERVATION_REQUIRED")
		}
		wire := map[string]any{"contextId": frame.Binding.ContextID, "selector": params["selector"]}
		raw, err := invoke("web.inspect", wire)
		if err != nil {
			return map[string]any{"outcome": OutcomeRejectedBeforeEffect}, err
		}
		capture, ok := raw.(contracts.WebInspection)
		if ok && s.Evidence != nil {
			s.Evidence.Delete(capture.EvidenceRef)
		}
		if !ok || capture.Binding.DocumentID != frame.Binding.DocumentID || !capture.Complete || len(capture.Elements) != 1 {
			return nil, errors.New("AGENT_WEB_TARGET_CHANGED")
		}
		found := compactWebScreen(id, capture).Nodes[0]
		expected := frame.Nodes[intParam(params["nodeRef"])-1]
		if found.ID != expected.ID || found.Tag != expected.Tag || found.Text != expected.Text || found.Protected {
			return nil, errors.New("AGENT_WEB_TARGET_CHANGED")
		}
		wire["captureId"] = capture.CaptureID
		if method == "web.fill" {
			wire["text"] = params["text"]
		}
		reply, err := invoke(method, wire)
		if err != nil {
			return reply, err
		}
		result := map[string]any{"ok": true, "documentId": frame.Binding.DocumentID}
		if outcome := actionOutcome(reply); outcome != "" {
			result["outcome"] = outcome
		}
		return result, nil
	}
	raw, err := invoke("web.targets", map[string]any{})
	if err != nil {
		return nil, err
	}
	targets, ok := raw.([]contracts.WebTarget)
	if !ok {
		return nil, errors.New("WEBVIEW_TARGET_CONTRACT_INVALID")
	}
	session.Web = nil
	var matches []contracts.WebTarget
	titles := make([]string, 0, len(targets))
	title := stringValue(params["title"])
	for _, target := range targets {
		// WebKit lists a provisional page before navigation commits.
		if target.URL == "" || target.URL == "about:blank" && target.Title == "" {
			continue
		}
		titles = append(titles, screenText(target.Title))
		if title == "" || title == target.Title || title == screenText(target.Title) {
			matches = append(matches, target)
		}
	}
	if len(matches) != 1 {
		return map[string]any{"titles": titles, "bound": false}, nil
	}
	target := matches[0]
	args := map[string]any{"targetId": target.TargetID, "url": target.URL}
	if roots := params["rootPath"]; roots != nil {
		args["rootPath"] = roots
	}
	raw, err = invoke("web.bind", args)
	if err != nil {
		return nil, err
	}
	binding, ok := raw.(contracts.WebBinding)
	if !ok {
		return nil, errors.New("WEBVIEW_BINDING_INVALID")
	}
	// Read controls and leaf content, excluding passwords and hidden form data.
	query := contracts.WebSelector{Steps: []contracts.WebSelectorStep{{Kind: "css", Value: ":is([id],button,a,input,textarea,select,iframe,canvas,[role],p,h1,h2,output):not(input[type=password]):not(input[type=hidden]):not(script):not(style)"}}}
	raw, err = invoke("web.inspect", map[string]any{"contextId": binding.ContextID, "selector": query})
	if err != nil {
		return nil, err
	}
	capture, ok := raw.(contracts.WebInspection)
	if !ok {
		return nil, errors.New("WEBVIEW_INSPECTION_INVALID")
	}
	frame := compactWebScreen(id, capture)
	frame.compareLastFill(session, capture)
	frame.Title = screenText(target.Title)
	session.Web = frame
	address, fragment := webAddressView(binding.URL)
	return map[string]any{
		"title": frame.Title, "url": address, "fragment": fragment,
		"targetId": binding.TargetID,
		"nodes":    len(frame.Nodes), "truncated": frame.Truncated,
		"controls": frame.historyControls(), "evidenceId": capture.EvidenceRef,
	}, nil
}

// Tool logs drop URL fragments to avoid leaking tokens. Keep simple document
// anchors separately for exact replay and omit local device container paths.
func setWebAddress(params map[string]any, address string) {
	delete(params, "fragment")
	parsed, err := url.Parse(address)
	if err != nil {
		return
	}
	safeAddress, fragment := webAddressView(address)
	if parsed.Scheme == "file" || parsed.Scheme == "resource" {
		address = safeAddress
	}
	params["url"] = address
	if fragment != "" {
		params["fragment"] = fragment
	}
}

func webAddressView(value string) (string, string) {
	parsed, err := url.Parse(value)
	if err != nil {
		return "", ""
	}
	switch strings.ToLower(parsed.Scheme) {
	case "file", "resource":
		// Expose the document name without a device container path.
		parsed.Host, parsed.Path, parsed.RawPath = "", "/"+path.Base(parsed.Path), ""
	case "http", "https":
	default:
		return "", ""
	}
	parsed.User = nil
	query := parsed.Query()
	for key := range query {
		query.Set(key, "")
	}
	parsed.RawQuery = query.Encode()
	parsed.ForceQuery = false
	fragment := ""
	if parsed.Fragment != "" && !strings.ContainsAny(parsed.Fragment, "?=&") &&
		!sensitiveKey(parsed.Fragment) && !sensitiveText(parsed.Fragment) {
		fragment = parsed.EscapedFragment()
	}
	parsed.Fragment, parsed.RawFragment = "", ""
	parsed.Path = redactSensitiveText(parsed.Path)
	parsed.RawPath = ""
	return parsed.String(), fragment
}

func displayWebURL(value string) string {
	address, fragment := webAddressView(value)
	if address == "" {
		return ""
	}
	if fragment != "" {
		return address + "#" + fragment
	}
	return address
}

// Tool logs can contain ordinary query values that generic credential
// redaction preserves. Expose the same address shape as the live Web screen.
func publicWebFields(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	fields := decode(raw)
	if address, ok := fields["url"].(string); ok {
		fields["url"] = displayWebURL(address)
	}
	if title, ok := fields["title"].(string); ok {
		fields["title"] = screenText(title)
	}
	roots, _ := fields["rootPath"].([]any)
	for _, item := range roots {
		root, _ := item.(map[string]any)
		if address, ok := root["expectedUrl"].(string); ok {
			root["expectedUrl"] = displayWebURL(address)
		}
	}
	return encode(fields)
}

func (s *Service) beginWeb(ctx context.Context, session *Session) error {
	if session.WebOwner != "" {
		return nil
	}
	if !session.webToolsAllowed() {
		return errors.New("AGENT_WEBVIEW_NOT_BOUNDARY")
	}
	if err := s.RequireAgentEnabled(ctx, session.WorkspaceID); err != nil {
		return err
	}
	port, err := s.WebPort(ctx, session.WorkspaceID, session.Target.DeviceID, stringValue(session.Target.App))
	if err != nil {
		return err
	}
	session.WebPort = port
	session.WebOwner = store.ID("agent-web")
	return nil
}
