package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/vilox-io/vilox/engine/internal/client"
	"github.com/vilox-io/vilox/engine/internal/orchestrator"
	"github.com/vilox-io/vilox/engine/internal/providers"
	"github.com/vilox-io/vilox/engine/internal/webui"
)

// studio owns only the loopback transport and assets. Domain operations still
// go through the same private API as the other product entry points.
type studio struct {
	URL       string
	assets    *os.Root
	listener  *net.TCPListener
	handedOff atomic.Bool
	server    *http.Server
	close     sync.Once
	err       error
}

func openStudio(c config, inherited *net.TCPListener, screen http.HandlerFunc,
	importHarmonySigning func(context.Context, string, string, providers.HarmonySigningConfig) error) (_ *studio, result error) {
	if c.webAddress == "" {
		return nil, nil
	}
	assets, err := os.OpenRoot(c.webAssets)
	if err != nil {
		return nil, err
	}
	s := &studio{assets: assets}
	defer func() {
		if result != nil {
			result = errors.Join(result, s.Close())
		}
	}()
	autoAddress := c.webAddress == "127.0.0.1:auto"
	address := c.webAddress
	if autoAddress {
		address = "127.0.0.1:0"
	}
	addr, err := net.ResolveTCPAddr("tcp", address)
	if err != nil {
		return nil, err
	}
	if inherited == nil {
		if autoAddress {
			for port := 5123; port <= 65535; port++ {
				addr.Port = port
				s.listener, err = net.ListenTCP("tcp", addr)
				if err == nil {
					break
				}
				if !errors.Is(err, syscall.EADDRINUSE) {
					return nil, err
				}
			}
			if s.listener == nil {
				return nil, errors.New("RUNTIME_WEB_LISTEN_UNAVAILABLE")
			}
		} else {
			s.listener, err = net.ListenTCP("tcp", addr)
			if err != nil {
				return nil, err
			}
		}
	} else {
		actual := inherited.Addr().(*net.TCPAddr)
		if !actual.IP.Equal(addr.IP) || (addr.Port != 0 && actual.Port != addr.Port) {
			return nil, errors.New("RUNTIME_INHERITED_WEB_ADDRESS_MISMATCH")
		}
		s.listener = inherited
	}
	s.URL = "http://" + s.listener.Addr().String()
	handler, err := webui.Handler(client.New(client.OperatorSocket(c.socket), "web"), s.URL, "/__vilox", assets.FS(), screen, importHarmonySigning)
	if err != nil {
		return nil, err
	}
	s.server = &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 1 << 16}
	return s, nil
}

func (s *studio) Serve(cancel context.CancelFunc) (<-chan error, error) {
	started := make(chan struct{})
	s.server.BaseContext = func(net.Listener) context.Context { close(started); return context.Background() }
	done := make(chan error, 1)
	go func() {
		err := s.server.Serve(s.listener)
		if errors.Is(err, http.ErrServerClosed) || s.handedOff.Load() && errors.Is(err, net.ErrClosed) {
			err = nil
		}
		if err != nil {
			cancel()
		}
		done <- err
	}()
	select {
	case <-started:
		return done, nil
	case err := <-done:
		return nil, err
	}
}

func (s *studio) HandOff() {
	if s == nil {
		return
	}
	s.handedOff.Store(true)
	s.server.SetKeepAlivesEnabled(false)
	s.listener.Close()
}

func (s *studio) Close() error {
	if s == nil {
		return nil
	}
	s.close.Do(func() {
		if s.server != nil {
			if s.handedOff.Load() {
				ctx, cancel := context.WithTimeout(context.Background(), orchestrator.ShutdownTimeout)
				s.err = s.server.Shutdown(ctx)
				cancel()
			}
			if err := s.server.Close(); !errors.Is(err, net.ErrClosed) {
				s.err = errors.Join(s.err, err)
			}
		}
		if s.listener != nil {
			if err := s.listener.Close(); !errors.Is(err, net.ErrClosed) {
				s.err = errors.Join(s.err, err)
			}
		}
		s.err = errors.Join(s.err, s.assets.Close())
	})
	return s.err
}
