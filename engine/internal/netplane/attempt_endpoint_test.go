package netplane

import (
	"bufio"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/proxyroute"
	"dev.vilox/engine/internal/store"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"
)

func TestAttemptEndpointChecksDevicePortsBeforePlanningOrDispatch(t *testing.T) {
	for _, unavailable := range []bool{false, true} {
		t.Run(fmt.Sprint(unavailable), func(t *testing.T) {
			n := setupNet(t)
			p := &recoveryReverseProbe{occupied: map[int]bool{}}
			// Host ports in this range remain usable, but the phone owns them.
			for port := 49152; port < 62000; port++ {
				p.occupied[port] = true
			}
			if unavailable {
				p.inventoryError = errors.New("device inventory unavailable")
			}
			n.Routes = proxyroute.New(n.DB, map[string]proxyroute.Adapter{"android": p}, "studio", n.ClaimProxyRoute, n.VerifyProxyListener)
			ctx := context.Background()
			s, err := n.Open(ctx, Session{WorkspaceID: "w", DeviceID: "phone", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{}})
			if err != nil {
				t.Fatal(err)
			}
			d := contracts.Device{DeviceID: "phone", Platform: "android", Kind: "physical", PlatformIdentityRef: "android:hardware", DebugTarget: "selected"}
			if _, err := n.PrepareProxyRoute(ctx, "w", s.SessionID, d, contracts.ProxyRouteRequest{Kind: "reverse", DevicePort: 18899}); err != nil {
				t.Fatal(err)
			}
			if _, err := n.Borrow(ctx, "w", s.SessionID, d.DeviceID, "run"); err != nil {
				t.Fatal(err)
			}
			b, err := n.ActivateRun(ctx, "w", d.DeviceID, "run", s.SessionID, "attempt", endpointTestClient(), "", nil)
			endpoints, readErr := n.RunEndpoints(ctx, "w", "run", d.DeviceID)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if unavailable {
				if !errors.Is(err, p.inventoryError) || len(endpoints) != 0 || p.open.Load() != 1 {
					t.Fatal("unreadable phone inventory dispatched a route", endpoints, p.open.Load(), err)
				}
				return
			}
			if err != nil || len(endpoints) != 1 || p.open.Load() != 2 {
				t.Fatal(endpoints, p.open.Load(), err)
			}
			e := endpoints[0]
			_, port, splitErr := net.SplitHostPort(e.ProxyAddress)
			number, parseErr := strconv.Atoi(port)
			if splitErr != nil || parseErr != nil || p.occupied[number] || e.HostAddress != e.ProxyAddress || e.EndpointID != b.EndpointID {
				t.Fatal("phone-owned port selected", e, splitErr, parseErr)
			}
			if _, err := n.CloseRun(ctx, "w", s.SessionID, d.DeviceID, "run"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func startEndpoint(t *testing.T, n *Netplane, s Session, run, attempt, body string) (contracts.Binding, contracts.NetworkProxyEndpoint) {
	t.Helper()
	b, err := n.ActivateRun(context.Background(), "w", s.DeviceID, run, s.SessionID, attempt, endpointTestClient(), "", []Rule{{ID: "case", Action: "mock", Status: 200, Body: body}})
	if err != nil {
		t.Fatal(err)
	}
	e, err := n.ProxyEndpoint(context.Background(), "w", s.SessionID, s.DeviceID, run, b.BindingID)
	if err != nil {
		t.Fatal(err)
	}
	return b, e
}

func TestAttemptEndpointRejectsOldSocketsAndKeepsSameAttemptRules(t *testing.T) {
	n := setupNet(t)
	s := openMock(t, n, "manual")
	ctx := context.Background()
	if _, err := n.Borrow(ctx, "w", s.SessionID, s.DeviceID, "run"); err != nil {
		t.Fatal(err)
	}
	first, old := startEndpoint(t, n, s, "run", "first", "old")
	sockets := []net.Conn{}
	for _, prefix := range []string{"", "POST http://example.invalid/x HTTP/1.1\r\nHost: example.invalid\r\nContent-Length: 8\r\n\r\na", "GET http://example.invalid/x HTTP/1.1\r\n"} {
		c, err := net.Dial("tcp", old.ProxyAddress)
		if err != nil {
			t.Fatal(err)
		}
		sockets = append(sockets, c)
		t.Cleanup(func() { c.Close() })
		if prefix != "" {
			io.WriteString(c, prefix)
		}
	}
	if err := n.CloseAttempt(ctx, "w", s.SessionID, s.DeviceID, "run", "first"); err != nil {
		t.Fatal(err)
	}
	second, next := startEndpoint(t, n, s, "run", "second", "second")
	if old.ProxyAddress == next.ProxyAddress || first.EndpointID == second.EndpointID {
		t.Fatal("attempt endpoint reused", old, next)
	}
	for _, c := range sockets {
		c.SetDeadline(time.Now().Add(time.Second))
		io.WriteString(c, "GET http://example.invalid/x HTTP/1.1\r\nHost: example.invalid\r\n\r\n")
		if _, err := bufio.NewReader(c).ReadByte(); err == nil {
			t.Fatal("old socket admitted")
		}
	}
	if c, err := net.DialTimeout("tcp", old.ProxyAddress, 100*time.Millisecond); err == nil {
		c.Close()
		t.Fatal("retired endpoint accepted a fresh connection")
	}
	rebound, err := n.ActivateRun(ctx, "w", s.DeviceID, "run", s.SessionID, "second", endpointTestClient(), "", []Rule{{ID: "scope", Action: "mock", Status: 200, Body: "scope"}})
	if err != nil {
		t.Fatal(err)
	}
	after, err := n.ProxyEndpoint(ctx, "w", s.SessionID, s.DeviceID, "run", rebound.BindingID)
	if err != nil || after.ProxyAddress != next.ProxyAddress || after.EndpointID != next.EndpointID {
		t.Fatal(after, err)
	}
	c, err := net.Dial("tcp", next.ProxyAddress)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(time.Second))
	io.WriteString(c, "GET http://example.invalid/x HTTP/1.1\r\nHost: example.invalid\r\n\r\n")
	if got := readResponse(t, bufio.NewReader(c)); got != "scope" {
		t.Fatal(got)
	}
	flows, err := n.BindingFlows(ctx, "w", second.BindingID)
	if err != nil || len(flows) != 0 {
		t.Fatal("old traffic entered next binding", flows, err)
	}
	if err := n.CloseAttempt(ctx, "w", s.SessionID, s.DeviceID, "run", "second"); err != nil {
		t.Fatal(err)
	}
	n.mu.Lock()
	if len(n.listeners[s.SessionID].endpoints) != 0 || len(n.listeners[s.SessionID].pending) != 0 || len(n.listeners[s.SessionID].conns) != 0 {
		t.Fatal("retired runtime retained")
	}
	n.mu.Unlock()
}

type acceptBarrier struct {
	conn             net.Conn
	entered, release chan struct{}
	once             sync.Once
}

func (b *acceptBarrier) Accept() (net.Conn, error) {
	first := false
	b.once.Do(func() { first = true; close(b.entered) })
	if !first {
		return nil, net.ErrClosed
	}
	<-b.release
	return b.conn, nil
}
func (b *acceptBarrier) Close() error   { return nil }
func (b *acceptBarrier) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1} }

type loopbackConn struct{ net.Conn }

func (loopbackConn) RemoteAddr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1} }

func TestAttemptEndpointAcceptBarrierCannotRetagOldConnection(t *testing.T) {
	n := setupNet(t)
	s := openMock(t, n, "manual")
	ctx := context.Background()
	if _, err := n.Borrow(ctx, "w", s.SessionID, s.DeviceID, "run"); err != nil {
		t.Fatal(err)
	}
	_, _ = startEndpoint(t, n, s, "run", "first", "first")
	n.mu.Lock()
	l := n.listeners[s.SessionID]
	e := l.endpoints["first"]
	n.mu.Unlock()
	left, right := net.Pipe()
	defer left.Close()
	defer right.Close()
	gate := &acceptBarrier{conn: loopbackConn{left}, entered: make(chan struct{}), release: make(chan struct{})}
	result := make(chan error, 1)
	go func() {
		c, err := (&boundListener{Listener: gate, n: n, l: l, endpoint: e}).Accept()
		if c != nil {
			c.Close()
		}
		result <- err
	}()
	<-gate.entered
	if err := n.CloseAttempt(ctx, "w", s.SessionID, s.DeviceID, "run", "first"); err != nil {
		t.Fatal(err)
	}
	b, _ := startEndpoint(t, n, s, "run", "second", "second")
	close(gate.release)
	if err := <-result; !errors.Is(err, net.ErrClosed) {
		t.Fatal("old Accept entered a replacement owner", err)
	}
	n.mu.Lock()
	current := l.current
	n.mu.Unlock()
	if current.Info.BindingID != b.BindingID || current.Active.Load() != 0 {
		t.Fatal("wrong binding accepted old socket")
	}
}

func storeRetirementFacts(t *testing.T, n *Netplane, run, device, attempt, inputID string) {
	t.Helper()
	ctx := context.Background()
	for _, pair := range [][2]string{{"worker", "worker_process"}, {"operations", "attempt_operations"}} {
		r := contracts.ResourceClosure{ResourceID: attempt + ":" + pair[0], Kind: pair[1], OwnerScope: "attempt", OwnerID: attempt, DeviceID: device, Critical: true, RequiredForVerdict: true, Status: "closed", ProofRef: "test-closed:" + attempt + ":" + pair[0]}
		if err := n.DB.Put(ctx, "closure", r.ResourceID, "w", r); err != nil {
			t.Fatal(err)
		}
	}
	if inputID != "" {
		input := contracts.NativeInput{InputID: inputID, OwnerID: run, DeviceID: device, Epoch: "1", SessionID: "session", PayloadHash: "hash", HoldID: "1", CertaintyMode: "native_rpc", Execution: contracts.NativeExecutionReply{RequestID: inputID, SessionID: "session", Status: "completed"}, Operation: "terminate", Payload: map[string]any{"app": "app"}, StudioState: "dispatching", Settlement: "settled_ok", CreatedAt: store.Now(), Receipt: contracts.Receipt{InputID: inputID, PayloadHash: "hash", Epoch: "1", SessionID: "session", Outcome: "native_settled_ok", Source: "test-receipt", At: store.Now()}}
		for _, row := range []store.Doc{{Kind: "device", ID: device, Value: contracts.Device{DeviceID: device, HoldID: "1", SessionID: "session"}}, {Kind: "hold", ID: "1", Workspace: "w", Value: contracts.Hold{HoldID: "1", DeviceID: device, WorkspaceID: "w", OwnerKind: "run", OwnerID: run, SessionID: "session", State: "active"}}} {
			if err := n.DB.Put(ctx, row.Kind, row.ID, row.Workspace, row.Value); err != nil {
				t.Fatal(err)
			}
		}
		if err := n.DB.Put(ctx, "input", inputID, "w", input); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAttemptEndpoint300CasesReleaseRuntimeAndRecycleOnlyAfterRunRetirement(t *testing.T) {
	n := setupNet(t)
	ctx := context.Background()
	const count = 300
	sessions := make([]Session, 3)
	for i := range sessions {
		s, err := n.Open(ctx, Session{WorkspaceID: "w", DeviceID: fmt.Sprintf("scale-%d", i), Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
		if err != nil {
			t.Fatal(err)
		}
		prepareTestRoute(t, n, s)
		if _, err := n.Borrow(ctx, "w", s.SessionID, s.DeviceID, "scale"); err != nil {
			t.Fatal(err)
		}
		sessions[i] = s
	}
	firstAddress := ""
	for base := 0; base < count; base += len(sessions) {
		batch := make([]*attemptEndpoint, len(sessions))
		for i, s := range sessions {
			attempt := fmt.Sprintf("case-%03d", base+i)
			b, e := startEndpoint(t, n, s, "scale", attempt, "body")
			if base+i == 0 {
				firstAddress = e.ProxyAddress
			}
			n.mu.Lock()
			batch[i] = n.listeners[s.SessionID].endpoints[attempt]
			n.mu.Unlock()
			if b.EndpointID != e.EndpointID {
				t.Fatal("runtime endpoint owner changed")
			}
			client := proxyClient(t, Session{Address: e.ProxyAddress})
			response, err := client.Get("http://example.invalid/x")
			if err != nil {
				t.Fatal(err)
			}
			io.Copy(io.Discard, response.Body)
			response.Body.Close()
			client.CloseIdleConnections()
		}
		n.mu.Lock()
		active := 0
		for _, l := range n.listeners {
			active += len(l.endpoints)
		}
		n.mu.Unlock()
		if active != len(sessions) {
			t.Fatal("active endpoints do not match device concurrency", active)
		}
		for i, s := range sessions {
			attempt := fmt.Sprintf("case-%03d", base+i)
			if err := n.CloseAttempt(ctx, "w", s.SessionID, s.DeviceID, "scale", attempt); err != nil {
				t.Fatal(err)
			}
			if _, err := batch[i].net.Accept(); !errors.Is(err, net.ErrClosed) {
				t.Fatal("listener descriptor survived closure", err)
			}
			n.mu.Lock()
			l := n.listeners[s.SessionID]
			remaining := len(l.endpoints) + len(l.pending) + len(l.conns)
			retired := batch[i].current == nil
			n.mu.Unlock()
			if remaining != 0 || !retired {
				t.Fatal("runtime objects retained", base+i, remaining)
			}
			storeRetirementFacts(t, n, "scale", s.DeviceID, attempt, "")
		}
		n.captureMemory.mu.Lock()
		retained := n.captureMemory.used
		n.captureMemory.mu.Unlock()
		if retained != 0 {
			t.Fatal("capture buffers retained", retained)
		}
	}
	rows, err := n.DB.List(ctx, "network_endpoint", "w")
	if err != nil || len(rows) != count {
		t.Fatal("historical receipt count", len(rows), err)
	}
	for i, s := range sessions {
		id := fmt.Sprintf("retire-%d", i)
		storeRetirementFacts(t, n, "scale", s.DeviceID, fmt.Sprintf("case-%03d", i), id)
		if _, err := n.ClaimRetirementInput(ctx, "w", "scale", s.DeviceID, id); err != nil {
			t.Fatal(err)
		}
		if err := n.ReclaimRunEndpoints(ctx, "w", "scale", s.DeviceID, id); err != nil {
			t.Fatal(err)
		}
		if _, err := n.Resume(ctx, "w", capturedSession(t, n, s.SessionID)); err != nil {
			t.Fatal(err)
		}
	}
	reserved, err := n.endpointReservations(ctx, "next-run")
	if err != nil || len(reserved) != 0 {
		t.Fatal("run reservations not recycled", reserved, err)
	}
	s := sessions[0]
	if _, err := n.Borrow(ctx, "w", s.SessionID, s.DeviceID, "next-run"); err != nil {
		t.Fatal(err)
	}
	_, next := startEndpoint(t, n, s, "next-run", "next", "next")
	if next.ProxyAddress != firstAddress {
		t.Fatal("deterministic allocator failed to reuse a proven retired address", next.ProxyAddress, firstAddress)
	}
}
