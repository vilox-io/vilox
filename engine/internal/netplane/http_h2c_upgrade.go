package netplane

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"

	"golang.org/x/net/http/httpguts"
	"golang.org/x/net/http2"
)

type tunnelHTTP2Key struct{}

func isTunnelH2CUpgrade(r *http.Request) bool {
	return r.ProtoMajor == 1 && r.ProtoMinor == 1 && r.Method != http.MethodConnect && !r.URL.IsAbs() &&
		httpguts.HeaderValuesContainsToken(r.Header.Values("Upgrade"), "h2c")
}

// Match x/net/h2c's HTTP/1 handshake, then use ServeConn's standard Upgrade
// entry on the already configured H2 owner. h2c.NewHandler supplies BaseConfig,
// which would create a different shutdown owner in x/net's Go 1.27 adapter.
func (n *Netplane) serveH2CUpgrade(c *boundConn, out http.ResponseWriter, in *http.Request, serve func(net.Conn, *http.Request, []byte)) error {
	fail := func(status int, err error) error {
		out.Header().Set("Connection", "close")
		http.Error(out, http.StatusText(status), status)
		return err
	}
	values := in.Header.Values("HTTP2-Settings")
	if len(values) != 1 || !httpguts.HeaderValuesContainsToken(in.Header.Values("Connection"), "Upgrade") ||
		!httpguts.HeaderValuesContainsToken(in.Header.Values("Connection"), "HTTP2-Settings") {
		return fail(http.StatusBadRequest, errors.New("H2C_UPGRADE_SETTINGS_INVALID"))
	}
	settings, err := base64.RawURLEncoding.DecodeString(values[0])
	if err != nil || len(settings)%6 != 0 {
		return fail(http.StatusBadRequest, errors.New("H2C_UPGRADE_SETTINGS_INVALID"))
	}
	for i := 0; i < len(settings); i += 6 {
		setting := http2.Setting{ID: http2.SettingID(binary.BigEndian.Uint16(settings[i:])), Val: binary.BigEndian.Uint32(settings[i+2:])}
		if err := setting.Valid(); err != nil {
			return fail(http.StatusBadRequest, err)
		}
	}
	// Upgrade requires the entire original HTTP/1 body before stream 1 can be
	// half-closed-remote. Reuse the workspace's existing retention limits.
	scope := rewriteScope{pool: n.captureMemory, workspace: c.listener.workspaceID}
	defer scope.close()
	body, err := scope.read(in.Context(), in.Body)
	if err != nil {
		return fail(http.StatusServiceUnavailable, err)
	}
	if err := in.Body.Close(); err != nil {
		return fail(http.StatusBadRequest, err)
	}
	hijacker, ok := out.(http.Hijacker)
	if !ok {
		return fail(http.StatusInternalServerError, errors.New("H2C_UPGRADE_HIJACK_UNAVAILABLE"))
	}
	conn, rw, err := hijacker.Hijack()
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: h2c\r\n\r\n"); err != nil {
		return err
	}
	if err := rw.Flush(); err != nil {
		return err
	}
	// The original H1 metadata was acknowledged before any transformation.
	// This clone is the same request delivered once as virtual H2 stream 1;
	// no incoming H2 HEADERS or END_STREAM bytes are invented for it.
	upgrade := in.Clone(context.WithValue(in.Context(), tunnelHTTP2Key{}, true))
	upgrade.Proto, upgrade.ProtoMajor, upgrade.ProtoMinor = "HTTP/2.0", 2, 0
	upgrade.TransferEncoding = nil
	upgrade.ContentLength = int64(body.buffer.Len())
	upgrade.Body = io.NopCloser(bytes.NewReader(body.buffer.Bytes()))
	if body.buffer.Len() == 0 {
		upgrade.Body = http.NoBody
	}
	serve(&bufferedConn{Conn: conn, reader: rw.Reader}, upgrade, settings)
	return nil
}

// This transport belongs to one accepted ingress, never to the binding or a
// sibling connection. Clone before changing protocols even when preceding H1
// requests have already initialized the old transport's pools.
func (t *transparentIngress) enableHTTP2Transport() error {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return context.Canceled
	}
	if t.http2Transport {
		t.mu.Unlock()
		return nil
	}
	previous := t.transport
	next := previous.Clone()
	next.Proxy = nil
	next.Protocols = new(http.Protocols)
	next.Protocols.SetUnencryptedHTTP2(true)
	t.transport, t.http2Transport = next, true
	t.mu.Unlock()
	// Closing an owned upstream connection removes it under t.mu.
	previous.CloseIdleConnections()
	return nil
}
