package main

import (
	"context"
	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func selectionFailureDetails(t *testing.T, reply map[string]any) client.CallError {
	t.Helper()
	var details any
	if rpc, ok := reply["error"].(map[string]any); ok {
		details = rpc["data"]
	} else if result, ok := reply["result"].(map[string]any); ok && result["isError"] == true {
		details = result["structuredContent"]
	}
	raw, err := json.Marshal(details)
	if err != nil {
		t.Fatal(err)
	}
	var call client.CallError
	if err = json.Unmarshal(raw, &call); err != nil || call.Request.RequestID == "" {
		t.Fatal("selection failure lost its original mutation locator", reply, err)
	}
	return call
}

func TestMCPSelectionFailureRetainsOriginalDelegationWithoutRetry(t *testing.T) {
	for _, mode := range []string{"denied", "disconnect"} {
		for _, implicit := range []bool{false, true} {
			name := mode + "/explicit"
			if implicit {
				name = mode + "/implicit"
			}
			t.Run(name, func(t *testing.T) {
				var bootstrapCalls, handshakes, delegations atomic.Int32
				requests := make(chan contracts.APIRequest, 8)
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var request contracts.APIRequest
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
						t.Error(err)
						return
					}
					switch request.Method {
					case "studio.status":
						handshakes.Add(1)
						_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]string{"protocolVersion": contracts.ProtocolVersion, "schemaHash": contracts.SchemaHash}})
					case "auth.delegateMcp":
						delegations.Add(1)
						requests <- request
						if mode == "disconnect" {
							connection, _, err := w.(http.Hijacker).Hijack()
							if err != nil {
								t.Error(err)
								return
							}
							_ = connection.Close()
							return
						}
						w.WriteHeader(http.StatusForbidden)
						_, _ = io.WriteString(w, `{"error":{"code":"MCP_PROJECT_VIEW_DENIED","message":"Project policy denied this delegation.","data":{"selectionId":"original-selection","state":"denied"}}}`)
					default:
						t.Errorf("selection failure dispatched another RPC: %s", request.Method)
						w.WriteHeader(http.StatusInternalServerError)
					}
				}))
				t.Cleanup(server.Close)
				transport := &http.Transport{Proxy: nil, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return (&net.Dialer{}).DialContext(ctx, "tcp", server.Listener.Addr().String())
				}}
				t.Cleanup(transport.CloseIdleConnections)
				root := client.New("unused", "selection-bootstrap-secret")
				root.HTTP = &http.Client{Transport: transport}
				bootstrap := func() (*client.Client, error) {
					bootstrapCalls.Add(1)
					return root, nil
				}
				workspace := ""
				first := mcpTool(1, "workspace.select", map[string]any{"workspaceId": "one"})
				if implicit {
					workspace = "one"
					first = mcpMessage(1, "resources/read", map[string]any{"uri": "vilox://runs"})
				}
				script := first + mcpMessage(2, "tools/list", nil) +
					mcpTool(3, "workspace.select", map[string]any{"workspaceId": "one"}) +
					mcpTool(4, "run.list", map[string]any{"params": map[string]any{}}) +
					mcpMessage(5, "resources/read", map[string]any{"uri": "vilox://runs"}) +
					mcpMessage(6, "tools/list", nil)
				replies, notifications, output := mcpReplies(t, script, workspace, bootstrap)
				if bootstrapCalls.Load() != 1 || handshakes.Load() != 1 || delegations.Load() != 1 || len(notifications) != 0 {
					t.Fatal("failed selection was retried or announced as bound", bootstrapCalls.Load(), handshakes.Load(), delegations.Load(), notifications)
				}
				original := <-requests
				firstFailure := selectionFailureDetails(t, replies[1])
				for id := 1; id <= 6; id++ {
					call := selectionFailureDetails(t, replies[id])
					if call.Request != firstFailure.Request || call.Request.Method != original.Method || call.Request.WorkspaceID != original.WorkspaceID || call.Request.RequestID != original.RequestID || !call.Request.Mutates || call.APIError.Code != firstFailure.APIError.Code || call.APIError.Message != firstFailure.APIError.Message {
						t.Fatal("a later response replaced the original failure", id, call, firstFailure)
					}
					if mode == "denied" {
						data, ok := call.APIError.Data.(map[string]any)
						if !ok || data["selectionId"] != "original-selection" || data["state"] != "denied" || call.APIError.Code != "MCP_PROJECT_VIEW_DENIED" || call.Request.Dispatch != client.ResponseReceived || call.HTTPStatus != http.StatusForbidden {
							t.Fatal("the canonical rejection or Data was lost", call)
						}
					} else if call.APIError.Code != "STUDIO_UNREACHABLE" || call.Request.Dispatch != client.DispatchUnknown || call.HTTPStatus != 0 {
						t.Fatal("lost delegation response was presented as settled", call)
					}
				}
				if strings.Contains(output, root.Token) || strings.Contains(output, `"token"`) {
					t.Fatal("selection diagnostics disclosed credentials")
				}
				// A new connection owns a new, explicit selection attempt.
				reconnected, _, _ := mcpReplies(t, first, workspace, bootstrap)
				if next := selectionFailureDetails(t, reconnected[1]); next.Request.RequestID == original.RequestID || delegations.Load() != 2 || bootstrapCalls.Load() != 2 {
					t.Fatal("a new connection did not own its own attempt", next)
				}
			})
		}
	}
}

func TestMCPSelectionValidationDoesNotFreezeAnUnattemptedConnection(t *testing.T) {
	root, _ := testMCPHost(t)
	bootstrapCalls := 0
	script := mcpTool(1, "workspace.select", map[string]any{"workspaceId": ""}) +
		mcpTool(2, "workspace.select", map[string]any{"workspaceId": "one"}) +
		mcpTool(3, "workspace.select", map[string]any{"workspaceId": "two"}) + mcpMessage(4, "tools/list", nil)
	replies, _, _ := mcpReplies(t, script, "two", func() (*client.Client, error) { bootstrapCalls++; return root, nil })
	if replies[1]["error"] == nil || !hasText(replies[2], "WORKSPACE_SCOPE_LOCKED") || hasText(replies[3], "isError") || !toolNames(t, replies[4])["verification.submit"] || bootstrapCalls != 1 {
		t.Fatal("pre-selection validation froze or substituted the explicit scope", replies, bootstrapCalls)
	}
}

func TestMCPActualHostRejectedSelectionRequiresReconnect(t *testing.T) {
	root, _ := testMCPHost(t)
	called := 0
	bootstrap := func() (*client.Client, error) { called++; return root, nil }
	script := mcpTool(1, "workspace.select", map[string]any{"workspaceId": "denied"}) +
		mcpTool(2, "workspace.select", map[string]any{"workspaceId": "one"}) + mcpMessage(3, "tools/list", nil)
	replies, notifications, _ := mcpReplies(t, script, "", bootstrap)
	first := selectionFailureDetails(t, replies[1])
	if first.APIError.Code != "MCP_PROJECT_VIEW_DENIED" || first.Request.WorkspaceID != "denied" || called != 1 || len(notifications) != 0 {
		t.Fatal("the actual host denial was not retained", first, called, notifications)
	}
	for _, id := range []int{2, 3} {
		if next := selectionFailureDetails(t, replies[id]); next.Request != first.Request || next.APIError.Code != first.APIError.Code {
			t.Fatal("the failed connection switched or replaced its rejection", next)
		}
	}
	reconnected, _, _ := mcpReplies(t, mcpTool(1, "workspace.select", map[string]any{"workspaceId": "one"})+mcpMessage(2, "tools/list", nil), "", bootstrap)
	if hasText(reconnected[1], "isError") || !toolNames(t, reconnected[2])["verification.submit"] || called != 2 {
		t.Fatal("a new connection could not select an allowed project", reconnected, called)
	}
}

func TestMCPBootstrapFailureIsRetainedUntilReconnect(t *testing.T) {
	first := errors.New("STUDIO_CREDENTIALS_UNAVAILABLE")
	called := 0
	connection := &mcpConnection{bootstrap: func(context.Context) (*client.Client, error) { called++; return nil, first }}
	if connection.selectWorkspace(context.Background(), "one") != first || connection.ready(context.Background()) != first || connection.selectWorkspace(context.Background(), "two") != first || called != 1 {
		t.Fatal("bootstrap failure was replaced or retried", called)
	}
}
