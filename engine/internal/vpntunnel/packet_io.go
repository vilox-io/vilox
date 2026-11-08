package vpntunnel

import (
	"context"
	"fmt"
	"io"
	"sync"
)

// iobased stops its reader silently and discards outbound write errors. Surface
// either failure to the owner so a dead TUN cannot remain an active capture.
type packetIO struct {
	io.ReadWriteCloser
	failed    chan error
	ctx       context.Context
	ready     <-chan struct{}
	closeOnce sync.Once
	closeErr  error
}

func (p *packetIO) failure(operation string, err error) {
	if err != nil {
		select {
		case p.failed <- fmt.Errorf("TUN_%s_FAILED: %w", operation, err):
		default:
		}
	}
}
func (p *packetIO) Read(raw []byte) (int, error) {
	<-p.ready
	if err := p.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := p.ReadWriteCloser.Read(raw)
	p.failure("READ", err)
	return n, err
}
func (p *packetIO) Write(raw []byte) (int, error) {
	<-p.ready
	if err := p.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := p.ReadWriteCloser.Write(raw)
	if err == nil && n != len(raw) {
		err = io.ErrShortWrite
	}
	p.failure("WRITE", err)
	return n, err
}

func (p *packetIO) Close() error {
	p.closeOnce.Do(func() { p.closeErr = p.ReadWriteCloser.Close() })
	return p.closeErr
}
