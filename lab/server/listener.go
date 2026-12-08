package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"sync"
	"syscall"
)

type listenPlan struct {
	hosts []string
	port  string
}

func parseListenAddresses(addresses []string) (listenPlan, error) {
	plan := listenPlan{}
	seen := map[string]bool{}
	for _, address := range addresses {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return plan, err
		}
		number, err := net.LookupPort("tcp", port)
		if err != nil {
			return plan, err
		}
		if ip := net.ParseIP(host); ip != nil {
			host = ip.String()
		}
		port = strconv.Itoa(number)
		if seen[host] || plan.port != "" && plan.port != port {
			return plan, errors.New("listeners require unique hosts and one canonical port per protocol")
		}
		seen[host], plan.port = true, port
		plan.hosts = append(plan.hosts, host)
	}
	if len(plan.hosts) == 0 {
		return plan, errors.New("at least one listener is required")
	}
	return plan, nil
}

func listenerInterface(ip net.IP) (int, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return 0, err
	}
	var matches []net.Interface
	for _, candidate := range interfaces {
		addresses, err := candidate.Addrs()
		if err != nil {
			return 0, err
		}
		for _, address := range addresses {
			current, _, err := net.ParseCIDR(address.String())
			if err == nil && current.Equal(ip) {
				matches = append(matches, candidate)
				break
			}
		}
	}
	if len(matches) > 1 {
		return 0, errors.New("LAB_LISTENER_INTERFACE_AMBIGUOUS")
	}
	if len(matches) == 0 || matches[0].Index <= 0 || matches[0].Flags&net.FlagUp == 0 {
		return 0, errors.New("LAB_LISTENER_INTERFACE_UNAVAILABLE")
	}
	return matches[0].Index, nil
}

func (p listenPlan) open(ctx context.Context) (listeners []*ownedListener, port string, err error) {
	defer func() {
		if err != nil {
			err = errors.Join(err, closeListeners(listeners))
		}
	}()
	port = p.port
	for _, host := range p.hosts {
		config := net.ListenConfig{Control: func(network, address string, socket syscall.RawConn) error {
			// Go has resolved hostname/wildcard semantics before Control. Scope
			// only the concrete local IP of this actual socket.
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			if host == "" {
				return nil
			}
			actual, err := netip.ParseAddr(host)
			if err != nil {
				return err
			}
			ip := net.IP(actual.AsSlice())
			if ip.IsUnspecified() || ip.IsLoopback() {
				return nil
			}
			index, err := listenerInterface(ip)
			if err != nil {
				return fmt.Errorf("listener %s: %w", address, err)
			}
			return bindListenerInterface(network, socket, index)
		}}
		var listener net.Listener
		listener, err = config.Listen(ctx, "tcp", net.JoinHostPort(host, port))
		if err != nil {
			return listeners, port, err
		}
		listeners = append(listeners, &ownedListener{Listener: listener, connections: map[*ownedConnection]bool{}})
		_, port, _ = net.SplitHostPort(listener.Addr().String())
	}
	return listeners, port, nil
}

// WebSocket and h2c Upgrade leave net/http's connection registry. The listener
// retains their raw sockets until the protocol closes them or the group stops.
type ownedListener struct {
	net.Listener
	mu          sync.Mutex
	closed      bool
	connections map[*ownedConnection]bool
	closeOnce   sync.Once
	closeErr    error
}

type ownedConnection struct {
	net.Conn
	owner *ownedListener
	once  sync.Once
	err   error
}

func (l *ownedListener) Accept() (net.Conn, error) {
	connection, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil, errors.Join(net.ErrClosed, connection.Close())
	}
	owned := &ownedConnection{Conn: connection, owner: l}
	l.connections[owned] = true
	return owned, nil
}

func (c *ownedConnection) Close() error {
	c.once.Do(func() {
		c.err = c.Conn.Close()
		c.owner.mu.Lock()
		delete(c.owner.connections, c)
		c.owner.mu.Unlock()
	})
	return c.err
}

func (l *ownedListener) Close() error {
	l.closeOnce.Do(func() {
		l.mu.Lock()
		l.closed = true
		connections := make([]*ownedConnection, 0, len(l.connections))
		for connection := range l.connections {
			connections = append(connections, connection)
		}
		l.mu.Unlock()
		l.closeErr = closeError(l.Listener.Close())
		for _, connection := range connections {
			l.closeErr = errors.Join(l.closeErr, closeError(connection.Close()))
		}
	})
	return l.closeErr
}

func closeError(err error) error {
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

func closeListeners(listeners []*ownedListener) error {
	var err error
	for _, listener := range listeners {
		err = errors.Join(err, listener.Close())
	}
	return err
}

func serveListeners(ctx context.Context, lab *Lab, plain, secure []*ownedListener, certificate *tls.Certificate, untrusted []*ownedListener, untrustedCertificate *tls.Certificate, publish func() error) (err error) {
	results := make(chan error, len(plain)+len(secure)+len(untrusted))
	servers := make([]*http.Server, 0, cap(results))
	received := 0
	defer func() {
		for _, server := range servers {
			err = errors.Join(err, server.Close())
		}
		err = errors.Join(err, closeListeners(plain), closeListeners(secure), closeListeners(untrusted))
		for received < cap(results) {
			result := <-results
			received++
			if result != http.ErrServerClosed {
				err = errors.Join(err, result)
			}
		}
	}()
	for _, listener := range plain {
		server := newServer("", lab)
		servers = append(servers, server)
		go func() { results <- server.Serve(listener) }()
	}
	for _, listener := range secure {
		server := newServer("", lab)
		server.TLSConfig = &tls.Config{Certificates: []tls.Certificate{*certificate}}
		servers = append(servers, server)
		go func() { results <- server.ServeTLS(listener, "", "") }()
	}
	for _, listener := range untrusted {
		server := newServer("", lab)
		server.TLSConfig = &tls.Config{Certificates: []tls.Certificate{*untrustedCertificate}}
		servers = append(servers, server)
		go func() { results <- server.ServeTLS(listener, "", "") }()
	}
	if err = publish(); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return nil
	case err = <-results:
		received++
		return err
	}
}
