package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// A real ADB smart socket and HTTP transport boundary; no connected device is used.
type sessionADBListener struct {
	net.Listener
	t *testing.T
}

func (l sessionADBListener) Accept() (net.Conn, error) {
	c, e := l.Listener.Accept()
	if e != nil {
		return nil, e
	}
	for _, want := range []string{"host:transport-id:43", "tcp:37191"} {
		got, e := readADBService(c)
		if e != nil || got != want {
			c.Close()
			return nil, fmt.Errorf("service %q want %q: %v", got, want, e)
		}
		if _, e = c.Write([]byte("OKAY")); e != nil {
			c.Close()
			return nil, e
		}
	}
	return c, nil
}
func TestNativeSessionTransportResolvesHardwareAndNeverReplaysAnInterruptedMutation(t *testing.T) {
	root := t.TempDir()
	commands := filepath.Join(root, "commands")
	tool := androidFakeTool(t, "printf '%s\\n' \"$*\" >> "+shellWord(commands)+"\nif [ \"$1\" = devices ];then printf 'List of devices attached\\nnew-usb device transport_id:43\\n';exit;fi\n[ \"$1\" = -t ] && [ \"$2\" = 43 ] || exit 11\ncase \"$4\" in *\"'ro.kernel.qemu'\"*) printf '0\\n';; *\"'ro.serialno'\"*) printf '"+testSerial+"\\n';; *) exit 12;;esac\n")
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	t.Setenv("ADB_SERVER_SOCKET", "tcp:"+listener.Addr().String())
	var mu sync.Mutex
	calls := 0
	session := "session-original"
	state := "idle"
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/v2/hello":
			json.NewEncoder(w).Encode(contracts.NativeHello{ProtocolVersion: contracts.NativeProtocolVersion, DeviceID: "device_expected", Platform: "android", Session: contracts.NativeExecutionStatus{SessionID: session, State: state}, Capabilities: map[string]contracts.Capability{}})
		case "/v2/execute":
			var c contracts.NativeCommand
			if e := json.NewDecoder(r.Body).Decode(&c); e != nil {
				t.Error(e)
			}
			if c.SessionID != session || c.RequestID != "request" {
				t.Error("execution identity changed", c)
			}
			calls++
			connection, _, e := w.(http.Hijacker).Hijack()
			if e != nil {
				t.Error(e)
				return
			}
			connection.Close()
		case "/v2/session/status", "/v2/session/stop", "/v2/session/open":
			var q contracts.NativeSessionRequest
			json.NewDecoder(r.Body).Decode(&q)
			if q.SessionID != session {
				t.Error("session request changed", q)
			}
			switch r.URL.Path {
			case "/v2/session/status":
				json.NewEncoder(w).Encode(contracts.NativeExecutionStatus{SessionID: session, State: state})
			case "/v2/session/stop":
				state = "stopped"
				json.NewEncoder(w).Encode(contracts.NativeSessionStopResult{SessionID: session, State: state})
			default:
				if state != "stopped" {
					t.Error("opened running session")
				}
				session = "session-replacement"
				state = "idle"
				json.NewEncoder(w).Encode(contracts.NativeHello{ProtocolVersion: contracts.NativeProtocolVersion, DeviceID: "device_expected", Platform: "android", Session: contracts.NativeExecutionStatus{SessionID: session, State: state}, Capabilities: map[string]contracts.Capability{}})
			}
		default:
			t.Error("unexpected route", r.URL.Path)
			http.NotFound(w, r)
		}
	})}
	go server.Serve(sessionADBListener{listener, t})
	defer server.Close()
	registry := providers.NewRegistry()
	p := New(tool, registry)
	d := lifecycleDevice()
	d.PreparationID = "prepare"
	d.SessionID = session
	d.Readiness = map[string]contracts.Readiness{}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	agent, e := p.openNativeAgent(ctx, d, "http://127.0.0.1:37191")
	if e != nil {
		t.Fatal(e)
	}
	defer agent.Close(context.Background())
	if e = registry.Bind(d, agent); e != nil {
		t.Fatal(e)
	}
	if e = p.ProbeControl(ctx, d); e != nil {
		t.Fatal(e)
	}
	_, e = p.Execute(ctx, d, contracts.NativeCommand{ProtocolVersion: contracts.NativeProtocolVersion, RequestID: "request", SessionID: d.SessionID, Sequence: "1", Operation: "terminate", Params: map[string]any{"app": "dev.vilox.demo"}})
	if e == nil {
		t.Fatal("missing mutation response became a completion")
	}
	status, e := p.SessionStatus(ctx, d)
	if e != nil || status.SessionID != d.SessionID {
		t.Fatal(status, e)
	}
	stopped, e := p.StopSession(ctx, d)
	if e != nil || stopped.State != "stopped" {
		t.Fatal(stopped, e)
	}
	next, e := p.OpenSession(ctx, d)
	if e != nil || next.Session.SessionID == d.SessionID {
		t.Fatal(next, e)
	}
	mu.Lock()
	n := calls
	mu.Unlock()
	if n != 1 {
		t.Fatal("native mutation was replayed", n)
	}
	raw, _ := os.ReadFile(commands)
	if strings.Contains(string(raw), "boot_id") || strings.Contains(string(raw), "forward") || strings.Contains(string(raw), "force-stop") {
		t.Fatal("session transport depended on phone restart/forward/shell input", string(raw))
	}
}
