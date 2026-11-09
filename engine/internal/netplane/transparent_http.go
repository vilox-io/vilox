package netplane

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"

	"golang.org/x/net/http2"
)

// Peek only while the bytes can still be the HTTP/2 client preface. Ordinary
// HTTP/1 requests need not fill 24 bytes, and neither protocol loses read-ahead.
func tunnelHTTP2PriorKnowledge(reader *bufio.Reader) (bool, error) {
	for length := 1; length <= len(http2.ClientPreface); length++ {
		prefix, err := reader.Peek(length)
		if err != nil {
			return false, err
		}
		if string(prefix) != http2.ClientPreface[:length] {
			return false, nil
		}
	}
	return true, nil
}

// Both explicit and transparent CONNECT use the same protocol/drain owner.
func (n *Netplane) serveTunnelHTTP(c *boundConn, ctx context.Context, conn net.Conn, handler http.Handler, useH2 bool) (result tunnelHTTPRetirement) {
	retiring := newRetiringTunnelHTTPConn(ctx, conn)
	conn = retiring
	var protocolErr error
	defer func() {
		_ = retiring.Close()
		result = retiring.retirement()
		result.drainErr = errors.Join(protocolErr, result.drainErr)
	}()
	var admission sync.Mutex
	var handlers sync.WaitGroup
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
		handler.ServeHTTP(out, in.WithContext(context.WithValue(in.Context(), tunnelHTTPRetirementKey{}, retiring)))
	})
	defer func() {
		admission.Lock()
		sealed = true
		admission.Unlock()
		handlers.Wait()
	}()
	if useH2 {
		retiring.http2 = newHTTP2Retirement()
		locked := &writeConn{Conn: conn}
		base := &http.Server{ConnState: func(_ net.Conn, state http.ConnState) { c.connectionState(state) }}
		h2 := &http2.Server{MaxConcurrentStreams: 32, MaxReadFrameSize: 1 << 20, IdleTimeout: 60 * time.Second, CountError: retiring.http2.countError}
		if err := http2.ConfigureServer(base, h2); err != nil {
			protocolErr = errors.New("HTTP_TUNNEL_PROTOCOL_SETUP_FAILED")
			return
		}
		c.mu.Lock()
		if c.draining {
			c.mu.Unlock()
			protocolErr = errors.New("HTTP_TUNNEL_ADMISSION_CLOSED")
			return
		}
		c.h2Done = make(chan struct{})
		done := c.h2Done
		c.mu.Unlock()
		defer close(done)
		h2Handler := http.HandlerFunc(func(out http.ResponseWriter, in *http.Request) {
			// Handler entry proves ServeConn registered with this configured
			// server; publishing before registration can lose a concurrent stop.
			c.mu.Lock()
			c.h2 = base
			draining := c.draining
			c.mu.Unlock()
			if draining {
				c.goAway()
			}
			ownedHandler.ServeHTTP(out, in)
		})
		// Use the configured server. x/net's Go1.27 adapter copies BaseConfig
		// into a separate server, which would detach our shutdown owner.
		h2.ServeConn(locked, &http2.ServeConnOpts{Context: ctx, Handler: h2Handler})
		return
	}
	server := &http.Server{Handler: ownedHandler, ConnState: func(_ net.Conn, state http.ConnState) { c.connectionState(state) }, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 1 << 20}
	_ = server.Serve(&oneListener{conn: conn, done: make(chan struct{})})
	return
}
