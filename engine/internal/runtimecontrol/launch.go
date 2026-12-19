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
	// himself. Only an explicit state constrains an explicit socket: the
	// injected default must never reject the instance the operator selected.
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

// ResolveActive reads the published payload selection exactly the way the
// demand-start path does and answers the launch fields for it. It is the
// shared resolution of launch.go's own start path and the daemon's launcher
// form — the binary started with no payload flags reads the same pointer
// instead of requiring a wrapper. The caller holds no lock: the pointer flip
// is atomic, and a torn read is impossible by construction.
func (l *Launch) ResolveActive() error {
	var installed Installed
	if err := l.Paths.Read("active", &installed); err != nil {
		return err
	}
	return l.ResolvePayload(installed.Manifest)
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

// ValidateStateTarget rejects a live instance when the operator explicitly
// named both socket and state and they do not belong together. Without an
// explicit state the socket alone is the selection and nothing is checked.
func (l Launch) ValidateStateTarget(status Status) error {
	if !l.StateExplicit || !l.ExplicitSocket() || status.Phase == "" {
		return nil
	}
	state, err := filepath.Abs(l.State)
	if err != nil {
		return err
	}
	if filepath.Clean(status.StateRoot) != filepath.Clean(state) {
		return fmt.Errorf(
			"RUNTIME_STATE_MISMATCH: socket %s serves state %q, this invocation targets %q",
			l.Socket, status.StateRoot, state,
		)
	}
	return nil
}

// ResolvePayload fills the launch fields from the payload manifest path:
// the binary inside its versions/ tree (never the stable-path copy, which
// may already name a newer build) and the companion artifacts the daemon's
// flags spell out.
func (l *Launch) ResolvePayload(manifestPath string) error {
	manifest, err := payload.Load(manifestPath)
	if err != nil {
		return err
	}
	base := filepath.Dir(manifestPath)
	l.Binary = filepath.Join(base, "bin", "vilox-engine")
	l.Payload = manifestPath
	if info, statErr := os.Stat(l.Binary); statErr != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
		return errors.New("PAYLOAD_EXECUTABLE_REQUIRED")
	}
	_ = manifest
	l.Node = filepath.Join(base, "node/bin/node")
	l.Worker = filepath.Join(base, "worker/dist/runner.js")
	l.Scrcpy = filepath.Join(base, "native/scrcpy-server")
	l.IOSWebInspector = filepath.Join(base, "bin/vilox-ios-webinspector")
	if l.WebAssets == "" {
		l.WebAssets = filepath.Join(base, "web")
	}
	return nil
}

// The caller holds bootstrap while selecting the manifest and publishing its executable.
func (p Paths) publishPayloadExecutable(ctx context.Context, manifestPath string) (string, error) {
	manifest, err := payload.Load(manifestPath)
	if err != nil {
		return "", err
	}
	return p.publishExecutable(ctx, filepath.Dir(manifestPath), manifest.Files["bin/vilox-engine"].Size)
}

// ReadStatus answers for the exact instance an explicit socket names: the
// socket is the selection, so the registry record — which describes whichever
// Engine wrote it last — is never consulted. Without an explicit socket the
// registry record is the selection; a stopped instance has no socket to call,
// so its last record is the answer.
func (l Launch) ReadStatus(ctx context.Context) (Status, error) {
	if l.ExplicitSocket() {
		return operatorStatus(ctx, l.operatorEndpoint())
	}
	var record Instance
	if err := l.Paths.Read("instance", &record); err != nil {
		return Status{}, err
	}
	if record.Phase == "stopped" {
		return Status{Instance: record}, nil
	}
	return operatorStatus(ctx, record.OperatorSocket)
}

func operatorStatus(ctx context.Context, operatorSocket string) (Status, error) {
	body, err := client.New(operatorSocket, "").Call(ctx, "engine.status", "", map[string]any{})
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
	status, statusErr := l.ReadStatus(statusContext)
	cancelStatus()
	if err := ctx.Err(); err != nil {
		return Status{}, err
	}
	if statusErr == nil && status.Phase != "stopped" {
		if err = l.ValidateStateTarget(status); err != nil {
			return status, err
		}
		if status.ProtocolVersion == contracts.ProtocolVersion {
			return status, nil
		}
		if err = l.stop(ctx, status); err != nil {
			return status, err
		}
	}
	if l.Payload == "" && l.Binary == "" {
		var installed Installed
		if err = l.Paths.Read("active", &installed); err == nil {
			l.Payload = installed.Manifest
		} else if !os.IsNotExist(err) {
			return Status{}, err
		}
	}
	var prior Instance
	readErr := l.Paths.Read("instance", &prior)
	if readErr != nil && !os.IsNotExist(readErr) {
		return Status{}, readErr
	}
	if !explicit && readErr == nil && prior.Phase == "stopped" {
		return Status{Instance: prior}, errors.New("ENGINE_STOPPED")
	}
	engineLock, err := l.Paths.Lock(ctx, "engine", true)
	if err != nil {
		return Status{Instance: prior}, errors.Join(statusErr, err)
	}
	engineLock.Close()
	if l.Payload != "" {
		base := filepath.Dir(l.Payload)
		l.Binary, err = l.Paths.publishPayloadExecutable(ctx, l.Payload)
		if err != nil {
			return Status{}, err
		}
		l.Node = filepath.Join(base, "node/bin/node")
		l.Worker = filepath.Join(base, "worker/dist/runner.js")
		l.Scrcpy = filepath.Join(base, "native/scrcpy-server")
		l.IOSWebInspector = filepath.Join(base, "bin/vilox-ios-webinspector")
		if l.WebAssets == "" {
			l.WebAssets = filepath.Join(base, "web")
		}
	}
	if l.WebAssets != "" && l.WebListen == "" {
		if readErr == nil && prior.WebURL != "" {
			l.WebListen, err = publishedWebListen(prior.WebURL)
			if err != nil {
				return Status{Instance: prior}, err
			}
		} else {
			l.WebListen, err = availableWebListen(5123)
			if err != nil {
				return Status{}, err
			}
		}
	}
	if l.Binary == "" {
		return Status{}, errors.New("RUNTIME_NOT_INSTALLED")
	}
	if err = ctx.Err(); err != nil {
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
	args := []string{"--state", l.State, "--runtime-root", l.Paths.Root, "--ready-socket", readySocket}
	// A fresh daemon owns a socket pair: the spawn argument is always the
	// restricted base path. Naming the operator endpoint selects the same
	// instance for contact, but the process itself must bind the base so its
	// derived operator socket matches what callers dial.
	spawnSocket := strings.TrimSuffix(l.Socket, ".operator")
	for _, pair := range [][2]string{{"--socket", spawnSocket}, {"--payload-manifest", l.Payload}, {"--node", l.Node}, {"--worker", l.Worker}, {"--scrcpy", l.Scrcpy}, {"--ios-webinspector", l.IOSWebInspector}, {"--web-assets", l.WebAssets}, {"--web-listen", l.WebListen}} {
		if pair[1] != "" {
			args = append(args, pair[0], pair[1])
		}
	}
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
		status, statusErr = l.ReadStatus(readyContext)
		if statusErr == nil {
			if status.Phase == "stopped" {
				return status, errors.New("ENGINE_STOPPED")
			}
			return status, nil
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
	if _, err := client.New(status.OperatorSocket, "").Call(ctx, "engine.stop", "", map[string]any{"drain": true}); err != nil {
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

func availableWebListen(first int) (string, error) {
	// The Engine binds this address itself; the probe only selects a fresh,
	// predictable loopback port before the child process starts.
	for port := first; port <= 65535; port++ {
		address := "127.0.0.1:" + strconv.Itoa(port)
		listener, err := net.Listen("tcp", address)
		if err != nil {
			continue
		}
		if err = listener.Close(); err != nil {
			return "", err
		}
		return address, nil
	}
	return "", errors.New("RUNTIME_WEB_LISTEN_UNAVAILABLE")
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
func NewLaunch(state, socket string) (Launch, error) {
	paths, err := DefaultPaths()
	if err != nil {
		return Launch{}, err
	}
	state, err = filepath.Abs(state)
	return Launch{Paths: paths, State: state, Socket: socket}, err
}

func StartupContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, 20*time.Second)
}
