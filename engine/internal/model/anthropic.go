package model

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

type modelKey struct {
	client *http.Client
	model  string
}

type modelInfo struct {
	ready     chan struct{}
	cancel    context.CancelFunc
	waiters   int
	finished  bool
	maxTokens int64
	err       error
}

func anthropicTokenUsage(raw json.RawMessage) tokenUsage {
	return parseTokenUsage(raw, "input_tokens", "output_tokens")
}

// Messages requires max_tokens on the wire. An explicitly configured request
// limit is sent as-is; otherwise use the provider's declared model capacity.
// This is not a task quota, and no model-name table or default invents a limit.
// Concurrent calls share discovery until the connection settings are replaced.
func (g *Gateway) anthropicMaxTokens(ctx context.Context, workspace string, c Config, credential requestCredential) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if c.OutputTokenLimit != 0 {
		return c.OutputTokenLimit, nil
	}
	client, err := g.httpClient(workspace, c)
	if err != nil {
		return 0, err
	}
	endpoint, err := url.Parse(c.Endpoint)
	if err != nil {
		return 0, err
	}
	if !strings.HasSuffix(endpoint.Path, "/messages") {
		return 0, errors.New("MODEL_METADATA_ENDPOINT_REQUIRED")
	}
	endpoint.Path = strings.TrimSuffix(endpoint.Path, "/messages") + "/models/"
	endpoint.RawPath = ""
	metadataURL := endpoint.String() + url.PathEscape(c.Model)
	key := modelKey{client, c.Model}
	g.clientsMu.Lock()
	if g.closed {
		g.clientsMu.Unlock()
		return 0, errors.New("MODEL_GATEWAY_CLOSED")
	}
	info := g.models[key]
	if info == nil {
		// Discovery belongs to the shared connection. One canceled device must
		// not cancel another device's read; the last reader closes the request.
		queryCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		info = &modelInfo{ready: make(chan struct{}), cancel: cancel}
		if g.models == nil {
			g.models = make(map[modelKey]*modelInfo)
		}
		g.models[key] = info
		go g.loadAnthropicModel(queryCtx, workspace, c, credential, metadataURL, key, info)
	}
	info.waiters++
	g.clientsMu.Unlock()
	defer func() {
		g.clientsMu.Lock()
		defer g.clientsMu.Unlock()
		info.waiters--
		if info.waiters == 0 && !info.finished {
			info.cancel()
			if g.models[key] == info {
				delete(g.models, key)
			}
		}
	}()
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-info.ready:
		return info.maxTokens, info.err
	}
}

func (g *Gateway) loadAnthropicModel(ctx context.Context, workspace string, c Config, credential requestCredential, metadataURL string, key modelKey, info *modelInfo) {
	defer info.cancel()
	data, err := g.requestJSON(ctx, workspace, c, credential, http.MethodGet, metadataURL, nil, 1<<20)
	if err == nil {
		var wire struct {
			ID        string `json:"id"`
			MaxTokens int64  `json:"max_tokens"`
		}
		if json.Unmarshal(data, &wire) != nil || wire.ID == "" || wire.MaxTokens <= 0 {
			err = errors.New("MODEL_METADATA_OUTPUT_CAPACITY_REQUIRED")
		} else {
			info.maxTokens = wire.MaxTokens
		}
	}
	info.err = err
	g.clientsMu.Lock()
	info.finished = true
	if err != nil && g.models[key] == info {
		delete(g.models, key)
	}
	close(info.ready)
	g.clientsMu.Unlock()
}
