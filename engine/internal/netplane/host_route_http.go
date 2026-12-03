package netplane

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"sync"
	"time"

	"golang.org/x/net/http2"
)

// CONNECT, HTTP/2 and H2C share one protocol owner.
func (n *Netplane) serveTunnelHTTP(c *boundConn, ctx context.Context, conn net.Conn, handler http.Handler, useH2 bool) {
	var admission sync.Mutex
	var handlers sync.WaitGroup
	var protocolHandlers sync.WaitGroup
	sealed := false
	ownedHandler := http.HandlerFunc(func(out http.ResponseWriter, in *http.Request) {
		admission.Lock()
		if sealed {
			admission.Unlock()
			return
		}
		handlers.Add(1)
		admission.Unlock()
		defer handlers.Done()
		handler.ServeHTTP(out, in)
	})
	serveH2 := func(h2conn net.Conn, upgrade *http.Request, settings []byte) {
		locked := &writeConn{Conn: h2conn}
		base := &http.Server{ConnState: func(_ net.Conn, state http.ConnState) { c.connectionState(state) }}
		h2 := &http2.Server{MaxConcurrentStreams: 32, MaxReadFrameSize: 1 << 20, IdleTimeout: 60 * time.Second}
		if _, direct := ctx.Value(proxyHTTP2IngressKey{}).(*proxyHTTP2Ingress); direct {
			base.MaxHeaderBytes, base.ReadHeaderTimeout = http.DefaultMaxHeaderBytes, 10*time.Second
			h2.MaxDecoderHeaderTableSize = 4096
		}
		if err := http2.ConfigureServer(base, h2); err != nil {
			return
		}
		c.mu.Lock()
		if c.draining {
			c.mu.Unlock()
			return
		}
		c.h2Done = make(chan struct{})
		done := c.h2Done
		c.mu.Unlock()
		defer close(done)
		h2Handler := http.HandlerFunc(func(out http.ResponseWriter, in *http.Request) {
			c.mu.Lock()
			c.h2 = base
			draining := c.draining
			c.mu.Unlock()
			if draining {
				c.goAway()
			}
			in = in.WithContext(context.WithValue(in.Context(), tunnelHTTP2Key{}, true))
			ownedHandler.ServeHTTP(out, in)
		})
		h2.ServeConn(locked, &http2.ServeConnOpts{Context: ctx, Handler: h2Handler, UpgradeRequest: upgrade, Settings: settings})
		admission.Lock()
		sealed = true
		admission.Unlock()
		handlers.Wait()
	}
	if useH2 {
		serveH2(conn, nil, nil)
		return
	}
	http1Handler := http.HandlerFunc(func(out http.ResponseWriter, in *http.Request) {
		admission.Lock()
		if sealed {
			admission.Unlock()
			return
		}
		protocolHandlers.Add(1)
		admission.Unlock()
		defer protocolHandlers.Done()
		if isTunnelH2CUpgrade(in) && tunnelTLSUnderlying(conn) == nil {
			if err := n.serveH2CUpgrade(c, out, in, serveH2); err != nil {
				out.Header().Set("Connection", "close")
				http.Error(out, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
			}
			return
		}
		ownedHandler.ServeHTTP(out, in)
	})
	server := &http.Server{Handler: http1Handler, ConnState: func(_ net.Conn, state http.ConnState) {
		c.connectionState(state)
	}, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 1 << 20}
	_ = server.Serve(&oneListener{conn: conn, done: make(chan struct{})})
	admission.Lock()
	sealed = true
	admission.Unlock()
	protocolHandlers.Wait()
	handlers.Wait()
}

func tunnelTLSUnderlying(conn net.Conn) *tls.Conn {
	for {
		switch typed := conn.(type) {
		case *boundConn:
			conn = typed.Conn
		case *bufferedConn:
			conn = typed.Conn
		case *tls.Conn:
			return typed
		default:
			return nil
		}
	}
}
