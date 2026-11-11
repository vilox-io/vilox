package netplane

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"

	"golang.org/x/net/http/httpguts"
	"golang.org/x/net/http2"
)

type tunnelHTTP2Key struct{}
type h2cStream1Key struct{}

func isTunnelH2CUpgrade(r *http.Request) bool {
	return r.ProtoMajor == 1 && r.ProtoMinor == 1 && r.Method != http.MethodConnect && !r.URL.IsAbs() &&
		httpguts.HeaderValuesContainsToken(r.Header.Values("Upgrade"), "h2c")
}

// Match x/net/h2c's HTTP/1 handshake, then use ServeConn's standard Upgrade
// entry on the already configured H2 owner. h2c.NewHandler supplies BaseConfig,
// which would create a different shutdown owner in x/net's Go 1.27 adapter.
func (n *Netplane) serveH2CUpgrade(c *boundConn, retiring *retiringTunnelHTTPConn, out http.ResponseWriter, in *http.Request, serve func(net.Conn, *http.Request, []byte)) error {
	fail := func(status int, err error) error {
		out.Header().Set("Connection", "close")
		http.Error(out, http.StatusText(status), status)
		retiring.http1HandlerReturned()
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
	conn, rw, err := tunnelHTTPHijack(context.WithValue(in.Context(), tunnelHTTPRetirementKey{}, retiring), hijacker)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := retiring.prepareH2CUpgrade(rw.Reader); err != nil {
		return err
	}
	if _, err := rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: h2c\r\n\r\n"); err != nil {
		return err
	}
	if err := rw.Flush(); err != nil {
		return err
	}
	if err := retiring.http1HandlerUpgraded(); err != nil {
		return err
	}
	// The original H1 metadata was acknowledged before any transformation.
	// This clone is the same request delivered once as virtual H2 stream 1;
	// no incoming H2 HEADERS or END_STREAM bytes are invented for it.
	upgrade := in.Clone(context.WithValue(in.Context(), h2cStream1Key{}, true))
	upgrade.Proto, upgrade.ProtoMajor, upgrade.ProtoMinor = "HTTP/2.0", 2, 0
	upgrade.TransferEncoding = nil
	upgrade.ContentLength = int64(body.buffer.Len())
	upgrade.Body = io.NopCloser(bytes.NewReader(body.buffer.Bytes()))
	if body.buffer.Len() == 0 {
		upgrade.Body = http.NoBody
	}
	serve(conn, upgrade, settings)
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

// H1 and H2 are adjacent portions of one original client stream. The read-ahead
// hash names the exact suffix moved out of net/http's joined HTTP/1 reader.
type httpH2CUpgradeFacts struct {
	Producer                  string `json:"producer"`
	ReadAheadBytes            int64  `json:"readAheadBytes"`
	ReadAheadSHA256           string `json:"readAheadSha256"`
	ReplayedBytes             int64  `json:"replayedBytes"`
	ReplayedSHA256            string `json:"replayedSha256"`
	SwitchingProtocolsWritten bool   `json:"switchingProtocolsWritten"`
}

func (c *retiringTunnelHTTPConn) prepareH2CUpgrade(reader *bufio.Reader) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closing || c.ctx.Err() != nil || c.http1 == nil || !c.result.httpHijackCompleted {
		return errors.New("H2C_UPGRADE_OWNER_UNCONFIRMED")
	}
	buffer := &captureBuffer{pool: c.http1.prefix.pool, workspace: c.http1.prefix.workspace}
	if !buffer.reserve(reader.Buffered()) {
		return errors.New("H2C_UPGRADE_MEMORY_BUDGET_EXCEEDED")
	}
	buffer.data = buffer.data[:reader.Buffered()]
	if _, err := io.ReadFull(reader, buffer.data); err != nil {
		buffer.close()
		return err
	}
	if err := c.http1.handoff(buffer.Bytes()); err != nil {
		buffer.close()
		return err
	}
	sum := sha256.Sum256(buffer.Bytes())
	c.http2Replay = buffer
	c.http2ReplayDigest = sha256.New()
	c.result.h2cUpgrade = &httpH2CUpgradeFacts{Producer: "go_http_h2c_upgrade_v1", ReadAheadBytes: int64(buffer.Len()), ReadAheadSHA256: hex.EncodeToString(sum[:]), ReplayedSHA256: hex.EncodeToString(c.http2ReplayDigest.Sum(nil))}
	return nil
}

func (c *retiringTunnelHTTPConn) http1HandlerUpgraded() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closing || c.ctx.Err() != nil {
		return errors.New("H2C_UPGRADE_OWNER_CLOSED")
	}
	c.http1.upgraded++
	c.http1.upgradeRequestSHA256 = c.http1.lastRequestSHA256
	c.http1Upgraded = true
	c.result.h2cUpgrade.SwitchingProtocolsWritten = true
	return nil
}

func (c *retiringTunnelHTTPConn) startHTTP2(upgrade bool) bool {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closing {
		return false
	}
	c.http2 = newHTTP2Retirement()
	if upgrade {
		c.http2.upgradeRequest(c.http1.upgradeRequestSHA256)
	}
	return true
}

func (c *retiringTunnelHTTPConn) httpUpgradeFailed(err error) {
	c.mu.Lock()
	c.result.drainErr = errors.Join(c.result.drainErr, err)
	c.mu.Unlock()
}
