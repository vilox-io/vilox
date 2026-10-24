package providers

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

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
}

// The endpoint is derived by the platform adapter from an owned debug forward
// or the paired CoreDevice tunnel. Arbitrary LAN endpoints are never accepted.
func NewAgent(endpoint string) (*Agent, error) {
	u, e := url.Parse(endpoint)
	if e != nil || u.Scheme != "http" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Port() == "" {
		return nil, errors.New("NATIVE_DEBUG_CARRIER_ENDPOINT_REQUIRED")
	}
	ip := net.ParseIP(u.Hostname())
	if ip == nil || !(ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()) {
		return nil, errors.New("NATIVE_DEBUG_CARRIER_ENDPOINT_REQUIRED")
	}
	client := func(limit int) *http.Client {
		return &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true, MaxConnsPerHost: limit}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	root, cancel := context.WithCancel(context.Background())
	return &Agent{root: root, cancel: cancel, BaseURL: endpoint, Control: client(2), Read: client(2), InputClient: client(1)}, nil
}
func (a *Agent) Call(ctx context.Context, method string, in, out any) error {
	read := method == "observe" || method == "candidate"
	fail := func(code observationFailureCode, err error) error {
		if read {
			return observationFailure(code, err)
		}
		return err
	}
	if err := ctx.Err(); err != nil {
		return fail(observationTransportFailed, err)
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return fail(observationTransportFailed, errors.New("NATIVE_BINDING_CLOSED"))
	}
	a.calls.Add(1)
	a.mu.Unlock()
	defer a.calls.Done()
	bound, cancelBinding := context.WithCancel(a.root)
	stopCaller := context.AfterFunc(ctx, cancelBinding)
	defer stopCaller()
	defer cancelBinding()
	ctx = bound
	budget := 10 * time.Second
	if method == "fence" || method == "journal" {
		budget = 3 * time.Second
	}
	if method != "input" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, budget)
		defer cancel()
	}
	b, e := json.Marshal(in)
	if e != nil {
		return fail(observationRequestInvalid, e)
	}
	r, e := http.NewRequestWithContext(ctx, http.MethodPost, a.BaseURL+"/v1/"+method, bytes.NewReader(b))
	if e != nil {
		return fail(observationRequestInvalid, e)
	}
	r.GetBody = nil
	r.Header.Set("Content-Type", "application/json")
	if read || method == "app-context" {
		// This internal read contract keeps the request stream open until the
		// response. A peer FIN then explicitly abandons the read, rather than
		// being mistaken for a generic HTTP client's legitimate half-close.
		r.Header.Set("X-Vilox-Read-Lifetime", "connection")
	}
	client := a.Control
	if method == "input" {
		client = a.InputClient
	} else if read {
		client = a.Read
	}
	resp, e := client.Do(r)
	if e != nil {
		return fail(observationTransportFailed, e)
	}
	defer resp.Body.Close()
	limit := int64(8 << 20)
	if read && resp.StatusCode != http.StatusOK {
		limit = 4096
	}
	body, e := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if e != nil {
		return fail(observationTransportFailed, e)
	}
	if int64(len(body)) > limit {
		return fail(observationResponseInvalid, errors.New("native response too large"))
	}
	if resp.StatusCode != 200 {
		if read {
			return decodeReadFailure(resp, body, method)
		}
		if method == "input" {
			return decodeInputRejection(resp.StatusCode, body, in)
		}
		return fmt.Errorf("native %s: status %d", method, resp.StatusCode)
	}
	if method == "candidate" && contracts.Validate("NativeCandidate", json.RawMessage(body)) != nil {
		return fail(observationValidationFailed, errors.New("NATIVE_CANDIDATE_SHAPE_INVALID"))
	}
	if e = json.Unmarshal(body, out); e != nil {
		return fail(observationDecodeFailed, e)
	}
	return nil
}

type Command struct {
	Tool        string
	Args        []string
	Stdin       []byte
	Timeout     time.Duration
	OutputLimit int // Default 4 MiB; explicit complete inventories may use up to 32 MiB.
}

var ErrCommandOutputLimit = errors.New("PLATFORM_COMMAND_OUTPUT_LIMIT_EXCEEDED")

// CommandError retains process diagnostics for scoped internal inspection.
// Its public text never includes command arguments or process output.
type CommandError struct {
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
	cmd := exec.CommandContext(ctx, c.Tool, c.Args...)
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
		failure := &CommandError{ExitCode: -1, ContextErr: ctx.Err(), Stdout: out.data.Bytes(), Stderr: diagnostic.data.Bytes(), OutputComplete: !out.overflow && !diagnostic.overflow, cause: e}
		if cmd.ProcessState != nil {
			failure.ExitCode = cmd.ProcessState.ExitCode()
			if status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
				failure.Signal = status.Signal()
			}
		}
		return nil, failure
	}
	if out.overflow {
		return nil, &CommandError{ExitCode: 0, cause: ErrCommandOutputLimit}
	}
	return out.data.Bytes(), nil
}

type AgentRegistry struct {
	InstanceID string
	Root       string
	Workspace  func(context.Context, string) (contracts.Workspace, error)
	Processes  *ManagedProcesses
	mu         sync.RWMutex
	agents     map[string]*Agent
}

func NewRegistry() *AgentRegistry {
	return &AgentRegistry{InstanceID: randomID(), agents: map[string]*Agent{}, Processes: NewProcesses()}
}
func (r *AgentRegistry) Get(d contracts.Device) (*Agent, error) {
	r.mu.RLock()
	a := r.agents[bindingKey(d)]
	r.mu.RUnlock()
	if a == nil {
		return nil, errors.New("native endpoint not prepared; no fallback transport")
	}
	return a, nil
}
func bindingKey(d contracts.Device) string {
	return d.DeviceID + "/" + d.ControllerBinding + "/" + d.ProviderInstance + "/" + d.JournalInstanceID + "/" + d.ConnectionGeneration
}
func (r *AgentRegistry) Bind(d contracts.Device, a *Agent) error {
	if d.DeviceID == "" || d.ControllerBinding == "" || d.ProviderInstance == "" || d.JournalInstanceID == "" {
		return errors.New("NATIVE_BINDING_IDENTITY_REQUIRED")
	}
	r.mu.Lock()
	key := bindingKey(d)
	old := r.agents[key]
	if old == nil {
		r.agents[key] = a
	}
	r.mu.Unlock()
	if old != nil && old != a {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		return a.Close(ctx)
	}
	return nil
}
func (r *AgentRegistry) Input(ctx context.Context, d contracts.Device, c contracts.NativeCommand) (contracts.Receipt, error) {
	a, e := r.Get(d)
	if e != nil {
		return contracts.Receipt{}, e
	}
	var receipt contracts.Receipt
	e = a.Call(ctx, "input", c, &receipt)
	return receipt, e
}
func (r *AgentRegistry) Observe(ctx context.Context, d contracts.Device) (RawObservation, error) {
	a, e := r.Get(d)
	if e != nil {
		return RawObservation{}, e
	}
	var o RawObservation
	e = a.Call(ctx, "observe", map[string]any{"epoch": d.Epoch, "controllerBinding": d.ControllerBinding}, &o)
	return o, e
}

func (r *AgentRegistry) ObserveCandidate(ctx context.Context, d contracts.Device) (contracts.NativeCandidate, error) {
	a, err := r.Get(d)
	if err != nil {
		return contracts.NativeCandidate{}, observationFailure(observationBindingFailed, err)
	}
	var candidate contracts.NativeCandidate
	err = a.Call(ctx, "candidate", map[string]any{"epoch": d.Epoch, "controllerBinding": d.ControllerBinding}, &candidate)
	if err == nil {
		err = ValidateCandidate(candidate, d)
		if err != nil {
			err = observationFailure(observationValidationFailed, err)
		}
	}
	return candidate, err
}
func (r *AgentRegistry) Fence(ctx context.Context, d contracts.Device, epoch string) (contracts.JournalProof, error) {
	a, e := r.Get(d)
	if e != nil {
		return contracts.JournalProof{}, e
	}
	var p contracts.JournalProof
	e = a.Call(ctx, "fence", map[string]any{"epoch": epoch, "controllerBinding": d.ControllerBinding}, &p)
	return p, e
}
func (r *AgentRegistry) Journal(ctx context.Context, d contracts.Device) (contracts.JournalProof, error) {
	a, e := r.Get(d)
	if e != nil {
		return contracts.JournalProof{}, e
	}
	var p contracts.JournalProof
	e = a.Call(ctx, "journal", map[string]any{"controllerBinding": d.ControllerBinding}, &p)
	return p, e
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
