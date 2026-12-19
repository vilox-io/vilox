package providers

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/executiontrace"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// An observation may use the caller's remaining budget while data flows.
// An unbounded caller still receives the default read deadline.
const NativeReadTimeout = 10 * time.Second

// A request-scoped timer cannot leak a socket deadline into a reused HTTP
// connection. A stalled read never replays the request.
type progressReader struct {
	io.Reader
	timer *time.Timer
}

func (r progressReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if n > 0 && err == nil && r.timer.Stop() {
		r.timer.Reset(NativeReadTimeout)
	}
	return n, err
}

// TransportError reports observed request writes, not a guessed SDK result.
// An interrupted write is never retried by the transport.
type TransportError struct {
	Written bool
	Cause   error
}

// ErrObservationWaitDeadline is the cause a waiting operation attaches to its
// positive condition budget. The wrapped deadline keeps errors.Is compatible
// with ordinary timeout handling while letting transport distinguish that
// deliberate wait boundary from peer damage and independent cancellation.
var ErrObservationWaitDeadline = fmt.Errorf("OBSERVATION_WAIT_DEADLINE: %w", context.DeadlineExceeded)

// ProtocolError means the carrier returned a response that violates the native
// contract. Reconnecting cannot turn that response into missing optional data.
type ProtocolError struct {
	Code  string
	Cause error
}

func (e *ProtocolError) Error() string { return e.Code }
func (e *ProtocolError) Unwrap() error { return e.Cause }

func (e *TransportError) Error() string { return "NATIVE_TRANSPORT_FAILED" }
func (e *TransportError) Unwrap() error { return e.Cause }

type nativeWrite struct{ bytes atomic.Int64 }
type trackedNativeConn struct {
	net.Conn
	current atomic.Pointer[nativeWrite]
}

func (c *trackedNativeConn) Write(data []byte) (int, error) {
	n, err := c.Conn.Write(data)
	if write := c.current.Load(); write != nil && n > 0 {
		write.bytes.Add(int64(n))
	}
	return n, err
}

type Agent struct {
	mu          sync.Mutex
	root        context.Context
	cancel      context.CancelFunc
	calls       sync.WaitGroup
	closed      bool
	BaseURL     string
	Control     *http.Client
	Read        *http.Client
	InputClient *http.Client
	closeClient func()
	DeviceID    string
	// Frozen preparation fact, assigned before registry publication. Session
	// replacement within that preparation does not change its Android user.
	AndroidUserID string
	// The native bootstrap owner survives control-session and carrier replacement.
	ConfigurationPreparationID string
	// AccessToken authenticates every request to a wildcard-listening executor.
	// It is generated per preparation, injected into the runner through the
	// xctestrun environment, and never logged; empty means the listener does
	// not authenticate (loopback-only carriers such as the iOS simulator).
	AccessToken string
	// Reject new lookups after launcher exit without interrupting in-flight inputs.
	launcherExit LauncherExit
}

// The endpoint is derived by the platform adapter from an owned debug forward
// or the paired CoreDevice tunnel. Arbitrary LAN endpoints are never accepted.
func NewAgent(endpoint string) (*Agent, error) {
	return NewAgentWithDialer(endpoint, nil)
}

// EndpointResolver re-reads the platform-owned carrier address for one
// prepared executor. Carriers whose address the platform reassigns underneath
// a live session — the iOS CoreDevice tunnel is reassigned when usbmuxd
// rebuilds the tunnel — must resolve at dial time rather than trusting the
// address observed when the preparation was planned. An empty result means
// the carrier currently has no usable address and the dial fails closed.
type EndpointResolver func(ctx context.Context) (string, error)

// ResolvingDialer returns a DialContext that asks resolver for the executor's
// current address on every new connection and dials that address instead of
// the one frozen into the Agent endpoint. The prepared endpoint remains the
// logical identity of the session; only the dialed host is re-read.
func ResolvingDialer(endpoint string, resolver EndpointResolver) (func(context.Context, string, string) (net.Conn, error), error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "http" || u.Port() == "" {
		return nil, errors.New("NATIVE_DEBUG_CARRIER_ENDPOINT_REQUIRED")
	}
	port := u.Port()
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, err := resolver(ctx)
		if err != nil {
			return nil, &EndpointResolutionError{Cause: err}
		}
		ip := net.ParseIP(host)
		if ip == nil || !(ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()) {
			return nil, &EndpointResolutionError{Cause: errors.New("IOS_DEVICE_TUNNEL_ADDRESS_INVALID")}
		}
		dialer := &net.Dialer{}
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err != nil {
			return nil, &CarrierDialError{Host: ip.String(), Cause: err}
		}
		return conn, nil
	}, nil
}

// EndpointResolutionError preserves the platform error before any dial.
type EndpointResolutionError struct {
	Cause error
}

func (e *EndpointResolutionError) Error() string { return "ENDPOINT_RESOLUTION_FAILED" }
func (e *EndpointResolutionError) Unwrap() error { return e.Cause }

// CarrierDialError keeps the OS result of dialing a resolved address.
type CarrierDialError struct {
	Host  string
	Cause error
}

func (e *CarrierDialError) Error() string { return "CARRIER_DIAL_FAILED" }
func (e *CarrierDialError) Unwrap() error { return e.Cause }

// SessionBrokenError marks a connection the platform opened and the peer then
// closed before or during the response. The carrier dial succeeded; the lost
// half is the runner's session — the executor process died, its listener
// stopped, or the XCTest host restarted it underneath this Engine.
type SessionBrokenError struct {
	Cause error
}

func (e *SessionBrokenError) Error() string { return "NATIVE_SESSION_CONNECTION_BROKEN" }
func (e *SessionBrokenError) Unwrap() error { return e.Cause }

// NewAgentWithResolver binds a prepared executor whose carrier address can
// drift. Every new connection re-resolves through the platform authority;
// connections already open keep their original peer until they close.
func NewAgentWithResolver(endpoint string, resolver EndpointResolver) (*Agent, error) {
	dial, err := ResolvingDialer(endpoint, resolver)
	if err != nil {
		return nil, err
	}
	return NewAgentWithDialer(endpoint, dial)
}

// NewAgentWithDialer uses the platform's service stream. The logical HTTP
// address is not a host listener when ADB supplies the underlying connection.
func NewAgentWithDialer(endpoint string, dial func(context.Context, string, string) (net.Conn, error)) (*Agent, error) {
	u, e := url.Parse(endpoint)
	if e != nil || u.Scheme != "http" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Port() == "" {
		return nil, errors.New("NATIVE_DEBUG_CARRIER_ENDPOINT_REQUIRED")
	}
	ip := net.ParseIP(u.Hostname())
	if ip == nil || !(ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()) {
		return nil, errors.New("NATIVE_DEBUG_CARRIER_ENDPOINT_REQUIRED")
	}
	// Control, read and input traffic share one connection pool. Native
	// readiness is proven against the exact carrier the run will use; three
	// pools let prepare pass on a hello connection while the act connection
	// was already broken underneath, and a dead pooled control connection
	// would never be noticed by act traffic. One pool cannot diverge.
	shared := &http.Transport{
		Proxy:               nil,
		DisableKeepAlives:   false,
		MaxConnsPerHost:     4,
		MaxIdleConns:        4,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     20 * time.Second,
	}
	shared.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		dialer := dial
		if dialer == nil {
			dialer = (&net.Dialer{}).DialContext
		}
		conn, err := dialer(ctx, network, address)
		if err != nil {
			return nil, err
		}
		return &trackedNativeConn{Conn: conn}, nil
	}
	client := &http.Client{Transport: shared, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	root, cancel := context.WithCancel(context.Background())
	return &Agent{root: root, cancel: cancel, BaseURL: endpoint, Control: client, Read: client, InputClient: client, closeClient: shared.CloseIdleConnections}, nil
}

func (a *Agent) Call(ctx context.Context, method string, in, out any) error {
	qualification := method == "session/open"
	if request, ok := in.(contracts.NativeHelloRequest); method == "hello" && ok {
		qualification = request.VerifySDK
	}
	read := method == "observe" || method == "candidate" || method == "app-context" || method == "default-http-proxy"
	fail := func(code observationFailureCode, err error) error {
		if read {
			// Log the retained cause before authority reconnect/drain handling can
			// replace it. Raw diagnostics stay in the protected Engine log; the
			// returned read failure still exposes only its canonical public code.
			attributes := []any{"deviceId", a.DeviceID, "method", method, "nativeCode", string(code), "causes", FailureCauses(err)}
			var transport *TransportError
			if errors.As(err, &transport) {
				attributes = append(attributes, "transportWritten", transport.Written)
			}
			if errors.Is(err, ErrObservationWaitDeadline) {
				slog.DebugContext(ctx, "Condition deadline ended native read", attributes...)
			} else {
				slog.WarnContext(ctx, "Native read failed", attributes...)
			}
			return observationFailure(code, err)
		}
		if method == "act" || method == "execute" {
			// Input submission failures lose their cause entirely without this;
			// reads already retain the same evidence above. Raw diagnostics stay
			// in the protected Engine log.
			attributes := []any{"deviceId", a.DeviceID, "method", method, "causes", FailureCauses(err)}
			var transport *TransportError
			if errors.As(err, &transport) {
				attributes = append(attributes, "transportWritten", transport.Written)
			}
			slog.WarnContext(ctx, "Native input failed", attributes...)
		}
		return err
	}
	if err := context.Cause(ctx); err != nil {
		return fail(observationTransportFailed, &TransportError{Cause: err})
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return fail(observationTransportFailed, &TransportError{Cause: errors.New("NATIVE_BINDING_CLOSED")})
	}
	a.calls.Add(1)
	a.mu.Unlock()
	defer a.calls.Done()
	bound, cancelBinding := context.WithCancel(ctx)
	stopBinding := context.AfterFunc(a.root, cancelBinding)
	defer stopBinding()
	defer cancelBinding()
	ctx = bound
	defer executiontrace.Stage(ctx, "native.rpc."+method)()
	budget := NativeReadTimeout
	if method != "execute" && method != "act" {
		// An action/condition owns its read deadline. Only unbounded reads
		// need the transport default; short control operations keep their cap.
		if _, bounded := ctx.Deadline(); !read || !bounded {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, budget)
			defer cancel()
		}
	}
	encoded := executiontrace.Stage(ctx, "native.encode")
	b, e := json.Marshal(in)
	encoded()
	if e != nil {
		return fail(observationRequestInvalid, &TransportError{Cause: e})
	}
	r, e := http.NewRequestWithContext(ctx, http.MethodPost, a.BaseURL+"/v2/"+method, bytes.NewReader(b))
	if e != nil {
		return fail(observationRequestInvalid, &TransportError{Cause: e})
	}
	r.GetBody = nil
	r.Header.Set("Content-Type", "application/json")
	if method == "observe" {
		r.Header.Set("Accept-Encoding", "deflate")
	}
	if a.AccessToken != "" {
		r.Header.Set("X-Vilox-Runner-Token", a.AccessToken)
	}
	if id := executiontrace.TraceID(ctx); id != "" {
		r.Header.Set("X-Vilox-Trace-ID", id)
	}
	if read {
		// This internal read contract keeps the request stream open until the
		// response. A peer FIN then explicitly abandons the read, rather than
		// being mistaken for a generic HTTP client's legitimate half-close.
		r.Header.Set("X-Vilox-Read-Lifetime", "connection")
	}
	write := &nativeWrite{}
	connectionReady := executiontrace.Stage(ctx, "native.connection")
	firstByte := executiontrace.Stage(ctx, "native.first_byte")
	r = r.WithContext(httptrace.WithClientTrace(r.Context(), &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		connectionReady()
		if conn, ok := info.Conn.(*trackedNativeConn); ok {
			conn.current.Store(write)
		}
	}, GotFirstResponseByte: firstByte}))
	client := a.Control
	if method == "execute" || method == "act" {
		client = a.InputClient
	} else if read {
		client = a.Read
	}
	observation, observing := out.(*RawObservation)
	var progress *time.Timer
	var stalled error
	if observing && method == "observe" {
		// A single deadline still bounds the case, assertion or manual read.
		// Within it bound the wait for headers and each gap in the body.
		var cancel context.CancelCauseFunc
		ctx, cancel = context.WithCancelCause(r.Context())
		defer cancel(nil)
		r = r.WithContext(ctx)
		stalled = fmt.Errorf("NATIVE_OBSERVATION_STALLED: %w", context.DeadlineExceeded)
		progress = time.AfterFunc(NativeReadTimeout, func() { cancel(stalled) })
		defer progress.Stop()
		observation.ResponseStage = "headers"
	}
	requested := time.Now()
	resp, e := client.Do(r)
	if progress != nil {
		observation.ResponseWaitMs = time.Since(requested).Milliseconds()
		if e != nil && errors.Is(context.Cause(ctx), ErrObservationWaitDeadline) {
			observation.ResponseStage = "waitExpired"
		} else if e != nil && context.Cause(ctx) == stalled {
			observation.ResponseStage = "headersStalled"
		}
	}
	if e != nil {
		// Classify the failure stage in the cause chain so the Engine log
		// separates resolution, dial refusal, cancellation, and a dropped
		// session instead of collapsing them into one opaque transport failure.
		cause := error(e)
		var resolution *EndpointResolutionError
		var dialFailure *CarrierDialError
		switch {
		case ctx.Err() != nil:
			cause = context.Cause(ctx)
		case errors.As(e, &resolution), errors.As(e, &dialFailure):
			// Already stage-classified by the resolving dialer.
		case errors.Is(e, context.Canceled) || errors.Is(e, context.DeadlineExceeded):
			// The caller stopped waiting. This is not peer evidence, so keep
			// the original cancellation as the transport cause.
		default:
			var netOp *net.OpError
			if errors.As(e, &netOp) && netOp.Op == "dial" {
				cause = &CarrierDialError{Host: r.URL.Hostname(), Cause: e}
			} else {
				cause = &SessionBrokenError{Cause: e}
			}
		}
		return fail(observationTransportFailed, &TransportError{Written: write.bytes.Load() > 0, Cause: cause})
	}
	defer resp.Body.Close()
	limit := int64(8 << 20)
	if read && resp.StatusCode != http.StatusOK {
		limit = 4096
	}
	readStarted := time.Now()
	readBody := executiontrace.Stage(ctx, "native.response_body")
	var reader io.Reader = resp.Body
	if progress != nil {
		observation.ResponseStage = "body"
		observation.ResponseLength = resp.ContentLength
		if progress.Stop() {
			progress.Reset(NativeReadTimeout)
		}
		reader = progressReader{Reader: resp.Body, timer: progress}
	}
	body, e := io.ReadAll(io.LimitReader(reader, limit+1))
	readMs := time.Since(readStarted).Milliseconds()
	readBody()
	if progress != nil {
		progress.Stop()
		observation.ResponseReadMs = readMs
		observation.ResponseBytes = int64(len(body))
		if errors.Is(context.Cause(ctx), ErrObservationWaitDeadline) {
			observation.ResponseStage = "waitExpired"
		} else if context.Cause(ctx) == stalled {
			observation.ResponseStage = "bodyStalled"
		}
	}
	if e != nil {
		slog.WarnContext(ctx, "native response body interrupted", "deviceId", a.DeviceID, "method", method,
			"expectedBytes", resp.ContentLength, "receivedBytes", len(body), "readMs", readMs, "context", context.Cause(ctx))
		if ctx.Err() != nil {
			return fail(observationTransportFailed, &TransportError{Written: true, Cause: context.Cause(ctx)})
		}
		return fail(observationTransportFailed, &TransportError{Written: true, Cause: &SessionBrokenError{Cause: e}})
	}
	if int64(len(body)) > limit {
		return fail(observationResponseInvalid, &ProtocolError{Code: "NATIVE_RESPONSE_TOO_LARGE"})
	}
	if resp.StatusCode != 200 {
		if read {
			return decodeReadFailure(resp, body, method)
		}
		var failure struct {
			Code   string `json:"code"`
			Method string `json:"method"`
		}
		if json.Unmarshal(body, &failure) == nil && failure.Method == method && failure.Code != "" {
			return &ProtocolError{Code: failure.Code}
		}
		if qualification && contracts.Validate("NativeQualificationError", json.RawMessage(body)) == nil {
			var failure contracts.NativeQualificationError
			if json.Unmarshal(body, &failure) == nil && failure.Method == method {
				return &ProtocolError{Code: failure.Code}
			}
		}
		return &ProtocolError{Code: "NATIVE_HTTP_RESPONSE_INVALID", Cause: fmt.Errorf("native %s: status %d", method, resp.StatusCode)}
	}
	shape := map[string]string{
		"execute":            "NativeExecutionReply",
		"act":                "NativeActResult",
		"candidate":          "NativeCandidate",
		"app-context":        "NativeAppContext",
		"default-http-proxy": "NativeDefaultHTTPProxy",
	}[method]
	if progress != nil {
		observation.ResponseStage = "decode"
	}
	decodeStarted := time.Now()
	defer executiontrace.Stage(ctx, "native.validate_decode")()
	if method == "observe" && resp.Header.Get("Content-Encoding") == "deflate" {
		wireBytes := len(body)
		compressed, err := zlib.NewReader(bytes.NewReader(body))
		if err != nil {
			return fail(observationDecodeFailed, err)
		}
		body, err = io.ReadAll(io.LimitReader(compressed, limit+1))
		if err = errors.Join(err, compressed.Close()); err != nil {
			return fail(observationDecodeFailed, err)
		}
		if int64(len(body)) > limit {
			return fail(observationResponseInvalid, &ProtocolError{Code: "NATIVE_RESPONSE_TOO_LARGE"})
		}
		slog.DebugContext(ctx, "native observation transfer", "deviceId", a.DeviceID, "wireBytes", wireBytes, "jsonBytes", len(body), "readMs", readMs)
	}
	if shape != "" && contracts.Validate(shape, json.RawMessage(body)) != nil {
		return fail(observationValidationFailed, &ProtocolError{Code: "NATIVE_RESPONSE_SHAPE_INVALID"})
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	if e = decoder.Decode(out); e != nil {
		return fail(observationDecodeFailed, &ProtocolError{Code: "NATIVE_RESPONSE_JSON_INVALID", Cause: e})
	}
	if decoder.Decode(new(any)) != io.EOF {
		return fail(observationDecodeFailed, &ProtocolError{Code: "NATIVE_RESPONSE_TRAILING_DATA"})
	}
	if observing {
		observation.ResponseStage = "complete"
		observation.ResponseReadMs = readMs
		observation.ResponseDecodeMs = time.Since(decodeStarted).Milliseconds()
	}
	return nil
}

type Command struct {
	RequireEmptyStderr bool // A successful exit with diagnostics remains an unaccepted protocol result.
	Tool               string
	Args               []string
	Stdin              []byte
	Timeout            time.Duration
	OutputLimit        int // Default 4 MiB; explicit complete inventories may use up to 32 MiB.
}

var ErrCommandOutputLimit = errors.New("PLATFORM_COMMAND_OUTPUT_LIMIT_EXCEEDED")

// CommandError retains process diagnostics for scoped internal inspection.
// Its public text never includes command arguments or process output.
type CommandError struct {
	Tool       string
	Args       []string
	ExitCode   int
	Signal     os.Signal
	ContextErr error
	// Platform adapters may inspect bounded diagnostics to distinguish an
	// explicit system refusal from a lost result. Error() never prints them.
	Stdout         []byte
	Stderr         []byte
	OutputComplete bool
	cause          error
}

func (e *CommandError) Error() string {
	if errors.Is(e.ContextErr, context.DeadlineExceeded) {
		return "PLATFORM_COMMAND_DEADLINE_EXCEEDED"
	}
	if errors.Is(e.ContextErr, context.Canceled) {
		return "PLATFORM_COMMAND_CANCELLED"
	}
	if errors.Is(e.cause, ErrCommandOutputLimit) {
		return ErrCommandOutputLimit.Error()
	}
	return "PLATFORM_COMMAND_FAILED"
}

func (e *CommandError) Unwrap() error { return e.cause }

func (e *CommandError) Is(target error) bool {
	return e.ContextErr != nil && errors.Is(e.ContextErr, target)
}

type limitedBuffer struct {
	data     bytes.Buffer
	limit    int
	overflow bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if n > b.limit-b.data.Len() {
		b.overflow = true
	}
	if b.data.Len() < b.limit {
		keep := b.limit - b.data.Len()
		if keep > n {
			keep = n
		}
		b.data.Write(p[:keep])
	}
	return n, nil
}

// Successful calls return stdout. Failed calls retain bounded diagnostics in
// CommandError for platform-specific receipt parsing, outside public error text.
func Run(ctx context.Context, c Command) ([]byte, error) {
	if c.OutputLimit == 0 {
		c.OutputLimit = 4 << 20
	}
	if c.OutputLimit < 1 || c.OutputLimit > 32<<20 {
		return nil, errors.New("PLATFORM_COMMAND_OUTPUT_LIMIT_INVALID")
	}
	if c.Timeout == 0 {
		c.Timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	// Own the argv used by this execution, including when the caller reuses
	// its command slice after Run returns. Public errors never render it.
	tool, args := c.Tool, append([]string(nil), c.Args...)
	cmd := exec.CommandContext(ctx, tool, args...)
	if filepath.Base(tool) == "hdc" {
		// The client may spawn the shared HDC server. Keep that server out
		// of the Engine job's process group when launchd cleans up the job.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
	cmd.Stdin = bytes.NewReader(c.Stdin)
	var out limitedBuffer
	out.limit = c.OutputLimit
	cmd.Stdout = &out
	var diagnostic limitedBuffer
	diagnostic.limit = 64 << 10
	cmd.Stderr = &diagnostic
	for _, v := range os.Environ() {
		n := strings.ToLower(strings.SplitN(v, "=", 2)[0])
		if n == "http_proxy" || n == "https_proxy" || n == "all_proxy" || n == "no_proxy" {
			continue
		}
		cmd.Env = append(cmd.Env, v)
	}
	if e := cmd.Run(); e != nil {
		failure := &CommandError{Tool: tool, Args: args, ExitCode: -1, ContextErr: ctx.Err(), Stdout: out.data.Bytes(), Stderr: diagnostic.data.Bytes(), OutputComplete: !out.overflow && !diagnostic.overflow, cause: e}
		if cmd.ProcessState != nil {
			failure.ExitCode = cmd.ProcessState.ExitCode()
			if status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
				failure.Signal = status.Signal()
			}
		}
		return nil, failure
	}
	if out.overflow {
		return nil, &CommandError{Tool: tool, Args: args, ExitCode: 0, Stdout: out.data.Bytes(), Stderr: diagnostic.data.Bytes(), OutputComplete: false, cause: ErrCommandOutputLimit}
	}
	if c.RequireEmptyStderr && diagnostic.data.Len() != 0 {
		return nil, &CommandError{Tool: tool, Args: args, ExitCode: 0, Stdout: out.data.Bytes(), Stderr: diagnostic.data.Bytes(), OutputComplete: !diagnostic.overflow}
	}
	stdout := out.data.Bytes()
	if filepath.Base(tool) == "hdc" {
		// The hdc client appends its own diagnostic warning lines to stdout
		// (not stderr) after the device's real output, for example an
		// ANSI-colored "[W][...] FreeChannelContinue handle->data is nullptr".
		// That noise corrupts every parsed inventory and process table. Drop
		// only those exact warning lines; device output is unaffected.
		stdout = dropHDCDiagnosticLines(stdout)
	}
	return stdout, nil
}

// HostProcessArgs reads arguments only for matching processes of this user.
// Reading every process's arguments can stall for tens of seconds while
// CoreSimulator boots, including when discovering other platforms.
func HostProcessArgs(ctx context.Context, ps, name, columns string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	raw, err := Run(ctx, Command{
		Tool: "/usr/bin/pgrep", Args: []string{"-x", "-u", strconv.Itoa(os.Getuid()), name},
	})
	if err == nil {
		pids := strings.Join(strings.Fields(string(raw)), ",")
		raw, err = Run(ctx, Command{Tool: ps, Args: []string{"-ww", "-p", pids, "-o", columns}})
	}
	// Both tools exit 1 with empty output for no matches, including processes
	// that exited between the name lookup and reading the command line.
	var failure *CommandError
	if errors.As(err, &failure) && failure.ExitCode == 1 && failure.ContextErr == nil &&
		len(failure.Stdout) == 0 && len(failure.Stderr) == 0 {
		return nil, nil
	}
	return raw, err
}

// dropHDCDiagnosticLines removes whole lines carrying the hdc client's own
// warning marker. The marker substring never appears in legitimate device
// output, and removing the whole line is correct because the warning occupies
// its own line after the device's trailing newline.
func dropHDCDiagnosticLines(raw []byte) []byte {
	const marker = "FreeChannelContinue handle->data is nullptr"
	if !bytes.Contains(raw, []byte(marker)) {
		return raw
	}
	var kept bytes.Buffer
	kept.Grow(len(raw))
	start := 0
	for start <= len(raw) {
		end := bytes.IndexByte(raw[start:], '\n')
		var line []byte
		var next int
		if end < 0 {
			line = raw[start:]
			next = len(raw) + 1
		} else {
			line = raw[start : start+end+1]
			next = start + end + 1
		}
		if !bytes.Contains(line, []byte(marker)) {
			kept.Write(line)
		}
		if next > len(raw) {
			break
		}
		start = next
	}
	return kept.Bytes()
}

type AgentRegistry struct {
	Root      string
	Workspace func(context.Context, string) (contracts.Workspace, error)
	Processes *ManagedProcesses
	// reprepare rebuilds one dead runner; nil disables recovery for platforms
	// whose carrier cannot die this way. recovering holds the per-device
	// singleflight so concurrent callers share one rebuild.
	reprepare  RunnerDeathRepreparer
	recovering sync.Map
	mu         sync.RWMutex
	agents     map[string]*Agent
	forwards   forwardOwner
}

// ExecuteDiagnostic sends a device-scoped diagnostic input outside the test
// evidence stream. The caller must allocate command.Sequence from the same
// prepared-device authority used for user inputs; the executor treats every
// execute request as the single mutation lane for its current session.
func (r *AgentRegistry) ExecuteDiagnostic(ctx context.Context, d contracts.Device, command contracts.NativeCommand) (contracts.NativeExecutionReply, error) {
	if command.Sequence == "" {
		return contracts.NativeExecutionReply{}, &TransportError{Cause: errors.New("NATIVE_EXECUTION_SEQUENCE_REQUIRED")}
	}
	if command.RequestID == "" {
		command.RequestID = "diagnostic-" + d.DeviceID + "-" + command.Sequence
	}
	return r.Execute(ctx, d, command)
}

var ErrNativeBindingUnavailable = errors.New("NATIVE_TRANSPORT_NOT_PREPARED")

func NewRegistry() *AgentRegistry {
	return &AgentRegistry{agents: map[string]*Agent{}, Processes: NewProcesses()}
}

// RecordPreparation writes the device marker before the preparation's steps
// create files. A later successful preparation uses it to remove the device's
// superseded directories, including ones left by an earlier Engine process.
func (r *AgentRegistry) RecordPreparation(deviceID, preparationID string) error {
	if r == nil || deviceID == "" || preparationID == "" {
		return errors.New("PREPARATION_DEVICE_REQUIRED")
	}
	dir := filepath.Join(r.Root, "preparations", preparationID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	raw, err := json.Marshal(struct {
		DeviceID string `json:"deviceId"`
	}{DeviceID: deviceID})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "device.json"), raw, 0600)
}

// CompletePreparation removes every earlier directory recorded for deviceID
// once preparationID is ready and bound. The current directory stays.
func (r *AgentRegistry) CompletePreparation(deviceID, preparationID string) {
	if r == nil || deviceID == "" || preparationID == "" {
		return
	}
	root := filepath.Join(r.Root, "preparations")
	entries, err := os.ReadDir(root)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("scan preparation directories", "path", root, "error", err)
		}
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == preparationID {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		if preparationDeviceID(dir) != deviceID {
			continue
		}
		if err := os.RemoveAll(dir); err != nil {
			slog.Warn("remove superseded preparation", "path", dir, "error", err)
		}
	}
}

// preparationDeviceID returns the device recorded by a preparation directory.
// device.json is written when planning; connection.json and run.json cover
// directories created by earlier Engine builds.
func preparationDeviceID(dir string) string {
	for _, name := range []string{"device.json", "connection.json"} {
		var record struct {
			DeviceID string `json:"deviceId"`
		}
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err == nil && json.Unmarshal(raw, &record) == nil && record.DeviceID != "" {
			return record.DeviceID
		}
	}
	// iOS embeds the bootstrap in the xctestrun handed to its runner.
	raw, err := os.ReadFile(filepath.Join(dir, "run.json"))
	if err != nil {
		return ""
	}
	var targets map[string]json.RawMessage
	if json.Unmarshal(raw, &targets) != nil {
		return ""
	}
	for _, targetRaw := range targets {
		var target struct {
			EnvironmentVariables map[string]string `json:"EnvironmentVariables"`
		}
		if json.Unmarshal(targetRaw, &target) != nil {
			continue
		}
		payload, err := base64.StdEncoding.DecodeString(target.EnvironmentVariables["VILOX_CONNECTION_BASE64"])
		if err != nil {
			continue
		}
		var bootstrap struct {
			DeviceID string `json:"deviceId"`
		}
		if json.Unmarshal(payload, &bootstrap) == nil && bootstrap.DeviceID != "" {
			return bootstrap.DeviceID
		}
	}
	return ""
}
func (r *AgentRegistry) Get(d contracts.Device) (*Agent, error) {
	if r == nil {
		return nil, errors.New("NATIVE_TRANSPORT_NOT_PREPARED")
	}
	r.mu.RLock()
	a := r.agents[d.DeviceID]
	r.mu.RUnlock()
	if a == nil || a.launcherExit.Closed() {
		return nil, ErrNativeBindingUnavailable
	}
	return a, nil
}

func (r *AgentRegistry) Bind(d contracts.Device, a *Agent) error {
	if d.DeviceID == "" || a == nil {
		return errors.New("NATIVE_BINDING_DEVICE_REQUIRED")
	}
	a.DeviceID = d.DeviceID
	r.mu.Lock()
	defer r.mu.Unlock()
	old := r.agents[d.DeviceID]
	if old != nil && old != a {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := old.Close(ctx); err != nil {
			return err
		}
	}
	r.agents[d.DeviceID] = a
	return nil
}

func (r *AgentRegistry) Unbind(ctx context.Context, deviceID string) error {
	if r == nil || deviceID == "" {
		return nil
	}
	r.mu.Lock()
	agent := r.agents[deviceID]
	delete(r.agents, deviceID)
	r.mu.Unlock()
	if agent == nil {
		return nil
	}
	return agent.Close(ctx)
}

func (r *AgentRegistry) Execute(ctx context.Context, d contracts.Device, command contracts.NativeCommand) (contracts.NativeExecutionReply, error) {
	if command.Operation == "act" {
		return r.executeAct(ctx, d, command)
	}
	agent, err := r.Get(d)
	if err != nil {
		return contracts.NativeExecutionReply{}, &TransportError{Cause: err}
	}
	deadline, bounded := ctx.Deadline()
	if !bounded {
		return contracts.NativeExecutionReply{}, &TransportError{Cause: errors.New("NATIVE_EXECUTION_DEADLINE_REQUIRED")}
	}
	// Admission and transport lookup have spent the original input budget.
	// The peer owns SDK work until it truly drains, even after this deadline.
	command.TimeoutMs = time.Until(deadline).Milliseconds()
	if command.TimeoutMs < 1 {
		return contracts.NativeExecutionReply{}, &TransportError{Cause: context.DeadlineExceeded}
	}
	var result contracts.NativeExecutionReply
	if err = agent.Call(ctx, "execute", command, &result); err != nil {
		return result, err
	}
	if contracts.Validate("NativeExecutionReply", result) != nil || result.RequestID != command.RequestID || result.SessionID != command.SessionID {
		return result, errors.New("NATIVE_EXECUTION_REPLY_INVALID")
	}
	return result, nil
}

// StopSession asks the runner to cooperatively stop its in-flight SDK work.
// The peer holds the single execution slot until that work drains; this is
// the only Engine-side signal that starts that drain after the caller has
// abandoned its transport wait. Returns the resulting session state.
func (r *AgentRegistry) StopSession(ctx context.Context, d contracts.Device) (string, error) {
	agent, err := r.Get(d)
	if err != nil {
		return "", err
	}
	var result contracts.NativeSessionStopResult
	if err := agent.Call(ctx, "session/stop", contracts.NativeSessionRequest{SessionID: d.SessionID}, &result); err != nil {
		return "", err
	}
	return result.State, nil
}

// OpenSession replaces a stopped execution session and returns the runner's
// new hello. The returned session identity must be written back into the
// prepared device state before any later input is dispatched.
func (r *AgentRegistry) OpenSession(ctx context.Context, d contracts.Device) (contracts.NativeHello, error) {
	agent, err := r.Get(d)
	if err != nil {
		return contracts.NativeHello{}, err
	}
	var hello contracts.NativeHello
	if err := agent.Call(ctx, "session/open", contracts.NativeSessionRequest{SessionID: d.SessionID}, &hello); err != nil {
		return contracts.NativeHello{}, err
	}
	if err := ValidateHello(hello, d); err != nil {
		return contracts.NativeHello{}, err
	}
	if hello.Session.State != "idle" {
		return contracts.NativeHello{}, errors.New("NATIVE_SESSION_NOT_IDLE")
	}
	return hello, nil
}

// DefaultHTTPProxy reads the device's default-network HTTP proxy fact from the
// pinned native connection, mirroring the app-context read: settle only
// observation conflicts, then require the response to belong to this
// prepared device and session.
func (r *AgentRegistry) DefaultHTTPProxy(ctx context.Context, d contracts.Device) (contracts.NativeDefaultHTTPProxy, error) {
	var empty contracts.NativeDefaultHTTPProxy
	agent, err := r.Get(d)
	if err != nil {
		return empty, err
	}
	params := contracts.NativeSessionRequest{SessionID: d.SessionID}
	if contracts.Validate("NativeSessionRequest", params) != nil {
		return empty, errors.New("invalid native default-http-proxy request")
	}
	deadline := time.Now().Add(ObserveSettleWindow)
	var current contracts.NativeDefaultHTTPProxy
	for {
		err := agent.Call(ctx, "default-http-proxy", params, &current)
		if err == nil {
			break
		}
		if err := SettleObservationConflict(ctx, deadline, err); err != nil {
			return empty, err
		}
	}
	// Agent.Call validates and decodes the native wire shape exactly once.
	if current.DeviceID != d.DeviceID || current.SessionID != d.SessionID {
		return empty, errors.New("native default-http-proxy response does not match the prepared device")
	}
	return current, nil
}

// DrainSession waits for the runner's execution slot to empty after a stop.
// It polls the session status with short control reads until the peer reports
// the terminal stopped state, the ctx deadline expires, or the peer
// disappears. Polling a terminal fact the runner itself reports is not a
// retry loop: an in-flight SDK call has no alternative completion channel once
// its caller is gone.
func (r *AgentRegistry) DrainSession(ctx context.Context, d contracts.Device) error {
	return r.waitSession(ctx, d, "stopping", "stopped")
}

func (r *AgentRegistry) waitSession(ctx context.Context, d contracts.Device, pending, done string) error {
	agent, err := r.Get(d)
	if err != nil {
		return err
	}
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		var status contracts.NativeExecutionStatus
		if err := agent.Call(ctx, "session/status", contracts.NativeSessionRequest{SessionID: d.SessionID}, &status); err != nil {
			return err
		}
		if status.SessionID != d.SessionID {
			return errors.New("NATIVE_SESSION_CHANGED")
		}
		switch status.State {
		case done:
			return nil
		case pending:
		default:
			return errors.New("NATIVE_SESSION_STATUS_INVALID")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (r *AgentRegistry) Observe(ctx context.Context, d contracts.Device, projection contracts.ObservationProjection, options CaptureOptions) (RawObservation, error) {
	if options.WaitForReadIdle {
		if err := r.waitSession(ctx, d, "running", "idle"); err != nil {
			return RawObservation{}, err
		}
	}
	// Reads are idempotent, so a runner proven dead justifies exactly one
	// transparent retry against the rebuilt session. Callers inside a run
	// still reject the retried frame at session validation — their evidence
	// must belong to the session the case started with — and pay nothing but
	// the recovery latency on this once-per-death path.
	observe := func(device contracts.Device) (RawObservation, error) {
		agent, err := r.Get(device)
		if err != nil {
			return RawObservation{}, err
		}
		var result RawObservation
		request := contracts.NativeObservationRequest{SessionID: device.SessionID, Projection: projection, FollowForeground: options.FollowForeground}
		err = agent.Call(ctx, "observe", request, &result)
		if err == nil && result.Projection != projection {
			err = observationFailure(observationResponseInvalid, errors.New("NATIVE_OBSERVATION_PROJECTION_MISMATCH"))
		}
		return result, err
	}
	result, err := observe(d)
	if err == nil || options.ExternalRecovery {
		return result, err
	}
	retryResult := result
	finalErr := r.retryIdempotent(ctx, d, err, func(device contracts.Device) error {
		var retryErr error
		retryResult, retryErr = observe(device)
		return retryErr
	})
	if finalErr == nil {
		return retryResult, nil
	}
	return result, finalErr
}

// CandidateFields returns the platform-specific projection for a visibility
// check. Nested selectors can require fields on ancestors or descendants.
func CandidateFields(selector contracts.Selector, supported ...string) []string {
	wanted := make(map[string]bool)
	var collect func(any)
	collect = func(value any) {
		switch node := value.(type) {
		case map[string]any:
			for key, child := range node {
				wanted[key] = true
				collect(child)
			}
		case []any:
			for _, child := range node {
				collect(child)
			}
		}
	}
	collect(selector)
	wanted["text"] = wanted["text"] || wanted["hasText"] || wanted["hasNotText"]
	fields := []string{"visible"}
	for _, field := range supported {
		if wanted[field] {
			fields = append(fields, field)
		}
	}
	return fields
}

func (r *AgentRegistry) ObserveCandidate(ctx context.Context, d contracts.Device, selector contracts.Selector, fields []string, options ...CaptureOptions) (RawObservation, error) {
	followForeground := false
	if len(options) != 0 {
		followForeground = options[0].FollowForeground
	}
	observe := func(device contracts.Device) (RawObservation, error) {
		agent, err := r.Get(device)
		if err != nil {
			return RawObservation{}, err
		}
		request := contracts.NativeCandidateRequest{SessionID: device.SessionID, Fields: fields, Selectors: []contracts.Selector{selector}, FollowForeground: followForeground}
		var result contracts.NativeCandidate
		if err = agent.Call(ctx, "candidate", request, &result); err != nil {
			return RawObservation{}, err
		}
		return RawObservation{
			Projection: contracts.ObserveTree, CaptureSeq: result.CaptureSeq, SessionID: result.SessionID,
			AppContext: result.AppContext, Viewport: result.Viewport, Tree: result.Tree, TreeStructure: result.TreeStructure,
			TreeComplete: &result.TreeComplete, KeyboardVisible: result.KeyboardVisible,
		}, nil
	}
	result, err := observe(d)
	if err == nil {
		return result, nil
	}
	retryResult := result
	finalErr := r.retryIdempotent(ctx, d, err, func(device contracts.Device) error {
		var retryErr error
		retryResult, retryErr = observe(device)
		return retryErr
	})
	if finalErr == nil {
		return retryResult, nil
	}
	return result, finalErr
}
func (a *Agent) Close(ctx context.Context) error {
	a.mu.Lock()
	a.closed = true
	a.cancel()
	if a.closeClient != nil {
		a.closeClient()
	} else {
		a.Control.CloseIdleConnections()
		a.Read.CloseIdleConnections()
		a.InputClient.CloseIdleConnections()
	}
	a.mu.Unlock()
	done := make(chan struct{})
	go func() { a.calls.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
