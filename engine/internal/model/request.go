package model

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"dev.vilox/engine/internal/executiontrace"
)

// ProviderRejectionError carries only the HTTP status, never provider content
// or credentials. Error retains the public code used by existing callers.
type ProviderRejectionError struct {
	HTTPStatus int
}

func (*ProviderRejectionError) Error() string { return "MODEL_PROVIDER_REJECTED" }

type inferenceDisabled struct{}

// All provider protocols share one owned transport. A request is submitted
// once; malformed answers and interrupted POSTs never trigger hidden retries.
func (g *Gateway) postJSON(ctx context.Context, c Config, body any, responseLimit int64) ([]byte, error) {
	return g.requestJSON(ctx, c, http.MethodPost, protocolURL(c), body, responseLimit)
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

func (g *Gateway) requestJSON(ctx context.Context, c Config, method, endpoint string, body any, responseLimit int64) ([]byte, error) {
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
	return g.requestHTTP(ctx, c, req, responseLimit)
}

func (g *Gateway) requestHTTP(ctx context.Context, c Config, req *http.Request, responseLimit int64) ([]byte, error) {
	if disabled, _ := ctx.Value(inferenceDisabled{}).(bool); disabled {
		return nil, errors.New("MODEL_CALLS_FORBIDDEN")
	}
	client, err := g.httpClient(c, false)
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
	if c.APIKeyEnv != "" {
		apiKey := os.Getenv(c.APIKeyEnv)
		if apiKey == "" {
			return nil, errors.New("MODEL_API_KEY_ENV_EMPTY:" + c.APIKeyEnv)
		}
		req.Header.Set("Authorization", "Bearer "+apiKey)
	} else if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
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
		return nil, &ProviderRejectionError{HTTPStatus: response.StatusCode}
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
