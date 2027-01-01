package runtimecontrol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/client"
	"github.com/vilox-io/vilox/engine/internal/localipc"
	"github.com/vilox-io/vilox/engine/internal/payload"
)

type Launch struct {
	Paths   Paths
	State   string
	Socket  string
	Payload string
	// StateExplicit records whether the operator named the state directory
	// himself. A default state must not override a socket-only selection.
	StateExplicit bool
	// A source checkout explicitly supplies its binaries/tools. Distribution
	// entry points instead require the immutable installed payload manifest.
	Binary          string
	Node            string
	Worker          string
	Scrcpy          string
	IOSWebInspector string
	WebAssets       string
	WebListen       string
}

// ExplicitSocket reports whether the launch names one instance directly.
// Entry points leave Socket empty unless the operator passed the flag, so a
// non-empty value is always his own selection — even when it happens to be
// the canonical path. The registry record, which describes whichever Engine
// wrote it last, is never consulted for an explicit selection.
func (l Launch) ExplicitSocket() bool {
	return l.Socket != ""
}

// operatorEndpoint is the operator control address of the instance the
// launch names. The CLI is always an operator caller: a restricted socket
// selects the instance and its operator endpoint answers it, while an
// already-operator address is used verbatim so it is never suffixed twice.
func (l Launch) operatorEndpoint() string {
	if strings.HasSuffix(l.Socket, ".operator") {
		return l.Socket
	}
	return client.OperatorSocket(l.Socket)
}

var ErrStateMismatch = errors.New("RUNTIME_STATE_MISMATCH")
var ErrEngineNotStarted = errors.New("ENGINE_NOT_STARTED: no Engine instance has been recorded in this runtime. Run vilox engine start")

// An explicit state constrains both the registry and a named endpoint.
func (l Launch) validateStateTarget(status Status) error {
	if !l.StateExplicit {
		return nil
	}
	state, err := filepath.Abs(l.State)
	if err != nil {
		return err
	}
	if filepath.Clean(status.StateRoot) != filepath.Clean(state) {
		return fmt.Errorf(
			"%w: socket %s serves state %q, this invocation targets %q",
			ErrStateMismatch, status.Socket, status.StateRoot, state,
		)
	}
	return nil
}

// EngineArgs binds every managed entry point to the tools and Studio from
// the same immutable payload. Only a demand start needs a ready socket.
func (l Launch) EngineArgs(readySocket string) []string {
	args := []string{"--state", l.State, "--runtime-root", l.Paths.Root}
	// A fresh daemon owns a socket pair: the spawn argument is always the
	// restricted base path. Naming the operator endpoint selects the same
	// instance for contact, but the process itself must bind the base so its
	// derived operator socket matches what callers dial.
	spawnSocket := strings.TrimSuffix(l.Socket, ".operator")
	for _, pair := range [][2]string{
		{"--ready-socket", readySocket},
		{"--socket", spawnSocket},
		{"--payload-manifest", l.Payload},
		{"--node", l.Node},
		{"--worker", l.Worker},
		{"--scrcpy", l.Scrcpy},
		{"--ios-webinspector", l.IOSWebInspector},
		{"--web-assets", l.WebAssets},
		{"--web-listen", l.WebListen},
	} {
		if pair[1] != "" {
			args = append(args, pair[0], pair[1])
		}
	}
	return args
}

// ResolveInstalled pins the daemon and its companions to one selection.
func (l *Launch) ResolveInstalled(installed Installed) (int64, error) {
	manifest, err := payload.Load(installed.Manifest)
	if err != nil {
		return 0, err
	}
	if manifest.BuildID != installed.BuildID || manifest.Version != installed.Version || manifest.InstallationID != installed.InstallationID {
		return 0, errors.New("RUNTIME_INSTALLED_IDENTITY_INVALID")
	}
	base := filepath.Dir(installed.Manifest)
	l.Payload = installed.Manifest
	l.Binary = filepath.Join(base, "bin", "vilox-engine")
	l.Node = filepath.Join(base, "node/bin/node")
	l.Worker = filepath.Join(base, "worker/dist/runner.js")
	l.Scrcpy = filepath.Join(base, "native/scrcpy-server")
	l.IOSWebInspector = filepath.Join(base, "bin/vilox-ios-webinspector")
	l.WebAssets = filepath.Join(base, "web")
	return manifest.Files["bin/vilox-engine"].Size, nil
}

// The caller holds bootstrap from selection through publication.
func (l *Launch) publishActive(ctx context.Context) error {
	var installed Installed
	if err := l.Paths.Read("active", &installed); err != nil {
		if os.IsNotExist(err) {
			return errors.New("RUNTIME_NOT_INSTALLED")
		}
		return err
	}
	size, err := l.ResolveInstalled(installed)
	if err != nil {
		return err
	}
	l.Binary, err = l.Paths.publishExecutable(ctx, filepath.Dir(l.Payload), size)
	return err
}

func (l *Launch) prepareStart(ctx context.Context, prior Instance) error {
	if l.Binary == "" {
		if err := l.publishActive(ctx); err != nil {
			return err
		}
	}
	if l.WebAssets != "" && l.WebListen == "" {
		// The Engine binds the port. The launcher never probes and releases it.
		l.WebListen = "127.0.0.1:auto"
		if prior.WebURL != "" {
			listen, err := publishedWebListen(prior.WebURL)
			if err != nil {
				return err
			}
			l.WebListen = listen
		}
	}
	return ctx.Err()
}

// ExecActive keeps the login job's PID and launchd restart policy. The
// launcher may be an earlier build. Only the freshly published executable
// receives the manifest and can announce its identity.
func (l Launch) ExecActive(ctx context.Context) error {
	if err := l.Paths.Prepare(l.State); err != nil {
		return err
	}
	lock, err := l.Paths.Lock(ctx, "bootstrap", true)
	if err != nil {
		return err
	}
	defer lock.Close()
	var prior Instance
	if err = l.Paths.Read("instance", &prior); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err = l.prepareStart(ctx, prior); err != nil {
		return err
	}
	return syscall.Exec(l.Binary, append([]string{l.Binary}, l.EngineArgs("")...), os.Environ())
}

// ReadStatus answers for the exact instance an explicit socket names: the
// socket is the selection, so the registry record — which describes whichever
// Engine wrote it last — is never consulted. Without an explicit socket the
// registry record is the selection; a stopped instance has no socket to call,
// so its last record is the answer.
func (l Launch) ReadStatus(ctx context.Context) (Status, error) {
	status, err := l.lookupStatus(ctx)
	if err != nil {
		return Status{}, err
	}
	return status, l.validateStateTarget(status)
}

func (l Launch) lookupStatus(ctx context.Context) (Status, error) {
	if l.ExplicitSocket() {
		return operatorStatus(ctx, l.operatorEndpoint())
	}
	var record Instance
	if err := l.Paths.Read("instance", &record); err != nil {
		if os.IsNotExist(err) {
			return Status{}, ErrEngineNotStarted
		}
		return Status{}, err
	}
	if record.Phase == "stopped" {
		return Status{Instance: record}, nil
	}
	return operatorStatus(ctx, record.OperatorSocket)
}

func operatorStatus(ctx context.Context, operatorSocket string) (Status, error) {
	c := client.New(operatorSocket, "")
	defer c.HTTP.CloseIdleConnections()
	body, err := c.Call(ctx, "engine.status", "", map[string]any{})
	if err != nil {
		return Status{}, err
	}
	var status Status
	if err := json.Unmarshal(body, &status); err != nil {
		return Status{}, err
	}
	return status, nil
}

// EnsureStarted reuses the Engine that owns the state directory or starts one.
// A persisted explicit stop is left untouched; only Start overrides it.
func (l Launch) EnsureStarted(ctx context.Context) (Status, error) {
	return l.start(ctx, false)
}

// Start is the operator's explicit request to start the shared Engine.
func (l Launch) Start(ctx context.Context) (Status, error) {
	return l.start(ctx, true)
}

// start returns the live Engine for this state directory. A new Engine starts
// only when engine.status is unreachable, or after stopping an Engine whose
// protocol version differs from this binary.
//
// The bootstrap lock is held across payload selection and launch, so an
// install replacing the active payload either completes before this start
// enters or waits for this start to finish; the active record is always read
// after any in-flight replacement has published the new pointer.
func (l Launch) start(ctx context.Context, explicit bool) (Status, error) {
	var err error
	l.State, err = filepath.Abs(l.State)
	if err != nil {
		return Status{}, err
	}
	if err = l.Paths.Prepare(l.State); err != nil {
		return Status{}, err
	}
	lock, err := l.Paths.Lock(ctx, "bootstrap", true)
	if err != nil {
		return Status{}, err
	}
	defer lock.Close()
	statusContext, cancelStatus := StartupContext(ctx)
	status, statusErr := l.lookupStatus(statusContext)
	cancelStatus()
	if err := ctx.Err(); err != nil {
		return Status{}, err
	}
	if statusErr == nil && status.Phase != "stopped" {
		if err = l.validateStateTarget(status); err != nil {
			return status, err
		}
		if status.ProtocolVersion == contracts.ProtocolVersion {
			return status, nil
		}
		if err = l.stop(ctx, status); err != nil {
			return status, err
		}
	}
	var prior Instance
	engineLock, err := l.Paths.Lock(ctx, "engine", true)
	if err != nil {
		return status, errors.Join(statusErr, err)
	}
	// The record belongs inside the lock wait: a daemon finishing a clean
	// stop turns closing into stopped exactly while this launcher waits.
	readErr := l.Paths.Read("instance", &prior)
	engineLock.Close()
	if readErr != nil && !os.IsNotExist(readErr) {
		return Status{}, readErr
	}
	if !explicit && readErr == nil && prior.Phase == "stopped" {
		return Status{Instance: prior}, errors.New("ENGINE_STOPPED")
	}
	if err = l.prepareStart(ctx, prior); err != nil {
		return Status{}, err
	}
	l.Binary, err = filepath.Abs(l.Binary)
	if err != nil {
		return Status{}, err
	}
	readySocket := filepath.Join(filepath.Dir(client.Socket(l.State)), ID("ready")+".sock")
	listener, err := localipc.Listen(readySocket)
	if err != nil {
		return Status{}, err
	}
	defer listener.Close()
	args := l.EngineArgs(readySocket)
	// Installing a payload may involve many durable file copies. Its duration
	// must not consume the new process's readiness budget. Caller cancellation
	// still bounds both phases; only this wait gets the startup deadline.
	readyContext, cancelReady := StartupContext(ctx)
	defer cancelReady()
	label := "dev.vilox.engine." + filepath.Base(client.Socket(l.State))
	if err = startManaged(readyContext, label, l.Paths.Root, l.Binary, args); err != nil {
		return Status{}, err
	}
	ready := make(chan error, 1)
	go func() {
		connection, err := listener.Accept()
		if err != nil {
			ready <- err
			return
		}
		defer connection.Close()
		stopClose := context.AfterFunc(readyContext, func() { _ = connection.Close() })
		defer stopClose()
		deadline, _ := readyContext.Deadline()
		_ = connection.SetDeadline(deadline)
		var receipt json.RawMessage
		decoder := json.NewDecoder(io.LimitReader(connection, 64<<10))
		err = decoder.Decode(&receipt)
		if err == nil {
			_, err = connection.Write([]byte{1})
		}
		ready <- err
	}()
	select {
	case <-readyContext.Done():
		return Status{}, readyContext.Err()
	case err := <-ready:
		if err != nil {
			return Status{}, err
		}
	}
	// The ready receipt is written before the HTTP listeners accept, so this
	// bounded observation waits for the new process to serve engine.status.
	for {
		status, statusErr = l.lookupStatus(readyContext)
		if statusErr == nil {
			if status.Phase == "stopped" {
				return status, errors.New("ENGINE_STOPPED")
			}
			return status, l.validateStateTarget(status)
		}
		select {
		case <-readyContext.Done():
			return Status{}, errors.Join(statusErr, readyContext.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// stop asks the running instance to drain and waits for its process to release
// the engine lock before another binary opens the same state.
func (l Launch) stop(ctx context.Context, status Status) error {
	c := client.New(status.OperatorSocket, "")
	_, err := c.Call(ctx, "engine.stop", "", map[string]any{"drain": true})
	c.HTTP.CloseIdleConnections()
	if err != nil {
		return err
	}
	lock, err := l.Paths.Lock(ctx, "engine", true)
	if err != nil {
		return err
	}
	return lock.Close()
}

// A published endpoint owns the loopback Web origin across runtime replacement.
// A fresh launch instead chooses the first free port from its fixed base.
func publishedWebListen(value string) (string, error) {
	endpoint, err := url.Parse(value)
	if err != nil || endpoint.Scheme != "http" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.ForceQuery || endpoint.Fragment != "" || (endpoint.Path != "" && endpoint.Path != "/") {
		return "", errors.New("RUNTIME_WEB_ENDPOINT_INVALID")
	}
	host, port, err := net.SplitHostPort(endpoint.Host)
	address := net.ParseIP(host)
	number, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || address == nil || !address.IsLoopback() || portErr != nil || number == 0 {
		return "", errors.New("RUNTIME_WEB_ENDPOINT_INVALID")
	}
	return endpoint.Host, nil
}

// NotifyReady is a one-shot notification, not the Engine's lifetime owner.
// A launcher that times out or exits must not tear down a ready Engine.
func NotifyReady(ctx context.Context, path string, instance Instance) error {
	connection, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		return err
	}
	defer connection.Close()
	stopClose := context.AfterFunc(ctx, func() { _ = connection.Close() })
	defer stopClose()
	if deadline, ok := ctx.Deadline(); ok {
		_ = connection.SetDeadline(deadline)
	}
	if err := json.NewEncoder(connection).Encode(instance); err != nil {
		return err
	}
	// Keep the connection open until the launcher acknowledges the receipt.
	var ack [1]byte
	if _, err := io.ReadFull(connection, ack[:]); err != nil {
		return err
	}
	if ack[0] != 1 {
		return errors.New("RUNTIME_READY_ACK_INVALID")
	}
	return nil
}

// NewLaunch locates the registry, not an executable in an App/plugin cache.
// Discovery can reuse an existing Engine even when this entry point has no
// bundled payload. Starting a new instance requires an installed payload or
// an explicitly supplied development binary.
func NewLaunch(state, socket string, stateExplicit bool) (Launch, error) {
	paths, err := DefaultPaths()
	if err != nil {
		return Launch{}, err
	}
	state, err = filepath.Abs(state)
	return Launch{Paths: paths, State: state, Socket: socket, StateExplicit: stateExplicit}, err
}

func StartupContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, 20*time.Second)
}
