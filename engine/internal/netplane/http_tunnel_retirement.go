package netplane

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"sync"
	"time"
)

type tunnelHTTPRetirement struct {
	drainErr, actualCloseErr error
	applicationTailBytes     int64
	rawTailBytes             int64
}

// HTTP owns protocol reads until Close begins. Close then joins that reader,
// sends the protocol/TCP write-side terminators, and drains the peer before
// retiring the socket. A successful socket Close alone cannot prove a clean
// capture: unread application data and failed drains remain separate facts.
type retiringTunnelHTTPConn struct {
	net.Conn
	ctx              context.Context
	physical         net.Conn
	readMu           sync.Mutex
	mu               sync.Mutex
	closing          bool
	result           tunnelHTTPRetirement
	once             sync.Once
	closeOnce        sync.Once
	stopCancellation func() bool
	cancelled        chan struct{}
}

func newRetiringTunnelHTTPConn(ctx context.Context, conn net.Conn) *retiringTunnelHTTPConn {
	physical := conn
	if secure, ok := conn.(*tls.Conn); ok {
		physical = secure.NetConn()
	}
	c := &retiringTunnelHTTPConn{Conn: conn, ctx: ctx, physical: physical, cancelled: make(chan struct{})}
	c.stopCancellation = context.AfterFunc(ctx, func() {
		defer close(c.cancelled)
		c.closeSocket()
	})
	return c
}

func (c *retiringTunnelHTTPConn) Read(b []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	c.mu.Lock()
	closing := c.closing
	c.mu.Unlock()
	if closing {
		return 0, io.EOF
	}
	n, err := c.Conn.Read(b)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closing {
		c.result.applicationTailBytes += int64(n)
		// Close's temporary read deadline joins the protocol reader. That
		// reader must not resume HTTP parsing while the owner drains.
		if err != nil {
			var timeout net.Error
			if !errors.Is(err, io.EOF) && !(errors.As(err, &timeout) && timeout.Timeout()) {
				c.result.drainErr = errors.Join(c.result.drainErr, err)
			}
		}
		return 0, io.EOF
	}
	return n, err
}

func (c *retiringTunnelHTTPConn) closeSocket() {
	c.closeOnce.Do(func() {
		err := c.physical.Close()
		c.mu.Lock()
		c.result.actualCloseErr = err
		c.mu.Unlock()
	})
}

func tunnelHTTPWriteCloser(conn net.Conn) (interface{ CloseWrite() error }, error) {
	for {
		switch typed := conn.(type) {
		case *boundConn:
			conn = typed.Conn
		case *bufferedConn:
			conn = typed.Conn
		case *transparentSourceConn:
			conn = typed.Conn
		default:
			writer, ok := conn.(interface{ CloseWrite() error })
			if !ok {
				return nil, errors.New("HTTP_TUNNEL_HALF_CLOSE_UNSUPPORTED")
			}
			return writer, nil
		}
	}
}

func (c *retiringTunnelHTTPConn) Close() error {
	c.once.Do(func() {
		c.mu.Lock()
		c.closing = true
		c.mu.Unlock()
		// H2 can leave its frame reader inside Read when it closes its
		// connection. Interrupt and join that read before taking ownership;
		// this deadline is a handoff, not a peer-wait timeout.
		err := c.Conn.SetReadDeadline(time.Now())
		c.readMu.Lock()
		defer c.readMu.Unlock()
		if err == nil {
			err = c.Conn.SetReadDeadline(time.Time{})
		}
		if err == nil {
			if secure, ok := c.Conn.(*tls.Conn); ok {
				err = secure.CloseWrite()
			}
		}
		if err == nil {
			var writer interface{ CloseWrite() error }
			writer, err = tunnelHTTPWriteCloser(c.physical)
			if err == nil {
				err = writer.CloseWrite()
			}
		}
		var applicationTail, rawTail int64
		if err == nil {
			applicationTail, err = io.Copy(io.Discard, c.Conn)
			if err == nil && c.physical != c.Conn {
				// TLS EOF proves close_notify, not TCP EOF. Keep reading the
				// original buffered carrier until its actual FIN as well.
				rawTail, err = io.Copy(io.Discard, c.physical)
			}
		}
		c.mu.Lock()
		c.result.drainErr = errors.Join(c.result.drainErr, err, c.ctx.Err())
		c.result.applicationTailBytes += applicationTail
		c.result.rawTailBytes += rawTail
		if c.result.applicationTailBytes != 0 || c.result.rawTailBytes != 0 {
			c.result.drainErr = errors.Join(c.result.drainErr, errors.New("HTTP_TUNNEL_UNPARSED_TAIL"))
		}
		c.mu.Unlock()
		c.closeSocket()
		if !c.stopCancellation() {
			<-c.cancelled
		}
	})
	result := c.retirement()
	return errors.Join(result.drainErr, result.actualCloseErr)
}

func (c *retiringTunnelHTTPConn) retirement() tunnelHTTPRetirement {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.result
}
