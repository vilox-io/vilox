package runtimecontrol

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/localipc"
	"dev.vilox/engine/internal/payload"
)

type Launch struct {
	Paths   Paths
	State   string
	Socket  string
	Payload string
	// A source checkout explicitly supplies its binaries/tools. Distribution
	// entry points instead require the immutable installed payload manifest.
	Binary                string
	Node                  string
	Worker                string
	Scrcpy                string
	IOSWebInspectorHelper string
	WebAssets             string
	WebListen             string
}

// ReadStatus reports the instance recorded in the state directory. A stopped
// instance has no socket to call, so its last record is the answer.
func (l Launch) ReadStatus(ctx context.Context) (Status, error) {
	var record Instance
	if err := l.Paths.Read("instance", &record); err != nil {
		return Status{}, err
	}
	if record.Phase == "stopped" {
		return Status{Instance: record}, nil
	}
	body, err := client.New(record.OperatorSocket, "").Call(ctx, "engine.status", "", map[string]any{})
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
func (l Launch) EnsureStarted(ctx context.Context) (Status, error) {
	return l.start(ctx)
}

// Start is the operator's explicit request to start the shared Engine.
func (l Launch) Start(ctx context.Context) (Status, error) {
	return l.start(ctx)
}

// start returns the live Engine for this state directory. A new Engine starts
// only when engine.status is unreachable, or after stopping an Engine whose
// protocol version differs from this binary.
//
// The bootstrap lock is held across payload selection and launch, so an
// install replacing the active payload either completes before this start
// enters or waits for this start to finish; the active record is always read
// after any in-flight replacement has published the new pointer.
func (l Launch) start(ctx context.Context) (Status, error) {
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
	return l.startLocked(ctx)
}

// startLocked is the body of start for callers already holding bootstrap.
func (l Launch) startLocked(ctx context.Context) (Status, error) {
	var err error
	l.State, err = filepath.Abs(l.State)
	if err != nil {
		return Status{}, err
	}
	if err = l.Paths.Prepare(l.State); err != nil {
		return Status{}, err
	}
	statusContext, cancelStatus := StartupContext(ctx)
	status, statusErr := l.ReadStatus(statusContext)
	cancelStatus()
	if err := ctx.Err(); err != nil {
		return Status{}, err
	}
	if statusErr == nil && status.Phase != "stopped" {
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
	engineLock, err := l.Paths.Lock(ctx, "engine", true)
	if err != nil {
		return Status{Instance: prior}, errors.Join(statusErr, err)
	}
	engineLock.Close()
	if l.Payload != "" {
		manifest, loadErr := payload.Load(l.Payload)
		if loadErr != nil {
			return Status{}, loadErr
		}
		base := filepath.Dir(l.Payload)
		l.Binary, err = l.Paths.publishExecutable(ctx, base, manifest.Files["bin/vilox-engine"].Size)
		if err != nil {
			return Status{}, err
		}
		l.Node = filepath.Join(base, "node/bin/node")
		l.Worker = filepath.Join(base, "worker/dist/runner.js")
		l.Scrcpy = filepath.Join(base, "native/scrcpy-server")
		l.IOSWebInspectorHelper = filepath.Join(base, "bin/vilox-ios-webinspector")
		if l.WebAssets == "" {
			l.WebAssets = filepath.Join(base, "web")
		}
	}
	if l.WebAssets != "" && l.WebListen == "" {
		l.WebListen = "127.0.0.1:0"
		if readErr == nil && prior.WebURL != "" {
			l.WebListen, err = publishedWebListen(prior.WebURL)
			if err != nil {
				return Status{Instance: prior}, err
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
	for _, pair := range [][2]string{{"--socket", l.Socket}, {"--payload-manifest", l.Payload}, {"--node", l.Node}, {"--worker", l.Worker}, {"--scrcpy", l.Scrcpy}, {"--ios-webinspector-helper", l.IOSWebInspectorHelper}, {"--web-assets", l.WebAssets}, {"--web-listen", l.WebListen}} {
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
	// The ready receipt is written before the HTTP listeners accept, so wait
	// until engine.status answers for the new process.
	for {
		status, statusErr := l.ReadStatus(readyContext)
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

// A published endpoint owns the default Web origin across runtime replacement.
// Port zero belongs only to first launch, never to an already published origin.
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
