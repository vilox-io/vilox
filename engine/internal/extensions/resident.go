package extensions

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
)

// One in-flight request per process. A lost reply has unknown effect, so a
// failed exchange retires the child and only a subsequent call can restart it.
type ProcessPool struct {
	mu       sync.Mutex
	children map[[32]byte]*resident
	evicting map[[32]byte]bool
	changed  chan struct{}
	closed   bool
	idle     time.Duration
}

type resident struct {
	proc    *preparedProcess
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	scanner *bufio.Scanner
	seq     uint64
	busy    bool
	timer   *time.Timer
}

func (r *resident) stop() {
	if r.timer != nil {
		r.timer.Stop()
	}
	r.proc.cancel()
	_ = r.stdin.Close()
	_ = r.stdout.Close()
	_ = r.proc.cmd.Wait()
	_ = r.proc.finish(context.Background(), false)
}

func startResident(proc *preparedProcess) (*resident, error) {
	in, err := proc.cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := proc.cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return nil, err
	}
	signal := proc.cmd.Cancel
	proc.cmd.Cancel = func() error {
		err := signal()
		_ = in.Close()
		_ = out.Close()
		return err
	}
	if err = proc.cmd.Start(); err != nil {
		in.Close()
		out.Close()
		return nil, errors.New(commandCodes.failed)
	}
	scanner := bufio.NewScanner(out)
	scanner.Buffer(make([]byte, 4096), contracts.RPCResponseBytes+1)
	return &resident{proc: proc, stdin: in, stdout: out, scanner: scanner, busy: true}, nil
}

func (pool *ProcessPool) notify() {
	if pool.changed != nil {
		close(pool.changed)
	}
	pool.changed = make(chan struct{})
}

// Keep the key and its slot occupied until the child and its process group
// exit. Waiting for a slow child must not block calls to the other child.
// The caller holds pool.mu on entry and again on return.
func (pool *ProcessPool) stopLocked(key [32]byte, r *resident) {
	r.busy = true
	pool.mu.Unlock()
	r.stop()
	pool.mu.Lock()
	delete(pool.children, key)
	pool.notify()
}

func (pool *ProcessPool) acquire(ctx context.Context, key [32]byte, proc *preparedProcess, plugin Installed) (*resident, error) {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	if pool.children == nil {
		pool.children = make(map[[32]byte]*resident)
		pool.evicting = make(map[[32]byte]bool)
		pool.notify()
	}
	for {
		if ctx.Err() != nil {
			return nil, commandCodes.cancellation(ctx.Err())
		}
		if pool.closed {
			return nil, errors.New("PLUGIN_RUNTIME_CLOSED")
		}
		child := pool.children[key]
		if child != nil && !child.busy {
			child.timer.Stop()
			child.busy = true
			return child, nil
		}
		if child == nil && len(pool.children) < 2 {
			fresh, err := startResident(proc)
			if err != nil {
				return nil, err
			}
			pool.children[key] = fresh
			return fresh, nil
		}
		changed := pool.changed
		// Reserve one eviction per incoming key. A different model may
		// release the other slot in parallel, but a second caller waits.
		if child == nil && !pool.evicting[key] {
			for oldKey, old := range pool.children {
				if !old.busy {
					pool.evicting[key] = true
					pool.stopLocked(oldKey, old)
					delete(pool.evicting, key)
					break
				}
			}
		}
		pool.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-changed:
			// The command was verified before waiting for the slot. A
			// replacement or damaged model during that wait must not be
			// passed to the child, including a newly available process.
			if err := verifyPackageIntegrity(plugin.Directory, plugin.PackageDigest); err != nil {
				pool.mu.Lock()
				return nil, err
			}
		}
		pool.mu.Lock()
	}
}

func (pool *ProcessPool) release(key [32]byte, r *resident, healthy bool) {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	if !healthy || pool.closed {
		pool.stopLocked(key, r)
		return
	}
	r.busy = false
	idle := pool.idle
	if idle == 0 {
		idle = 2 * time.Minute
	}
	seq := r.seq
	r.timer = time.AfterFunc(idle, func() {
		pool.mu.Lock()
		defer pool.mu.Unlock()
		if pool.children[key] == r && !r.busy && r.seq == seq {
			pool.stopLocked(key, r)
		}
	})
	pool.notify()
}

func (pool *ProcessPool) Close() {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	pool.closed = true
	pool.notify()
	for _, r := range pool.children {
		r.proc.cancel()
	}
	for key, r := range pool.children {
		if !r.busy {
			pool.stopLocked(key, r)
		}
	}
	for len(pool.children) > 0 {
		changed := pool.changed
		pool.mu.Unlock()
		<-changed
		pool.mu.Lock()
	}
}

func (pool *ProcessPool) call(ctx context.Context, e Executor, p Installed, command string, input []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	proc, err := e.prepareProcess(context.WithoutCancel(ctx), p, append(strings.Fields(command), "--stdio-v1"), commandCodes)
	if err != nil {
		return nil, err
	}
	identity, _ := json.Marshal([]any{e.WorkspaceID, p.PackageDigest, p.Directory, command, proc.cmd.Env})
	key := sha256.Sum256(identity)
	r, err := pool.acquire(ctx, key, proc, p)
	if r == nil || r.proc != proc {
		proc.cancel()
	}
	if err != nil {
		return nil, err
	}
	healthy := false
	defer func() { pool.release(key, r, healthy) }()
	if err := ctx.Err(); err != nil {
		return nil, commandCodes.cancellation(err)
	}
	stop := context.AfterFunc(ctx, r.proc.cancel)
	r.seq++
	frame, err := json.Marshal(struct {
		ID    uint64          `json:"id"`
		Input json.RawMessage `json:"input"`
	}{r.seq, input})
	if err == nil {
		_, err = r.stdin.Write(append(frame, '\n'))
	}
	var reply struct {
		ID     uint64          `json:"id"`
		Result json.RawMessage `json:"result"`
	}
	if err != nil || !r.scanner.Scan() || contracts.DecodeJSON(r.scanner.Bytes(), &reply) != nil ||
		reply.ID != r.seq || len(reply.Result) == 0 || reply.Result[0] != '{' {
		stop()
		if ctx.Err() != nil {
			return nil, commandCodes.cancellation(ctx.Err())
		}
		return nil, errors.New("PLUGIN_STDIO_RESPONSE_INVALID")
	}
	if !stop() || ctx.Err() != nil {
		return nil, commandCodes.cancellation(ctx.Err())
	}
	healthy = true
	return reply.Result, nil
}
