package netplane

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"golang.org/x/net/http/httpguts"
)

// A successful upstream CONNECT has already selected its route. Every later
// protocol owner must take this exact channel; a second dial would bypass the
// App's proxy and its original CONNECT decision.
type transparentConnectChannel struct {
	mu          sync.Mutex
	conn        net.Conn
	destination string
	host        string
	owner       *connectLiveInputOwner
}

func (c *transparentConnectChannel) take() (net.Conn, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil {
		return nil, errors.New("TRANSPARENT_CONNECT_CHANNEL_ALREADY_TAKEN")
	}
	conn := c.conn
	c.conn = nil
	return conn, nil
}

// net/http's ordinary Transport treats CONNECT responses as HTTP bodies. This
// connection retains response read-ahead and transfers the actual tunnel bytes.
type transparentConnectConn struct {
	net.Conn
	reader io.Reader
}

func (c *transparentConnectConn) Read(data []byte) (int, error) { return c.reader.Read(data) }

func (c *transparentConnectConn) CloseWrite() error {
	conn := c.Conn
	for {
		if upstream, ok := conn.(*transparentUpstreamConn); ok {
			conn = upstream.Conn
			continue
		}
		writer, err := tunnelHTTPWriteCloser(conn)
		if err != nil {
			return err
		}
		return writer.CloseWrite()
	}
}

func (t *transparentIngress) roundTripHTTP(original, outgoing *http.Request) (response *http.Response, resultErr error) {
	proxyForm, _ := original.Context().Value(transparentProxyFormKey{}).(bool)
	if !proxyForm {
		return t.transport.RoundTrip(outgoing)
	}
	// These credentials belong to the original proxy, not to the origin. The
	// shared forwarding path removes hop headers; restore only this hop's
	// original authorization. Evidence's header filter still excludes it.
	outgoing.Header["Proxy-Authorization"] = original.Header.Values("Proxy-Authorization")
	if outgoing.Method != http.MethodConnect {
		return t.transport.RoundTrip(outgoing)
	}
	// Request.Write closes the trace-owned body once it is called. Keep the
	// same contract on failures before Write, and retain a Close error even
	// when a concurrent write/transport error is already being returned.
	if outgoing.Body != nil {
		defer func() {
			if closeErr := outgoing.Body.Close(); closeErr != nil {
				if !errors.Is(resultErr, closeErr) {
					resultErr = errors.Join(resultErr, closeErr)
				}
				if response != nil {
					resultErr = errors.Join(resultErr, response.Body.Close())
					response = nil
				}
			}
		}()
	}
	upstream, err := t.dial(outgoing.Context(), "tcp", outgoing.URL.Host)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(outgoing.Context(), func() { _ = upstream.Close() })
	defer stop()
	if err = upstream.SetDeadline(time.Now().Add(30 * time.Second)); err != nil {
		_ = upstream.Close()
		return nil, err
	}
	// Request.Write preserves CONNECT's authority-form, and supplies the same
	// real WroteHeader/WroteRequest trace receipts as the standard transport.
	if err = outgoing.Write(upstream); err != nil {
		_ = upstream.Close()
		return nil, err
	}
	reader := bufio.NewReader(upstream)
	response, err = http.ReadResponse(reader, outgoing)
	if err == nil {
		err = upstream.SetDeadline(time.Time{})
	}
	if err != nil {
		_ = upstream.Close()
		return nil, err
	}
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		// RFC 9110: a successful CONNECT has no HTTP message body. Its next
		// octet belongs to the tunnel even without a Content-Length header.
		response.ContentLength = 0
		response.Body = &transparentConnectConn{Conn: upstream, reader: reader}
	} else {
		response.Body = &transparentConnectConn{Conn: upstream, reader: response.Body}
	}
	return response, nil
}

// Return false only when this response is not a transparent proxy CONNECT.
func (record *flowCapture) serveTransparentConnect(w http.ResponseWriter) bool {
	t, ok := record.request.Context().Value(transparentRequestKey{}).(*transparentIngress)
	proxyForm, _ := record.request.Context().Value(transparentProxyFormKey{}).(bool)
	if !ok || !proxyForm {
		return false
	}
	// Proxy authentication belongs to this captured hop. The ordinary origin
	// response path strips hop headers, so retain its actual challenge here.
	if values := record.response.Header.Values("Proxy-Authenticate"); len(values) != 0 {
		w.Header()["Proxy-Authenticate"] = append([]string{}, values...)
	}
	if record.request.Method != http.MethodConnect || record.response.StatusCode < 200 || record.response.StatusCode >= 300 {
		return false
	}
	upstream, ok := record.response.Body.(net.Conn)
	if !ok {
		record.flow.Incomplete = true
		record.fail(w, 502, "transparent_connect_channel_missing", "Vilox CONNECT channel unavailable")
		return true
	}
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		record.flow.Incomplete = true
		record.fail(w, 502, "transparent_connect_hijack_unavailable", "Vilox CONNECT handoff unavailable")
		return true
	}
	down, buffered, err := tunnelHTTPHijack(record.request.Context(), hijacker)
	if err != nil {
		record.flow.Incomplete = true
		record.flow.Error = "transparent_connect_hijack_failed"
		return true
	}
	defer down.Close()
	t.c.upgraded.Store(true)
	if _, err = fmt.Fprintf(buffered, "%s %s\r\n", record.response.Proto, record.response.Status); err == nil {
		err = record.response.Header.Write(buffered)
	}
	if err == nil {
		_, err = buffered.WriteString("\r\n")
	}
	if err == nil {
		err = buffered.Flush()
	}
	if err != nil {
		record.flow.Incomplete = true
		record.flow.Error = "transparent_connect_handshake_delivery_failed"
		return true
	}
	record.connectHandshakeComplete = true
	record.responseBody = newCapture(http.NoBody, record.n.captureMemory, record.l.workspaceID)
	record.deliveredStatus = record.response.StatusCode
	record.deliveredHeaders = record.response.Header
	record.deliveredKnown = true
	retiring := record.request.Context().Value(tunnelHTTPRetirementKey{}).(*retiringTunnelHTTPConn)
	child := newTransparentIngress(t.n, t.l, t.c, "http", t.original)
	child.parentTunnelID = t.id
	child.nativeConnectionID = t.nativeConnectionID
	child.applicationEndpoint = t.applicationEndpoint
	protocol := &connectProtocolRetirement{Contract: connectProtocolContract, PhysicalSource: newOpaqueCapture(t).identity, ParentTunnelID: t.id, TunnelID: child.id, Layer: connectProtocolLayer, Authority: record.request.Host}
	input, finish, err := retiring.transferHTTPConnect(buffered.Reader, t, child, protocol, requestPublicationAdmission(record.request), record.deliveredStatus)
	if err != nil {
		_ = child.close()
		record.flow.Incomplete = true
		record.flow.Error = "transparent_connect_owner_transfer_failed"
		return true
	}
	child.connectChannel = &transparentConnectChannel{conn: upstream, destination: upstream.RemoteAddr().String(), host: record.request.URL.Hostname(), owner: retiring.connectLive}
	t.c.registerLiveInputOwner(child)
	t.signalWireChanged()
	child.transport.MaxConnsPerHost = 1
	source := net.Conn(&transparentSourceConn{Conn: input, owner: child})
	terminal := "transparent_connect_protocol_read_failed"
	defer func() {
		cancelled := child.ctx.Err() != nil
		if err != nil {
			_ = child.event("network.tunnel_protocol_failed", "unknown", err.Error())
		}
		child.retire(source, terminal, cancelled)
		child.mu.Lock()
		retirement := child.httpRetirement
		protocol.TLSHandshakeComplete, protocol.TLSRecordBoundaries = child.tlsHandshakeComplete, child.tlsRecordBoundaries
		protocol.TLSHandshakeRetired = terminal == "transparent_tls_handshake_failed" &&
			child.tlsHandshakeError != "" && !child.tlsHandshakeComplete &&
			retirement == nil && child.sourceCloseCompleted && child.upstreamCloseCompleted
		child.mu.Unlock()
		protocol.Protocol, protocol.Input = child.protocol, input.snapshot()
		protocol.DecodedRequests, protocol.Cancelled, protocol.Terminal = child.requests.Load(), cancelled, terminal
		if child.closeErr != nil {
			protocol.UpstreamCloseError = child.closeErr.Error()
		}
		if err != nil {
			protocol.ProtocolReadError = err.Error()
		}
		if retirement != nil {
			var marshalErr error
			protocol.HTTPRetirement, marshalErr = json.Marshal(retirement.facts())
			err = errors.Join(err, marshalErr)
		}
		if err != nil && protocol.ProtocolReadError == "" {
			protocol.ProtocolReadError = err.Error()
		}
		finish(tunnelHTTPConnectRetirement{protocol: protocol, terminal: terminal, protocolErr: err, nested: retirement})
		if terminal != "" || cancelled || child.closeErr != nil {
			record.flow.Incomplete = true
			record.flow.Error = "transparent_connect_tunnel_incomplete"
		}
	}()
	if err = source.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return true
	}
	reader := bufio.NewReader(source)
	first, err := reader.Peek(1)
	emptyInput := false
	if err != nil {
		// A client may close its write side immediately after CONNECT. Only
		// the original child reader can prove EOF before any tunnel byte and
		// before local close; the normal HTTP owner then joins its retirement.
		observed := input.snapshot()
		emptyInput = errors.Is(err, io.EOF) && observed.ReadEOFBeforeLocalClose && observed.ReadBytes == 0 && observed.ReadError == ""
		if !emptyInput {
			return true
		}
	}
	if err = source.SetReadDeadline(time.Time{}); err != nil {
		return true
	}
	if !emptyInput {
		if first[0] == 0x16 {
			child.protocol = "tls"
		} else if !httpguts.ValidHeaderFieldName(string(first)) {
			child.protocol = "opaque"
		}
	}
	if err = child.event("network.tunnel_opened", "open", ""); err != nil {
		terminal = "transparent_connect_publication_failed"
		return true
	}
	bufferedSource := &bufferedConn{Conn: source, reader: reader}
	if emptyInput {
		terminal = child.serveHTTPInput(bufferedSource, false)
	} else if child.protocol == "opaque" {
		terminal = child.relayOpaque(bufferedSource, transportLayerTCP, nil)
	} else {
		var protocolSource net.Conn = bufferedSource
		if child.protocol == "tls" {
			protocolSource = newTLSRecordBoundaryConn(bufferedSource, child.id)
			child.mu.Lock()
			child.tlsRecordBoundaries = true
			child.mu.Unlock()
		}
		terminal = child.serveHTTP(protocolSource)
	}
	return true
}
