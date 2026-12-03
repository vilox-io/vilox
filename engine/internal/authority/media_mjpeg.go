package authority

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicestream"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"image/jpeg"
	"io"
	"strconv"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	mjpegFPS     = 10
	mjpegMaxSide = 1280
)

type mjpegSubscriber struct {
	frames chan providers.VideoPacket
}

type mjpegHub struct {
	mu      sync.Mutex
	subs    map[*mjpegSubscriber]struct{}
	cancel  context.CancelFunc
	stopped bool
}

func (m *Media) serveMJPEG(ctx context.Context, socket *websocket.Conn, device contracts.Device) {
	sub, hub := m.subscribeMJPEG(device)
	if sub == nil {
		return
	}
	defer hub.unsubscribe(sub)
	for {
		select {
		case packet, ok := <-sub.frames:
			if !ok {
				return
			}
			socket.SetWriteDeadline(time.Now().Add(2 * time.Second))
			if err := socket.WriteJSON(packet); err != nil {
				return
			}
		case <-ctx.Done():
			return
		}
	}
}

func (m *Media) subscribeMJPEG(device contracts.Device) (*mjpegSubscriber, *mjpegHub) {
	m.mu.Lock()
	start := false
	var ctx context.Context
	for {
		hub := m.mjpeg[device.DeviceID]
		if hub == nil {
			var cancel context.CancelFunc
			ctx, cancel = context.WithCancel(context.Background())
			hub = &mjpegHub{subs: map[*mjpegSubscriber]struct{}{}, cancel: cancel}
			m.mjpeg[device.DeviceID] = hub
			start = true
		}
		sub := &mjpegSubscriber{frames: make(chan providers.VideoPacket, 1)}
		hub.mu.Lock()
		if hub.stopped {
			hub.mu.Unlock()
			if m.mjpeg[device.DeviceID] == hub {
				delete(m.mjpeg, device.DeviceID)
			}
			continue
		}
		hub.subs[sub] = struct{}{}
		hub.mu.Unlock()
		m.mu.Unlock()
		if start {
			go m.runMJPEG(ctx, device, hub)
		}
		return sub, hub
	}
}

func (m *Media) runMJPEG(ctx context.Context, device contracts.Device, hub *mjpegHub) {
	defer func() {
		hub.finish()
		m.mu.Lock()
		if m.mjpeg[device.DeviceID] == hub {
			delete(m.mjpeg, device.DeviceID)
		}
		m.mu.Unlock()
	}()
	provider := m.Authority.providers[device.Platform]
	source, ok := provider.(interface {
		MJPEG(context.Context, contracts.Device, int, int) (io.ReadCloser, error)
	})
	if !ok {
		return
	}
	stream, err := source.MJPEG(ctx, device, mjpegFPS, mjpegMaxSide)
	if err != nil {
		return
	}
	defer stream.Close()
	go func() {
		<-ctx.Done()
		_ = stream.Close()
	}()
	reader := devicestream.NewMJPEGReader(stream, "vilox")
	sequence := 0
	for {
		frame, err := reader.Next()
		if err != nil {
			return
		}
		config, err := jpeg.DecodeConfig(bytes.NewReader(frame))
		if err != nil || config.Width < 1 || config.Height < 1 {
			continue
		}
		// The capture itself has already happened. Only hold the native lane
		// long enough to keep input ahead of stream publication.
		laneCtx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		release, err := m.Authority.nativeTurn(laneCtx, device.DeviceID)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			continue
		}
		release()
		sequence++
		hub.publish(providers.VideoPacket{
			Seq:        strconv.Itoa(sequence),
			Codec:      "jpeg",
			Width:      config.Width,
			Height:     config.Height,
			PTS:        strconv.FormatInt(time.Now().UnixMicro(), 10),
			Data:       frame,
			ReceivedAt: store.Now(),
		})
	}
}

func (h *mjpegHub) publish(packet providers.VideoPacket) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopped {
		return
	}
	for sub := range h.subs {
		select {
		case sub.frames <- packet:
		default:
			select {
			case <-sub.frames:
			default:
			}
			select {
			case sub.frames <- packet:
			default:
			}
		}
	}
}

func (h *mjpegHub) unsubscribe(sub *mjpegSubscriber) {
	h.mu.Lock()
	delete(h.subs, sub)
	last := len(h.subs) == 0 && !h.stopped
	if last {
		h.stopped = true
		h.cancel()
	}
	h.mu.Unlock()
}

func (h *mjpegHub) stop() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopped {
		return
	}
	h.stopped = true
	h.cancel()
	for sub := range h.subs {
		close(sub.frames)
	}
	h.subs = map[*mjpegSubscriber]struct{}{}
}

func (h *mjpegHub) finish() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopped {
		return
	}
	h.stopped = true
	h.cancel()
	for sub := range h.subs {
		close(sub.frames)
	}
	h.subs = map[*mjpegSubscriber]struct{}{}
}
