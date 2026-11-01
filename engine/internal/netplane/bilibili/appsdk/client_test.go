package appsdk

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"reflect"
	"testing"
	"time"
)

const discoveryFixture = `{"device_id":"fixture-buvid","device_name":"Fixture","platform":"ios","app_version":"1","tools":[{"group":"router","name":"navigate","title":"Navigate","description":"Existing SDK tool","parameters":{"type":"object","properties":{"url":{"type":"string"}},"required":["url"],"additionalProperties":false}},{"group":"general","name":"theme","parameters":{"type":"object"}}]}`

func peerMessage(t *testing.T, reader io.Reader) map[string]json.RawMessage {
	t.Helper()
	body, err := ReadFrame(reader)
	if err != nil {
		t.Error(err)
		return nil
	}
	var message map[string]json.RawMessage
	if err := json.Unmarshal(body, &message); err != nil {
		t.Error(err)
	}
	return message
}

func sendPeer(t *testing.T, writer io.Writer, body string) {
	t.Helper()
	if _, err := WriteFrame(writer, []byte(body)); err != nil {
		t.Error(err)
	}
}

func TestExistingSDKDiscoverInvokeNotificationsAndDeclaredSchema(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		connection, err := listener.Accept()
		if err != nil {
			t.Error(err)
			return
		}
		defer connection.Close()
		discover := peerMessage(t, connection)
		if string(discover["id"]) != `"discover-original"` || string(discover["method"]) != `"discover"` || string(discover["jsonrpc"]) != `"2.0"` {
			t.Error("wrong kntr JSONRPC wire", discover)
		}
		sendPeer(t, connection, `{"jsonrpc":"2.0","method":"event","params":{"type":"page_changed"}}`)
		sendPeer(t, connection, `{"jsonrpc":"2.0","id":"discover-original","result":`+discoveryFixture+`}`)
		invoke := peerMessage(t, connection)
		if string(invoke["id"]) != `"action-original"` || string(invoke["method"]) != `"invoke"` || string(invoke["params"]) != `{"args":{"url":"bilibili://pgc/season/5598"},"tool":"router.navigate"}` {
			t.Error("tool was renamed, params fabricated, or identity changed", invoke)
		}
		sendPeer(t, connection, `{"jsonrpc":"2.0","id":"action-original","result":{"success":true,"large":"9007199254740993"}}`)
	}()
	client, err := Dial(context.Background(), listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	notifications := []string{}
	client.Notify = func(value Notification) { notifications = append(notifications, value.Method) }
	discovery, result := client.Discover(context.Background(), "discover-original")
	if result.Error != nil || result.Settlement != "completed" || discovery.DeviceID != "fixture-buvid" || discovery.Tools[0].ID != "router.navigate" || discovery.Tools[0].Effect != "write" || discovery.Tools[1].Effect != "unknown" || !reflect.DeepEqual(notifications, []string{"event"}) {
		t.Fatal(discovery, result, notifications)
	}
	for _, mode := range []string{"wrong-schema", "unknown-tool"} {
		tool, params := "router.navigate", map[string]any{}
		if mode == "unknown-tool" {
			tool = "arbitrary.exec"
		}
		result = client.Invoke(context.Background(), mode, tool, params)
		if result.Dispatched || result.Settlement != "not_dispatched" || result.Error == nil {
			t.Fatal("invalid call reached SDK", result)
		}
	}
	result = client.Invoke(context.Background(), "action-original", "router.navigate", map[string]any{"url": "bilibili://pgc/season/5598"})
	if result.Error != nil || !result.Dispatched || result.Settlement != "completed" || string(result.Result) != `{"success":true,"large":"9007199254740993"}` {
		t.Fatal(result)
	}
	<-done
}

func TestSDKUncertainInvocationNeverRetriesOrClaimsCancellationUndo(t *testing.T) {
	for _, mode := range []string{"disconnect", "cancel", "wrong-id", "rpc-error"} {
		t.Run(mode, func(t *testing.T) {
			host, peer := net.Pipe()
			client := NewClient(host)
			defer client.Close()
			discovery, _ := parseDiscovery([]byte(discoveryFixture))
			client.discovery = &discovery
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan struct{})
			go func() {
				defer close(done)
				defer peer.Close()
				request := peerMessage(t, peer)
				if string(request["id"]) != `"durable-original"` {
					t.Error(request)
				}
				switch mode {
				case "cancel":
					cancel()
					_, _ = io.Copy(io.Discard, peer)
				case "wrong-id":
					sendPeer(t, peer, `{"jsonrpc":"2.0","id":"another-operation","result":{}}`)
				case "rpc-error":
					sendPeer(t, peer, `{"jsonrpc":"2.0","id":"durable-original","error":{"code":-32601,"message":"Unknown tool"}}`)
				}
			}()
			result := client.Invoke(ctx, "durable-original", "router.navigate", map[string]any{"url": "bilibili://fixture"})
			if !result.Dispatched || result.Error == nil || result.RequestID != "durable-original" {
				t.Fatal(result)
			}
			if mode == "rpc-error" {
				if result.Settlement != "completed" || result.Error.RPCCode == nil || *result.Error.RPCCode != -32601 {
					t.Fatal("definitive remote error was lost", result)
				}
			} else if result.Settlement != "unknown" {
				t.Fatal("missing reply invented an outcome", result)
			}
			<-done
		})
	}
}

func TestSDKReverseRegistrationNeedsExplicitBUVIDPairing(t *testing.T) {
	for _, expected := range []string{"fixture-buvid", "", "native-uuid-is-not-buvid"} {
		t.Run(fmt.Sprintf("expected=%s", expected), func(t *testing.T) {
			host, peer := net.Pipe()
			defer peer.Close()
			client := NewClient(host)
			defer client.Close()
			go sendPeer(t, peer, `{"jsonrpc":"2.0","method":"register","params":`+discoveryFixture+`}`)
			discovery, err := client.AcceptRegister(context.Background(), expected)
			if expected == "native-uuid-is-not-buvid" {
				if err == nil || err.Error() != "APP_SDK_REGISTRATION_IDENTITY_MISMATCH" {
					t.Fatal("reverse connection crossed device identity", discovery, err)
				}
				return
			}
			if err != nil || discovery.DeviceID != "fixture-buvid" || client.paired != (expected != "") {
				t.Fatal(discovery, err)
			}
			if expected == "" {
				result := client.Invoke(context.Background(), "unpaired", "router.navigate", map[string]any{"url": "bilibili://fixture"})
				if result.Dispatched || result.Error == nil || result.Error.Code != "APP_SDK_PAIRING_REQUIRED" {
					t.Fatal("unpaired simulator was used", result)
				}
			}
		})
	}
}

func TestSDKCallerDeadlineClosesActualConnectionAfterDispatch(t *testing.T) {
	host, peer := net.Pipe()
	defer peer.Close()
	client := NewClient(host)
	defer client.Close()
	discovery, _ := parseDiscovery([]byte(discoveryFixture))
	client.discovery = &discovery
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		_ = peerMessage(t, peer)
		_, _ = io.Copy(io.Discard, peer)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	result := client.Invoke(ctx, "deadline-original", "router.navigate", map[string]any{"url": "bilibili://fixture"})
	if result.Settlement != "unknown" || result.Error == nil || result.Error.Code != "APP_SDK_CANCELLED" {
		t.Fatal(result)
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("caller cancellation left the actual SDK connection open")
	}
}

func TestMixedAndUnknownToolEffectsRequireMutationAuthority(t *testing.T) {
	for id, want := range map[string]string{"webview.console": "unknown", "database.query": "unknown", "general.theme": "unknown", "new.tool": "unknown", "router.navigate": "write", "device.info": "read"} {
		if got := toolEffect(id); got != want {
			t.Fatalf("%s: effect=%s want=%s", id, got, want)
		}
	}
}
