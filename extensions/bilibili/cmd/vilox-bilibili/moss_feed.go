package main

import (
	"context"
	"io"

	"dev.vilox/engine/extensions/bilibili/internal/netplane"
)

type mossReadEvent struct {
	message  netplane.GRPCMessage
	position int64
	drained  bool
	err      error
}

// The barrier is emitted when the shared framing reader asks for bytes beyond
// a supplied chunk. Complete-message events precede that barrier; a partial
// header/payload asks for the next chunk without manufacturing EOF.
type mossChunkReader struct {
	ctx        context.Context
	chunks     <-chan []byte
	events     chan<- mossReadEvent
	current    []byte
	position   int64
	chunkEnded bool
}

func (r *mossChunkReader) emit(event mossReadEvent) bool {
	select {
	case r.events <- event:
		return true
	case <-r.ctx.Done():
		return false
	}
}
func (r *mossChunkReader) Read(body []byte) (int, error) {
	for len(r.current) == 0 {
		if r.chunkEnded {
			if !r.emit(mossReadEvent{position: r.position, drained: true}) {
				return 0, r.ctx.Err()
			}
			r.chunkEnded = false
		}
		select {
		case next, ok := <-r.chunks:
			if !ok {
				return 0, io.EOF
			}
			r.current = next
			r.chunkEnded = true
		case <-r.ctx.Done():
			return 0, r.ctx.Err()
		}
	}
	n := copy(body, r.current)
	r.current = r.current[n:]
	r.position += int64(n)
	return n, nil
}

type mossDirection struct {
	chunks   chan []byte
	events   chan mossReadEvent
	stop     context.CancelFunc
	done     chan struct{}
	boundary int64
	position int64
	index    int64
	spans    []mossEvidenceSpan
}
type mossEvidenceSpan struct {
	start, end int64
	id         string
}

func newMossDirection(ctx context.Context, encoding string) *mossDirection {
	life, cancel := context.WithCancel(ctx)
	d := &mossDirection{chunks: make(chan []byte), events: make(chan mossReadEvent), stop: cancel, done: make(chan struct{})}
	go func() {
		defer close(d.done)
		source := &mossChunkReader{ctx: life, chunks: d.chunks, events: d.events}
		reader := netplane.NewGRPCReader(source, encoding)
		for {
			message, err := reader.Next()
			if !source.emit(mossReadEvent{message: message, position: source.position, err: err}) || err != nil {
				return
			}
		}
	}()
	return d
}
func (d *mossDirection) close() { d.stop(); <-d.done }
func (d *mossDirection) references(end int64) []string {
	refs := []string{}
	for _, span := range d.spans {
		if span.start < end && span.end > d.boundary {
			refs = append(refs, span.id)
		}
	}
	for len(d.spans) > 0 && d.spans[0].end <= end {
		d.spans = d.spans[1:]
	}
	d.boundary = end
	return refs
}
