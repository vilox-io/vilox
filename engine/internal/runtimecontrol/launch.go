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
	"syscall"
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

var errRuntimeStateUnconfirmed = errors.New("RUNTIME_STATE_UNCONFIRMED")

func (l Launch) ReadStatus(ctx context.Context) (Status, error) {
	var record Instance
	if err := l.Paths.Read("instance", &record); err != nil {
		return Status{}, err
	}
	if record.StateRoot != l.State {
		return Status{}, errors.New("RUNTIME_STATE_ROOT_CONFLICT")
	}
	if record.ProtocolVersion != contracts.ProtocolVersion || record.SchemaHash != contracts.SchemaHash {
		return Status{}, errors.New("RUNTIME_VERSION_CONFLICT")
	}
	if record.Phase == "stopped" {
		lock, err := l.Paths.Lock(context.Background(), "engine", false)
		if err != nil {
			return Status{}, errors.New("RUNTIME_EXIT_UNCONFIRMED")
		}
		lock.Close()
		return Status{Instance: record}, nil
	}
	body, err := client.New(record.OperatorSocket, "").Call(ctx, "engine.status", "", map[string]any{})
	if err != nil {
		return Status{}, errRuntimeStateUnconfirmed
	}
	var status Status
	if json.Unmarshal(body, &status) != nil || status.RuntimeID != record.RuntimeID || status.StoreID != record.StoreID || status.StateRoot != l.State || status.ProtocolVersion != contracts.ProtocolVersion || status.SchemaHash != contracts.SchemaHash {
		return Status{}, errors.New("RUNTIME_IDENTITY_MISMATCH")
	}
	return status, nil
}

// EnsureStarted starts or reconnects the installed Engine. A persisted explicit
// stop requires Start, even if the old Engine could not finish shutting down.
func (l Launch) EnsureStarted(ctx context.Context) (Status, error) {
	return l.start(ctx, "", "", false)
}

// Start is the operator's explicit request to start the shared Engine.
func (l Launch) Start(ctx context.Context) (Status, error) {
	return l.start(ctx, "", "", true)
}

// Recover restarts only the explicitly named, exited Engine. Native inputs and
// resource records remain in the same store and are reconciled by its owners;
// this does not certify their completion or replay any operation.
func (l Launch) Recover(ctx context.Context, expectedRuntimeID, source string) (Status, error) {
	if expectedRuntimeID == "" {
		return Status{}, errors.New("RUNTIME_RECOVERY_ID_REQUIRED")
	}
	return l.start(ctx, expectedRuntimeID, source, true)
}

// Only the bootstrap lock is held while waiting for a new instance. The child
// takes the engine lock before opening state. No failed connection or launch
// timeout kills or replays an existing Engine or native input.
func (l Launch) start(ctx context.Context, recoveryID, source string, explicit bool) (Status, error) {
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
	if l.Payload == "" && l.Binary == "" {
		var installed Installed
		if err = l.Paths.Read("active", &installed); err == nil {
			l.Payload = installed.Manifest
		} else if !os.IsNotExist(err) {
			return Status{}, err
		}
	}
	statusContext, cancelStatus := StartupContext(ctx)
	status, statusErr := l.ReadStatus(statusContext)
	cancelStatus()
	if err := ctx.Err(); err != nil {
		return Status{}, err
	}
	if recoveryID != "" && statusErr == nil && status.Phase != "stopped" {
		return status, errors.New("RUNTIME_IN_USE")
	}
	if recoveryID == "" && statusErr == nil && status.Phase != "stopped" {
		if status.Phase != "ready" {
			return status, ErrEngineClosing
		}
		if l.Payload != "" {
			manifest, e := payload.Load(l.Payload)
			if e != nil {
				return status, e
			}
			if manifest.InstallationID == "" || manifest.InstallationID != status.PayloadID {
				return status, errors.New("RUNTIME_PAYLOAD_CONFLICT")
			}
		}
		return status, nil
	}
	var prior Instance
	readErr := l.Paths.Read("instance", &prior)
	if readErr != nil && !os.IsNotExist(readErr) {
		return Status{}, readErr
	}
	if readErr == nil && prior.StateRoot != l.State {
		return Status{}, errors.New("RUNTIME_STATE_ROOT_CONFLICT")
	}
	if recoveryID != "" {
		if readErr != nil || prior.RuntimeID != recoveryID {
			return Status{}, errors.New("RUNTIME_ID_MISMATCH")
		}
		if prior.Phase == "stopped" {
			return Status{}, errors.New("RUNTIME_RECOVERY_NOT_REQUIRED")
		}
	}
	restartExited := recoveryID == "" && readErr == nil && prior.Phase != "stopped"
	if restartExited && (!errors.Is(statusErr, errRuntimeStateUnconfirmed) || prior.RuntimeID == "" || prior.PID <= 0 || prior.PayloadID == "" || l.Payload == "") {
		return Status{Instance: prior}, statusErr
	}
	if !explicit && readErr == nil && prior.Phase == "stopped" {
		if statusErr != nil {
			return Status{Instance: prior}, statusErr
		}
		return status, errors.New("ENGINE_STOPPED")
	}
	engineLock, err := l.Paths.Lock(ctx, "engine", false)
	if err != nil {
		if restartExited {
			return Status{Instance: prior}, errors.Join(statusErr, err)
		}
		return Status{}, err
	}
	if restartExited {
		// Signal 0 only asks whether the recorded PID exists. An occupied PID
		// (even if reused) or an indeterminate answer is not proof of exit.
		// The Engine itself must take this same lock before opening the store.
		exited := errors.Is(syscall.Kill(prior.PID, 0), syscall.ESRCH)
		engineLock.Close()
		if !exited {
			return Status{Instance: prior}, statusErr
		}
		if !explicit && prior.ShutdownID != "" {
			return Status{Instance: prior}, errors.New("ENGINE_STOPPED")
		}
		if l.Socket != "" && l.Socket != prior.Socket {
			return Status{Instance: prior}, errors.New("RUNTIME_SOCKET_CONFLICT")
		}
	} else {
		engineLock.Close()
	}
	if recoveryID != "" && source != "" {
		installed, installErr := l.Paths.install(ctx, source, recoveryID)
		if installErr != nil {
			return Status{}, installErr
		}
		l.Payload = installed.Manifest
	}
	if l.Payload != "" {
		manifest, loadErr := payload.Load(l.Payload)
		if loadErr != nil {
			return Status{}, loadErr
		}
		if manifest.InstallationID == "" {
			return Status{}, errors.New("RUNTIME_PAYLOAD_NOT_INSTALLED")
		}
		if restartExited && manifest.InstallationID != prior.PayloadID {
			return Status{Instance: prior}, errors.New("RUNTIME_PAYLOAD_CONFLICT")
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
	type receipt struct {
		record Instance
		pid    int
		err    error
	}
	ready := make(chan receipt, 1)
	go func() {
		connection, err := listener.Accept()
		if err != nil {
			ready <- receipt{err: err}
			return
		}
		defer connection.Close()
		stopClose := context.AfterFunc(readyContext, func() { _ = connection.Close() })
		defer stopClose()
		deadline, _ := readyContext.Deadline()
		_ = connection.SetDeadline(deadline)
		pid, err := localipc.PeerPID(connection)
		if err != nil {
			ready <- receipt{err: err}
			return
		}
		var instance Instance
		decoder := json.NewDecoder(io.LimitReader(connection, 64<<10))
		err = decoder.Decode(&instance)
		if err == nil {
			_, err = connection.Write([]byte{1})
		}
		ready <- receipt{record: instance, pid: pid, err: err}
	}()
	select {
	case <-readyContext.Done():
		return Status{}, errors.New("RUNTIME_START_UNCONFIRMED")
	case value := <-ready:
		if value.err != nil || value.record.PID != value.pid || value.record.StateRoot != l.State || value.record.SchemaHash != contracts.SchemaHash {
			return Status{}, errors.New("RUNTIME_START_UNCONFIRMED")
		}
		status, err := l.ReadStatus(readyContext)
		if err == nil && (status.RuntimeID != value.record.RuntimeID || status.StoreID != value.record.StoreID || status.PID != value.pid) {
			return Status{}, errors.New("RUNTIME_IDENTITY_MISMATCH")
		}
		return status, err
	}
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
	// Keep the connection open until the launcher has read its kernel peer PID.
	// Darwin stops providing LOCAL_PEERPID once the peer disconnects.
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
