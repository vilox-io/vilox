package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/agentloop"
	"github.com/vilox-io/vilox/engine/internal/authority"
	"github.com/vilox-io/vilox/engine/internal/deviceendpoint"
	"github.com/vilox-io/vilox/engine/internal/devicestream"
	"github.com/vilox-io/vilox/engine/internal/evidence"
	"github.com/vilox-io/vilox/engine/internal/localipc"
	"github.com/vilox-io/vilox/engine/internal/model"
	"github.com/vilox-io/vilox/engine/internal/netplane"
	"github.com/vilox-io/vilox/engine/internal/orchestrator"
	"github.com/vilox-io/vilox/engine/internal/protocolsource"
	"github.com/vilox-io/vilox/engine/internal/resources"
	"github.com/vilox-io/vilox/engine/internal/runtimecontrol"
	"github.com/vilox-io/vilox/engine/internal/store"
)

type Server struct {
	agentActivities agentloop.Activities
	Media           *authority.Media
	Logs            *devicestream.Logs
	Store           *store.Store
	Evidence        *evidence.Store
	Authority       *authority.Authority
	Orchestrator    *orchestrator.Orchestrator
	Net             *netplane.Netplane
	Model           *model.Gateway
	Protocol        *protocolsource.Manager
	Resources       *resources.Manager
	Endpoints       *deviceendpoint.Manager
	CatalogSources  *CatalogSources
	Socket          string
	OperatorSocket  string
	Runtime         *runtimecontrol.Lifecycle
	// Updater answers engine.updateStatus and takes the engine.update nudge.
	// Nil on an Engine with no update loop (a source checkout): the methods
	// then report idle rather than failing, because "nothing will ever
	// update" is the honest state of a development binary.
	Updater  EngineUpdater
	server   *http.Server
	mutation sync.Mutex
	// Inherited carries the listeners handed over by the daemon this one
	// replaces: Serve uses them instead of binding the socket paths, so the
	// paths never close between the two processes. Nil on a cold start.
	Inherited         *InheritedListeners
	notAccepting      atomic.Bool
	handoverMu        sync.Mutex
	handoverOpen      bool
	captureSessionsMu sync.Mutex
	captureSessions   map[string]string
	listenersMu       sync.Mutex
	listeners         []net.Listener
}

// EngineUpdater is the daemon update loop's surface to the API layer.
type EngineUpdater interface {
	// Status is the state machine's current answer.
	Status() contracts.UpdateStatus
	// Nudge asks the loop to evaluate now rather than at its next tick. The
	// answer is the state after the nudge is queued, never a promise that a
	// handover started — quiet and safety checks still decide.
	Nudge() contracts.UpdateStatus
}

// InheritedListeners are the sockets taken in handoff.Take, keyed to the
// paths they serve. A handover moves the pair atomically or not at all: one
// without the other is never served.
type InheritedListeners struct {
	Restricted *net.UnixListener
	Operator   *net.UnixListener
}

// HandOff stops accepting on every listener at once. The sockets themselves
// stay open — the new process holds its own copies and is already serving —
// so a connection that arrives from now on waits in the backlog for the new
// process rather than being refused. In-flight work drains through the
// ordinary shutdown path.
func (s *Server) HandOff() {
	s.notAccepting.Store(true)
	s.listenersMu.Lock()
	defer s.listenersMu.Unlock()
	for _, listener := range s.listeners {
		listener.Close()
	}
}

func (s *Server) HandedOff() bool { return s.notAccepting.Load() }

// FreezeAdmission refuses new process-owned device and execution state while
// one handover attempt proves its successor. Without this the quiet check is
// only a snapshot: a run admitted during the spawn would be cut by the drain
// it never consented to. Reads and unrelated settings stay admitted; runtime
// operations stay admitted so status and stop remain observable. A failed
// attempt must thaw admission exactly once.
func (s *Server) FreezeAdmission() {
	s.handoverMu.Lock()
	s.handoverOpen = true
	s.handoverMu.Unlock()
}

func (s *Server) ThawAdmission() {
	s.handoverMu.Lock()
	s.handoverOpen = false
	s.handoverMu.Unlock()
}

func (s *Server) AdmissionFrozen() bool {
	s.handoverMu.Lock()
	defer s.handoverMu.Unlock()
	return s.handoverOpen
}

// blocksHandover is the narrow set of methods whose success would create
// process-owned device or execution state that cannot migrate. Configuration
// writes do not block: they are durable state the successor reads too.
func blocksHandover(method string) bool {
	switch method {
	case "device.prepare", "device.act", "capture.ca", "app.install", "app.uninstall", "run.start", "run.rerun", "run.import", "task.start", "plugin.invoke":
		return true
	case "agent.create", "agent.message", "agent.demonstrate", "agent.step", "agent.approve":
		return true
	}
	return false
}

// Listener is the serving socket — restricted, or the operator one when
// operator is set. The handover orchestration uses it to hand out the
// listener's own file copy; callers never close what it returns.
func (s *Server) Listener(operator bool) net.Listener {
	s.listenersMu.Lock()
	defer s.listenersMu.Unlock()
	if operator {
		if len(s.listeners) > 1 {
			return s.listeners[1]
		}
		return nil
	}
	if len(s.listeners) > 0 {
		return s.listeners[0]
	}
	return nil
}

// closesWhenHandedOff makes each reply after HandOff close its connection:
// the client's next request dials anew and lands on the process serving the
// socket now. Without it a keep-alive connection would break unanswered when
// this process exits (magpie #3451). Event streams are the exception — the
// close header on an SSE response changes nothing the client can act on
// mid-stream, and the stream's own end is the drain's business.
func (s *Server) closesWhenHandedOff(handler http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.notAccepting.Load() && r.URL.Path != "/events" && r.URL.Path != "/v1/events" {
			w.Header().Set("Connection", "close")
		}
		handler.ServeHTTP(w, r)
	})
}

// Serve reports readiness only after the private socket and HTTP handler exist.
// A failed notification closes the listener instead of announcing a usable host.
//
// When Inherited listeners are present they are used verbatim: their paths
// are exactly the socket paths of this state directory because the handover
// keyed them so. A mismatch — a pointed-at state directory the handover never
// served — is a startup error, never a silent rebind that would leave two
// processes believing they own the service.
func (s *Server) Serve(ctx context.Context, ready func() error) (result error) {
	var listener, operator net.Listener
	var e error
	readySucceeded := false
	inherited := s.Inherited
	if inherited != nil {
		if inherited.Restricted == nil || inherited.Restricted.Addr().String() != s.Socket {
			return errors.New("RUNTIME_INHERITED_SOCKET_MISMATCH")
		}
		listener = inherited.Restricted
		if s.OperatorSocket != "" {
			if inherited.Operator == nil || inherited.Operator.Addr().String() != s.OperatorSocket {
				return errors.New("RUNTIME_INHERITED_SOCKET_MISMATCH")
			}
			operator = inherited.Operator
		}
	} else {
		listener, e = localipc.Listen(s.Socket)
		if e != nil {
			return e
		}
		if s.OperatorSocket != "" {
			operator, e = localipc.Listen(s.OperatorSocket)
			if e != nil {
				listener.Close()
				return e
			}
		}
	}
	listeners := []net.Listener{listener}
	if operator != nil {
		listeners = append(listeners, operator)
	}
	// net/http closes its listeners too. Pathname lifetime is explicit:
	// Go's UnixListener would remove the pathname on any close, even when an
	// inherited descriptor still serves it. The last serving generation owns
	// removal, and only once its readiness callback completed; a generation
	// that never acknowledged takeover must leave the predecessor's paths alone.
	for _, ln := range listeners {
		ln.(*net.UnixListener).SetUnlinkOnClose(false)
	}
	defer func() {
		removePaths := readySucceeded && !s.notAccepting.Load()
		for _, ln := range listeners {
			if removePaths {
				if err := os.Remove(ln.Addr().String()); err != nil && !errors.Is(err, os.ErrNotExist) {
					result = errors.Join(result, err)
				}
			}
			ln.Close()
		}
	}()
	serveCtx, stopServing := context.WithCancel(ctx)
	defer stopServing()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /rpc", s.rpc)
	mux.HandleFunc("GET /events", s.events)
	mux.HandleFunc("GET /v1/events", s.events)
	mux.HandleFunc("GET /v1/files", s.file)
	mux.HandleFunc("GET /v1/logs", s.deviceLogs)
	mux.HandleFunc("POST /v1/uploads", s.upload)
	s.server = &http.Server{Handler: s.closesWhenHandedOff(mux), ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 1 << 16, BaseContext: func(net.Listener) context.Context {
		return serveCtx
	}, ConnContext: func(ctx context.Context, connection net.Conn) context.Context {
		return context.WithValue(ctx, transportKey{}, transportIdentity{Verified: localipc.SameUser(connection), Operator: operator != nil && connection.LocalAddr().String() == s.OperatorSocket})
	}}
	shutdown := make(chan error, 1)
	go func() {
		<-serveCtx.Done()
		stop, cancel := context.WithTimeout(context.Background(), orchestrator.ShutdownTimeout)
		defer cancel()
		shutdown <- s.shutdown(stop)
	}()
	s.listenersMu.Lock()
	s.listeners = listeners
	s.listenersMu.Unlock()
	served := make(chan error, len(listeners))
	for _, owned := range listeners {
		go func() { served <- s.server.Serve(owned) }()
	}
	if result == nil && ready != nil {
		result = ready()
	}
	readySucceeded = result == nil
	if !readySucceeded {
		stopServing()
	}
	for range listeners {
		err := <-served
		if !errors.Is(err, http.ErrServerClosed) && !(s.notAccepting.Load() && errors.Is(err, net.ErrClosed)) {
			result = errors.Join(result, err)
		}
		// During handoff the parent closes both listeners. Wait for both Serve
		// calls to unregister before Shutdown closes its registered listeners.
		if !s.notAccepting.Load() {
			stopServing()
		}
	}
	stopServing()
	return errors.Join(result, <-shutdown)
}

func (s *Server) shutdown(ctx context.Context) error {
	if s.Orchestrator != nil {
		s.Orchestrator.StopAdmission()
	}
	httpDone := make(chan error, 1)
	go func() {
		err := s.server.Shutdown(ctx)
		if err != nil {
			// Shutdown does not close active connections when its budget expires.
			// Cut those transports, retain the error, and never claim normal drain.
			err = errors.Join(err, s.server.Close())
		}
		httpDone <- err
	}()
	var runErr error
	if s.Orchestrator != nil {
		runErr = s.Orchestrator.Close(ctx)
	}
	httpErr := <-httpDone
	return errors.Join(runErr, httpErr)
}
