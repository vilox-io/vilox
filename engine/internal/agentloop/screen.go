package agentloop

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/vilox-io/vilox/engine/contracts"
)

var errNodeNotObserved = errors.New("AGENT_NODE_NOT_OBSERVED")

// References only address the latest live frame. The durable selector uses
// semantic properties and the closest named ancestor, never a list index.
type screenNode struct {
	Ref                 int    `json:"ref"`
	Parent              int    `json:"parent,omitempty"`
	ID                  string `json:"id,omitempty"`
	Text                string `json:"text,omitempty"`
	CaptionClass        string `json:"captionClass,omitempty"`
	LengthUTF16         int    `json:"lengthUTF16,omitempty"`
	TextTail            string `json:"textTail,omitempty"`
	Label               string `json:"label,omitempty"`
	Role                string `json:"role,omitempty"`
	Enabled             bool   `json:"enabled"`
	Clickable           bool   `json:"clickable,omitempty"`
	Editable            bool   `json:"editable,omitempty"`
	Scrollable          bool   `json:"scrollable,omitempty"`
	Checked             *bool  `json:"checked,omitempty"`
	Selected            *bool  `json:"selected,omitempty"`
	Focused             *bool  `json:"focused,omitempty"`
	Protected           bool   `json:"protected,omitempty"`
	InputProtection     string `json:"inputProtection,omitempty"`
	LocalInputAvailable bool   `json:"localInputAvailable,omitempty"`
	LocalInputReason    string `json:"localInputReason,omitempty"`
	LocalInputLabel     string `json:"localInputLabel,omitempty"`
	CoveredByKeyboard   bool   `json:"coveredByKeyboard,omitempty"`
}

type liveScreen struct {
	Platform          string                                    `json:"platform,omitempty"`
	ObservationID     string                                    `json:"observationId"`
	DeviceID          string                                    `json:"deviceId"`
	AppID             string                                    `json:"appId"`
	Nodes             []screenNode                              `json:"nodes"`
	LocalInputTargets map[int]contracts.NativeActTargetIdentity `json:"localInputTargets,omitempty"`
	WebViewBoundary   bool                                      `json:"-"`
	Protected         bool                                      `json:"protected,omitempty"`
	Truncated         bool                                      `json:"truncated,omitempty"`
	ValuesRedacted    bool                                      `json:"valuesRedacted,omitempty"`
	KeyboardVisible   bool                                      `json:"keyboardVisible,omitempty"`
	observedBools     map[int]nativeObservedBooleans            `json:"-"`
}

type nativeObservedBooleans struct {
	Enabled *bool
	Visible *bool
}

type modelScreen struct {
	ObservationID   string `json:"observationId"`
	DeviceID        string `json:"deviceId"`
	AppID           string `json:"appId"`
	Nodes           []any  `json:"nodes"`
	Protected       bool   `json:"protected,omitempty"`
	Truncated       bool   `json:"truncated,omitempty"`
	ValuesRedacted  bool   `json:"valuesRedacted,omitempty"`
	KeyboardVisible bool   `json:"keyboardVisible,omitempty"`
}

type redactedScreenNode struct {
	Ref             int    `json:"ref"`
	Protected       bool   `json:"protected,omitempty"`
	InputProtection string `json:"inputProtection,omitempty"`
	LocalInputLabel string `json:"localInputLabel,omitempty"`
}

// Some native trees cannot identify secure editors. Keep the control
// addressable by ID, but keep its value and child captions out of the
// model projection and the archived observation. Explicitly protected
// controls follow the same rule: their subtree is part of the private editor,
// never public observation content for the model.
func redactSensitiveEditors(nodes []contracts.UINode) bool {
	redacted := false
	for i := range nodes {
		node := &nodes[i]
		if node.InputProtection == "protected" || node.InputProtection == "unknown" || node.InputProtection == "" && node.Editable != nil && *node.Editable {
			node.Text, node.Label, node.Hint, node.Placeholder, node.Children = "", nil, nil, nil, nil
			redacted = true
		} else if redactSensitiveEditors(node.Children) {
			redacted = true
		}
	}
	return redacted
}

func compactScreen(call ToolCall, object map[string]any) *liveScreen {
	if object["source"] != "live" || object["stale"] != false || object["tree"] == nil {
		return nil
	}
	var roots []contracts.UINode
	rawTree := encode(object["tree"])
	if json.Unmarshal(rawTree, &roots) != nil {
		return nil
	}
	rawRoots, _ := object["tree"].([]any)
	screen := &liveScreen{
		Platform:      stringValue(object["platform"]),
		ObservationID: call.ID,
		DeviceID:      stringValue(decode(call.Params)["deviceId"]),
		AppID:         stringValue(object["appId"]),
		Protected:     contracts.HasProtectedInput(roots),
	}
	keyboardRects := screen.scanFrame(roots, nil)
	if redactSensitiveEditors(roots) {
		screen.ValuesRedacted = true
		object["tree"] = roots
	}
	// The pixels can contain editors missing from an incomplete tree.
	if screen.ValuesRedacted || len(roots) == 0 || object["treeComplete"] == false {
		delete(object, "screenshot")
	}
	var visit func([]contracts.UINode, []any, int)
	visit = func(nodes []contracts.UINode, rawNodes []any, parent int) {
		aligned := len(nodes) == len(rawNodes)
		for index, node := range nodes {
			var rawNode map[string]any
			if aligned {
				rawNode, _ = rawNodes[index].(map[string]any)
			}
			// Keyboard keys are system input chrome, never action targets,
			// and their captions stay out of the model projection.
			if isKeyboardNode(node) {
				continue
			}
			if !includeScreenNode(node) {
				continue
			}
			if len(screen.Nodes) >= 120 {
				screen.Truncated = true
				return
			}
			id := node.ID
			for _, field := range node.UnavailableFields {
				if field == "id" {
					id = ""
					break
				}
			}
			item := screenNode{
				Parent: parent, ID: id, Enabled: node.Enabled, Clickable: node.Clickable,
				Editable: node.Editable != nil && *node.Editable, Scrollable: node.Scrollable != nil && *node.Scrollable,
				Focused: node.Focused, Checked: node.Checked, Selected: node.Selected,
				Protected:         node.InputProtection == "protected",
				InputProtection:   node.InputProtection,
				CoveredByKeyboard: keyboardCovered(node.Bounds, keyboardRects),
			}
			facts := nativeObservedBooleans{Enabled: observedEnabled(node, rawNode)}
			if !unavailableNodeField(node, "visible") {
				facts.Visible = node.Visible
			}
			if item.InputProtection == "" && item.Editable {
				item.InputProtection = "unknown"
			}
			if node.Role != nil {
				item.Role = *node.Role
			}
			// Native accessibility trees also contain the embedded document.
			// Keep its boundary so the decision model can select DOM inspection.
			if isWebViewNode(node) {
				item.Role = "webview"
			}
			// Some native trees expose an action container with its caption
			// in a separate text child. Keep the caption inside the row scope
			// without binding the action to a transient container ID.
			if item.Clickable && !item.Editable && node.Text == "" {
				if caption := actionCaption(node.Children); caption != nil {
					item.CaptionClass = caption.Class
					node.Text, node.Children = caption.Text, nil
				}
			}
			if !item.Protected {
				item.Text = screenText(node.Text)
				if item.Editable && node.InputProtection == "public" && utf8.RuneCountInString(node.Text) > 120 {
					value := []rune(node.Text)
					item.LengthUTF16 = len(utf16.Encode(value))
					clean := []rune(redactSensitiveText(node.Text))
					if len(clean) > 12 {
						item.TextTail = string(clean[len(clean)-12:])
					} else {
						item.TextTail = string(clean)
					}
				}
				if node.Label != nil {
					item.Label = screenText(*node.Label)
				}
				if item.Text == item.Label {
					item.Label = ""
				}
			}
			next := parent
			if item.Role == "webview" || item.ID != "" || item.Text != "" || item.Label != "" || item.Editable || item.Clickable || item.Scrollable {
				item.Ref = len(screen.Nodes) + 1
				if item.Editable {
					if identity, ok := observedTargetIdentity(node); ok {
						if screen.LocalInputTargets == nil {
							screen.LocalInputTargets = make(map[int]contracts.NativeActTargetIdentity)
						}
						screen.LocalInputTargets[item.Ref] = identity
					}
				}
				screen.Nodes = append(screen.Nodes, item)
				next = item.Ref
				if facts.Enabled != nil || facts.Visible != nil {
					if screen.observedBools == nil {
						screen.observedBools = make(map[int]nativeObservedBooleans)
					}
					screen.observedBools[item.Ref] = facts
				}
			}
			var rawChildren []any
			if rawNode != nil {
				rawChildren, _ = rawNode["children"].([]any)
			}
			visit(node.Children, rawChildren, next)
		}
	}
	visit(roots, rawRoots, 0)
	screen.annotateLocalInput()
	return screen
}

func observedEnabled(node contracts.UINode, rawNode map[string]any) *bool {
	if unavailableNodeField(node, "enabled") {
		return nil
	}
	if rawNode != nil {
		value, ok := rawNode["enabled"].(bool)
		if !ok {
			return nil
		}
		return &value
	}
	if node.Enabled {
		value := true
		return &value
	}
	return nil
}

func unavailableNodeField(node contracts.UINode, field string) bool {
	for _, unavailable := range node.UnavailableFields {
		if unavailable == field {
			return true
		}
	}
	return false
}

func isWebViewNode(node contracts.UINode) bool {
	return node.TypeName == "webView" || node.Class == "android.webkit.WebView" || node.Class == "Web" || node.Class == "rootWebArea"
}

func isKeyboardNode(node contracts.UINode) bool {
	return node.TypeName == "keyboard" || node.Role != nil && *node.Role == "keyboard"
}

// Scan the full frame before the 120-node model limit. The keyboard may
// follow the controls it covers, and an embedded web view can occur late.
func (s *liveScreen) scanFrame(nodes []contracts.UINode, keyboards [][]int64) [][]int64 {
	for _, node := range nodes {
		if node.Visible != nil && !*node.Visible {
			continue
		}
		if isKeyboardNode(node) {
			if node.Visible != nil {
				s.KeyboardVisible = true
				if b := node.Bounds; len(b) == 4 && b[0] < b[2] && b[1] < b[3] {
					keyboards = append(keyboards, b)
				}
			}
			continue
		}
		s.WebViewBoundary = s.WebViewBoundary || isWebViewNode(node)
		keyboards = s.scanFrame(node.Children, keyboards)
	}
	return keyboards
}

// Leave partially covered controls to the platform's native hit test.
func keyboardCovered(bounds []int64, rects [][]int64) bool {
	if len(bounds) != 4 || bounds[0] >= bounds[2] || bounds[1] >= bounds[3] {
		return false
	}
	for _, rect := range rects {
		if rect[0] <= bounds[0] && bounds[2] <= rect[2] && rect[1] <= bounds[1] && bounds[3] <= rect[3] {
			return true
		}
	}
	return false
}

func includeScreenNode(node contracts.UINode) bool {
	if node.Visible != nil && !*node.Visible {
		return false
	}
	// Android adds these inert window decorations after app launch.
	// They are outside the app content and cannot be action targets.
	return !((node.ID == "android:id/navigationBarBackground" || node.ID == "android:id/statusBarBackground") &&
		!node.Clickable && len(node.Children) == 0)
}

func actionCaption(children []contracts.UINode) *contracts.UINode {
	var caption *contracts.UINode
	for i := range children {
		child := &children[i]
		if child.Visible != nil && !*child.Visible {
			continue
		}
		if child.Clickable || child.InputProtection == "protected" || child.Editable != nil && *child.Editable ||
			len(child.Children) > 0 || child.ID != "" || child.Checked != nil || child.Selected != nil && *child.Selected {
			return nil
		}
		if child.Text == "" && (child.Label == nil || *child.Label == "") {
			continue
		}
		if child.Text == "" || caption != nil || child.Class == "" {
			return nil
		}
		caption = child
	}
	if caption != nil {
		for i := range children {
			if &children[i] != caption && children[i].Class == caption.Class {
				return nil
			}
		}
	}
	return caption
}

func screenText(text string) string {
	runes := []rune(redactSensitiveText(strings.TrimSpace(text)))
	if len(runes) > 120 {
		return string(runes[:120]) + "…"
	}
	return string(runes)
}

// Resolve a static caption to the matching control used for action dispatch.
func (s *liveScreen) sameTextControlParent(ref int) int {
	node := s.Nodes[ref-1]
	if node.Parent > 0 && !node.Clickable && !node.Editable && node.ID == "" && node.Text != "" {
		parent := s.Nodes[node.Parent-1]
		if parent.Text == node.Text && (parent.Clickable || parent.Role == "button" || parent.Checked != nil) {
			return parent.Ref
		}
	}
	return ref
}

func (s *liveScreen) selector(ref int) (map[string]any, error) {
	if ref < 1 || ref > len(s.Nodes) {
		return nil, errors.New("AGENT_NODE_NOT_OBSERVED")
	}
	n := s.Nodes[ref-1]
	if n.Protected {
		return nil, errors.New("AGENT_PROTECTED_INPUT")
	}
	if !n.Enabled {
		return nil, errors.New("AGENT_NODE_DISABLED")
	}
	if parentRef := s.sameTextControlParent(ref); parentRef != ref {
		return s.selector(parentRef)
	}
	textTarget := safeTarget("text", n.Text)
	if n.Editable {
		textTarget = nil
	}
	labelTarget := safeTarget("label", n.Label)
	// Prefer a unique semantic ID on a complete projection. Capture-local
	// NodeID values never enter screenNode. When the same caption appears
	// across scoped targets, keep the existing ancestor-scoped caption
	// locator instead of recording a per-row control ID that can be
	// regenerated between observations.
	if n.ID != "" && !s.Truncated && s.countIDs(n.ID) == 1 {
		if s.Protected {
			return map[string]any{"id": n.ID}, nil
		}
		target := textTarget
		if target == nil && !n.Editable {
			target = labelTarget
		}
		if target != nil && s.countTarget(target) > 1 {
			if scoped, ok := s.uniqueScopedTarget(ref, target); ok {
				return scoped, nil
			}
		}
		return map[string]any{"id": n.ID}, nil
	}
	var target map[string]any
	switch {
	case textTarget != nil:
		target = textTarget
	case !s.Truncated && labelTarget != nil && n.ID != "":
		target = labelTarget
	case n.ID != "":
		target = map[string]any{"id": n.ID}
	case labelTarget != nil:
		target = labelTarget
	default:
		if s.inWebViewPreview(ref) {
			return nil, errors.New("AGENT_WEBVIEW_NODE_USE_DOM")
		}
		return nil, errors.New("AGENT_NODE_NEEDS_ANCHOR")
	}
	// Scope repeated targets by their enclosing row. A unique label does
	// not need a platform-specific root such as the Android content view.
	if s.countTarget(target) == 1 && !s.Truncated {
		return target, nil
	}
	for parent := n.Parent; parent > 0; {
		ancestor := s.Nodes[parent-1]
		if ancestor.ID != "" {
			return map[string]any{"kind": "descendant", "ancestor": map[string]any{"id": ancestor.ID}, "locator": target}, nil
		}
		parent = ancestor.Parent
	}
	return nil, errors.New("AGENT_NODE_AMBIGUOUS")
}

// inWebViewPreview reports whether the node belongs to the native preview of
// an embedded web page. Compaction always promotes the webview container
// itself and parents promoted children directly to the nearest promoted
// ancestor, so walking the Parent chain reaches it.
func (s *liveScreen) inWebViewPreview(ref int) bool {
	for current := ref; current > 0; {
		node := s.Nodes[current-1]
		if node.Role == "webview" {
			return true
		}
		current = node.Parent
	}
	return false
}

func safeTarget(field, value string) map[string]any {
	if value == "" || strings.HasSuffix(value, "…") || sensitiveText(value) {
		return nil
	}
	return map[string]any{field: value}
}

func matchTarget(target map[string]any, node screenNode) bool {
	return target["text"] == node.Text || target["label"] == node.Label || target["id"] == node.ID
}

func (s *liveScreen) countTarget(target map[string]any) int {
	matches := 0
	for _, candidate := range s.Nodes {
		if matchTarget(target, candidate) {
			matches++
		}
	}
	return matches
}

func (s *liveScreen) countIDs(id string) int {
	matches := 0
	for _, candidate := range s.Nodes {
		if candidate.ID == id {
			matches++
		}
	}
	return matches
}

func (s *liveScreen) uniqueScopedTarget(ref int, target map[string]any) (map[string]any, bool) {
	for parent := s.Nodes[ref-1].Parent; parent > 0; {
		ancestor := s.Nodes[parent-1]
		if ancestor.ID != "" {
			if s.countIDs(ancestor.ID) != 1 || s.countDescendantTarget(parent, target) != 1 {
				return nil, false
			}
			return map[string]any{
				"kind":     "descendant",
				"ancestor": map[string]any{"id": ancestor.ID},
				"locator":  target,
			}, true
		}
		parent = ancestor.Parent
	}
	return nil, false
}

func (s *liveScreen) countDescendantTarget(ancestorRef int, target map[string]any) int {
	matches := 0
	for ref := 1; ref <= len(s.Nodes); ref++ {
		if !s.isDescendant(ref, ancestorRef) {
			continue
		}
		if matchTarget(target, s.Nodes[ref-1]) {
			matches++
		}
	}
	return matches
}

func (s *liveScreen) isDescendant(ref, ancestorRef int) bool {
	for parent := s.Nodes[ref-1].Parent; parent > 0; {
		if parent == ancestorRef {
			return true
		}
		parent = s.Nodes[parent-1].Parent
	}
	return false
}

func localInputProtection(node screenNode) string {
	protection := node.InputProtection
	if protection == "" && node.Protected {
		protection = "protected"
	}
	return protection
}

func observedTargetIdentity(node contracts.UINode) (contracts.NativeActTargetIdentity, bool) {
	if strings.TrimSpace(node.ID) == "" || node.Class == "" || node.Editable == nil {
		return contracts.NativeActTargetIdentity{}, false
	}
	for _, field := range node.UnavailableFields {
		switch field {
		case "id", "class", "enabled", "editable":
			return contracts.NativeActTargetIdentity{}, false
		}
	}
	return contracts.NativeActTargetIdentity{
		ID:       node.ID,
		Class:    node.Class,
		Enabled:  node.Enabled,
		Editable: *node.Editable,
	}, true
}

// Local input needs a protected or unknown editable control with one stable
// ID in a complete projection. The projection and dispatch share this check.
func (s *liveScreen) localInputRefusal(node screenNode) string {
	if !node.Editable {
		return "AGENT_LOCAL_INPUT_NOT_EDITABLE"
	}
	protection := localInputProtection(node)
	if protection != "protected" && protection != "unknown" {
		return "AGENT_LOCAL_INPUT_NOT_PROTECTED"
	}
	if !node.Enabled {
		return "AGENT_NODE_DISABLED"
	}
	if strings.TrimSpace(node.ID) == "" || s.Truncated {
		return "AGENT_LOCAL_INPUT_SELECTOR_UNAVAILABLE"
	}
	matches := 0
	for _, candidate := range s.Nodes {
		if candidate.ID == node.ID {
			matches++
		}
	}
	if matches != 1 {
		return "AGENT_LOCAL_INPUT_SELECTOR_UNAVAILABLE"
	}
	if _, ok := s.LocalInputTargets[node.Ref]; !ok {
		return "AGENT_LOCAL_INPUT_SELECTOR_UNAVAILABLE"
	}
	return ""
}

func (s *liveScreen) annotateLocalInput() {
	for index := range s.Nodes {
		node := &s.Nodes[index]
		if !node.Editable {
			continue
		}
		protection := localInputProtection(*node)
		if protection != "protected" && protection != "unknown" {
			continue
		}
		if reason := s.localInputRefusal(*node); reason != "" {
			node.LocalInputReason = reason
		} else {
			node.LocalInputAvailable = true
		}
	}
}

// Use the same labels in the decision frame and in wait-for-change comparisons.
func (session *Session) observedScreen(call ToolCall, object map[string]any) *liveScreen {
	screen := compactScreen(call, object)
	if screen == nil || len(session.LocalInputFields) == 0 ||
		screen.AppID == "" || screen.AppID != stringValue(session.Target.App) ||
		screen.DeviceID == "" || screen.DeviceID != session.Target.DeviceID {
		return screen
	}
	for i := range screen.Nodes {
		node := &screen.Nodes[i]
		if node.LocalInputAvailable {
			label := session.LocalInputFields[node.ID]
			if session.localInputComplete(label) {
				node.LocalInputAvailable = false
				continue
			}
			node.LocalInputLabel = label
		}
	}
	return screen
}

func (s *liveScreen) localInputLabelRef(label string) int {
	if s == nil || label == "" {
		return 0
	}
	ref := 0
	for _, node := range s.Nodes {
		if node.LocalInputAvailable && node.LocalInputLabel == label {
			if ref != 0 {
				return 0
			}
			ref = node.Ref
		}
	}
	return ref
}

// Local input only addresses a protected or unknown editable control by a
// unique observed ID. It never falls back to text, labels or coordinates.
func (s *liveScreen) localInputSelector(ref int) (map[string]any, contracts.NativeActTargetIdentity, error) {
	var identity contracts.NativeActTargetIdentity
	if s == nil || ref < 1 || ref > len(s.Nodes) {
		return nil, identity, errors.New("AGENT_NODE_NOT_OBSERVED")
	}
	node := s.Nodes[ref-1]
	if reason := s.localInputRefusal(node); reason != "" {
		return nil, identity, errors.New(reason)
	}
	identity, ok := s.LocalInputTargets[node.Ref]
	if !ok {
		return nil, identity, errors.New("AGENT_LOCAL_INPUT_SELECTOR_UNAVAILABLE")
	}
	return map[string]any{"id": node.ID}, identity, nil
}

// Protected-input pauses expose only the public node reference and protection
// class. Native fingerprints stay in the session until the local same-user
// input path resolves the selected node again.
func (s *liveScreen) localInputPendingData(ref int) map[string]any {
	if s == nil || ref < 1 || ref > len(s.Nodes) {
		return nil
	}
	node := s.Nodes[ref-1]
	if !node.Editable {
		return nil
	}
	protection := localInputProtection(node)
	if protection != "protected" && protection != "unknown" {
		return nil
	}
	target := map[string]any{
		"appId":           s.AppID,
		"deviceId":        s.DeviceID,
		"observationId":   s.ObservationID,
		"nodeRef":         node.Ref,
		"inputProtection": protection,
	}
	if reason := s.localInputRefusal(node); reason != "" {
		target["localInputReason"] = reason
	} else {
		target["localInputAvailable"] = true
	}
	if node.LocalInputLabel != "" {
		target["localInputLabel"] = node.LocalInputLabel
	}
	return map[string]any{"localInput": target}
}

// The model decides from compact screen facts, not the native fingerprints
// retained only for authorized local input dispatch.
func (s *liveScreen) modelView() *modelScreen {
	if s == nil {
		return nil
	}
	view := &modelScreen{
		ObservationID:   s.ObservationID,
		DeviceID:        s.DeviceID,
		AppID:           s.AppID,
		Nodes:           make([]any, len(s.Nodes)),
		Protected:       s.Protected,
		Truncated:       s.Truncated,
		ValuesRedacted:  s.ValuesRedacted,
		KeyboardVisible: s.KeyboardVisible,
	}
	for index, node := range s.Nodes {
		if node.modelProtected() {
			protection := node.InputProtection
			if protection != "protected" && protection != "unknown" {
				if node.Protected {
					protection = "protected"
				} else {
					protection = "unknown"
				}
			}
			view.Nodes[index] = redactedScreenNode{
				Ref:             node.Ref,
				Protected:       node.Protected || protection == "protected",
				InputProtection: protection,
				LocalInputLabel: node.LocalInputLabel,
			}
			continue
		}
		node.Text = screenText(node.Text)
		node.Label = screenText(node.Label)
		node.TextTail = redactSensitiveText(node.TextTail)
		view.Nodes[index] = node
	}
	return view
}

func (n screenNode) modelProtected() bool {
	if n.Protected || n.InputProtection == "protected" || n.InputProtection == "unknown" {
		return true
	}
	return n.InputProtection == "" && n.Editable
}

// Freeze defaults before approval. Keep the unit and count in the session so
// long repetitions survive the bounded tool history and replay as one input.
func normalizeNativeAction(params map[string]any, platform string) error {
	action := stringValue(params["action"])
	if raw, supplied := params["durationMs"]; supplied {
		duration, ok := contracts.JSONInteger(raw)
		if action != "longPress" || !ok || duration < 1 {
			return invalidActionStage("long_press_duration")
		}
		if platform == "harmony" && duration < 1500 {
			return invalidActionStage("harmony_long_press_duration")
		}
		params["durationMs"] = duration
	} else if action == "longPress" {
		params["durationMs"] = int64(1500)
	}
	raw, repeated := params["repeatCount"]
	replace, supplied := params["replace"]
	if action != "type" {
		if repeated || supplied {
			return invalidActionStage("type_options")
		}
		return nil
	}
	if _, valid := replace.(bool); supplied && !valid {
		return invalidActionStage("type_options")
	}
	params["replace"] = replace == true
	unit, valid := params["text"].(string)
	length := utf8.RuneCountInString(unit)
	if !valid || length > 16384 {
		return invalidActionStage("type_text")
	}
	if repeated {
		count, ok := contracts.JSONInteger(raw)
		if !ok || length == 0 || len(unit) > stringBudget || count < 1 || count > int64(16384/length) {
			return invalidActionStage("type_repeat")
		}
		params["repeatCount"] = count
	}
	return nil
}

func nativeInputText(params map[string]any) string {
	text := stringValue(params["text"])
	if count := intParam(params["repeatCount"]); count > 1 {
		return strings.Repeat(text, count)
	}
	return text
}

func (session Session) resolveAction(params map[string]any) error {
	screen := session.Screen
	if screen == nil || screen.DeviceID != stringValue(params["deviceId"]) || screen.ObservationID != stringValue(params["observationId"]) {
		return errors.New("AGENT_LIVE_OBSERVATION_REQUIRED")
	}
	if app, ok := session.Target.App.(string); ok && app != "" && app != screen.AppID {
		return errors.New("AGENT_APP_CHANGED")
	}
	if screen.AppID == "" {
		return errors.New("AGENT_APP_UNAVAILABLE")
	}
	params["expectedApp"] = screen.AppID
	action := stringValue(params["action"])
	if _, supplied := params["targetText"]; supplied && action != "tap" && action != "longPress" {
		return errors.New("AGENT_TARGET_TEXT_NOT_APPLICABLE")
	}
	switch action {
	case "key", "back", "home":
		if action == "key" && stringValue(params["key"]) == "" {
			return invalidActionStage("native_key")
		}
	case "swipe":
		return errors.New("AGENT_SCROLL_CONTAINER_REQUIRED")
	case "tap", "type", "longPress", "scroll":
		ref, ok := params["nodeRef"].(float64)
		if !ok || ref != float64(int(ref)) || ref < 1 || ref > float64(len(screen.Nodes)) {
			return errNodeNotObserved
		}
		node := screen.Nodes[int(ref)-1]
		if (action == "tap" || action == "longPress") && node.CoveredByKeyboard {
			return errors.New("AGENT_NODE_COVERED_BY_KEYBOARD")
		}
		if action == "scroll" {
			switch params["direction"] {
			case "up", "down", "left", "right":
			default:
				return invalidActionStage("scroll_direction")
			}
		}
		if action == "scroll" && !node.Scrollable {
			return errors.New("AGENT_SCROLL_CONTAINER_REQUIRED")
		}
		if action == "type" && node.Editable && node.InputProtection != "public" {
			return errors.New("AGENT_PROTECTED_INPUT")
		}
		if label, supplied := params["targetText"]; supplied {
			text, ok := label.(string)
			if !ok || text == "" || (node.Text != text && node.Label != text) {
				return errors.New("AGENT_NODE_TEXT_MISMATCH")
			}
		}
		target, err := screen.selector(int(ref))
		if err != nil {
			return err
		}
		params["selector"] = target
		delete(params, "x")
		delete(params, "y")
	default:
		return invalidActionStage("native_action")
	}
	return normalizeNativeAction(params, screen.Platform)
}

func recoverableActionSelectionError(err error) bool {
	if err == nil {
		return false
	}
	switch err.Error() {
	case "AGENT_LIVE_OBSERVATION_REQUIRED", "AGENT_SCROLL_CONTAINER_REQUIRED", "AGENT_NODE_NOT_OBSERVED",
		"AGENT_NODE_TEXT_MISMATCH", "AGENT_TARGET_TEXT_NOT_APPLICABLE", "AGENT_NODE_DISABLED",
		"AGENT_NODE_NEEDS_ANCHOR", "AGENT_NODE_AMBIGUOUS", "AGENT_WEBVIEW_NODE_USE_DOM",
		"AGENT_NODE_COVERED_BY_KEYBOARD":
		return true
	}
	return false
}

// Preserve named readbacks for author-selected assertions after the live
// evidence store expires. A repeated ID or a truncated projection cannot
// identify a unique locator.
func (s *liveScreen) observedText() []observedText {
	if s == nil || s.Truncated {
		return nil
	}
	counts := make(map[string]int)
	for _, node := range s.Nodes {
		counts[node.ID]++
	}
	var values []observedText
	for _, node := range s.Nodes {
		if node.ID == "" || counts[node.ID] != 1 || node.modelProtected() {
			continue
		}
		if !node.Editable && node.Text == "" && node.Checked == nil {
			continue
		}
		facts := s.observedBools[node.Ref]
		entry := observedText{
			Ref: node.Ref, ID: node.ID, Editable: node.Editable, Checked: node.Checked,
			Enabled: facts.Enabled, Visible: facts.Visible,
		}
		if !node.Editable {
			entry.Text = node.Text
			entry.CaptionClass = node.CaptionClass
		}
		values = append(values, entry)
	}
	return values
}
