package devicestream

import (
	"errors"
	"io"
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

func newRelay(address string, upstream net.Conn) (*relay, error) {
	l, err := net.Listen("tcp4", address)
	if err != nil {
		return nil, err
	}
	r := &relay{listener: l, upstream: upstream, done: make(chan struct{})}
	go func() {
		defer close(r.done)
		peer, err := l.Accept()
		r.mu.Lock()
		r.peer = peer
		stopping := r.stopping
		r.mu.Unlock()
		r.noteError(l.Close())
		if err != nil {
			r.stopHandles()
			return
		}
		if stopping {
			r.noteError(peer.Close())
			return
		}
		copied := make(chan struct{}, 2)
		go func() { _, _ = io.Copy(upstream, peer); copied <- struct{}{} }()
		go func() { _, _ = io.Copy(peer, upstream); copied <- struct{}{} }()
		<-copied
		r.stopHandles()
		<-copied
	}()
	return r, nil
}

func (r *relay) closed() bool {
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}

func (r *relay) close() error {
	r.stopHandles()
	<-r.done
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closeErr
}

func (r *relay) cleanlyClosed() bool {
	if !r.closed() {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closeErr == nil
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
