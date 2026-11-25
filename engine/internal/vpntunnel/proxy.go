package vpntunnel

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sync"
)

const TunnelProtocolHeader = "Vilox-Tunnel-Protocol"
const TunnelConnectionHeader = "Vilox-Tunnel-Connection-Id"

// A cancel/negotiation failure and the relay may all retire the same carrier.
// Close is attempted once and its original result remains authoritative.
type carrierConn struct {
	net.Conn
	once     sync.Once
	closeErr error
}

func (c *carrierConn) Close() error {
	c.once.Do(func() { c.closeErr = c.Conn.Close() })
	return c.closeErr
}

func (c *carrierConn) CloseWrite() error { return closeTCPWrite(c.Conn) }

type carrierRetirementError struct{ err error }

func (e *carrierRetirementError) Error() string {
	return "VPN_CARRIER_RETIREMENT_UNKNOWN: " + e.err.Error()
}
func (e *carrierRetirementError) Unwrap() error { return e.err }

// This outcome is produced only after the carrier has closed without
// returning a stream to Tunnel. The App's inspected prefix never left it.
type truncatedCarrierResponse struct{ cause error }

func (e *truncatedCarrierResponse) Error() string { return e.cause.Error() }
func (e *truncatedCarrierResponse) Unwrap() error { return e.cause }

type bufferedStream struct {
	net.Conn
	reader io.Reader
}

func (c *bufferedStream) Read(raw []byte) (int, error) { return c.reader.Read(raw) }
func (c *bufferedStream) CloseWrite() error            { return closeTCPWrite(c.Conn) }

// ProxyConnector negotiates only the transparent carrier contract. An ordinary
// proxy without the exact protocol echo is rejected, never silently reused.
// Authority is always the original IP:port; observed Host/SNI stays in payload.
func ProxyConnector(proxy string, dial func(context.Context, string, string) (net.Conn, error)) func(context.Context, TCPDestination) (net.Conn, error) {
	return func(ctx context.Context, target TCPDestination) (_ net.Conn, err error) {
		if endpoint, err := netip.ParseAddrPort(proxy); err != nil || endpoint.Port() == 0 {
			return nil, errors.New("VPN_PROXY_LITERAL_ADDRESS_REQUIRED")
		}
		if destination, err := netip.ParseAddrPort(target.OriginalDestination); err != nil || destination.Port() == 0 || destination.Addr().Zone() != "" {
			return nil, errors.New("VPN_ORIGINAL_DESTINATION_INVALID")
		}
		if target.Protocol != "http" && target.Protocol != "tls" && target.Protocol != "opaque" && target.Protocol != "unclassified" {
			return nil, errors.New("VPN_TCP_PROTOCOL_UNSUPPORTED")
		}
		if !validNativeConnectionID(target.NativeConnectionID) {
			return nil, errors.New("VPN_NATIVE_CONNECTION_ID_REQUIRED")
		}
		rawConn, err := dial(ctx, "tcp", proxy)
		if err != nil {
			return nil, err
		}
		conn := &carrierConn{Conn: rawConn}
		responseTruncated := false
		cancelled := make(chan struct{})
		stop := context.AfterFunc(ctx, func() { conn.Close(); close(cancelled) })
		defer func() {
			if !stop() {
				<-cancelled
			}
			if ctx.Err() != nil {
				err = errors.Join(err, ctx.Err())
			}
			if err != nil {
				if closeErr := conn.Close(); closeErr != nil {
					err = errors.Join(err, &carrierRetirementError{closeErr})
				} else if responseTruncated && ctx.Err() == nil {
					err = &truncatedCarrierResponse{cause: err}
				}
			}
		}()
		request := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: target.OriginalDestination}, Host: target.OriginalDestination, Header: http.Header{TunnelProtocolHeader: {target.Protocol}, TunnelConnectionHeader: {target.NativeConnectionID}}}
		if err := request.Write(conn); err != nil {
			return nil, err
		}
		reader := bufio.NewReader(io.LimitReader(conn, http.DefaultMaxHeaderBytes+1))
		response, err := http.ReadResponse(reader, request)
		if err != nil {
			responseTruncated = errors.Is(err, io.ErrUnexpectedEOF)
			return nil, err
		}
		if response.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("VPN_PROXY_CONNECT_STATUS:%d", response.StatusCode)
		}
		values := response.Header.Values(TunnelProtocolHeader)
		if len(values) != 1 || values[0] != target.Protocol {
			return nil, errors.New("TRANSPARENT_PROXY_PROTOCOL_UNCONFIRMED")
		}
		identities := response.Header.Values(TunnelConnectionHeader)
		if len(identities) != 1 || identities[0] != target.NativeConnectionID {
			return nil, errors.New("TRANSPARENT_PROXY_CONNECTION_UNCONFIRMED")
		}
		buffered := make([]byte, reader.Buffered())
		if _, err := io.ReadFull(reader, buffered); err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return &bufferedStream{Conn: conn, reader: io.MultiReader(bytes.NewReader(buffered), conn)}, nil
	}
}
