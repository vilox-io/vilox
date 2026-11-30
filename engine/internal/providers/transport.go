package providers

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/executiontrace"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Native reads have one end-to-end deadline, including platform metadata.
// A caller's earlier deadline always wins.
const NativeReadTimeout = 10 * time.Second

// TransportError reports observed request writes, not a guessed SDK result.
// An interrupted write is never retried by the transport.
type TransportError struct {
	Written bool
	Cause   error
}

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
	DeviceID    string
	generation  string
	// Frozen preparation fact, assigned before registry publication. Session
	// replacement within that preparation does not change its Android user.
	AndroidUserID string
	// The native bootstrap owner survives control-session and carrier replacement.
	ConfigurationPreparationID string
}

// Generation belongs to a verified, admitted logical control binding. HTTP
// socket churn and session/open leave this Agent and its generation intact.
func (a *Agent) ConnectionGeneration() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.generation
}

// Control receipts have a separate, bounded lifetime from an authored action.
// This budget never grants more native readiness, input, or verification time.
const nativeControlTimeout = 3 * time.Second

// The endpoint is derived by the platform adapter from an owned debug forward
// or the paired CoreDevice tunnel. Arbitrary LAN endpoints are never accepted.
func NewAgent(endpoint string) (*Agent, error) {
	return NewAgentWithDialer(endpoint, nil)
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
	client := func(limit int, keepAlive bool) *http.Client {
		dialer := dial
		if dialer == nil {
			dialer = (&net.Dialer{}).DialContext
		}
		trackedDial := func(ctx context.Context, network, address string) (net.Conn, error) {
			conn, err := dialer(ctx, network, address)
			if err != nil {
				return nil, err
			}
			return &trackedNativeConn{Conn: conn}, nil
		}
		return &http.Client{Transport: &http.Transport{Proxy: nil, DialContext: trackedDial, DisableKeepAlives: !keepAlive, MaxConnsPerHost: limit, MaxIdleConns: limit, MaxIdleConnsPerHost: limit, IdleConnTimeout: 20 * time.Second}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	root, cancel := context.WithCancel(context.Background())
	return &Agent{root: root, cancel: cancel, BaseURL: endpoint, Control: client(2, true), Read: client(2, false), InputClient: client(1, true)}, nil
}

func networkCaptureShapes(method string) (request, response string) {
	switch method {
	case "network-capture/trust":
		return "NativeCaptureTrustRequest", "NativeCaptureTrustResult"
	case "network-capture/certificate-material":
		return "NativeHarmonyCertificateMaterialRequest", "NativeHarmonyCertificateResult"
	case "network-capture/certificate-read", "network-capture/certificate-query":
		return "NativeHarmonyCertificateReadRequest", "NativeHarmonyCertificateResult"
	case "network-capture/configuration-restore":
		return "NativeIOSConfigurationRestoreRequest", "NativeIOSConfigurationRestoreResult"
	case "network-capture/routing":
		return "NativeNetworkCaptureRoutingRequest", "NativeNetworkCaptureRoutingResult"
	case "network-capture/prepare":
		return "NativeNetworkCapturePrepareRequest", "NativeNetworkCaptureResult"
	case "network-capture/consent", "network-capture/start":
		return "NativeNetworkCaptureMutationRequest", "NativeNetworkCaptureResult"
	case "network-capture/stop":
		return "NativeNetworkCaptureStopRequest", "NativeNetworkCaptureResult"
	case "network-capture/status":
		return "NativeNetworkCaptureStatusRequest", "NativeNetworkCaptureResult"
	case "network-capture/events":
		return "NativeNetworkCaptureEventsRequest", "NativeNetworkCaptureEventsResult"
	// Harmony and iOS expose these distinct current canonical source paths.
	case "network-capture/fence":
		return "NativeNetworkCaptureSourceFenceRequest", "NativeNetworkCaptureSourceFenceResult"
	case "network-capture/retire-source":
		return "NativeNetworkCaptureSourceRetirementRequest", "NativeNetworkCaptureResult"
	case "network-capture/source-fence":
		return "NativeIOSPacketSourceFenceRequest", "NativeIOSPacketSourceFenceResult"
	case "network-capture/source-observe":
		return "NativeIOSPacketSourceObserveRequest", "NativeIOSPacketSourceObserveResult"
	case "network-capture/source-events":
		return "NativeIOSPacketSourceEventsRequest", "NativeNetworkCaptureEventsResult"
	case "network-capture/source-retirement":
		return "NativeIOSPacketSourceRetirementRequest", "NativeNetworkCaptureResult"
	}
	return "", ""
}

func (a *Agent) Call(ctx context.Context, method string, in, out any) error {
	captureRequest, captureResponse := networkCaptureShapes(method)
	qualification := method == "session/open"
	if request, ok := in.(contracts.NativeHelloRequest); method == "hello" && ok {
		qualification = request.VerifySDK
	}
	if captureRequest != "" && contracts.Validate(captureRequest, in) != nil {
		return &TransportError{Cause: &ProtocolError{Code: "NATIVE_REQUEST_SHAPE_INVALID"}}
	}
	read := method == "observe" || method == "candidate" || method == "app-context"
	captureWait := false
	if request, ok := in.(contracts.NativeNetworkCaptureStatusRequest); method == "network-capture/status" && ok {
		captureWait = request.WaitForSettlement
	}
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
			slog.WarnContext(ctx, "Native read failed", attributes...)
			return observationFailure(code, err)
		}
		return err
	}
	if err := ctx.Err(); err != nil {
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
	if method == "session/status" || method == "session/stop" {
		budget = nativeControlTimeout
	}
	// Capture owns its caller deadline and the Engine's already frozen stop
	// budget. UI read/control caps cannot replace either of those facts.
	if method != "execute" && method != "act" && method != "act/query" && captureRequest == "" {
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
	if id := executiontrace.TraceID(ctx); id != "" {
		r.Header.Set("X-Vilox-Trace-ID", id)
	}
	if read || captureWait {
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
	} else if read || captureWait {
		client = a.Read
	}
	resp, e := client.Do(r)
	if e != nil {
		return fail(observationTransportFailed, &TransportError{Written: write.bytes.Load() > 0, Cause: e})
	}
	defer resp.Body.Close()
	limit := int64(8 << 20)
	if (read || captureRequest != "") && resp.StatusCode != http.StatusOK {
		limit = 4096
	}
	readBody := executiontrace.Stage(ctx, "native.response_body")
	body, e := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	readBody()
	if e != nil {
		return fail(observationTransportFailed, &TransportError{Written: true, Cause: e})
	}
	if int64(len(body)) > limit {
		if captureRequest != "" && resp.StatusCode != http.StatusOK {
			slog.WarnContext(ctx, "Native capture HTTP response rejected", "deviceId", a.DeviceID,
				"method", method, "httpStatus", resp.StatusCode, "responseCode", "NATIVE_RESPONSE_TOO_LARGE")
			return &ProtocolError{Code: "NATIVE_RESPONSE_TOO_LARGE", Cause: fmt.Errorf("native %s: status %d", method, resp.StatusCode)}
		}
		return fail(observationResponseInvalid, &ProtocolError{Code: "NATIVE_RESPONSE_TOO_LARGE"})
	}
	if resp.StatusCode != 200 {
		if read {
			return decodeReadFailure(resp, body, method)
		}
		if qualification && contracts.Validate("NativeQualificationError", json.RawMessage(body)) == nil {
			var failure contracts.NativeQualificationError
			if json.Unmarshal(body, &failure) == nil && failure.Method == method {
				return &ProtocolError{Code: failure.Code}
			}
		}
		var cause error = fmt.Errorf("native %s: status %d", method, resp.StatusCode)
		if captureRequest != "" {
			code := nativeCaptureFailureCode(resp, body, method)
			if code != "" {
				cause = &CodedCause{Code: code, Cause: cause}
			}
			slog.WarnContext(ctx, "Native capture HTTP response rejected", "deviceId", a.DeviceID,
				"method", method, "httpStatus", resp.StatusCode, "nativeCode", code)
		}
		return &ProtocolError{Code: "NATIVE_HTTP_RESPONSE_INVALID", Cause: cause}
	}
	shape := map[string]string{
		"hello": "NativeHello", "session/open": "NativeHello", "session/status": "NativeExecutionStatus",
		"session/stop": "NativeSessionStopResult", "execute": "NativeExecutionReply",
		"preparation/dispose": "NativePreparationDisposeResult",
		"act":                 "NativeActResult", "act/query": "NativeActQueryResult",
		"candidate": "NativeCandidate", "app-context": "NativeAppContext",
	}[method]
	if captureResponse != "" {
		shape = captureResponse
	}
	defer executiontrace.Stage(ctx, "native.validate_decode")()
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
	return nil
}

// Current capture producers return either {code} or {code, method}. A method
// supplied by the native peer must identify this exact call. Retain only the
// bounded diagnostic, never arbitrary response fields or content.
func nativeCaptureFailureCode(response *http.Response, body []byte, expectedMethod string) string {
	media, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		return ""
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return ""
	}
	var code string
	seenCode, seenMethod := false, false
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return ""
		}
		switch key {
		case "code":
			if seenCode || decoder.Decode(&code) != nil || !publicCauseCode.MatchString(code) {
				return ""
			}
			seenCode = true
		case "method":
			var method string
			if seenMethod || decoder.Decode(&method) != nil || method != expectedMethod {
				return ""
			}
			seenMethod = true
		default:
			return ""
		}
	}
	if !seenCode {
		return ""
	}
	if token, err = decoder.Token(); err != nil || token != json.Delim('}') {
		return ""
	}
	if _, err = decoder.Token(); err != io.EOF {
		return ""
	}
	return code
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
	if filepath.Base(tool) == "hdc" {
		// Harmony's hdc control multiplexes every operation through one local
		// server. Keep Vilox off the default server so another vendor control
		// stack cannot become the implicit owner of device state. The endpoint is
		// loopback-only and affects only this process invocation.
		args = append([]string{"-s", HarmonyHDCServerEndpoint()}, args...)
	}
	cmd := exec.CommandContext(ctx, tool, args...)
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
	InstanceID string
	Root       string
	Workspace  func(context.Context, string) (contracts.Workspace, error)
	Processes  *ManagedProcesses
	mu         sync.RWMutex
	agents     map[string]*Agent
}

var ErrNativeBindingUnavailable = errors.New("NATIVE_TRANSPORT_NOT_PREPARED")

func NewRegistry() *AgentRegistry {
	return &AgentRegistry{InstanceID: randomID(), agents: map[string]*Agent{}, Processes: NewProcesses()}
}
func (r *AgentRegistry) Get(d contracts.Device) (*Agent, error) {
	if r == nil {
		return nil, errors.New("NATIVE_TRANSPORT_NOT_PREPARED")
	}
	r.mu.RLock()
	a := r.agents[bindingKey(d)]
	r.mu.RUnlock()
	if a == nil {
		return nil, ErrNativeBindingUnavailable
	}
	return a, nil
}

// ReadCaptureTrust uses the exact current native binding. It cannot launch
// an App, change system trust, or take ownership of the execution session.
func (r *AgentRegistry) ReadCaptureTrust(ctx context.Context, d contracts.Device, q contracts.NativeCaptureTrustRequest) (bool, error) {
	a, err := r.Get(d)
	if err != nil {
		return false, err
	}
	if a.ConfigurationPreparationID == "" || d.ConnectionGeneration == "" || a.ConnectionGeneration() != d.ConnectionGeneration {
		return false, errors.New("NETWORK_CAPTURE_TRUST_BINDING_CHANGED")
	}
	q.DeviceID = d.DeviceID
	q.PreparationID = a.ConfigurationPreparationID
	var result contracts.NativeCaptureTrustResult
	ctx, cancel := context.WithTimeout(ctx, nativeControlTimeout)
	defer cancel()
	if err = a.Call(ctx, "network-capture/trust", q, &result); err != nil {
		return false, err
	}
	if result.DeviceID != q.DeviceID || result.PreparationID != q.PreparationID || result.CaSha256 != q.CaSha256 {
		return false, errors.New("NETWORK_CAPTURE_TRUST_REPLY_MISMATCH")
	}
	if current, err := r.Get(d); err != nil || current != a || a.ConnectionGeneration() != d.ConnectionGeneration {
		return false, errors.New("NETWORK_CAPTURE_TRUST_BINDING_CHANGED")
	}
	return result.TrustVerified, nil
}

func bindingKey(d contracts.Device) string {
	return d.DeviceID + "/" + d.PreparationID
}
func (r *AgentRegistry) Bind(d contracts.Device, a *Agent) error {
	if d.DeviceID == "" || d.PreparationID == "" || d.SessionID == "" {
		return errors.New("NATIVE_BINDING_IDENTITY_REQUIRED")
	}
	r.mu.Lock()
	key := bindingKey(d)
	old := r.agents[key]
	if old == nil {
		a.mu.Lock()
		a.generation = randomID()
		a.mu.Unlock()
		r.agents[key] = a
	}
	r.mu.Unlock()
	if old != nil && old != a {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		return errors.Join(errors.New("NATIVE_BINDING_ALREADY_EXISTS"), a.Close(ctx))
	}
	return nil
}

// Replace publishes a newly verified connection to the same executor. Closing
// the old host streams does not stop or reissue work in the native executor.
func (r *AgentRegistry) Replace(ctx context.Context, d contracts.Device, agent *Agent) error {
	if d.DeviceID == "" || d.PreparationID == "" || d.SessionID == "" || agent == nil {
		return errors.New("NATIVE_BINDING_IDENTITY_REQUIRED")
	}
	key := bindingKey(d)
	r.mu.RLock()
	old := r.agents[key]
	r.mu.RUnlock()
	if old != nil && old != agent {
		if err := old.Close(ctx); err != nil {
			return err
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.agents[key] != old {
		return errors.New("NATIVE_BINDING_CHANGED")
	}
	if old != agent {
		agent.mu.Lock()
		agent.generation = randomID()
		agent.mu.Unlock()
	}
	r.agents[key] = agent
	return nil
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
func (r *AgentRegistry) SessionStatus(ctx context.Context, d contracts.Device) (contracts.NativeExecutionStatus, error) {
	var result contracts.NativeExecutionStatus
	err := r.sessionCall(ctx, d, "session/status", "NativeExecutionStatus", &result)
	if err == nil && result.SessionID != d.SessionID {
		err = ErrNativeControlIdentityChanged
	}
	return result, err
}
func (r *AgentRegistry) StopSession(ctx context.Context, d contracts.Device) (contracts.NativeSessionStopResult, error) {
	var result contracts.NativeSessionStopResult
	err := r.sessionCall(ctx, d, "session/stop", "NativeSessionStopResult", &result)
	if err == nil && result.SessionID != d.SessionID {
		err = ErrNativeControlIdentityChanged
	}
	return result, err
}
func (r *AgentRegistry) OpenSession(ctx context.Context, d contracts.Device) (contracts.NativeHello, error) {
	var result contracts.NativeHello
	err := r.sessionCall(ctx, d, "session/open", "NativeHello", &result)
	if err == nil {
		err = ValidateHello(result, d)
		if err == nil && result.Session.SessionID == d.SessionID {
			err = errors.New("NATIVE_SESSION_NOT_REPLACED")
		}
	}
	return result, err
}
func (r *AgentRegistry) sessionCall(ctx context.Context, d contracts.Device, method, shape string, out any) error {
	agent, err := r.Get(d)
	if err != nil {
		return err
	}
	if err = agent.Call(ctx, method, contracts.NativeSessionRequest{SessionID: d.SessionID}, out); err != nil {
		return err
	}
	if err = contracts.Validate(shape, out); err != nil {
		return errors.New("NATIVE_SESSION_RESPONSE_INVALID")
	}
	return nil
}
func (r *AgentRegistry) Observe(ctx context.Context, d contracts.Device, projection contracts.ObservationProjection, options CaptureOptions) (RawObservation, error) {
	agent, err := r.Get(d)
	if err != nil {
		return RawObservation{}, err
	}
	var result RawObservation
	request := contracts.NativeObservationRequest{SessionID: d.SessionID, Projection: projection}
	for _, field := range options.Fields {
		if field == "clickable" {
			request.Fields = []string{"clickable"}
			break
		}
	}
	err = agent.Call(ctx, "observe", request, &result)
	if err == nil && result.Projection != projection {
		err = observationFailure(observationResponseInvalid, errors.New("NATIVE_OBSERVATION_PROJECTION_MISMATCH"))
	}
	return result, err
}
func (r *AgentRegistry) ObserveCandidate(ctx context.Context, d contracts.Device, options CaptureOptions) (contracts.NativeCandidate, error) {
	agent, err := r.Get(d)
	if err != nil {
		return contracts.NativeCandidate{}, observationFailure(observationBindingFailed, err)
	}
	var result contracts.NativeCandidate
	if err = agent.Call(ctx, "candidate", contracts.NativeCandidateRequest{SessionID: d.SessionID, Fields: options.CandidateFields(), Selectors: append([]contracts.Selector{}, options.Selectors...)}, &result); err == nil {
		if err = ValidateCandidate(result, d, options); err != nil {
			err = observationFailure(observationValidationFailed, err)
		}
	}
	return result, err
}

func (a *Agent) Close(ctx context.Context) error {
	a.mu.Lock()
	a.closed = true
	a.cancel()
	a.Control.CloseIdleConnections()
	a.Read.CloseIdleConnections()
	a.InputClient.CloseIdleConnections()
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
func (r *AgentRegistry) CloseBinding(ctx context.Context, d contracts.Device) error {
	r.mu.Lock()
	key := bindingKey(d)
	agent := r.agents[key]
	delete(r.agents, key)
	r.mu.Unlock()
	if agent == nil {
		return nil
	}
	return agent.Close(ctx)
}
