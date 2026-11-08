package workersup

import (
	"context"
	"errors"
	"slices"
	"sync"
)

const (
	compilationLimit = 1
	workerQueueLimit = 64
)

var ErrWorkerQueueFull = errors.New("WORKER_QUEUE_FULL")

// Device scheduling owns attempt concurrency. This pool accounts for every
// author process and serializes compilation without capping independent
// attempts or holding an execution slot while compilation waits.
type workerAdmission struct {
	mu        sync.Mutex
	active    int
	compiling int
	waiters   []*workerWaiter
}

type workerWaiter struct {
	ctx         context.Context
	compilation bool
	ready       chan struct{}
	granted     bool
	err         error
}

func compilation(args []string) bool {
	return len(args) > 0 && (args[0] == "collect" || args[0] == "project-config" || args[0] == "export-flow")
}

func (p *workerAdmission) acquire(ctx context.Context, compile bool) (func(), error) {
	p.mu.Lock()
	if err := ctx.Err(); err != nil {
		p.mu.Unlock()
		return nil, err
	}
	// Remove canceled waiters before enforcing the bounded queue. This also
	// admits older eligible work before a new arrival can claim capacity.
	p.admitLocked()
	if p.available(compile) {
		p.claim(compile)
		p.mu.Unlock()
		return p.release(compile), nil
	}
	if len(p.waiters) == workerQueueLimit {
		p.mu.Unlock()
		return nil, ErrWorkerQueueFull
	}
	w := &workerWaiter{ctx: ctx, compilation: compile, ready: make(chan struct{})}
	p.waiters = append(p.waiters, w)
	p.admitLocked()
	p.mu.Unlock()

	select {
	case <-w.ready:
		if w.err != nil {
			return nil, w.err
		}
		if err := ctx.Err(); err != nil {
			p.release(compile)()
			return nil, err
		}
		return p.release(compile), nil
	case <-ctx.Done():
		p.mu.Lock()
		if w.granted {
			p.active--
			if compile {
				p.compiling--
			}
		} else {
			for i, queued := range p.waiters {
				if queued == w {
					p.waiters = slices.Delete(p.waiters, i, i+1)
					break
				}
			}
		}
		p.admitLocked()
		p.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (p *workerAdmission) available(compile bool) bool {
	return !compile || p.compiling < compilationLimit
}

func (p *workerAdmission) claim(compile bool) {
	p.active++
	if compile {
		p.compiling++
	}
}

// The oldest runnable waiter wins. A collection blocked by its subquota does
// not prevent an older eligible attempt from using otherwise idle capacity.
func (p *workerAdmission) admitLocked() {
	for i := 0; i < len(p.waiters); {
		w := p.waiters[i]
		if err := w.ctx.Err(); err != nil {
			p.waiters = slices.Delete(p.waiters, i, i+1)
			w.err = err
			close(w.ready)
			continue
		}
		if !p.available(w.compilation) {
			i++
			continue
		}
		p.waiters = slices.Delete(p.waiters, i, i+1)
		p.claim(w.compilation)
		w.granted = true
		close(w.ready)
	}
}

func (p *workerAdmission) release(compile bool) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			p.mu.Lock()
			p.active--
			if compile {
				p.compiling--
			}
			p.admitLocked()
			p.mu.Unlock()
		})
	}
}
