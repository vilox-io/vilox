package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
)

func TestProgramCommandParsesScopeAndDirectoryBeforeConnecting(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	p, err := parseProgramCommand("w", []string{"command", "--its-own-flag"})
	if err != nil || p.cwd != cwd || len(p.scopes) != 0 || !slices.Equal(p.args, []string{"command", "--its-own-flag"}) {
		t.Fatal(p, err)
	}
	directory := t.TempDir()
	directory, err = filepath.EvalSymlinks(directory)
	if err != nil {
		t.Fatal(err)
	}
	p, err = parseProgramCommand("w", []string{"--scopes", `["network"]`, "--cwd", directory, "--", "command", "--scope"})
	if err != nil || p.cwd != directory || !slices.Equal(p.scopes, []string{"network"}) || !slices.Equal(p.args, []string{"command", "--scope"}) {
		t.Fatal(p, err)
	}
	for _, args := range [][]string{
		{}, {"--scopes", "null", "command"}, {"--scopes", `"network"`, "command"},
		{"--scopes", `["network","network"]`, "command"}, {"--scopes", `["policy.admin"]`, "command"},
		{"--cwd", filepath.Join(directory, "absent"), "command"}, {"--cwd"},
	} {
		if _, err := parseProgramCommand("w", args); err == nil {
			t.Fatal("invalid invocation accepted", args)
		}
	}
	if _, err := parseProgramCommand("", []string{"command"}); err == nil {
		t.Fatal("program inferred a workspace from cwd")
	}
}

func TestProgramDirectoryAndNetworkGrantReachRealChildAndRPC(t *testing.T) {
	h := newBlackBoxHost(t, 0)
	w := h.workspace(t, "program directory")
	var workspace contracts.Workspace
	if _, err := h.db.Get(context.Background(), "workspace", w, &workspace); err != nil {
		t.Fatal(err)
	}
	workspace.Root = "" // No author files or Test operation is needed.
	workspace.Policy["program"] = map[string]any{"network": true}
	if err := h.db.Put(context.Background(), "workspace", w, w, workspace); err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	directory, proof := t.TempDir(), filepath.Join(t.TempDir(), "child.json")
	directory, err = filepath.EvalSymlinks(directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GO_VILOX_EXEC_HELPER", proof)
	t.Setenv("VILOX_ATTEMPT_TOKEN", "not-forwarded")
	program, err := parseProgramCommand(w, []string{"--scopes", `["network"]`, "--cwd", directory, executable, "-test.run=^TestProgramExecHelper$"})
	if err != nil {
		t.Fatal(err)
	}
	if code := runProgramCommand(context.Background(), h.cli, w, program); code != 0 {
		t.Fatal("child program failed", code)
	}
	raw, err := os.ReadFile(proof)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Directory, Token string
		Scopes           []string
	}
	if err := json.Unmarshal(raw, &result); err != nil || result.Directory != directory || !slices.Equal(result.Scopes, []string{"network.manual", "view"}) {
		t.Fatal("child environment/directory changed", err)
	}
	if _, err := h.auth.Authenticate(context.Background(), "Bearer "+result.Token); err == nil {
		t.Fatal("completed program grant was not revoked")
	}
}

func TestProgramExecHelper(t *testing.T) {
	proof := os.Getenv("GO_VILOX_EXEC_HELPER")
	if proof == "" {
		return
	}
	if os.Getenv("VILOX_ATTEMPT_TOKEN") != "" {
		t.Fatal("attempt identity leaked into a local program")
	}
	c := client.New(os.Getenv("VILOX_ENGINE_SOCKET"), os.Getenv("VILOX_ENGINE_TOKEN"))
	w := os.Getenv("VILOX_WORKSPACE_ID")
	var session contracts.NetworkSession
	raw, err := c.Call(context.Background(), "network.open", w, map[string]any{"listenAddress": "127.0.0.1:0", "sourceAddress": "127.0.0.1"})
	if err != nil || json.Unmarshal(raw, &session) != nil || session.SessionID == "" || session.DeviceID != "" {
		t.Fatal("program could not use standalone network API", err)
	}
	if _, err := c.Call(context.Background(), "network.close", w, map[string]any{"sessionId": session.SessionID}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Call(context.Background(), "manual.open", w, map[string]any{"deviceId": "fake-device-1"}); err == nil {
		t.Fatal("network grant also allowed device control")
	}
	directory, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	var scopes []string
	if err := json.Unmarshal([]byte(os.Getenv("VILOX_ENGINE_SCOPES")), &scopes); err != nil {
		t.Fatal(err)
	}
	result, _ := json.Marshal(map[string]any{"directory": directory, "token": os.Getenv("VILOX_ENGINE_TOKEN"), "scopes": scopes})
	if err := os.WriteFile(proof, result, 0600); err != nil {
		t.Fatal(err)
	}
}
