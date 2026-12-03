package orchestrator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
)

func (o *Orchestrator) backendOperation(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	method := getString(params, "method")
	if method == "" {
		method = "GET"
	}
	origin, base, err := selectBackendOrigin(c.workspace.BackendOrigins, params)
	if err != nil {
		return stepOutcome{Err: err}
	}
	target, err := backendTarget(base, getString(params, "path"))
	if err != nil {
		return stepOutcome{Err: err}
	}
	body, err := backendRequest(ctx, method, target, params["body"])
	if err != nil {
		return stepOutcome{Err: err}
	}
	return stepOutcome{Value: map[string]any{"origin": origin, "path": getString(params, "path"), "response": body}, Target: origin + getString(params, "path")}
}

func (o *Orchestrator) checkBackend(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	id := getString(params, "obligationId")
	path := getString(params, "path")
	assertion := rundirAssertion(id, "backend", params["expected"], "")
	origin, base, err := selectBackendOrigin(c.workspace.BackendOrigins, params)
	if err != nil {
		return stepOutcome{Assertion: assertion, Target: path, Err: err}
	}
	target, err := backendTarget(base, path)
	if err != nil {
		return stepOutcome{Assertion: assertion, Target: path, Err: err}
	}
	actual, err := backendRequest(ctx, "GET", target, nil)
	if err != nil {
		return stepOutcome{Assertion: assertion, Target: origin + path, Err: err}
	}
	actualJSON, _ := json.Marshal(actual)
	var expectedValue any
	rawExpected, _ := json.Marshal(params["expected"])
	_ = json.Unmarshal(rawExpected, &expectedValue)
	expectedJSON, _ := json.Marshal(expectedValue)
	assertion.Actual = string(actualJSON)
	if !bytes.Equal(actualJSON, expectedJSON) {
		return stepOutcome{Assertion: assertion, Target: origin + path, Err: fmt.Errorf("ASSERTION_FAILED: expected %s, got %s", expectedJSON, actualJSON)}
	}
	return stepOutcome{Assertion: assertion, Target: origin + path, Value: map[string]any{"status": "pass", "obligationId": id}}
}

func selectBackendOrigin(origins []string, params map[string]any) (string, *url.URL, error) {
	origin, specified := params["origin"]
	if !specified {
		if len(origins) != 1 {
			return "", nil, errors.New("BACKEND_ORIGIN_REQUIRED")
		}
		return parseBackendOrigin(origins[0])
	}
	selected, ok := origin.(string)
	if !ok || selected == "" {
		return "", nil, errors.New("BACKEND_ORIGIN_INVALID")
	}
	for _, candidate := range origins {
		if candidate == selected {
			return parseBackendOrigin(selected)
		}
	}
	return "", nil, errors.New("BACKEND_ORIGIN_NOT_ALLOWED")
}

func parseBackendOrigin(selected string) (string, *url.URL, error) {
	base, err := url.Parse(selected)
	if err != nil || base.Scheme != "http" && base.Scheme != "https" || base.Hostname() == "" ||
		base.User != nil || base.Opaque != "" || base.Path != "" || base.RawQuery != "" ||
		base.ForceQuery || base.Fragment != "" || base.String() != selected {
		return "", nil, errors.New("BACKEND_ORIGIN_INVALID")
	}
	return selected, base, nil
}

func backendTarget(base *url.URL, path string) (*url.URL, error) {
	relative, err := url.Parse(path)
	if err != nil || relative.IsAbs() || relative.Host != "" || !strings.HasPrefix(relative.Path, "/") {
		return nil, errors.New("BACKEND_PATH_OUT_OF_SCOPE")
	}
	return base.ResolveReference(relative), nil
}

func backendRequest(ctx context.Context, method string, target *url.URL, body any) (any, error) {
	if method != "GET" && method != "POST" && method != "PUT" && method != "DELETE" {
		return nil, errors.New("BACKEND_METHOD_NOT_ALLOWED")
	}
	var payload []byte
	if body != nil {
		payload, _ = json.Marshal(body)
	} else {
		payload = []byte("{}")
	}
	request, err := http.NewRequestWithContext(ctx, method, target.String(), bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	transport := &http.Transport{Proxy: nil, DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("BACKEND_REQUEST_FAILED: %w", err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 2<<20+1))
	if err != nil || len(raw) > 2<<20 {
		return nil, errors.New("BACKEND_RESPONSE_INCOMPLETE")
	}
	if response.StatusCode >= 400 {
		return nil, fmt.Errorf("BACKEND_HTTP_%d", response.StatusCode)
	}
	if len(raw) == 0 {
		return map[string]any{}, nil
	}
	var value any
	if contracts.DecodeJSON(raw, &value) != nil {
		return nil, errors.New("BACKEND_INVALID_JSON")
	}
	return value, nil
}
