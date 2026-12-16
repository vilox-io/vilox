package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/api"
	"github.com/vilox-io/vilox/engine/internal/handoff"
	"github.com/vilox-io/vilox/engine/internal/payload"
	"github.com/vilox-io/vilox/engine/internal/runtimecontrol"
)

// The daemon's own update loop. vilox cannot reexec in place the way a
// single-binary tool does — the new build lives in another versions/ tree —
// so a restart is a small protocol between two processes: this one spawns the
// new binary, offers it the listening sockets over SCM_RIGHTS, and only when
// the new process says it serves does this one stop accepting and drain.
// Every step before the ack is reversible: the sockets never leave this
// process until the new one has proven itself, so a new process that dies
// young costs nothing but the wait.
//
// The loop never downloads anything itself: publishing is the CLI's or the
// installer's job (vilox update), and what this loop watches is the fact —
// active.json pointing at a different build than the one this process runs.

const (
	// updateTick is how often the loop compares the active pointer. Cheap: a
	// 0600 file read of a few hundred bytes.
	updateTick = time.Minute
	// idleSettle is how long after the last request and device session the
	// Engine stays before a handover: toolchain calls come in bursts, and
	// restarting inside a burst's gap is restarting mid-call.
	idleSettle = 10 * time.Second
	// handoverOfferTimeout bounds the wait for the spawned process to connect
	// and take the offer. Engine startup is heavy, but the connection itself
	// is the child's first act, long before providers assemble.
	handoverOfferTimeout = 30 * time.Second
	// handoverAckTimeout bounds the wait for the new process to serve on the
	// inherited sockets. The ack is written after Serve's listeners accept,
	// which is after full assembly — this is the honest cost of a verified
	// takeover.
	handoverAckTimeout = 2 * time.Minute
	// spawnBackoff keeps a child that never connects from being respawned in
	// a tight loop: the update stays blocked, retried by the next tick after
	// the backoff.
	spawnBackoff = 5 * time.Minute
)

// updater is the loop's state, answerable through engine.updateStatus.
type updater struct {
	mu      sync.Mutex
	state   string
	version string
	err     string
	// handoverInFlight gates the one spawn at a time: no loop of children.
	handoverInFlight bool
	lastSpawnFailed  time.Time
	// nudged is set by the engine.update RPC: the next tick acts without
	// waiting for the minute hand.
	nudged chan struct{}
}

func newUpdater() *updater {
	return &updater{state: "idle", nudged: make(chan struct{}, 1)}
}

func (u *updater) status() contracts.UpdateStatus {
	u.mu.Lock()
	defer u.mu.Unlock()
	return contracts.UpdateStatus{State: u.state, Version: u.version, Error: u.err}
}

// Status is the API surface's read of the loop.
func (u *updater) Status() contracts.UpdateStatus { return u.status() }

// Nudge answers engine.update: evaluate now, answer what the machine holds.
// The state may still be idle for a beat — the evaluation itself decides,
// and a quiet Engine answers ready or blocked on the same call's heels.
func (u *updater) Nudge() contracts.UpdateStatus {
	u.nudge()
	return u.status()
}

func (u *updater) mark(state, version string, err error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.state = state
	u.version = version
	if err != nil {
		u.err = err.Error()
	} else {
		u.err = ""
	}
}

func (u *updater) transition(state, version string) {
	u.mark(state, version, nil)
}

// nudge asks the loop to look now rather than at the next minute. False when
// a nudge is already pending — the loop acts once either way.
func (u *updater) nudge() {
	select {
	case u.nudged <- struct{}{}:
	default:
	}
}

// updateRuntime is what the loop needs of the assembled Engine.
type updateRuntime struct {
	paths     runtimecontrol.Paths
	config    config
	lifecycle *runtimecontrol.Lifecycle
	server    *api.Server
	idle      func() bool // device sessions of any shape quiet
	lock      *runtimecontrol.Lock
	studio    *studio
	version   string
	buildID   string
}

// deviceIdle is the update's fact about device work: nothing held at all —
// no run, no preparation, no manual gesture, no watching screen. Device state
// lives in this process and cannot migrate to the next one, so a handover
// with a session held would cut it off mid-flight.
func (rt *updateRuntime) deviceIdle() bool { return rt.idle() }

// serve watches the active pointer and hands over when it moves. It runs for
// the daemon's lifetime; a closing Engine makes no more decisions.
func (u *updater) serve(ctx context.Context, rt *updateRuntime) {
	tick := time.NewTicker(updateTick)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-u.nudged:
		}
		if rt.lifecycle.Closing() || rt.server.HandedOff() {
			return
		}
		u.consider(ctx, rt)
	}
}

// consider reads the active pointer and, when it names a build other than
// this process's, drives one handover attempt. Every failure is classified
// into the status — a feed or a spawn that broke is retried by the tick,
// never by a loop inside one attempt.
func (u *updater) consider(ctx context.Context, rt *updateRuntime) {
	var installed runtimecontrol.Installed
	if err := rt.paths.Read("active", &installed); err != nil {
		if os.IsNotExist(err) {
			// No installed payload at all: a source-checkout engine never
			// updates itself.
			return
		}
		u.mark("idle", "", err)
		return
	}
	if installed.BuildID == rt.buildID && installed.Version == rt.version {
		if u.status().State != "ready" && u.status().State != "blocked" {
			u.transition("idle", "")
		}
		return
	}
	// The published build must be a complete payload before it is worth a
	// handover: half-written or protocol-foreign installs are rejected by the
	// same loader the launcher uses.
	manifest, err := payload.Load(installed.Manifest)
	if err != nil {
		u.mark("blocked", installed.Version, err)
		return
	}
	if manifest.BuildID != installed.BuildID {
		u.mark("blocked", installed.Version, errors.New("UPDATE_PAYLOAD_IDENTITY_DIFFERS"))
		return
	}
	// Wait for quiet: no request in flight, nothing settled just now, and no
	// device session of any shape. There is no forcing end to this wait — a
	// device session cannot migrate, so cutting it is strictly worse than
	// running the older build longer.
	// The quiet check becomes durable only after FreezeAdmission below: new
	// process-owned device or execution work is refused for the attempt, so
	// the spawn's cost cannot turn this instant's fact into a lie. Work the
	// freeze cannot know about — a stream already open, a run already in
	// flight — is exactly what the quiet check measured before freezing.
	if rt.lifecycle.InFlight() != 0 || !rt.lifecycle.QuietFor(idleSettle) || !rt.deviceIdle() {
		u.transition("blocked", installed.Version)
		return
	}
	u.mu.Lock()
	if u.handoverInFlight {
		u.mu.Unlock()
		return
	}
	if !u.lastSpawnFailed.IsZero() && time.Since(u.lastSpawnFailed) < spawnBackoff {
		u.mu.Unlock()
		u.transition("blocked", installed.Version)
		return
	}
	u.handoverInFlight = true
	u.mu.Unlock()
	// Freeze before publishing the ready state: after this point no new
	// process-owned device or execution work can begin, so the quiet fact just
	// measured remains true for the whole attempt rather than only at its
	// instant. Runtime/read operations stay available throughout.
	rt.server.FreezeAdmission()
	// RPCs register with the lifecycle before checking the freeze. Recheck
	// after freezing to cover work admitted during the initial idle check.
	if rt.lifecycle.InFlight() != 0 || !rt.lifecycle.QuietFor(idleSettle) || !rt.deviceIdle() {
		rt.server.ThawAdmission()
		u.mu.Lock()
		u.handoverInFlight = false
		u.mu.Unlock()
		u.transition("blocked", installed.Version)
		return
	}
	u.transition("ready", installed.Version)
	go func() {
		defer func() {
			u.mu.Lock()
			u.handoverInFlight = false
			u.mu.Unlock()
		}()
		err := u.handover(ctx, rt, installed)
		if err != nil {
			// The failed attempt never took ownership of the sockets, so the
			// requests it refused can be admitted again exactly here. A committed
			// handover never thaws: this process is draining toward exit.
			rt.server.ThawAdmission()
			slog.Error("update handover failed", "version", installed.Version, "error", err)
			u.mu.Lock()
			u.lastSpawnFailed = time.Now()
			u.mu.Unlock()
			u.mark("blocked", installed.Version, err)
		}
	}()
}

// handover runs the spawn–offer–ack–drain sequence once. On any error before
// the ack this process keeps serving untouched: the sockets were never given
// up, the child either never started or closed its half without acking.
func (u *updater) handover(ctx context.Context, rt *updateRuntime, installed runtimecontrol.Installed) error {
	base := filepath.Dir(installed.Manifest)
	binary := filepath.Join(base, "bin", "vilox-engine")
	if info, err := os.Stat(binary); err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
		return errors.New("UPDATE_BINARY_MISSING")
	}
	offer, err := handoff.Open(rt.paths.Root, binary)
	if err != nil {
		return err
	}
	// The offer lives exactly as long as the attempt; its pointer never
	// outlives the process that can serve it.
	defer offer.Close()
	args := engineArgs(rt.config, installed)
	cmd := exec.Command(binary, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	// The engine lock fd passes to the child at index 0 (fd 3 there): the
	// registry stays closed to other engines across the whole swap, because
	// the flock never leaves the family — the child owns it from its first
	// instruction rather than from a lock attempt after the parent exits.
	cmd.ExtraFiles = []*os.File{rt.lock.File()}
	cmd.Env = append(os.Environ(), engineLockInheritEnv+"=0")
	if err := cmd.Start(); err != nil {
		return err
	}
	// Reap the child whenever it exits; its early death is read through the
	// offer connection dropping, never through a zombie.
	reaped := make(chan error, 1)
	go func() { reaped <- cmd.Wait() }()
	committed := false
	defer func() {
		if !committed {
			_ = cmd.Process.Kill()
		}
	}()
	offerCtx, cancelOffer := context.WithTimeout(ctx, handoverOfferTimeout)
	defer cancelOffer()
	type accepted struct {
		conn *handoff.Conn
		err  error
	}
	waiting := make(chan accepted, 1)
	go func() {
		conn, err := offer.Accept(offerCtx)
		waiting <- accepted{conn, err}
	}()
	var conn *handoff.Conn
	select {
	case result := <-waiting:
		if result.err != nil {
			return errors.Join(errors.New("UPDATE_HANDOVER_NO_TAKER"), result.err)
		}
		conn = result.conn
	case err := <-reaped:
		return errors.Join(errors.New("UPDATE_CHILD_DIED_BEFORE_TAKE"), err)
	case <-ctx.Done():
		return ctx.Err()
	}
	defer conn.Close()
	if conn.Hello.PID != cmd.Process.Pid || conn.Hello.Version != installed.Version {
		return errors.New("UPDATE_HANDOVER_CHILD_MISMATCH")
	}
	restricted, err := listenerFile(rt.server, false)
	if err != nil {
		return err
	}
	defer restricted.Close()
	operator, err := listenerFile(rt.server, true)
	if err != nil {
		return err
	}
	defer operator.Close()
	var web *os.File
	if rt.studio != nil {
		web, err = rt.studio.listener.File()
		if err != nil {
			return err
		}
		defer web.Close()
	}
	meta := handoff.Meta{
		Socket:         rt.config.socket,
		OperatorSocket: rt.server.OperatorSocket,
		Version:        rt.version,
		PID:            os.Getpid(),
	}
	if err := conn.Give(restricted, operator, web, meta); err != nil {
		return err
	}
	ack := make(chan error, 1)
	go func() { ack <- conn.AwaitAck(handoverAckTimeout) }()
	select {
	case err := <-ack:
		if err != nil {
			return err
		}
	case err := <-reaped:
		return errors.Join(errors.New("UPDATE_CHILD_DIED_BEFORE_ACK"), err)
	case <-ctx.Done():
		return ctx.Err()
	}
	committed = true
	// Closing the listeners starts the HTTP drain. An explicit lifecycle.Stop
	// here would overwrite the successor's published instance with this PID.
	if rt.studio != nil {
		rt.studio.HandOff()
	}
	rt.server.HandOff()
	slog.Info("update handover serving", "version", installed.Version)
	return nil
}

// listenerFile is the serving listener's own copy for the handover, the way
// net.Listener.File hands it out. Giving the copy keeps the original in this
// process usable until HandOff — the copy shares the socket, never its owner.
func listenerFile(server *api.Server, operator bool) (*os.File, error) {
	listener := server.Listener(operator)
	if listener == nil {
		return nil, errors.New("UPDATE_LISTENER_MISSING")
	}
	unixListener, ok := listener.(*net.UnixListener)
	if !ok {
		return nil, errors.New("UPDATE_LISTENER_TYPE_INVALID")
	}
	return unixListener.File()
}

// engineArgs rebuilds the command line a launcher would pass, retargeted at
// the new payload and minus the one-shot startup receipt: the handover child
// answers to the offer, not to a ready socket.
func engineArgs(c config, installed runtimecontrol.Installed) []string {
	base := filepath.Dir(installed.Manifest)
	args := []string{"--state", c.root, "--runtime-root", c.paths.Root}
	resolved := map[string]string{
		"--payload-manifest": installed.Manifest,
		"--node":             filepath.Join(base, "node/bin/node"),
		"--worker":           filepath.Join(base, "worker/dist/runner.js"),
		"--scrcpy":           filepath.Join(base, "native/scrcpy-server"),
		"--ios-webinspector": filepath.Join(base, "bin/vilox-ios-webinspector"),
	}
	if c.webAddress != "" {
		resolved["--web-assets"] = filepath.Join(base, "web")
	}
	for _, pair := range [][2]string{
		{"--socket", c.socket},
		{"--payload-manifest", resolved["--payload-manifest"]},
		{"--node", resolved["--node"]},
		{"--worker", resolved["--worker"]},
		{"--scrcpy", resolved["--scrcpy"]},
		{"--ios-webinspector", resolved["--ios-webinspector"]},
		{"--web-assets", resolved["--web-assets"]},
		{"--web-listen", c.webAddress},
	} {
		if pair[1] != "" {
			args = append(args, pair[0], pair[1])
		}
	}
	return args
}

const engineLockInheritEnv = "VILOX_ENGINE_LOCK_FD"

// inheritedLockFD is the engine lock descriptor passed by the daemon that
// spawned this one for a handover, -1 on any ordinary start. The env var is
// positional (ExtraFiles entry 0 lives at fd 3); the value is the index, so a
// foreign environment can never adopt a lock it does not hold.
func inheritedLockFD() int {
	value := os.Getenv(engineLockInheritEnv)
	if value == "" {
		return -1
	}
	index, err := strconv.Atoi(value)
	if err != nil || index < 0 {
		return -1
	}
	return 3 + index
}
