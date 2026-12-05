package netplane

import "errors"

var errRewriteMemory = errors.New("REWRITE_MEMORY_BUDGET_EXCEEDED")
var errRewriteSize = errors.New("REWRITE_BODY_BUDGET_EXCEEDED")

// All retained input, intermediate and output buffers have one request owner.
// Passthrough replays exactly the consumed prefix before continuing the reader.
type rewriteScope struct {
	pool      *captureMemory
	workspace string
	buffers   []*captureBuffer
}

func (s *rewriteScope) close() {
	for _, buffer := range s.buffers {
		buffer.close()
	}
	s.buffers = nil
}
func (s *rewriteScope) buffer() *captureBuffer {
	buffer := &captureBuffer{pool: s.pool, workspace: s.workspace, data: []byte{}}
	s.buffers = append(s.buffers, buffer)
	return buffer
}
func (s *rewriteScope) copy(data []byte) (*captureBuffer, error) {
	if len(data) > maxCapturedBody {
		return nil, errRewriteSize
	}
	buffer := s.buffer()
	if !buffer.reserve(len(data)) {
		return nil, errRewriteMemory
	}
	buffer.data = append(buffer.data, data...)
	return buffer, nil
}
func (s *rewriteScope) scratch(size int) (func(), error) {
	if size < 0 || !s.pool.acquire(s.workspace, size) {
		return nil, errRewriteMemory
	}
	return func() { s.pool.release(s.workspace, size) }, nil
}

// Library serializers return their own backing allocation. Reserve its bound
// before calling them, then adopt the actual capacity instead of copying it.
func (s *rewriteScope) allocated(bound int, apply func() ([]byte, error)) (*captureBuffer, error) {
	if bound < 0 || bound > maxCapturedBody+2 {
		return nil, errRewriteSize
	}
	reservation := max(64, bound*2)
	if !s.pool.acquire(s.workspace, reservation) {
		return nil, errRewriteMemory
	}
	data, err := apply()
	if err != nil || len(data) > maxCapturedBody+2 || cap(data) > reservation {
		s.pool.release(s.workspace, reservation)
		if err != nil {
			return nil, err
		}
		return nil, errRewriteSize
	}
	s.pool.release(s.workspace, reservation-cap(data))
	buffer := &captureBuffer{pool: s.pool, workspace: s.workspace, data: data}
	s.buffers = append(s.buffers, buffer)
	return buffer, nil
}
