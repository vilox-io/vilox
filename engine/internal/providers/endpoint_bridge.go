package providers

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
)

// ListenDeviceEndpoint exposes a device transport to one plugin invocation.
// A readiness check and subsequent RPCs may each open their own connection.
func ListenDeviceEndpoint(ctx context.Context, dial func(context.Context) (net.Conn, error)) (string, func(context.Context) error, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	lifetime, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	var acceptErr error
	context.AfterFunc(lifetime, func() { listener.Close() })
	go func() {
		defer close(done)
		var active sync.WaitGroup
		defer active.Wait()
		defer cancel()
		for {
			conn, err := listener.Accept()
			if err != nil {
				if !errors.Is(err, net.ErrClosed) {
					acceptErr = err
				}
				return
			}
			active.Add(1)
			go func() {
				defer active.Done()
				defer conn.Close()
				upstream, err := dial(lifetime)
				if err != nil {
					return
				}
				defer upstream.Close()
				stop := context.AfterFunc(lifetime, func() { conn.Close(); upstream.Close() })
				defer stop()
				relayEndpoint(conn, upstream)
			}()
		}
	}()
	release := func(cleanup context.Context) error {
		cancel()
		select {
		case <-done:
			return acceptErr
		case <-cleanup.Done():
			return cleanup.Err()
		}
	}
	return listener.Addr().String(), release, nil
}

func relayEndpoint(client, device net.Conn) {
	var copies sync.WaitGroup
	copyStream := func(dst, src net.Conn) {
		defer copies.Done()
		_, err := io.Copy(dst, src)
		if writer, ok := dst.(interface{ CloseWrite() error }); ok && err == nil && writer.CloseWrite() == nil {
			return
		}
		dst.Close()
		src.Close()
	}
	copies.Add(2)
	go copyStream(client, device)
	copyStream(device, client)
	copies.Wait()
}
