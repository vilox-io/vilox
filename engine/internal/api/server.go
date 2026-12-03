package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"dev.vilox/engine/internal/appsdk"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/devicehostroute"
	"dev.vilox/engine/internal/devicestream"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/flowdecode"
	"dev.vilox/engine/internal/localipc"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/orchestrator"
	"dev.vilox/engine/internal/protocolsource"
	"dev.vilox/engine/internal/runtimecontrol"
	"dev.vilox/engine/internal/store"
)

type Server struct {
	DecodeStreams      *flowdecode.FlowStreamService
	SDK                *appsdk.Manager
	Media              *authority.Media
	Logs               *devicestream.Logs
	Store              *store.Store
	Authority          *authority.Authority
	Orchestrator       *orchestrator.Orchestrator
	Net                *netplane.Netplane
	HostRoutes         *devicehostroute.Manager
	Evidence           *evidence.Store
	Model              *model.Gateway
	Protocol           *protocolsource.Manager
	Socket             string
	OperatorSocket     string
	Runtime            *runtimecontrol.Lifecycle
	server             *http.Server
	mutation           sync.Mutex
	workspaceAdmission sync.Map
	archiveStreams     sync.Map
	archiveClosing     atomic.Bool
}

// Serve reports readiness only after the private socket and HTTP handler exist.
// A failed notification closes the listener instead of announcing a usable host.
func (s *Server) Serve(ctx context.Context, ready func() error) error {
	listener, e := localipc.Listen(s.Socket)
	if e != nil {
		return e
	}
	defer listener.Close()
	var operator net.Listener
	if s.OperatorSocket != "" {
		operator, e = localipc.Listen(s.OperatorSocket)
		if e != nil {
			return e
		}
		defer operator.Close()
	}
	serveCtx, stopServing := context.WithCancel(ctx)
	defer stopServing()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /rpc", s.rpc)
	mux.HandleFunc("GET /events", s.events)
	mux.HandleFunc("GET /report/archive", s.reportArchiveStream)
	s.server = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 1 << 16, BaseContext: func(net.Listener) context.Context { return serveCtx }, ConnContext: func(ctx context.Context, connection net.Conn) context.Context {
		return context.WithValue(ctx, transportKey{}, transportIdentity{Verified: localipc.SameUser(connection), Operator: operator != nil && connection.LocalAddr().String() == s.OperatorSocket})
	}}
	if ready != nil {
		if e = ready(); e != nil {
			return e
		}
	}
	shutdown := make(chan error, 1)
	go func() {
		<-serveCtx.Done()
		stop, cancel := context.WithTimeout(context.Background(), orchestrator.ShutdownTimeout)
		defer cancel()
		shutdown <- s.shutdown(stop)
	}()
	listeners := []net.Listener{listener}
	if operator != nil {
		listeners = append(listeners, operator)
	}
	served := make(chan error, len(listeners))
	for _, owned := range listeners {
		go func() { served <- s.server.Serve(owned) }()
	}
	var result error
	for range listeners {
		err := <-served
		if !errors.Is(err, http.ErrServerClosed) {
			result = errors.Join(result, err)
		}
		// Failure on either endpoint closes admission and drains both. Wait
		// for every Serve call before the daemon releases its dependencies.
		stopServing()
	}
	return errors.Join(result, <-shutdown)
}

func (s *Server) shutdown(ctx context.Context) error {
	s.cancelArchiveStreams()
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
	var routeErr error
	if s.HostRoutes != nil {
		routeErr = s.HostRoutes.CloseOwned(ctx)
	}
	return errors.Join(runErr, httpErr, routeErr)
}
