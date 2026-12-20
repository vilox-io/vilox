package recording

import (
	"encoding/json"
	"errors"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
)

const (
	maxWebURL           = 16384
	maxWebRootDepth     = 16
	maxWebSelectorSteps = 16
	maxWebSelectorValue = 4096
	maxWebSelectorIndex = 999
)

type webStepParams struct {
	URL          string
	Title        string
	RootPath     []contracts.WebRoot
	Selector     contracts.WebSelector
	Text         string
	Expected     string
	ObligationID string
}

func decodeWebStepParams(params map[string]any, operation string) (webStepParams, error) {
	url, ok := params["url"].(string)
	if !ok || url == "" {
		return webStepParams{}, errors.New("RECORDED_WEB_URL_REQUIRED")
	}
	if fragment, _ := params["fragment"].(string); fragment != "" {
		url = strings.SplitN(url, "#", 2)[0] + "#" + fragment
	}
	if len(url) > maxWebURL {
		return webStepParams{}, errors.New("RECORDED_WEB_URL_UNSUPPORTED")
	}
	roots, err := decodeWebRoots(params["rootPath"])
	if err != nil {
		return webStepParams{}, err
	}
	selector, err := decodeWebSelector(params["selector"])
	if err != nil {
		return webStepParams{}, err
	}
	title, _ := params["title"].(string)
	decoded := webStepParams{URL: url, Title: title, RootPath: roots, Selector: selector}
	switch operation {
	case "web.fill":
		text, ok := params["text"].(string)
		if !ok {
			return webStepParams{}, errors.New("RECORDED_TEXT_REQUIRED")
		}
		decoded.Text = text
	case "web.assert":
		expected, ok := params["expected"].(string)
		if !ok {
			return webStepParams{}, errors.New("RECORDED_ASSERTION_EXPECTED_REQUIRED")
		}
		id, _ := params["obligationId"].(string)
		if id == "" {
			return webStepParams{}, errors.New("RECORDED_ASSERTION_ID_REQUIRED")
		}
		decoded.Expected = expected
		decoded.ObligationID = id
	}
	return decoded, nil
}

func decodeWebRoots(value any) ([]contracts.WebRoot, error) {
	if value == nil {
		return nil, nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, errors.New("RECORDED_WEB_ROOT_UNSUPPORTED")
	}
	var roots []contracts.WebRoot
	if json.Unmarshal(raw, &roots) != nil {
		return nil, errors.New("RECORDED_WEB_ROOT_UNSUPPORTED")
	}
	return roots, nil
}

func decodeWebSelector(value any) (contracts.WebSelector, error) {
	if value == nil {
		return contracts.WebSelector{}, errors.New("RECORDED_SELECTOR_REQUIRED")
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return contracts.WebSelector{}, errors.New("RECORDED_WEB_SELECTOR_UNSUPPORTED")
	}
	var selector contracts.WebSelector
	if json.Unmarshal(raw, &selector) != nil {
		return contracts.WebSelector{}, errors.New("RECORDED_WEB_SELECTOR_UNSUPPORTED")
	}
	if len(selector.Steps) == 0 {
		return contracts.WebSelector{}, errors.New("RECORDED_SELECTOR_REQUIRED")
	}
	return selector, nil
}

// Local documents have a device-specific container path. Match the observed
// title and filename, keep the live platform path and query, and replace any
// stale listing fragment with the recorded one before strict URL binding.
const localWebPageHelper = `async function localPage(title: string, filename: string, fragment: string, queryKeys: string[]) {
  const target = await context.agent.waitFor(async () => {
    const matches = (await context.web.targets()).filter(page => {
      if (page.title !== title || !/^(file|resource):/.test(page.url)) return false;
      const address = new URL(page.url);
      if (address.pathname.split('/').pop() !== filename) return false;
      const keys = new Set(address.searchParams.keys());
      return keys.size === queryKeys.length && queryKeys.every(key => keys.has(key));
    });
    if (matches.length > 1) throw new Error('WEB_TARGET_AMBIGUOUS');
    return matches[0] ?? false;
  }, { projection: 'none', timeoutMs: context.timeouts.remainingMs() });
  const boundary = target.url.indexOf('#');
  const url = (boundary === -1 ? target.url : target.url.slice(0, boundary)) + fragment;
  return context.web.page({ url, targetId: target.targetId });
}`

const httpWebPageHelper = `async function httpPage(url: string) {
  const expected = new URL(url);
  const target = await context.agent.waitFor(async () => {
    const candidates = (await context.web.targets()).flatMap(page => {
      if (typeof page.url !== 'string' || !page.url || !URL.canParse(page.url)) return [];
      const current = new URL(page.url);
      if (current.origin !== expected.origin || current.pathname !== expected.pathname ||
          current.search !== expected.search) return [];
      return [{ page, exact: current.href === expected.href }];
    });
    // Prefer exact URLs. A unique base-URL match handles a stale WebKit
    // fragment listing while the final bind keeps the recorded full URL.
    const exact = candidates.filter(candidate => candidate.exact);
    const matches = exact.length > 0 ? exact : candidates;
    if (matches.length > 1) throw new Error('WEB_TARGET_AMBIGUOUS');
    return matches[0]?.page ?? false;
  }, { projection: 'none', timeoutMs: context.timeouts.remainingMs() });
  return context.web.page({ url, targetId: target.targetId });
}`

func renderWebPage(rawURL, title string, roots []contracts.WebRoot) (string, error) {
	if len(roots) > maxWebRootDepth {
		return "", errors.New("RECORDED_WEB_ROOT_UNSUPPORTED")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.User != nil {
		return "", errors.New("RECORDED_WEB_URL_UNSUPPORTED")
	}
	expression := "context.web.page(" + literal(map[string]any{"url": rawURL}) + ")"
	if parsed.Scheme == "http" || parsed.Scheme == "https" {
		if parsed.Host == "" {
			return "", errors.New("RECORDED_WEB_URL_UNSUPPORTED")
		}
		expression = "httpPage(" + literal(rawURL) + ")"
	} else if parsed.Scheme == "file" || parsed.Scheme == "resource" {
		file := path.Base(parsed.EscapedPath())
		if file == "." || file == "/" || strings.TrimSpace(title) == "" {
			return "", errors.New("RECORDED_WEB_TARGET_INCOMPLETE")
		}
		fragment := ""
		if index := strings.IndexByte(rawURL, '#'); index >= 0 {
			fragment = rawURL[index:]
		}
		keys := make([]string, 0)
		for key := range parsed.Query() {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		expression = "localPage(" + literal(title) + ", " + literal(file) + ", " + literal(fragment) + ", " + literal(keys) + ")"
	}
	for _, root := range roots {
		if strings.TrimSpace(root.Selector) == "" || len(root.Selector) > maxWebSelectorValue {
			return "", errors.New("RECORDED_WEB_ROOT_UNSUPPORTED")
		}
		switch root.Kind {
		case "frame":
			if root.ExpectedURL == "" {
				return "", errors.New("RECORDED_WEB_ROOT_UNSUPPORTED")
			}
			expression = "(await " + expression + ").frame(" + literal(root.Selector) + ", " + literal(root.ExpectedURL) + ")"
		case "shadow":
			expression = "(await " + expression + ").shadow(" + literal(root.Selector) + ")"
		default:
			return "", errors.New("RECORDED_WEB_ROOT_UNSUPPORTED")
		}
	}
	return expression, nil
}

func renderWebSelector(selector contracts.WebSelector) (string, error) {
	if len(selector.Steps) > maxWebSelectorSteps {
		return "", errors.New("RECORDED_WEB_SELECTOR_UNSUPPORTED")
	}
	var chain strings.Builder
	for index, step := range selector.Steps {
		call, err := webSelectorCall(index, step)
		if err != nil {
			return "", err
		}
		chain.WriteString(call)
	}
	return chain.String(), nil
}

func webSelectorCall(index int, step contracts.WebSelectorStep) (string, error) {
	switch step.Kind {
	case "css":
		if !validWebSelectorValue(step) {
			return "", errors.New("RECORDED_WEB_SELECTOR_UNSUPPORTED")
		}
		return ".locator(" + literal(step.Value) + ")", nil
	case "testId":
		if !validWebSelectorValue(step) {
			return "", errors.New("RECORDED_WEB_SELECTOR_UNSUPPORTED")
		}
		return ".getByTestId(" + literal(step.Value) + ")", nil
	case "text":
		if !validWebSelectorValue(step) {
			return "", errors.New("RECORDED_WEB_SELECTOR_UNSUPPORTED")
		}
		return ".getByText(" + literal(step.Value) + ", " + literal(map[string]any{"exact": step.Exact}) + ")", nil
	case "label":
		if !validWebSelectorValue(step) {
			return "", errors.New("RECORDED_WEB_SELECTOR_UNSUPPORTED")
		}
		return ".getByLabel(" + literal(step.Value) + ", " + literal(map[string]any{"exact": step.Exact}) + ")", nil
	case "role":
		if !validWebSelectorValue(step) {
			return "", errors.New("RECORDED_WEB_SELECTOR_UNSUPPORTED")
		}
		options := map[string]any{"exact": step.Exact}
		if step.Name != "" {
			options["name"] = step.Name
		}
		if step.IncludeHidden {
			options["includeHidden"] = true
		}
		return ".getByRole(" + literal(step.Value) + ", " + literal(options) + ")", nil
	case "nth":
		if index == 0 || step.Index == nil || *step.Index < 0 || *step.Index > maxWebSelectorIndex {
			return "", errors.New("RECORDED_WEB_SELECTOR_UNSUPPORTED")
		}
		return ".nth(" + strconv.FormatInt(*step.Index, 10) + ")", nil
	default:
		return "", errors.New("RECORDED_WEB_SELECTOR_UNSUPPORTED")
	}
}

func validWebSelectorValue(step contracts.WebSelectorStep) bool {
	return strings.TrimSpace(step.Value) != "" && len(step.Value) <= maxWebSelectorValue && len(step.Name) <= maxWebSelectorValue
}

func renderWebStep(step Step, params map[string]any) (string, error) {
	decoded, err := decodeWebStepParams(params, step.Operation)
	if err != nil {
		return "", err
	}
	page, err := renderWebPage(decoded.URL, decoded.Title, decoded.RootPath)
	if err != nil {
		return "", err
	}
	selector, err := renderWebSelector(decoded.Selector)
	if err != nil {
		return "", err
	}
	locator := "(await " + page + ")" + selector
	switch step.Operation {
	case "web.click":
		return "await " + locator + ".click();", nil
	case "web.fill":
		return "await " + locator + ".fill(" + literal(decoded.Text) + ");", nil
	case "web.scroll":
		return "await " + locator + ".scrollIntoViewIfNeeded();", nil
	case "web.assert":
		return "await expect(" + locator + ", " + literal(decoded.ObligationID) + ").toHaveText(" + literal(decoded.Expected) + ");", nil
	default:
		return "", errors.New("RECORDED_OPERATION_UNSUPPORTED")
	}
}
