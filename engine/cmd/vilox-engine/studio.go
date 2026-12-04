package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/webui"
)

// studio owns only the loopback transport and assets. Domain operations still
// go through the same private API as the other product entry points.
type studio struct {
	URL      string
	assets   *os.Root
	listener net.Listener
	server   *http.Server
	close    sync.Once
	err      error
}

func openStudio(c config, screen http.HandlerFunc) (_ *studio, result error) {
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
	s.listener, err = net.Listen("tcp", c.webAddress)
	if err != nil {
		return nil, err
	}
	s.URL = "http://" + s.listener.Addr().String()
	handler, err := webui.Handler(client.New(client.OperatorSocket(c.socket), "web"), s.URL, "/__vilox", assets.FS(), screen)
	if err != nil {
		return nil, err
	}
	s.server = &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 1 << 16}
	return s, nil
}

func (s *studio) Serve(cancel context.CancelFunc) <-chan error {
	done := make(chan error, 1)
	go func() {
		err := s.server.Serve(s.listener)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		if err != nil {
			cancel()
		}
		done <- err
	}()
	return done
}

func (s *studio) Close() error {
	if s == nil {
		return nil
	}
	s.close.Do(func() {
		if s.server != nil {
			s.err = s.server.Close()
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
