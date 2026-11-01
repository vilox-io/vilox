package devicestream_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/devicestream"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/netplane/bilibili/appsdk"
)

// Business framing lives exclusively in this integration test and the actual
// installed extension. The production stream never imports a business package.
func TestInstalledExtensionSDKProtocolRunsThroughManagedStream(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the actual extension CLI")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	engine, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	source := t.TempDir()
	build := exec.CommandContext(ctx, "go", "build", "-o", filepath.Join(source, "vilox-bilibili"), "./internal/netplane/bilibili/cmd/vilox-bilibili")
	build.Dir = engine
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatal(err, string(output))
	}
	for _, name := range []string{"vilox-plugin.json", "flow.schema.json", "sdk.schema.json", "context.schema.json"} {
		body, err := os.ReadFile(filepath.Join(engine, "..", "extensions", "bilibili", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(source, name), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	plugins := extensions.Manager{Root: t.TempDir()}
	plugin, err := plugins.Install(ctx, source, nil)
	if err != nil {
		t.Fatal(err)
	}
	bridge, err := plugins.OpenBridge(ctx, plugin.ID, plugin.Version, "app-sdk")
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	peerDone := make(chan error, 1)
	var invokes atomic.Int32
	go func() {
		conn, err := l.Accept()
		if err != nil {
			peerDone <- err
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(10 * time.Second))
		for index := 0; index < 2; index++ {
			raw, err := appsdk.ReadFrame(conn)
			if err != nil {
				peerDone <- err
				return
			}
			var request struct {
				ID     string `json:"id"`
				Method string `json:"method"`
				Params struct {
					Tool string            `json:"tool"`
					Args map[string]string `json:"args"`
				} `json:"params"`
			}
			if err := json.Unmarshal(raw, &request); err != nil {
				peerDone <- err
				return
			}
			var result any
			if index == 0 {
				if request.Method != "discover" {
					peerDone <- fmt.Errorf("first SDK method %q", request.Method)
					return
				}
				result = map[string]any{"device_id": "fixture-buvid", "device_name": "managed stream peer", "platform": "android", "app_version": "fixture",
					"tools": []any{map[string]any{"group": "router", "name": "navigate", "title": "Navigate", "description": "fixture",
						"parameters": map[string]any{"type": "object", "required": []string{"url"}, "properties": map[string]any{"url": map[string]any{"type": "string"}}}}}}
			} else {
				if request.Method != "invoke" || request.Params.Tool != "router.navigate" || request.Params.Args["url"] != "bilibili://managed-stream-fixture" {
					peerDone <- fmt.Errorf("unexpected SDK invocation %s", raw)
					return
				}
				invokes.Add(1)
				result = map[string]any{"managed": true}
			}
			response, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
			if _, err := appsdk.WriteFrame(conn, response); err != nil {
				peerDone <- err
				return
			}
		}
		peerDone <- nil
	}()
	_, db, carrier, _, q := fixture(t, "socket")
	carrier.address = l.Addr().String()
	resolve := devicestream.Resolver(func(_ context.Context, _, id, version, bridgeID string) (devicestream.Declaration, error) {
		installed, release, err := plugins.Acquire(id, version)
		if err != nil {
			return devicestream.Declaration{}, err
		}
		defer release()
		raw, err := os.ReadFile(filepath.Join(installed.Directory, "vilox-plugin.json"))
		if err != nil {
			return devicestream.Declaration{}, err
		}
		hash := sha256.Sum256(raw)
		for _, contribution := range installed.DeviceBridges {
			if contribution.ID == bridgeID {
				return devicestream.Declaration{DevicePort: contribution.DevicePort, ManifestSHA256: hex.EncodeToString(hash[:])}, nil
			}
		}
		return devicestream.Declaration{}, fmt.Errorf("bridge is not installed")
	})
	m, err := devicestream.New(db, map[string]devicestream.Carrier{"android": carrier}, resolve, "extension-stream-owner", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.CloseOwned(context.Background())
	q.PluginID, q.PluginVersion, q.BridgeID = plugin.ID, plugin.Version, "app-sdk"
	r, err := m.Open(ctx, "workspace", q)
	if err != nil || r.State != "ready" || r.DevicePort != 19820 || r.HostAddress == l.Addr().String() {
		t.Fatal("extension bypassed declared managed transport", r, err)
	}
	connected, err := bridge.Call(ctx, extensions.BridgeRequest{RequestID: "managed-connect", Operation: "connect", Mode: "dial", Address: r.HostAddress, ExpectedSDKDeviceID: "fixture-buvid"}, nil)
	if err != nil || connected.State != "connected" || connected.Identity["deviceId"] != "fixture-buvid" || r.PlatformIdentityRef == connected.Identity["deviceId"] {
		t.Fatal(connected, err)
	}
	if _, err := m.Verify(ctx, "workspace", r.StreamID); err != nil {
		t.Fatal(err)
	}
	result, err := bridge.Call(ctx, extensions.BridgeRequest{RequestID: "managed-call", Operation: "call", SessionID: connected.SessionID,
		Tool: "router.navigate", Params: json.RawMessage(`{"url":"bilibili://managed-stream-fixture"}`)}, nil)
	if err != nil || result.Settlement != "completed" || string(result.Result) != `{"managed":true}` || invokes.Load() != 1 || carrier.opens.Load() != 1 {
		t.Fatal(result, err, invokes.Load(), carrier.opens.Load())
	}
	if err := <-peerDone; err != nil {
		t.Fatal(err)
	}
	if err := bridge.Close(); err != nil {
		t.Fatal(err)
	}
	closed, err := m.Close(ctx, "workspace", r.StreamID)
	if err != nil || closed.State != "closed" || closure(t, db, closed).Status != "closed" {
		t.Fatal(closed, err)
	}
}
