package main

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/client"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func failedVerificationRPC(t *testing.T) (*client.CallError, *client.Client) {
	t.Helper()
	root, _ := testMCPHost(t)
	body, err := root.Call(context.Background(), "auth.delegateMcp", "one", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	var grant struct{ Token string }
	if err = json.Unmarshal(body, &grant); err != nil || grant.Token == "" {
		t.Fatal("test delegation failed", err)
	}
	scoped := client.New(root.Socket, grant.Token)
	_, err = scoped.Call(context.Background(), "verification.submit", "one", map[string]any{"goal": "plan a test", "execute": false})
	var call *client.CallError
	if !errors.As(err, &call) {
		t.Fatal("durably recorded API rejection lost its structured error", err)
	}
	return call, scoped
}

func TestCLIErrorJSONRetainsRealMutationFailureAndExactRequestStatusLocator(t *testing.T) {
	call, scoped := failedVerificationRPC(t)
	var output bytes.Buffer
	writeCLIError(&output, fmt.Errorf("verification: %w", call))
	var decoded client.CallError
	if err := json.Unmarshal(output.Bytes(), &decoded); err != nil {
		t.Fatal("CLI error is not one structured JSON result", output.String(), err)
	}
	if decoded.Request != call.Request || decoded.APIError.Code != "VERIFICATION_PLANNER_UNAVAILABLE" || decoded.Request.Method != "verification.submit" || decoded.Request.WorkspaceID != "one" || decoded.Request.RequestID == "" || decoded.Request.Dispatch != client.ResponseReceived {
		t.Fatal("CLI discarded mutation identity", decoded)
	}
	data, ok := decoded.APIError.Data.(map[string]any)
	if !ok || data["verificationId"] == "" || data["state"] != "failed" {
		t.Fatal("CLI discarded the durable verification record", decoded.APIError)
	}
	body, err := scoped.Call(context.Background(), "request.status", decoded.Request.WorkspaceID, map[string]any{"method": decoded.Request.Method, "requestId": decoded.Request.RequestID})
	if err != nil {
		t.Fatal("original mutation cannot be located for explicit readback", err)
	}
	var status struct {
		Status string `json:"status"`
		Result struct {
			Error struct {
				Code string         `json:"code"`
				Data map[string]any `json:"data"`
			} `json:"error"`
		} `json:"result"`
	}
	if err = json.Unmarshal(body, &status); err != nil || status.Status != "complete" || status.Result.Error.Code != decoded.APIError.Code || status.Result.Error.Data["verificationId"] != data["verificationId"] {
		t.Fatal("request.status did not identify the original durable failure", string(body), err)
	}
	if strings.Contains(output.String(), scoped.Token) || strings.Contains(output.String(), "plan a test") {
		t.Fatal("CLI error disclosed its authorization or request body")
	}
}

func TestMCPToolErrorRetainsRealAPIDataAndMutationReference(t *testing.T) {
	root, secret := testMCPHost(t)
	script := mcpTool(1, "vilox_workspace_select", map[string]any{"workspaceId": "one"}) +
		mcpTool(2, "vilox_verification_submit", map[string]any{"params": map[string]any{"goal": "plan a test", "execute": false}})
	replies, _, output := mcpReplies(t, script, "", func() (*client.Client, error) { return root, nil })
	result, ok := replies[2]["result"].(map[string]any)
	if !ok || result["isError"] != true {
		t.Fatal("MCP did not deliver the actual API failure", replies[2])
	}
	body, err := json.Marshal(result["structuredContent"])
	if err != nil {
		t.Fatal(err)
	}
	var call client.CallError
	if err = json.Unmarshal(body, &call); err != nil || call.APIError.Code != "VERIFICATION_PLANNER_UNAVAILABLE" || call.Request.Method != "verification.submit" || call.Request.WorkspaceID != "one" || call.Request.RequestID == "" || !call.Request.Mutates || call.Request.Dispatch != client.ResponseReceived {
		t.Fatal("MCP structuredContent lost the original request", result, err)
	}
	data, ok := call.APIError.Data.(map[string]any)
	if !ok || data["verificationId"] == "" || data["state"] != "failed" || !hasText(replies[2], "VERIFICATION_PLANNER_UNAVAILABLE") {
		t.Fatal("MCP lost the durable failure or readable diagnostic", result)
	}
	if strings.Contains(output, secret) || strings.Contains(output, `"token"`) || strings.Contains(output, "plan a test") {
		t.Fatal("MCP error disclosed credentials or request body")
	}
}

func TestJoinedRPCFailuresPreserveCleanupMutationLocatorInCLIAndMCP(t *testing.T) {
	call, _ := failedVerificationRPC(t)
	read := &client.CallError{Request: client.RequestReference{Method: "report.exportRead", WorkspaceID: "one", Dispatch: client.ResponseReceived}, APIError: call.APIError}
	joined := errors.Join(read, fmt.Errorf("owned archive cleanup: %w", call))
	var output bytes.Buffer
	writeCLIError(&output, joined)
	var view callErrorView
	if err := json.Unmarshal(output.Bytes(), &view); err != nil || view.Request != read.Request || len(view.Related) != 1 || view.Related[0].Request != call.Request {
		t.Fatal("CLI discarded a joined mutation failure", output.String(), err)
	}
	tool := mcpResult(nil, joined)
	if details, ok := tool["structuredContent"].(*callErrorView); !ok || len(details.Related) != 1 || details.Related[0].Request != call.Request {
		t.Fatal("MCP tool discarded a joined mutation failure", tool)
	}
	rpc := mcpRPCError(joined)
	if details, ok := rpc["data"].(*callErrorView); !ok || len(details.Related) != 1 || details.Related[0].Request != call.Request {
		t.Fatal("MCP resource error discarded its structured locator", rpc)
	}
}
