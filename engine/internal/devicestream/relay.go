package devicestream

import (
	"errors"
	"net"
	"sync"
)

// A relay accepts exactly one bridge process connection and never reconnects
// the SDK. EOF or cancellation closes both sides rather than replaying bytes.
type relay struct {
	listener net.Listener
	upstream net.Conn
	mu       sync.Mutex
	peer     net.Conn
	done     chan struct{}
	closeErr error
	stopping bool
	once     sync.Once
}

func (r *relay) close() error {
	r.stopHandles()
	<-r.done
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closeErr
}

func (r *relay) noteError(err error) {
	if err != nil && !errors.Is(err, net.ErrClosed) {
		r.mu.Lock()
		r.closeErr = errors.Join(r.closeErr, err)
		r.mu.Unlock()
	}
}

func (r *relay) stopHandles() {
	r.once.Do(func() {
		r.mu.Lock()
		r.stopping = true
		peer := r.peer
		r.mu.Unlock()
		r.noteError(r.listener.Close())
		r.noteError(r.upstream.Close())
		if peer != nil {
			r.noteError(peer.Close())
		}
	})
}
