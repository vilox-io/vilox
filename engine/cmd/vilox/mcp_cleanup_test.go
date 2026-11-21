package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func TestMCPEOFClosesActualOwnedHoldCaptureAndCredential(t *testing.T) {
	h := newBlackBoxHost(t, 0)
	workspace := h.workspace(t, "stdio cleanup")
	var w contracts.Workspace
	if _, err := h.db.Get(context.Background(), "workspace", workspace, &w); err != nil {
		t.Fatal(err)
	}
	w.Policy["mcp"] = map[string]any{"view": true, "device": true, "network": true}
	if err := h.db.Put(context.Background(), "workspace", workspace, workspace, w); err != nil {
		t.Fatal(err)
	}
	device := "fake-device-1"
	if _, err := h.authority.Prepare(context.Background(), device, providers.Preparation{WorkspaceID: workspace}); err != nil {
		t.Fatal(err)
	}
	script := mcpTool(1, "workspace.select", map[string]any{"workspaceId": workspace}) + mcpTool(2, "manual.open", map[string]any{"params": map[string]any{"deviceId": device}}) + mcpTool(3, "network.open", map[string]any{"params": map[string]any{"listenAddress": "127.0.0.1:0", "sourceAddress": "127.0.0.1"}})
	replies, _, _ := mcpReplies(t, script, "", func() (*client.Client, error) { return h.mcp, nil })
	read := func(id int, target any) {
		t.Helper()
		result := replies[id]["result"].(map[string]any)
		if result["isError"] == true {
			t.Fatal(replies[id])
		}
		raw := result["content"].([]any)[0].(map[string]any)["text"].(string)
		if err := json.Unmarshal([]byte(raw), target); err != nil {
			t.Fatal(err)
		}
	}
	var hold contracts.Hold
	var session contracts.NetworkSession
	read(2, &hold)
	read(3, &session)
	if session.Owner.Kind != "manual" || session.Owner.PrincipalID == "" || session.Owner.PrincipalID != hold.PrincipalID {
		t.Fatal(hold, session)
	}
	var principal authz.Principal
	if _, err := h.db.Get(context.Background(), "principal", session.Owner.PrincipalID, &principal); err != nil || !principal.Revoked {
		t.Fatal(principal, err)
	}
	if _, err := h.db.Get(context.Background(), "hold", hold.HoldID, &hold); err != nil || hold.State != "released" {
		t.Fatal(hold, err)
	}
	if _, err := h.db.Get(context.Background(), "network_session", session.SessionID, &session); err != nil || session.State != "ended" {
		t.Fatal(session, err)
	}
	if conn, err := net.DialTimeout("tcp", session.Address, time.Second); err == nil {
		conn.Close()
		t.Fatal("EOF left the original proxy listener open")
	}
}
func TestMCPRejectsRemovedRawToolNamesOnActualStdio(t *testing.T) {
	code, output := mcpTranscript(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"vilox_run_start","arguments":{"params":{}}}}`+"\n", func(ctx context.Context, input io.Reader, output io.Writer) int {
		return serveMCPContext(ctx, input, output, func(context.Context) (*client.Client, error) { t.Fatal("removed tool reached Engine"); return nil, nil }, "")
	})
	if code != 0 || !strings.Contains(output, "Unknown tool") {
		t.Fatal(code, output)
	}
}
