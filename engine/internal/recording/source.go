package recording

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"sort"
	"strings"
)

type Step struct {
	Index     int            `json:"index"`
	Operation string         `json:"operation"`
	Target    string         `json:"target"`
	Params    map[string]any `json:"params"`
	Source    string         `json:"source,omitempty"`
}

func literal(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	var render func(json.RawMessage) string
	render = func(item json.RawMessage) string {
		if len(item) > 0 && item[0] == '{' {
			var object map[string]json.RawMessage
			if json.Unmarshal(item, &object) != nil {
				panic(errors.New("recording value is not an object"))
			}
			keys := make([]string, 0, len(object))
			for key := range object {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			fields := make([]string, 0, len(keys))
			for _, key := range keys {
				name, _ := json.Marshal(key)
				if key == "__proto__" {
					name = append(append([]byte("["), name...), ']')
				}
				fields = append(fields, string(name)+":"+render(object[key]))
			}
			return "{" + strings.Join(fields, ",") + "}"
		}
		if len(item) > 0 && item[0] == '[' {
			var array []json.RawMessage
			if json.Unmarshal(item, &array) != nil {
				panic(errors.New("recording value is not an array"))
			}
			items := make([]string, len(array))
			for index, value := range array {
				items[index] = render(value)
			}
			return "[" + strings.Join(items, ",") + "]"
		}
		return string(item)
	}
	return render(raw)
}

func selectorParam(params map[string]any) map[string]any {
	selector, _ := params["selector"].(map[string]any)
	return selector
}

func validateScroll(selector map[string]any, direction string) error {
	if len(selector) == 0 {
		return errors.New("RECORDED_SELECTOR_REQUIRED")
	}
	switch direction {
	case "up", "down", "left", "right":
		return nil
	default:
		return errors.New("RECORDED_SCROLL_DIRECTION_INVALID")
	}
}

func ScrollStep(selector map[string]any, direction string, app any) (Step, error) {
	if err := validateScroll(selector, direction); err != nil {
		return Step{}, err
	}
	params := map[string]any{"selector": selector, "direction": direction}
	if app != nil {
		params["app"] = app
	}
	return Step{Operation: "scroll", Params: params}, nil
}

// Bindings are the receiver expressions in the test callback. A destructured
// parameter can expose only a subset of the context, possibly under aliases.
type Bindings struct {
	UI    string `json:"ui"`
	App   string `json:"app"`
	Agent string `json:"agent"`
}

var defaultBindings = Bindings{UI: "context.ui", App: "context.app", Agent: "context.agent"}

func RenderStep(step Step) (string, error) {
	return defaultBindings.renderStep(step)
}

func (b Bindings) renderStep(step Step) (string, error) {
	params := step.Params
	if params == nil {
		params = map[string]any{}
	}
	switch step.Operation {
	case "web.click", "web.fill", "web.scroll", "web.assert":
		return renderWebStep(step, params)
	case "launch", "terminate":
		if b.App == "" {
			return "", errors.New("RECORDING_APP_BINDING_REQUIRED")
		}
	case "agent.check":
		if b.Agent == "" {
			return "", errors.New("RECORDING_AGENT_BINDING_REQUIRED")
		}
	case "raw":
	default:
		if b.UI == "" {
			return "", errors.New("RECORDING_UI_BINDING_REQUIRED")
		}
	}
	locator := b.UI + ".locator(" + literal(selectorParam(params)) + ")"
	options := map[string]any{}
	for _, key := range []string{"app", "timeoutMs", "verify", "capture"} {
		if params[key] != nil {
			options[key] = params[key]
		}
	}
	switch step.Operation {
	case "tap", "click":
		if selectorParam(params) == nil {
			return "", errors.New("RECORDED_SELECTOR_REQUIRED")
		}
		if len(options) == 0 {
			return "await " + locator + ".click();", nil
		}
		return "await " + locator + ".click(" + literal(options) + ");", nil
	case "longPress":
		if selectorParam(params) == nil {
			return "", errors.New("RECORDED_SELECTOR_REQUIRED")
		}
		if params["durationMs"] != nil {
			options["durationMs"] = params["durationMs"]
		}
		if len(options) == 0 {
			return "await " + locator + ".longPress();", nil
		}
		return "await " + locator + ".longPress(" + literal(options) + ");", nil
	case "type", "fill":
		if selectorParam(params) == nil {
			return "", errors.New("RECORDED_SELECTOR_REQUIRED")
		}
		text, ok := params["text"].(string)
		if !ok {
			return "", errors.New("RECORDED_TEXT_REQUIRED")
		}
		options["replace"] = params["replace"] == true || step.Operation == "fill"
		return "await " + locator + ".type(" + literal(text) + ", " + literal(options) + ");", nil
	case "scroll":
		direction, _ := params["direction"].(string)
		if err := validateScroll(selectorParam(params), direction); err != nil {
			return "", err
		}
		args := literal(direction)
		if len(options) != 0 {
			args += ", " + literal(options)
		}
		return "await " + locator + ".scroll(" + args + ");", nil
	case "scrollIntoViewIfNeeded":
		if selectorParam(params) == nil {
			return "", errors.New("RECORDED_SELECTOR_REQUIRED")
		}
		container, _ := params["container"].(map[string]any)
		containerID, _ := container["id"].(string)
		if strings.TrimSpace(containerID) == "" {
			return "", errors.New("RECORDED_SCROLL_CONTAINER_ID_REQUIRED")
		}
		return "await " + locator + ".scrollIntoViewIfNeeded({ container: " + b.UI + ".locator(" + literal(container) + ") });", nil
	case "key":
		key, _ := params["key"].(string)
		if key == "" {
			return "", errors.New("RECORDED_KEY_REQUIRED")
		}
		return "await " + b.UI + ".key(" + literal(sdkKey(key)) + ");", nil
	case "swipe":
		return "await " + b.UI + ".swipe(" + literal(params) + ");", nil
	case "tapPoint":
		x, xOK := numberValue(params["x"])
		y, yOK := numberValue(params["y"])
		if !xOK || !yOK {
			return "", errors.New("RECORDED_POINT_REQUIRED")
		}
		observation := "(await " + b.UI + `.observe({ projection: "combined" }) as { obsId: string }).obsId`
		if value, ok := params["observationId"].(string); ok && value != "" {
			observation = literal(value)
		}
		return "await " + b.UI + ".tapPoint({ x: " + literal(x) + ", y: " + literal(y) + ", observationId: " + observation + " });", nil
	case "launch", "terminate":
		options := map[string]any{}
		for key, value := range params {
			if key == "app" {
				options["expectedApp"] = value
			} else {
				options[key] = value
			}
		}
		return "await " + b.App + "." + step.Operation + "(" + literal(options) + ");", nil
	case "waitHidden", "waitVisible":
		if selectorParam(params) == nil {
			return "", errors.New("RECORDED_SELECTOR_REQUIRED")
		}
		if step.Operation == "waitVisible" {
			return "await " + locator + ".waitFor();", nil
		}
		return "await " + locator + ".waitFor({ state: 'hidden' });", nil
	case "assert":
		if selectorParam(params) == nil {
			return "", errors.New("RECORDED_SELECTOR_REQUIRED")
		}
		id, _ := params["obligationId"].(string)
		if id == "" {
			return "", errors.New("RECORDED_ASSERTION_ID_REQUIRED")
		}
		condition, _ := params["condition"].(string)
		switch condition {
		case "visible":
			return "await expect(" + locator + ", " + literal(id) + ").toBeVisible();", nil
		case "text":
			return "await expect(" + locator + ", " + literal(id) + ").toHaveText(" + literal(params["expected"]) + ");", nil
		case "inputValue":
			return "await expect(await " + locator + ".inputValue(), " + literal(id) + ").toEqual(" + literal(params["expected"]) + ");", nil
		case "checked":
			if params["expected"] == false {
				return "await expect(" + locator + ", " + literal(id) + ").not.toBeChecked();", nil
			}
			return "await expect(" + locator + ", " + literal(id) + ").toBeChecked();", nil
		case "value":
			return "await expect(" + locator + ", " + literal(id) + ").toEqual(" + literal(params["expected"]) + ");", nil
		}
		return "", errors.New("RECORDED_ASSERTION_UNSUPPORTED")
	case "agent.check":
		expectation, _ := params["expectation"].(string)
		if strings.TrimSpace(expectation) == "" {
			return "", errors.New("RECORDED_EXPECTATION_REQUIRED")
		}
		id, _ := params["obligationId"].(string)
		if id == "" {
			return "", errors.New("RECORDED_ASSERTION_ID_REQUIRED")
		}
		return "await " + b.Agent + ".check(" + literal(expectation) + ", " + literal(id) + ");", nil
	case "raw":
		source, _ := params["source"].(string)
		if strings.TrimSpace(source) == "" {
			source = step.Source
		}
		if strings.TrimSpace(source) == "" {
			return "", errors.New("RECORDED_SOURCE_REQUIRED")
		}
		return strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(source), ";")) + ";", nil
	default:
		if strings.TrimSpace(step.Source) != "" {
			return strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(step.Source), ";")) + ";", nil
		}
		return "", errors.New("RECORDED_OPERATION_UNSUPPORTED")
	}
}

func (b Bindings) RenderBody(steps []Step, indent string) (string, error) {
	if indent == "" {
		indent = "  "
	}
	setup, lines, err := b.RenderStatements(steps, indent)
	if err != nil {
		return "", err
	}
	for i := range lines {
		lines[i] = indent + lines[i]
	}
	return setup + strings.Join(lines, "\n"), nil
}

// RenderStatements keeps shared WebView setup separate from the individual
// commands so that an editor can splice them into their original positions.
func (b Bindings) RenderStatements(steps []Step, indent string) (string, []string, error) {
	lines := make([]string, 0, len(steps))
	needsLocalPage := false
	needsHTTPPage := false
	for _, step := range steps {
		line, err := b.renderStep(step)
		if err != nil {
			return "", nil, err
		}
		if strings.HasPrefix(step.Operation, "web.") && strings.Contains(line, "await localPage(") {
			needsLocalPage = true
		}
		if strings.HasPrefix(step.Operation, "web.") && strings.Contains(line, "await httpPage(") {
			needsHTTPPage = true
		}
		lines = append(lines, line)
	}
	var setup string
	if needsHTTPPage {
		setup = indent + strings.ReplaceAll(httpWebPageHelper, "\n", "\n"+indent) + "\n\n"
	}
	if needsLocalPage {
		setup = indent + strings.ReplaceAll(localWebPageHelper, "\n", "\n"+indent) + "\n\n" + setup
	}
	return setup, lines, nil
}

func Source(title string, steps []Step) (string, error) {
	return ApplicationSource(title, "", steps)
}

func ApplicationSource(title, appID string, steps []Step, packages ...string) (string, error) {
	return ApplicationSourceNetwork(title, appID, steps, nil, packages...)
}

// ApplicationSourceNetwork renders the same test as ApplicationSource with an
// explicit author network declaration. A nil proxyOptional keeps the default
// batch semantics; true or false is emitted verbatim into the test options.
func ApplicationSourceNetwork(title, appID string, steps []Step, proxyOptional *bool, packages ...string) (string, error) {
	// The logical application selects its own platform package at run time.
	// Keep explicit package constraints for any other app in the recording.
	if appID != "" && len(packages) != 0 {
		steps = slices.Clone(steps)
		for i, step := range steps {
			app, _ := step.Params["app"].(string)
			if app != "" && slices.Contains(packages, app) {
				steps[i].Params = maps.Clone(step.Params)
				delete(steps[i].Params, "app")
			}
		}
	}
	body, err := defaultBindings.RenderBody(steps, "  ")
	if err != nil {
		return "", err
	}
	imports := "test"
	if strings.Contains(body, "expect(") {
		imports = "expect, test"
	}
	if strings.TrimSpace(body) != "" {
		body += "\n"
	}
	requires := map[string]any{}
	for _, step := range steps {
		switch step.Operation {
		case "assert":
			id, _ := step.Params["obligationId"].(string)
			requires[id] = "ui"
			if step.Params["condition"] == "inputValue" {
				requires[id] = "value"
			}
		case "web.assert":
			id, _ := step.Params["obligationId"].(string)
			requires[id] = map[string]any{"source": "ui", "sourceStrength": "dom-tree"}
		case "agent.check":
			id, _ := step.Params["obligationId"].(string)
			requires[id] = "visual"
		}
	}
	application := ""
	if appID != "" {
		application = "appId: " + literal(appID) + ", "
	}
	network := ""
	if proxyOptional != nil {
		network = "network: " + literal(map[string]any{"proxyOptional": *proxyOptional}) + ", "
	}
	return "import { " + imports + " } from '@vilox/test';\n\ntest(" + literal(title) + ", { " + application + network + "requires: " + literal(requires) + " }, async context => {\n" + body + "});\n", nil
}
