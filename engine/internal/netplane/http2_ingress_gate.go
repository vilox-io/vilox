package netplane

import (
	"errors"
	"io"
	"net/http"
	"time"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
	h2server "golang.org/x/net/viloxhttp2server"
)

// Only direct prior-knowledge HTTP origins use this gate. Go's public Request
// omits the original :scheme; validate it before releasing any header block to
// the existing H2 server, rather than guessing or rewriting pseudoheaders.
type http2IngressGate struct {
	owner       *retiringTunnelHTTPConn
	framer      *http2.Framer
	raw         captureBuffer
	offset      int
	capturing   bool
	prefaceLeft int
	payloadLeft uint32
	highestID   uint32
	encodedMax  int
	headerTime  time.Duration
	failure     error
}

func newHTTP2IngressGate(owner *retiringTunnelHTTPConn, memory *captureMemory, workspace string, base *http.Server, server *h2server.Server) *http2IngressGate {
	g := &http2IngressGate{owner: owner, raw: captureBuffer{pool: memory, workspace: workspace},
		prefaceLeft: len(proxyHTTP2Preface), encodedMax: 2 * base.MaxHeaderBytes, headerTime: base.ReadHeaderTimeout}
	g.framer = http2.NewFramer(nil, http2IngressReader{gate: g})
	g.framer.SetMaxReadFrameSize(server.MaxReadFrameSize)
	g.framer.MaxHeaderListSize = uint32(base.MaxHeaderBytes)
	g.framer.ReadMetaHeaders = hpack.NewDecoder(server.MaxDecoderHeaderTableSize, nil)
	return g
}

// Framer owns header decoding. This reader retains the unchanged original
// block, including padding and CONTINUATION framing, before it can reach Go.
type http2IngressReader struct{ gate *http2IngressGate }

func (r http2IngressReader) Read(b []byte) (int, error) {
	g := r.gate
	if g.capturing {
		remaining := g.encodedMax - g.raw.Len()
		if remaining == 0 {
			return 0, errors.New("HTTP2_INGRESS_ENCODED_HEADERS_TOO_LARGE")
		}
		b = b[:min(len(b), remaining)]
		// Reserve before reading: a budget failure must not consume source
		// bytes that cannot then be accounted as retained/unparsed input.
		if required := g.raw.Len() + len(b); required > cap(g.raw.data) {
			capacity := max(required, min(g.encodedMax, cap(g.raw.data)*2))
			if !g.raw.reserve(capacity) {
				return 0, errors.New("HTTP2_INGRESS_HEADER_MEMORY_UNAVAILABLE")
			}
		}
	}
	n, err := g.owner.readGatedHTTP2Source(b)
	if g.capturing {
		g.raw.data = append(g.raw.data, b[:n]...)
	}
	return n, err
}

func (g *http2IngressGate) fail(err error) (int, error) {
	g.failure = err
	if !errors.Is(err, io.EOF) {
		g.owner.http2.countError("ingress_header_validation")
	}
	return 0, err
}

func (g *http2IngressGate) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	if g.failure != nil {
		return 0, g.failure
	}
	if g.prefaceLeft != 0 {
		n, err := g.owner.readGatedHTTP2Source(b[:min(len(b), g.prefaceLeft)])
		g.prefaceLeft -= n
		return n, err
	}
	if g.offset < g.raw.Len() {
		n := copy(b, g.raw.Bytes()[g.offset:])
		g.offset += n
		if g.offset == g.raw.Len() {
			if cap(g.raw.data) > 9 {
				g.raw.close()
			} else {
				// Reuse the tiny frame-header slot without per-DATA-frame
				// allocation; release larger header blocks immediately.
				g.raw.data = g.raw.data[:0]
			}
			g.offset = 0
		}
		return n, nil
	}
	if g.payloadLeft != 0 {
		n, err := g.owner.readGatedHTTP2Source(b[:min(len(b), int(g.payloadLeft))])
		g.payloadLeft -= uint32(n)
		if errors.Is(err, io.EOF) && g.payloadLeft != 0 {
			err = io.ErrUnexpectedEOF
		}
		return n, err
	}
	g.capturing = true
	header, err := g.framer.ReadFrameHeader()
	if err != nil {
		if errors.Is(err, io.EOF) && g.raw.Len() != 0 {
			err = io.ErrUnexpectedEOF
		}
		return g.fail(err)
	}
	if header.Type != http2.FrameHeaders {
		// The public Framer API permits consuming this payload directly.
		// Only its nine original header bytes are buffered; DATA bodies and
		// control frames remain byte-for-byte streamed to the H2 server.
		g.capturing = false
		g.payloadLeft = header.Length
		return g.Read(b)
	}
	previous, applied, err := g.owner.beginHTTP2HeaderDeadline(g.headerTime)
	if err != nil {
		return g.fail(err)
	}
	frame, parseErr := g.framer.ReadFrameForHeader(header)
	restoreErr := g.owner.restoreHTTP2HeaderDeadline(previous, applied)
	if errors.Is(parseErr, io.EOF) {
		// At least the HEADERS frame header was already consumed. Even an
		// EOF before its first payload byte is an incomplete original block.
		parseErr = io.ErrUnexpectedEOF
	}
	if err := errors.Join(parseErr, restoreErr); err != nil {
		return g.fail(err)
	}
	meta := frame.(*http2.MetaHeadersFrame)
	if meta.Truncated {
		return g.fail(errors.New("HTTP2_INGRESS_HEADERS_TOO_LARGE"))
	}
	if meta.StreamID > g.highestID {
		if meta.PseudoValue("scheme") != "http" {
			return g.fail(errors.New("HTTP2_INGRESS_SCHEME_UNSUPPORTED"))
		}
		method := meta.PseudoValue("method")
		if method == "" || method == http.MethodConnect || meta.PseudoValue("path") == "" {
			return g.fail(errors.New("HTTP2_INGRESS_ORIGIN_REQUEST_REQUIRED"))
		}
		g.highestID = meta.StreamID
	} else if len(meta.PseudoFields()) != 0 || !meta.StreamEnded() {
		// Request trailers legitimately omit :scheme, including gRPC. The
		// real server still owns open/closed stream and trailer admission.
		return g.fail(errors.New("HTTP2_INGRESS_TRAILERS_INVALID"))
	}
	g.capturing = false
	return g.Read(b)
}

// Called under the existing protocol read lock. Raw source reads count once;
// later replay of an accepted header block is protocol delivery, not more IO.
func (c *retiringTunnelHTTPConn) readGatedHTTP2Source(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.result.applicationReadBytes += int64(n)
	c.result.applicationReadEOF = c.result.applicationReadEOF || errors.Is(err, io.EOF)
	if c.closing {
		c.result.applicationTailBytes += int64(n)
		c.result.applicationHandoffBytes += int64(n)
		_, _ = c.applicationTail.Write(b[:n])
		c.result.applicationHandoffErr = err
		return 0, io.EOF
	}
	if err != nil && !errors.Is(err, io.EOF) {
		c.result.applicationReadErr = errors.Join(c.result.applicationReadErr, err)
	}
	return n, err
}

func (c *retiringTunnelHTTPConn) readGatedHTTP2(b []byte) (int, error) {
	n, err := c.http2Gate.Read(b)
	c.mu.Lock()
	if c.closing {
		// These may be already-read accepted bytes, not a second socket read.
		c.result.applicationTailBytes += int64(n)
		c.result.applicationHandoffBytes += int64(n)
		_, _ = c.applicationTail.Write(b[:n])
		c.mu.Unlock()
		return 0, io.EOF
	}
	c.result.protocolReadBytes += int64(n)
	c.result.protocolReadEOF = c.result.protocolReadEOF || errors.Is(err, io.EOF)
	c.result.protocolReadEOFBeforeLocalClose = c.result.protocolReadEOFBeforeLocalClose ||
		errors.Is(err, io.EOF) && !c.localCloseStarted && c.ctx.Err() == nil
	if err != nil && !errors.Is(err, io.EOF) {
		c.result.drainErr = errors.Join(c.result.drainErr, err)
	}
	c.mu.Unlock()
	if n != 0 {
		c.http2.observe(b[:n], true)
	}
	return n, err
}

// One header-block budget covers all CONTINUATION frames. Respect a previous
// earlier deadline and never restore over a concurrent close or deadline owner.
func (c *retiringTunnelHTTPConn) beginHTTP2HeaderDeadline(budget time.Duration) (previous, applied time.Time, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closing {
		return time.Time{}, time.Time{}, io.ErrClosedPipe
	}
	previous = c.readDeadline
	applied = time.Now().Add(budget)
	if !previous.IsZero() && previous.Before(applied) {
		applied = previous
	}
	if err = c.Conn.SetReadDeadline(applied); err == nil {
		c.readDeadline = applied
	}
	return
}

func (c *retiringTunnelHTTPConn) restoreHTTP2HeaderDeadline(previous, applied time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closing || !c.readDeadline.Equal(applied) {
		return nil
	}
	if err := c.Conn.SetReadDeadline(previous); err != nil {
		return err
	}
	c.readDeadline = previous
	return nil
}
