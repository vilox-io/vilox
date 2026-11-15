package netplane

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"dev.vilox/engine/internal/store"
	"golang.org/x/net/http2"
)

const proxyHTTP2Preface = http2.ClientPreface

type proxyHTTP2IngressKey struct{}

// A cleartext H2 connection owns its upstream protocol choice. The binding's
// ordinary transport remains available to simultaneous HTTP/1 connections.
type proxyHTTP2Ingress struct {
	transport *http.Transport
}

// Retain only the possible original preface; ordinary H1 and TLS abandon this
// probe at their first different byte. Parsed request fields cannot prove that
// net/http received the exact original HTTP/2 preface bytes.
func (c *boundConn) observeProxyHTTP2Preface(raw []byte) {
	if len(raw) == 0 || c.proxyPrefaceDone.Load() {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.proxyPrefaceDone.Load() {
		return
	}
	for _, value := range raw {
		if value != proxyHTTP2Preface[c.proxyPrefaceSize] {
			c.proxyPrefaceDone.Store(true)
			return
		}
		c.proxyPreface[c.proxyPrefaceSize] = value
		c.proxyPrefaceSize++
		if c.proxyPrefaceSize == len(c.proxyPreface) {
			c.proxyPrefaceDone.Store(true)
			return
		}
	}
}

func isProxyHTTP2Preface(r *http.Request) bool {
	return r.Method == "PRI" && r.Proto == "HTTP/2.0" && r.RequestURI == "*" && len(r.Header) == 0
}

func (n *Netplane) serveProxyHTTP2(l *listener, c *boundConn, w http.ResponseWriter) {
	if !c.enterSource() {
		http.Error(w, "binding sealed", http.StatusServiceUnavailable)
		return
	}
	defer c.leaveSource()
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "HTTP/2 ingress unavailable", http.StatusInternalServerError)
		return
	}
	raw, rw, err := hijacker.Hijack()
	if err != nil {
		return
	}
	defer raw.Close()
	// net/http cancels the PRI request after hijacking; the accepted source,
	// rather than that synthetic request, owns every subsequent H2 stream.
	ctx, cancel := context.WithCancel(c.sourceContext)
	defer cancel()
	id := store.ID("tunnel")
	if err := n.identifySource(c, id, ""); err != nil {
		c.recordSourceFailure(err)
		return
	}
	gap := func(reason string, cause error) {
		data := map[string]any{"captureSourceId": id, "tunnelId": id, "sourceId": c.sourceID, "sessionId": c.binding.Info.SessionID,
			"bindingId": c.binding.Info.BindingID, "deviceId": l.deviceID, "generation": c.binding.Info.Revision, "protocol": "http", "reason": reason}
		if cause != nil {
			data["error"] = cause.Error()
		}
		if err := n.DB.Append(context.Background(), l.workspaceID, "network.capture_gap", c.binding.Info.BindingID, data); err != nil {
			c.recordSourceFailure(err)
			c.cancelSource()
		}
	}
	if err := raw.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		gap("proxy_http2_preface_deadline_failed", err)
		return
	}
	// The HTTP/1 owner consumed the first request line and empty header block.
	// Validate the remaining preface before restoring it for the H2 owner; keep
	// any SETTINGS or stream bytes already buffered after these six bytes.
	const suffix = "SM\r\n\r\n"
	var tail [len(suffix)]byte
	if _, err := io.ReadFull(rw.Reader, tail[:]); err != nil {
		gap("proxy_http2_preface_read_failed", err)
		return
	}
	if string(tail[:]) != suffix {
		gap("proxy_http2_preface_invalid", nil)
		return
	}
	c.mu.Lock()
	preface, complete := c.proxyPreface, c.proxyPrefaceSize == len(c.proxyPreface)
	c.mu.Unlock()
	if !complete {
		gap("proxy_http2_preface_invalid", nil)
		return
	}
	if err := raw.SetReadDeadline(time.Time{}); err != nil {
		gap("proxy_http2_preface_deadline_failed", err)
		return
	}
	p := &proxyHTTP2Ingress{transport: c.binding.Transport.Clone()}
	p.transport.Protocols = new(http.Protocols)
	p.transport.Protocols.SetUnencryptedHTTP2(true)
	defer p.transport.CloseIdleConnections()
	ctx = context.WithValue(ctx, boundKey{}, c)
	ctx = context.WithValue(ctx, proxyHTTP2IngressKey{}, p)
	conn := &bufferedConn{Conn: raw, reader: bufio.NewReader(io.MultiReader(bytes.NewReader(preface[:]), rw.Reader))}
	handler := http.HandlerFunc(func(out http.ResponseWriter, in *http.Request) {
		// The source gate validated original :scheme=http before releasing this
		// HEADERS block. Go's handler API omits that pseudoheader from URL.
		if in.URL.Scheme != "" && in.URL.Scheme != "http" {
			http.Error(out, "HTTP2_INGRESS_SCHEME_UNSUPPORTED", http.StatusBadRequest)
			return
		}
		in.URL.Scheme = "http"
		if in.URL.Host == "" {
			in.URL.Host = in.Host
		}
		n.handle(l, out, in)
	})
	retirement := n.serveTunnelHTTP(c, ctx, conn, handler, true)
	if retirement.drainErr != nil {
		gap("proxy_http2_drain_failed", retirement.drainErr)
	}
	if retirement.actualCloseErr != nil {
		c.recordSourceFailure(errors.Join(errors.New("NETWORK_SOURCE_CLOSE_UNCONFIRMED"), retirement.actualCloseErr))
	}
	if retirement.sourceRetired() {
		if err := n.DB.Append(context.Background(), l.workspaceID, "network.tunnel_closed", c.binding.Info.BindingID, map[string]any{
			"captureSourceId": id, "tunnelId": id, "sourceId": c.sourceID, "sessionId": c.binding.Info.SessionID,
			"bindingId": c.binding.Info.BindingID, "deviceId": l.deviceID, "generation": c.binding.Info.Revision,
			"captureSourceRetired": true, "producersRetired": true, "httpRetirement": retirement.facts(),
		}); err != nil {
			c.recordSourceFailure(err)
			c.cancelSource()
		}
	}
}
