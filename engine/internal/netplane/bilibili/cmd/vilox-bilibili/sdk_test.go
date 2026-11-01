package main

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/netplane/bilibili/appsdk"
)

func sdkReply(connection net.Conn, request []byte, result any) error {
	var value struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(request, &value); err != nil {
		return err
	}
	encoded, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": value.ID, "result": result})
	_, err := appsdk.WriteFrame(connection, encoded)
	return err
}
func sdkDiscovery() map[string]any {
	return map[string]any{"device_id": "fixture-buvid", "device_name": "Protocol peer", "platform": "ios", "app_version": "fixture", "tools": []any{map[string]any{"group": "router", "name": "navigate", "title": "Navigate", "description": "fixture", "parameters": map[string]any{"type": "object", "required": []string{"url"}, "properties": map[string]any{"url": map[string]any{"type": "string"}}}}}}
}
func TestInstalledSDKBridgeRealBinaryProtocol(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and installs the actual extension")
	}
	source := t.TempDir()
	engine, err := filepath.Abs("../../../../..")
	if err != nil {
		t.Fatal(err)
	}
	build := exec.Command("go", "build", "-o", filepath.Join(source, "vilox-bilibili"), "./internal/netplane/bilibili/cmd/vilox-bilibili")
	build.Dir = engine
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatal(err, string(output))
	}
	extension := filepath.Join(engine, "..", "extensions", "bilibili")
	for _, name := range []string{"vilox-plugin.json", "flow.schema.json", "sdk.schema.json", "context.schema.json"} {
		body, err := os.ReadFile(filepath.Join(extension, name))
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(source, name), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	manager := extensions.Manager{Root: t.TempDir()}
	plugin, err := manager.Install(context.Background(), source, nil)
	if err != nil {
		t.Fatal(err)
	}
	bridge, err := manager.OpenBridge(context.Background(), plugin.ID, plugin.Version, "app-sdk")
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	peerDone := make(chan error, 1)
	go func() {
		connection, err := listener.Accept()
		if err != nil {
			peerDone <- err
			return
		}
		defer connection.Close()
		request, err := appsdk.ReadFrame(connection)
		if err == nil {
			err = sdkReply(connection, request, sdkDiscovery())
		}
		if err != nil {
			peerDone <- err
			return
		}
		request, err = appsdk.ReadFrame(connection)
		if err != nil {
			peerDone <- err
			return
		}
		var invoke struct {
			Method string `json:"method"`
			Params struct {
				Tool string            `json:"tool"`
				Args map[string]string `json:"args"`
			} `json:"params"`
		}
		err = json.Unmarshal(request, &invoke)
		if err == nil && (invoke.Method != "invoke" || invoke.Params.Tool != "router.navigate" || invoke.Params.Args["url"] != "bilibili://fixture") {
			t.Errorf("wrong SDK invocation: %s", request)
		}
		if err == nil {
			err = sdkReply(connection, request, map[string]any{"ok": true})
		}
		peerDone <- err
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	connected, err := bridge.Call(ctx, extensions.BridgeRequest{RequestID: "connect", Operation: "connect", Mode: "dial", Address: listener.Addr().String(), ExpectedSDKDeviceID: "fixture-buvid"}, nil)
	if err != nil || connected.State != "connected" || connected.Identity["deviceId"] != "fixture-buvid" || bridge.EffectForTool("router.navigate") != "write" {
		t.Fatal(connected, err)
	}
	result, err := bridge.Call(ctx, extensions.BridgeRequest{RequestID: "stable-call-id", Operation: "call", SessionID: connected.SessionID, Tool: "router.navigate", Params: json.RawMessage(`{"url":"bilibili://fixture"}`)}, nil)
	if err != nil || result.Settlement != "completed" || string(result.Result) != `{"ok":true}` {
		t.Fatal(result, err)
	}
	if err = <-peerDone; err != nil {
		t.Fatal(err)
	}
	if err := bridge.Close(); err != nil {
		t.Fatal(err)
	}
	reverse, err := manager.OpenBridge(context.Background(), plugin.ID, plugin.Version, "app-sdk")
	if err != nil {
		t.Fatal(err)
	}
	defer reverse.Close()
	reversePeer := make(chan error, 1)
	accepted, err := reverse.Call(ctx, extensions.BridgeRequest{RequestID: "reverse-connect", Operation: "connect", Mode: "accept", Address: "127.0.0.1:0", ExpectedSDKDeviceID: "fixture-buvid"}, func(progress extensions.BridgeResponse) {
		go func() {
			connection, err := net.Dial("tcp", progress.Address)
			if err != nil {
				reversePeer <- err
				return
			}
			defer connection.Close()
			registration, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "register", "params": sdkDiscovery()})
			if _, err = appsdk.WriteFrame(connection, registration); err != nil {
				reversePeer <- err
				return
			}
			request, err := appsdk.ReadFrame(connection)
			if err == nil {
				err = sdkReply(connection, request, map[string]any{"reverse": true})
			}
			reversePeer <- err
		}()
	})
	if err != nil || accepted.State != "connected" || accepted.Identity["deviceId"] != "fixture-buvid" {
		t.Fatal(accepted, err)
	}
	result, err = reverse.Call(ctx, extensions.BridgeRequest{RequestID: "reverse-call", Operation: "call", SessionID: accepted.SessionID, Tool: "router.navigate", Params: json.RawMessage(`{"url":"bilibili://fixture"}`)}, nil)
	if err != nil || result.Settlement != "completed" || string(result.Result) != `{"reverse":true}` {
		t.Fatal(result, err)
	}
	if err := <-reversePeer; err != nil {
		t.Fatal(err)
	}
	if err := reverse.Close(); err != nil {
		t.Fatal(err)
	}
	if err := manager.Remove(plugin.ID); err != nil {
		t.Fatal(err)
	}
}
