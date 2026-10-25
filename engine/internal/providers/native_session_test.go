package providers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func sessionTestDevice() contracts.Device {
	return contracts.Device{DeviceID: "device", Platform: "ios", PreparationID: "prepare", SessionID: "session"}
}
func sessionTestCommand(d contracts.Device) contracts.NativeCommand {
	return contracts.NativeCommand{ProtocolVersion: contracts.NativeProtocolVersion, RequestID: "request", SessionID: d.SessionID,
		Sequence: "1", Operation: "launch", Params: map[string]any{"app": "dev.vilox.demo"}}
}
func boundTestRegistry(t *testing.T, d contracts.Device, server *httptest.Server) (*AgentRegistry, *Agent) {
	t.Helper()
	agent, err := NewAgent(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = agent.Close(context.Background()) })
	registry := NewRegistry()
	if err = registry.Bind(d, agent); err != nil {
		t.Fatal(err)
	}
	return registry, agent
}

func TestNativeExecutionAcceptsOnlyMatchingCurrentCallReply(t *testing.T) {
	for _, mutation := range []string{"completed", "failed", "rejected", "interrupted", "request", "session", "empty", "invalid-status", "old-receipt", "unknown-field", "malformed"} {
		t.Run(mutation, func(t *testing.T) {
			d := sessionTestDevice()
			command := sessionTestCommand(d)
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != http.MethodPost || r.URL.Path != "/v2/execute" {
					t.Error("wrong native operation", r.Method, r.URL.Path)
				}
				var request contracts.NativeCommand
				if json.NewDecoder(r.Body).Decode(&request) != nil || request.RequestID != command.RequestID || request.SessionID != command.SessionID || request.Sequence != command.Sequence {
					t.Error("request identity changed", request)
				}
				reply := map[string]any{"requestId": command.RequestID, "sessionId": command.SessionID, "status": "completed"}
				switch mutation {
				case "failed", "rejected", "interrupted":
					reply["status"] = mutation
				case "request":
					reply["requestId"] = "other"
				case "session":
					reply["sessionId"] = "other"
				case "empty":
					reply["sessionId"] = ""
				case "invalid-status":
					reply["status"] = "pass"
				case "old-receipt":
					reply = map[string]any{"inputId": command.RequestID, "outcome": "native_settled_ok", "source": "device_journal"}
				case "unknown-field":
					reply["verdict"] = "pass"
				case "malformed":
					io.WriteString(w, `{"requestId":`)
					return
				}
				json.NewEncoder(w).Encode(reply)
			}))
			defer server.Close()
			registry, _ := boundTestRegistry(t, d, server)
			reply, err := registry.Execute(context.Background(), d, command)
			valid := mutation == "completed" || mutation == "failed" || mutation == "rejected" || mutation == "interrupted"
			if valid && (err != nil || reply.Status != mutation) || !valid && err == nil {
				t.Fatal("invalid call outcome boundary", reply, err)
			}
			if calls.Load() != 1 {
				t.Fatal("native command repeated", calls.Load())
			}
		})
	}
}

func TestSessionControlsUseExplicitSessionAndRejectForeignReplies(t *testing.T) {
	for _, operation := range []string{"session/status", "session/stop", "session/open"} {
		for _, mutation := range []string{"matching", "session", "invalid-state", "unknown-field"} {
			t.Run(operation+"/"+mutation, func(t *testing.T) {
				d := sessionTestDevice()
				var calls atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					if r.URL.Path != "/v2/"+operation {
						t.Error("control used another endpoint", r.URL.Path)
					}
					var request map[string]string
					if json.NewDecoder(r.Body).Decode(&request) != nil || len(request) != 1 || request["sessionId"] != d.SessionID {
						t.Error("wrong session control", request)
					}
					sessionID, state := d.SessionID, "idle"
					if operation == "session/stop" {
						state = "stopping"
					}
					if operation == "session/open" {
						sessionID = "replacement"
					}
					if mutation == "session" {
						sessionID = "foreign"
						if operation == "session/open" {
							sessionID = d.SessionID
						}
					}
					if mutation == "invalid-state" {
						state = "fenced"
					}
					reply := map[string]any{"sessionId": sessionID, "state": state}
					if operation == "session/open" {
						reply = map[string]any{"protocolVersion": contracts.NativeProtocolVersion, "deviceId": d.DeviceID, "platform": d.Platform, "session": reply, "capabilities": map[string]any{}}
					}
					if mutation == "unknown-field" {
						reply["journal"] = map[string]any{}
					}
					json.NewEncoder(w).Encode(reply)
				}))
				defer server.Close()
				registry, _ := boundTestRegistry(t, d, server)
				var err error
				switch operation {
				case "session/status":
					_, err = registry.SessionStatus(context.Background(), d)
				case "session/stop":
					_, err = registry.StopSession(context.Background(), d)
				case "session/open":
					_, err = registry.OpenSession(context.Background(), d)
				}
				if (err == nil) != (mutation == "matching") || calls.Load() != 1 {
					t.Fatal("invalid control reply accepted or retried", err, calls.Load())
				}
			})
		}
	}
}

// These tests observe actual TCP writes and closure. They do not infer a native
// SDK outcome from a connection failure or claim device acceptance.
type failedWriteConn struct {
	net.Conn
	partial bool
	writes  *atomic.Int32
}

func (c *failedWriteConn) Write(data []byte) (int, error) {
	c.writes.Add(1)
	if !c.partial {
		return 0, io.ErrClosedPipe
	}
	n, err := c.Conn.Write(data[:max(1, len(data)/2)])
	if err != nil {
		return n, err
	}
	return n, io.ErrClosedPipe
}
func TestNativeTransportDistinguishesNoBytesFromPartialRequestWrite(t *testing.T) {
	for _, partial := range []bool{false, true} {
		t.Run(map[bool]string{false: "not-written", true: "partial-write"}[partial], func(t *testing.T) {
			var writes, calls, dials atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
			defer server.Close()
			agent, err := NewAgentWithDialer(server.URL, func(ctx context.Context, network, address string) (net.Conn, error) {
				dials.Add(1)
				conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
				if err != nil {
					return nil, err
				}
				return &failedWriteConn{Conn: conn, partial: partial, writes: &writes}, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			defer agent.Close(context.Background())
			err = agent.Call(context.Background(), "execute", sessionTestCommand(sessionTestDevice()), &contracts.NativeExecutionReply{})
			var failure *TransportError
			if !errors.As(err, &failure) || failure.Written != partial {
				t.Fatal("request write evidence lost", err, failure)
			}
			if writes.Load() != 1 || dials.Load() != 1 || calls.Load() != 0 {
				t.Fatal("request repeated or incomplete request dispatched", writes.Load(), dials.Load(), calls.Load())
			}
		})
	}
}

func TestNativeMutationLosingReplyOnReusedHTTPConnectionIsNeverResent(t *testing.T) {
	var calls, connections atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/execute" {
			t.Error(r.URL.Path)
		}
		var request contracts.NativeCommand
		if json.NewDecoder(r.Body).Decode(&request) != nil {
			t.Error("incomplete mutation request")
		}
		if calls.Add(1) == 1 {
			json.NewEncoder(w).Encode(contracts.NativeExecutionReply{RequestID: request.RequestID, SessionID: request.SessionID, Status: "completed"})
			return
		}
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_ = conn.Close() // Request was read, response was lost.
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
	}
	server.Start()
	defer server.Close()
	d := sessionTestDevice()
	registry, _ := boundTestRegistry(t, d, server)
	first := sessionTestCommand(d)
	if _, err := registry.Execute(context.Background(), d, first); err != nil {
		t.Fatal(err)
	}
	second := first
	second.RequestID = "second"
	second.Sequence = "2"
	_, err := registry.Execute(context.Background(), d, second)
	var failure *TransportError
	if !errors.As(err, &failure) || !failure.Written {
		t.Fatal("lost response claimed no write", err)
	}
	if calls.Load() != 2 || connections.Load() != 1 {
		t.Fatal("mutation retried or healthy keepalive not reused", calls.Load(), connections.Load())
	}
}

func TestExecuteCancelledBeforeTransportHasNotWrittenAnyBytes(t *testing.T) {
	var dials atomic.Int32
	agent, err := NewAgentWithDialer("http://127.0.0.1:37191", func(context.Context, string, string) (net.Conn, error) { dials.Add(1); return nil, io.ErrClosedPipe })
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close(context.Background())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = agent.Call(ctx, "execute", sessionTestCommand(sessionTestDevice()), &contracts.NativeExecutionReply{})
	var failure *TransportError
	if !errors.As(err, &failure) || failure.Written || !errors.Is(err, context.Canceled) || dials.Load() != 0 {
		t.Fatal("pre-cancelled call lost exact no-write fact", err, dials.Load())
	}
}

func TestNewSessionNeverRebindsAnOldCaptureReferenceToNewNodes(t *testing.T) {
	d := sessionTestDevice()
	current := d.SessionID
	effects := 0
	var mu sync.Mutex
	paths := []string{}
	// The SDK fixture accepts only retained nodes in its own session. The test
	// exercises the production Registry and HTTP wire, not device acceptance.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/v2/session/stop":
			json.NewEncoder(w).Encode(contracts.NativeSessionStopResult{SessionID: current, State: "stopped"})
		case "/v2/session/open":
			current = "new-session"
			json.NewEncoder(w).Encode(contracts.NativeHello{ProtocolVersion: contracts.NativeProtocolVersion, DeviceID: d.DeviceID, Platform: d.Platform,
				Session: contracts.NativeExecutionStatus{SessionID: current, State: "idle"}, Capabilities: map[string]contracts.Capability{}})
		case "/v2/execute":
			var command contracts.NativeCommand
			if json.NewDecoder(r.Body).Decode(&command) != nil {
				t.Error("invalid native command")
			}
			reply := contracts.NativeExecutionReply{RequestID: command.RequestID, SessionID: command.SessionID, Status: "rejected", Code: "NATIVE_CAPTURE_SESSION_CHANGED"}
			if command.Observation.SessionID == current && command.SessionID == current {
				effects++
				reply.Status = "completed"
				reply.Code = ""
			}
			json.NewEncoder(w).Encode(reply)
		default:
			t.Error("unexpected history or capture request", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	registry, _ := boundTestRegistry(t, d, server)
	if _, err := registry.StopSession(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	hello, err := registry.OpenSession(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	oldSession := d.SessionID
	d.SessionID = hello.Session.SessionID
	command := contracts.NativeCommand{ProtocolVersion: contracts.NativeProtocolVersion, RequestID: "old-frame", SessionID: d.SessionID, Sequence: "1", Operation: "tap",
		Params:      map[string]any{"app": "dev.vilox.demo", "selector": map[string]any{"nodeId": "1:0"}},
		Observation: contracts.NativeCaptureRef{CaptureSeq: "1", SessionID: oldSession, AppContext: "dev.vilox.demo", Viewport: map[string]any{}}}
	reply, err := registry.Execute(context.Background(), d, command)
	if err != nil || reply.Status != "rejected" || reply.Code != "NATIVE_CAPTURE_SESSION_CHANGED" {
		t.Fatal("stale capture silently rebound", reply, err)
	}
	command.RequestID = "new-frame"
	command.Sequence = "2"
	command.Observation.SessionID = d.SessionID
	if reply, err = registry.Execute(context.Background(), d, command); err != nil || reply.Status != "completed" {
		t.Fatal("fresh session/capture rejected", reply, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if effects != 1 || len(paths) != 4 {
		t.Fatal("old node caused extra native effect or hidden lookup", effects, paths)
	}
}
