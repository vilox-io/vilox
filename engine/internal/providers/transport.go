package providers

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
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

func NewAgent(endpoint string, ca, cert, key []byte, serverName string) (*Agent, error) {
	u, e := url.Parse(endpoint)
	if e != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("native endpoint requires explicit HTTPS identity")
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return nil, errors.New("invalid pinned native CA")
	}
	pair, e := tls.X509KeyPair(cert, key)
	if e != nil {
		return nil, e
	}
	client := func(limit int) *http.Client {
		return &http.Client{Transport: &http.Transport{Proxy: nil, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, Certificates: []tls.Certificate{pair}, ServerName: serverName}, DisableKeepAlives: true, MaxConnsPerHost: limit, TLSHandshakeTimeout: 5 * time.Second}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	root, cancel := context.WithCancel(context.Background())
	return &Agent{root: root, cancel: cancel, BaseURL: strings.TrimRight(endpoint, "/"), Control: client(2), Read: client(2), InputClient: client(1)}, nil

}
func (a *Agent) Call(ctx context.Context, method string, in, out any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return errors.New("NATIVE_BINDING_CLOSED")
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
		return e
	}
	r, e := http.NewRequestWithContext(ctx, http.MethodPost, a.BaseURL+"/v1/"+method, bytes.NewReader(b))
	if e != nil {
		return e
	}
	r.GetBody = nil
	r.Header.Set("Content-Type", "application/json")
	client := a.Control
	if method == "input" {
		client = a.InputClient
	} else if method == "observe" {
		client = a.Read
	}
	resp, e := client.Do(r)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	body, e := io.ReadAll(io.LimitReader(resp.Body, 8<<20+1))
	if e != nil {
		return e
	}
	if len(body) > 8<<20 {
		return errors.New("native response too large")
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("native %s: status %d", method, resp.StatusCode)
	}
	return json.Unmarshal(body, out)
}

type Command struct {
	Tool    string
	Args    []string
	Stdin   []byte
	Timeout time.Duration
}
type limitedBuffer struct {
	bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if b.Len() < b.limit {
		keep := b.limit - b.Len()
		if keep > n {
			keep = n
		}
		b.Buffer.Write(p[:keep])
	}
	return n, nil
}

// Tool stderr is not returned: SDKs may echo provisioning secrets or signed settings.
func Run(ctx context.Context, c Command) ([]byte, error) {
	if c.Timeout == 0 {
		c.Timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.Tool, c.Args...)
	cmd.Stdin = bytes.NewReader(c.Stdin)
	var out limitedBuffer
	out.limit = 4 << 20
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	for _, v := range os.Environ() {
		n := strings.ToLower(strings.SplitN(v, "=", 2)[0])
		if n == "http_proxy" || n == "https_proxy" || n == "all_proxy" || n == "no_proxy" {
			continue
		}
		cmd.Env = append(cmd.Env, v)
	}
	if e := cmd.Run(); e != nil {
		return nil, fmt.Errorf("%s failed (%T); inspect scoped platform diagnostics", c.Tool, e)
	}
	return out.Bytes(), nil
}

type AgentRegistry struct {
	InstanceID string
	Root       string
	Workspace  func(context.Context, string) (contracts.Workspace, error)
	Processes  *ManagedProcesses
	mu         sync.RWMutex
	agents     map[string]*Agent
	Keys       privacy.KeyStore
}

func NewRegistry(keys privacy.KeyStore) *AgentRegistry {
	return &AgentRegistry{InstanceID: randomID(), agents: map[string]*Agent{}, Keys: keys, Processes: NewProcesses()}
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
