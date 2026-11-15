package netplane

import (
	"context"
	"crypto/tls"
	"dev.vilox/engine/internal/contracts"
	"io"
	"mime"
	"net/http"
	"net/http/httptrace"
	"strconv"
	"strings"
	"sync"
	"time"
)

func exchangeHeaders(headers http.Header) map[string][]string {
	result := map[string][]string{}
	for key, values := range headers {
		if strings.EqualFold(key, "Proxy-Authorization") || strings.EqualFold(key, "X-VILOX-Attempt") {
			continue
		}
		result[key] = append([]string{}, values...)
	}
	return result
}
func requestMetadata(request *http.Request) contracts.NetworkRequestMetadata {
	return contracts.NetworkRequestMetadata{Method: request.Method, URL: request.URL.String(), Host: request.Host, Protocol: request.Proto, Headers: exchangeHeaders(request.Header), Trailers: exchangeHeaders(request.Trailer), ContentLength: strconv.FormatInt(request.ContentLength, 10), TransferEncoding: append([]string{}, request.TransferEncoding...)}
}

// Classification uses an ASCII MIME token with HTTP optional whitespace;
// rule validation separately checks parameters. gRPC-Web has different framing.
func grpcMediaType(contentType string) bool {
	media, _, _ := strings.Cut(contentType, ";")
	media = strings.Trim(media, " \t")
	for i := range len(media) {
		if media[i] <= 0x20 || media[i] >= 0x7f {
			return false
		}
	}
	name, _, err := mime.ParseMediaType(media)
	return err == nil && (name == "application/grpc" || strings.HasPrefix(name, "application/grpc+"))
}

func responseMetadata(response *http.Response) contracts.NetworkResponseMetadata {
	metadata := contracts.NetworkResponseMetadata{Status: int64(response.StatusCode), Headers: exchangeHeaders(response.Header), Trailers: exchangeHeaders(response.Trailer), ContentLength: strconv.FormatInt(response.ContentLength, 10), TransferEncoding: append([]string{}, response.TransferEncoding...), Protocol: response.Proto, StatusText: response.Status}
	if grpcMediaType(response.Header.Get("Content-Type")) {
		method := ""
		if response.Request != nil {
			method = response.Request.Method
		}
		shape := grpcTrailersOnly(response, method)
		metadata.GrpcTrailersOnly = &shape
	}
	return metadata
}
func exchangeBound(exchange contracts.NetworkExchange) int {
	stringsBound := func(values ...string) int {
		size := 0
		for _, value := range values {
			size += len(value)*6 + 2
		}
		return size
	}
	headersBound := func(headers map[string][]string) int {
		size := 0
		for key, values := range headers {
			size += len(key)*6 + 8
			for _, value := range values {
				size += len(value)*6 + 4
			}
		}
		return size
	}
	requestBound := func(request contracts.NetworkRequestMetadata) int {
		return stringsBound(request.Method, request.URL, request.Host, request.Protocol, request.ContentLength) + headersBound(request.Headers) + headersBound(request.Trailers) + len(request.TransferEncoding)*64
	}
	responseBound := func(response contracts.NetworkResponseMetadata) int {
		return stringsBound(response.Protocol, response.StatusText, response.ContentLength) + headersBound(response.Headers) + headersBound(response.Trailers) + len(response.TransferEncoding)*64
	}
	return 2048 + requestBound(exchange.Request) + requestBound(exchange.ForwardedRequest) + responseBound(exchange.Response) + responseBound(exchange.DeliveredResponse)
}

// Transport return and request-body retirement are independent producer receipts.
// GotConn has no matching WroteRequest on some HTTP/2 admission/header failures;
// WroteRequest describes wire completion, not the lifetime of a body reader.
// The handler/tunnel still owns response publication and socket retirement.
type outgoingTrace struct {
	mu                                          sync.Mutex
	binding                                     *runtimeBinding
	headers, trailers                           http.Header
	headersDone                                 bool
	active                                      int
	returned, closed, wroteRequest, writeFailed bool
	done                                        chan struct{}
	upstream                                    upstreamTraceFacts
	dialAddress, connectionAddress              string
}

func newOutgoingTrace(binding *runtimeBinding) *outgoingTrace {
	binding.Active.Add(1)
	return &outgoingTrace{binding: binding, headers: http.Header{}, trailers: http.Header{}, done: make(chan struct{})}
}
func (trace *outgoingTrace) completeLocked() {
	if trace.returned && trace.active == 0 && !trace.closed {
		trace.closed = true
		close(trace.done)
	}
}
func (trace *outgoingTrace) context(ctx context.Context) context.Context {
	return httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GetConn: func(string) {
			trace.mu.Lock()
			defer trace.mu.Unlock()
			trace.upstream.GetConn++
			trace.dialAddress, trace.connectionAddress = "", ""
		},
		ConnectStart: func(string, string) { trace.mu.Lock(); trace.upstream.ConnectStarted++; trace.mu.Unlock() },
		ConnectDone: func(_, address string, err error) {
			trace.mu.Lock()
			defer trace.mu.Unlock()
			trace.upstream.ConnectCompleted++
			trace.dialAddress = address
			if err != nil {
				trace.upstream.Errors = append(trace.upstream.Errors, upstreamStageError{Stage: "connect", Error: upstreamErrors(err)})
			}
		},
		TLSHandshakeStart: func() { trace.mu.Lock(); trace.upstream.TLSStarted++; trace.mu.Unlock() },
		TLSHandshakeDone: func(_ tls.ConnectionState, err error) {
			trace.mu.Lock()
			defer trace.mu.Unlock()
			trace.upstream.TLSCompleted++
			if err != nil {
				trace.upstream.Errors = append(trace.upstream.Errors, upstreamStageError{Stage: "tls_handshake", Error: upstreamErrors(err)})
			}
		},
		GotFirstResponseByte: func() { trace.mu.Lock(); trace.upstream.FirstResponseByte++; trace.mu.Unlock() },
		GotConn: func(info httptrace.GotConnInfo) {
			trace.mu.Lock()
			defer trace.mu.Unlock()
			trace.upstream.GotConn++
			trace.connectionAddress = info.Conn.RemoteAddr().String()
			if info.Reused {
				trace.upstream.ReusedConn++
			}
			trace.headers = http.Header{}
			trace.trailers = http.Header{}
			trace.headersDone = false
			trace.wroteRequest = false
		},
		WroteHeaderField: func(key string, values []string) {
			trace.mu.Lock()
			defer trace.mu.Unlock()
			headers := trace.headers
			if trace.headersDone {
				headers = trace.trailers
			}
			for _, value := range values {
				headers.Add(key, value)
			}
		},
		WroteHeaders: func() { trace.mu.Lock(); trace.headersDone = true; trace.upstream.WroteHeaders++; trace.mu.Unlock() },
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			trace.mu.Lock()
			defer trace.mu.Unlock()
			trace.upstream.WroteRequest++
			if info.Err != nil {
				trace.upstream.Errors = append(trace.upstream.Errors, upstreamStageError{Stage: "request_write", Error: upstreamErrors(info.Err)})
			}
			trace.wroteRequest = true
			trace.writeFailed = trace.writeFailed || info.Err != nil
		},
	})
}

// GotConn identifies the socket actually assigned to this request, including a
// reused connection. ConnectDone is a separate attempted-dial fact: a failed
// TCP connect or TLS handshake must not manufacture an assigned peer socket.
func (trace *outgoingTrace) destination() string {
	trace.mu.Lock()
	defer trace.mu.Unlock()
	return trace.connectionAddress
}

func (trace *outgoingTrace) dialAttemptDestination() string {
	trace.mu.Lock()
	defer trace.mu.Unlock()
	return trace.dialAddress
}

// The RoundTripper contract requires Body.Close even on errors, possibly after
// RoundTrip returns. Keep the empty-body sentinel intact: wrapping http.NoBody
// changes HTTP/2's END_STREAM boundary. A real body instead retains its captured
// buffers until Close has returned and every admitted Read has finished.
func (trace *outgoingTrace) body(body io.ReadCloser) io.ReadCloser {
	if body == nil || body == http.NoBody {
		return body
	}
	trace.mu.Lock()
	trace.active++
	trace.binding.Active.Add(1)
	trace.mu.Unlock()
	return &outgoingBody{body: body, trace: trace}
}

type outgoingBody struct {
	body      io.ReadCloser
	trace     *outgoingTrace
	mu        sync.Mutex
	reads     int
	closing   bool
	closed    bool
	retired   bool
	closeOnce sync.Once
	closeErr  error
}

func (body *outgoingBody) Read(data []byte) (int, error) {
	body.mu.Lock()
	if body.closing {
		body.mu.Unlock()
		return 0, io.ErrClosedPipe
	}
	body.reads++
	body.mu.Unlock()
	defer func() {
		body.mu.Lock()
		defer body.mu.Unlock()
		body.reads--
		body.retireLocked()
	}()
	return body.body.Read(data)
}

func (body *outgoingBody) Close() error {
	body.closeOnce.Do(func() {
		body.mu.Lock()
		body.closing = true
		body.mu.Unlock()
		body.closeErr = body.body.Close()
		if body.closeErr != nil {
			body.trace.binding.recordCleanupFailure(body.closeErr)
		}
		body.mu.Lock()
		defer body.mu.Unlock()
		body.closed = true
		body.retireLocked()
	})
	return body.closeErr
}

func (body *outgoingBody) retireLocked() {
	if !body.closed || body.reads != 0 || body.retired {
		return
	}
	body.retired = true
	body.trace.mu.Lock()
	defer body.trace.mu.Unlock()
	body.trace.active--
	body.trace.binding.Active.Add(-1)
	body.trace.completeLocked()
}

func (trace *outgoingTrace) returnedFromTransport() {
	trace.mu.Lock()
	defer trace.mu.Unlock()
	trace.returned = true
	trace.binding.Active.Add(-1)
	trace.completeLocked()
}
func (trace *outgoingTrace) wait() bool {
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case <-trace.done:
		return true
	case <-timer.C:
		return false
	}
}
func (trace *outgoingTrace) snapshot(request *http.Request) (contracts.NetworkRequestMetadata, bool, bool) {
	trace.mu.Lock()
	defer trace.mu.Unlock()
	if !trace.headersDone {
		return contracts.NetworkRequestMetadata{}, false, false
	}
	headers := http.Header(exchangeHeaders(trace.headers))
	protocol := "HTTP/1.1"
	if headers.Get(":method") != "" {
		protocol = "HTTP/2.0"
	}
	method := request.Method
	if value := headers.Get(":method"); value != "" {
		method = value
	}
	host := request.Host
	if value := headers.Get(":authority"); value != "" {
		host = value
	} else if value := headers.Get("Host"); value != "" {
		host = value
	}
	url := request.URL.Scheme + "://" + request.URL.Host + request.URL.RequestURI()
	for _, key := range []string{":method", ":path", ":scheme", ":authority"} {
		headers.Del(key)
	}
	metadata := contracts.NetworkRequestMetadata{Method: method, URL: url, Host: host, Protocol: protocol, Headers: headers, Trailers: exchangeHeaders(trace.trailers), ContentLength: headers.Get("Content-Length")}
	if value := headers.Get("Transfer-Encoding"); value != "" {
		metadata.TransferEncoding = strings.Split(value, ",")
	}
	return metadata, true, trace.closed && trace.wroteRequest && !trace.writeFailed
}

type streamWriter struct {
	writer http.ResponseWriter
	ctx    context.Context
	flush  bool
}

func (writer streamWriter) Write(data []byte) (int, error) {
	if err := writer.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := writer.writer.Write(data)
	if err == nil && n > 0 && writer.flush {
		err = http.NewResponseController(writer.writer).Flush()
	}
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	return n, err
}
func streamingResponse(response *http.Response) bool {
	contentType := response.Header.Get("Content-Type")
	return response.ContentLength < 0 || grpcMediaType(contentType) || strings.HasPrefix(strings.ToLower(contentType), "text/event-stream")
}
