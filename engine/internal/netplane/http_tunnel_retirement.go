package netplane

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"net"
	"sync"
	"time"
)

type tunnelHTTPRetirement struct {
	drainErr, actualCloseErr  error
	applicationReadBytes      int64
	applicationReadEOF        bool
	applicationReadErr        error
	protocolReadBytes         int64
	protocolReadEOF           bool
	applicationTailBytes      int64
	rawTailBytes              int64
	applicationHandoffBytes   int64
	applicationHandoffErr     error
	applicationDrainBytes     int64
	applicationDrainAttempted bool
	applicationDrainEOF       bool
	rawDrainAttempted         bool
	rawDrainEOF               bool
	drainFailureStage         string
	closeContextErr           error
	applicationTailSHA256     string
	rawTailSHA256             string
}

// These are retirement observations, not a claim that HTTP parsed the bytes.
// Keep the same facts on the source's gap and close events so a completed
// exchange cannot hide an unconfirmed connection tail.
func (r tunnelHTTPRetirement) facts() map[string]any {
	facts := map[string]any{
		"applicationReadBytes": r.applicationReadBytes, "applicationReadEOF": r.applicationReadEOF,
		"protocolReadBytes": r.protocolReadBytes, "protocolReadEOF": r.protocolReadEOF,
		"applicationTailBytes": r.applicationTailBytes, "rawTailBytes": r.rawTailBytes,
		"applicationHandoffBytes": r.applicationHandoffBytes,
		"applicationDrainBytes":   r.applicationDrainBytes, "applicationDrainAttempted": r.applicationDrainAttempted,
		"applicationDrainEOF": r.applicationDrainEOF, "rawDrainAttempted": r.rawDrainAttempted, "rawDrainEOF": r.rawDrainEOF,
	}
	for key, err := range map[string]error{
		"applicationReadError": r.applicationReadErr, "applicationHandoffError": r.applicationHandoffErr,
		"drainError": r.drainErr, "actualCloseError": r.actualCloseErr, "closeContextError": r.closeContextErr,
	} {
		if err != nil {
			facts[key] = err.Error()
		}
	}
	if r.drainFailureStage != "" {
		facts["drainFailureStage"] = r.drainFailureStage
	}
	if r.applicationTailSHA256 != "" {
		facts["applicationTailSHA256"] = r.applicationTailSHA256
	}
	if r.rawTailSHA256 != "" {
		facts["rawTailSHA256"] = r.rawTailSHA256
	}
	return facts
}

// TLS handshake records have already been consumed before this owner is
// created. Only a fully drained, actually closed stream with no decrypted
// application data proves an empty HTTP connection.
func (r tunnelHTTPRetirement) cleanEmpty() bool {
	return r.applicationReadBytes == 0 && r.applicationReadEOF && r.applicationReadErr == nil && r.drainErr == nil && r.actualCloseErr == nil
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
	applicationTail  hash.Hash
	once             sync.Once
	closeOnce        sync.Once
	stopCancellation func() bool
	cancelled        chan struct{}
}

func newRetiringTunnelHTTPConn(ctx context.Context, conn net.Conn) *retiringTunnelHTTPConn {
	physical := conn
	if secure := tunnelHTTPUnderlyingTLS(conn); secure != nil {
		physical = secure.NetConn()
	}
	c := &retiringTunnelHTTPConn{Conn: conn, ctx: ctx, physical: physical, cancelled: make(chan struct{}), applicationTail: sha256.New()}
	c.stopCancellation = context.AfterFunc(ctx, func() {
		defer close(c.cancelled)
		c.closeSocket()
	})
	return c
}

// A protocol probe may replay already decrypted application bytes. Keep TLS
// close_notify and the underlying TCP FIN in the same retirement owner.
func tunnelHTTPUnderlyingTLS(conn net.Conn) *tls.Conn {
	for {
		switch typed := conn.(type) {
		case *protocolReplayConn:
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
	c.result.applicationReadBytes += int64(n)
	if errors.Is(err, io.EOF) {
		c.result.applicationReadEOF = true
	}
	if c.closing {
		c.result.applicationTailBytes += int64(n)
		c.result.applicationHandoffBytes += int64(n)
		_, _ = c.applicationTail.Write(b[:n])
		c.result.applicationHandoffErr = err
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
	if err != nil && !errors.Is(err, io.EOF) {
		c.result.applicationReadErr = errors.Join(c.result.applicationReadErr, err)
	}
	c.result.protocolReadBytes += int64(n)
	c.result.protocolReadEOF = c.result.protocolReadEOF || errors.Is(err, io.EOF)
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
		case *protocolReplayConn:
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
		stage := "interrupt_protocol_read"
		err := c.Conn.SetReadDeadline(time.Now())
		c.readMu.Lock()
		defer c.readMu.Unlock()
		if err == nil {
			stage = "restore_read_deadline"
			err = c.Conn.SetReadDeadline(time.Time{})
		}
		if err == nil {
			if secure := tunnelHTTPUnderlyingTLS(c.Conn); secure != nil {
				stage = "tls_close_write"
				err = secure.CloseWrite()
			}
		}
		if err == nil {
			stage = "tcp_close_write"
			var writer interface{ CloseWrite() error }
			writer, err = tunnelHTTPWriteCloser(c.physical)
			if err == nil {
				err = writer.CloseWrite()
			}
		}
		var applicationTail, rawTail int64
		applicationEOF, rawEOF := false, false
		applicationAttempted, rawAttempted := false, false
		rawDigest := sha256.New()
		if err == nil {
			stage = "application_drain"
			applicationAttempted = true
			applicationTail, err = io.Copy(c.applicationTail, c.Conn)
			applicationEOF = err == nil
			if err == nil && c.physical != c.Conn {
				// TLS EOF proves close_notify, not TCP EOF. Keep reading the
				// original buffered carrier until its actual FIN as well.
				stage = "raw_drain"
				rawAttempted = true
				rawTail, err = io.Copy(rawDigest, c.physical)
				rawEOF = err == nil
			}
		}
		c.mu.Lock()
		if err != nil {
			c.result.drainFailureStage = stage
		}
		c.result.closeContextErr = c.ctx.Err()
		c.result.drainErr = errors.Join(c.result.drainErr, err, c.result.closeContextErr)
		c.result.applicationReadBytes += applicationTail
		c.result.applicationReadEOF = c.result.applicationReadEOF || applicationEOF
		c.result.applicationTailBytes += applicationTail
		c.result.rawTailBytes += rawTail
		c.result.applicationDrainBytes = applicationTail
		c.result.applicationDrainAttempted = applicationAttempted
		c.result.applicationDrainEOF = applicationEOF
		c.result.rawDrainAttempted = rawAttempted
		c.result.rawDrainEOF = rawEOF
		if c.result.applicationTailBytes != 0 {
			c.result.applicationTailSHA256 = hex.EncodeToString(c.applicationTail.Sum(nil))
		}
		if rawTail != 0 {
			c.result.rawTailSHA256 = hex.EncodeToString(rawDigest.Sum(nil))
		}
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
