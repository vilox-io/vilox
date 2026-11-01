package netplane

import (
	"errors"
	"net"
)

// A producer can finish its goroutines while a resource's close receipt is
// unknown. Retain that failure on its existing binding until formal closure.
func (b *runtimeBinding) recordCleanupFailure(err error) {
	if err == nil {
		return
	}
	b.cleanupMu.Lock()
	b.cleanupErr = errors.Join(b.cleanupErr, err)
	b.cleanupMu.Unlock()
}

func (b *runtimeBinding) cleanupResult() error {
	b.cleanupMu.Lock()
	defer b.cleanupMu.Unlock()
	return b.cleanupErr
}

func bindingCleanupResult(bindings []*runtimeBinding) error {
	var result error
	for _, b := range bindings {
		result = errors.Join(result, b.cleanupResult())
	}
	return result
}

func (c *boundConn) closeOwnedResource() {
	if err := c.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		c.binding.recordCleanupFailure(errors.Join(errors.New("NETWORK_SOURCE_CLOSE_UNCONFIRMED"), err))
	}
}
