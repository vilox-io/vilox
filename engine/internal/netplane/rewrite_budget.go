package netplane

import (
	"bytes"
	"context"
	"errors"
	"io"
)

var errRewriteMemory = errors.New("REWRITE_MEMORY_BUDGET_EXCEEDED")
var errRewriteSize = errors.New("REWRITE_BODY_BUDGET_EXCEEDED")

// All retained input, intermediate and output buffers have one request owner.
// Passthrough replays exactly the consumed prefix before continuing the reader.
type rewriteScope struct {
	pool      *captureMemory
	workspace string
	buffers   []*captureBuffer
}
type rewriteInput struct {
	buffer *captureBuffer
	tail   []byte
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
func (input *rewriteInput) replay(reader io.Reader) io.Reader {
	return io.MultiReader(bytes.NewReader(input.buffer.Bytes()), bytes.NewReader(input.tail), reader)
}
func (s *rewriteScope) read(ctx context.Context, reader io.Reader) (*rewriteInput, error) {
	input := &rewriteInput{buffer: s.buffer()}
	buffer := input.buffer
	for {
		if err := ctx.Err(); err != nil {
			return input, err
		}
		if buffer.Len() > maxCapturedBody {
			return input, errRewriteSize
		}
		if buffer.Len() == cap(buffer.data) {
			capacity := min(maxCapturedBody+1, max(32<<10, cap(buffer.data)*2), s.pool.available(s.workspace))
			if capacity <= buffer.Len() || !buffer.reserve(capacity) {
				// This fixed one-byte I/O probe distinguishes EOF from exhausted
				// growth without allocating an unbudgeted body-sized buffer.
				var probe [1]byte
				n, err := reader.Read(probe[:])
				if n == 0 && err == io.EOF {
					return input, nil
				}
				if n > 0 {
					input.tail = append(input.tail, probe[:n]...)
				}
				if err != nil && err != io.EOF {
					return input, err
				}
				return input, errRewriteMemory
			}
		}
		before := buffer.Len()
		n, err := reader.Read(buffer.data[before:cap(buffer.data)])
		buffer.data = buffer.data[:before+n]
		if err == io.EOF {
			if buffer.Len() > maxCapturedBody {
				return input, errRewriteSize
			}
			return input, nil
		}
		if err != nil {
			return input, err
		}
	}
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
