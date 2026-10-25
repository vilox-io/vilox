package model

import (
	"errors"
	"net/http"
)

type clientKey struct {
	workspace, connection, provider, endpoint string
	localOnly                                 bool
}

// Connections belong to the gateway configuration, not to individual model
// requests. Credentials remain request headers, never shared transport state.
func (g *Gateway) httpClient(c Config, localOnly bool) (*http.Client, error) {
	key := clientKey{c.WorkspaceID, c.ConnectionID, c.Provider, c.Endpoint, localOnly}
	g.clientsMu.Lock()
	defer g.clientsMu.Unlock()
	if g.closed {
		return nil, errors.New("MODEL_GATEWAY_CLOSED")
	}
	if client := g.clients[key]; client != nil {
		return client, nil
	}
	client, err := g.newHTTPClient(c, localOnly)
	if err != nil {
		return nil, err
	}
	if g.clients == nil {
		g.clients = make(map[clientKey]*http.Client)
	}
	g.clients[key] = client
	return client, nil
}

func (g *Gateway) retireClients(workspace string) {
	g.clientsMu.Lock()
	defer g.clientsMu.Unlock()
	for key, client := range g.clients {
		if key.workspace == workspace {
			client.CloseIdleConnections()
			delete(g.clients, key)
			for model := range g.models {
				if model.client == client {
					delete(g.models, model)
				}
			}
		}
	}
}

// Close follows request/attempt shutdown. It is idempotent and prevents a late
// caller from reopening a connection after the Engine has drained its work.
func (g *Gateway) Close() {
	g.clientsMu.Lock()
	defer g.clientsMu.Unlock()
	g.closed = true
	for key, client := range g.clients {
		client.CloseIdleConnections()
		delete(g.clients, key)
	}
	for _, info := range g.models {
		info.cancel()
	}
	clear(g.models)
}
