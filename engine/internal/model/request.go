package model

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/vilox-io/vilox/engine/internal/envvars"
	"github.com/vilox-io/vilox/engine/internal/executiontrace"
)

type requestCredential struct {
	apiKey    string
	reference string
}

// Keep the provider status for diagnosis without exposing its response body.
type ProviderRejection struct{ Status int }

func (e *ProviderRejection) Error() string { return "MODEL_PROVIDER_REJECTED" }

// All provider protocols share one owned transport. A request is submitted
// once; malformed answers and interrupted POSTs never trigger hidden retries.
func (g *Gateway) postJSON(ctx context.Context, workspace string, c Config, credential requestCredential, body any, responseLimit int64) ([]byte, error) {
	return g.requestJSON(ctx, workspace, c, credential, http.MethodPost, protocolURL(c), body, responseLimit)
}

// protocolURL turns the configured base URL (for example
// https://api.openai.com/v1) into the protocol's call URL. A URL that already
// ends with the call path is used as-is.
func protocolURL(c Config) string {
	suffix := map[string]string{
		"openai-responses":   "/responses",
		"chat-completions":   "/chat/completions",
		"anthropic-messages": "/messages",
	}[c.Protocol]
	base := strings.TrimRight(c.Endpoint, "/")
	if suffix == "" || strings.HasSuffix(base, suffix) {
		return base
	}
	return base + suffix
}

func (g *Gateway) requestJSON(ctx context.Context, workspace string, c Config, credential requestCredential, method, endpoint string, body any, responseLimit int64) ([]byte, error) {
	var raw []byte
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return g.requestHTTP(ctx, workspace, c, credential, req, responseLimit)
}

// Resolve only the active workspace's declared credential for this request.
func (g *Gateway) resolveCredential(ctx context.Context, workspace string, c Config) (requestCredential, error) {
	if c.APIKeyEnv != "" {
		if workspace != "" && g.Store != nil {
			values, err := (&envvars.Service{Store: g.Store}).Resolve(ctx, workspace)
			if err != nil {
				return requestCredential{}, err
			}
			if apiKey := values[c.APIKeyEnv]; apiKey != "" {
				return requestCredential{apiKey: apiKey, reference: "workspace-env:" + c.APIKeyEnv}, nil
			}
		}
		return requestCredential{reference: "env:" + c.APIKeyEnv}, errors.New("MODEL_API_KEY_ENV_EMPTY:" + c.APIKeyEnv)
	}
	reference := ""
	if c.APIKey != "" || len(c.Headers) != 0 {
		reference = "connection:" + c.ConnectionID
	}
	return requestCredential{apiKey: c.APIKey, reference: reference}, nil
}

func (g *Gateway) requestHTTP(ctx context.Context, workspace string, c Config, credential requestCredential, req *http.Request, responseLimit int64) ([]byte, error) {
	client, err := g.httpClient(workspace, c)
	if err != nil {
		return nil, err
	}
	req.GetBody = nil
	for name, value := range c.Headers {
		req.Header.Set(name, value)
	}
	if _, configured := req.Header["User-Agent"]; !configured {
		req.Header.Set("User-Agent", "Vilox")
	}
	if credential.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+credential.apiKey)
	}
	if c.Protocol == "anthropic-messages" {
		req.Header.Set("anthropic-version", "2023-06-01")
	}
	response, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("MODEL_REQUEST_FAILED")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		slog.WarnContext(ctx, "model_provider_rejected", "traceId", executiontrace.TraceID(ctx),
			"connectionId", c.ConnectionID, "protocol", c.Protocol, "model", c.Model, "httpStatus", response.StatusCode)
		return nil, &ProviderRejection{Status: response.StatusCode}
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, responseLimit+1))
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, errors.New("MODEL_REQUEST_FAILED")
	}
	if int64(len(data)) > responseLimit {
		return nil, errors.New("MODEL_RESPONSE_TOO_LARGE")
	}
	return data, nil
}
