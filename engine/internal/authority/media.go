package authority

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"

	"github.com/gorilla/websocket"
)

// Media serves live device screens to Studio over one WebSocket channel.
// Android streams the scrcpy H.264 bitstream; iOS and HarmonyOS relay the
// native continuous screenshot stream as JPEG frames. It holds no device
// ownership beyond a watcher connection.
type Media struct {
	Authority      *Authority
	ScrcpyArtifact string
	address        string
	server         *http.Server
	upgrader       websocket.Upgrader
	mu             sync.Mutex
	sources        map[string]*screenSource
}

func NewMedia(a *Authority, artifact string) (*Media, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	m := &Media{
		Authority:      a,
		ScrcpyArtifact: artifact,
		address:        listener.Addr().String(),
		sources:        map[string]*screenSource{},
		upgrader: websocket.Upgrader{
			CheckOrigin: func(r *http.Request) bool {
				origin := r.Header.Get("Origin")
				if origin == "" {
					return true
				}
				parsed, err := url.Parse(origin)
				return err == nil && (parsed.Hostname() == "127.0.0.1" || parsed.Hostname() == "localhost")
			},
		},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /video", m.ServeVideo)
	m.server = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 8192}
	go m.server.Serve(listener)
	return m, nil
}

// ScreenTicket is the device.screen result. Mode selects the Studio decoder:
// h264 carries scrcpy video packets, screenshots carries JPEG frames.
type ScreenTicket struct {
	URL       string `json:"url"`
	ExpiresAt string `json:"expiresAt"`
	Mode      string `json:"mode"`
	Evidence  bool   `json:"evidence"`
}

func (m *Media) Ticket(ctx context.Context, deviceID string, fps, maxSide int, sameOrigin bool) (ScreenTicket, error) {
	device, err := m.Authority.LiveDevice(ctx, deviceID)
	if err != nil {
		return ScreenTicket{}, err
	}
	if device.Platform == "android" && m.ScrcpyArtifact == "" {
		return ScreenTicket{}, errors.New("DEVICE_PREVIEW_ARTIFACT_UNAVAILABLE")
	}
	mode := "screenshots"
	if device.Platform == "android" {
		mode = "h264"
	}
	query := url.Values{"deviceId": []string{deviceID}}
	if fps > 0 {
		query.Set("fps", strconv.Itoa(fps))
	}
	if maxSide > 0 {
		query.Set("maxSide", strconv.Itoa(maxSide))
	}
	base := "/v1/video"
	if !sameOrigin {
		base = "ws://" + m.address + "/video"
	}
	return ScreenTicket{
		URL:       base + "?" + query.Encode(),
		ExpiresAt: time.Now().Add(30 * time.Minute).UTC().Format(time.RFC3339),
		Mode:      mode,
		Evidence:  false,
	}, nil
}

// screenSource is one device's active frame producer. The first watcher
// starts it; when the last watcher disconnects the producer stops, so devices
// without viewers never capture.
type screenSource struct {
	deviceID string
	platform string
	done     <-chan struct{}
	close    context.CancelFunc
	watchers int
	frames   chan sourceFrame
	errMu    sync.Mutex
	err      error
	finished chan struct{}
}

type sourceFrame struct {
	binary bool
	packet providers.VideoPacket
	jpeg   []byte
}

func (m *Media) ServeVideo(w http.ResponseWriter, r *http.Request) {
	deviceID := r.URL.Query().Get("deviceId")
	if deviceID == "" {
		http.Error(w, "deviceId required", http.StatusBadRequest)
		return
	}
	fps, _ := strconv.Atoi(r.URL.Query().Get("fps"))
	maxSide, _ := strconv.Atoi(r.URL.Query().Get("maxSide"))
	if fps <= 0 {
		fps = 10
	}
	if maxSide <= 0 {
		maxSide = 1280
	}
	release, err := m.Authority.holdDeviceRead(deviceID, "studio")
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	defer release()
	device, err := m.Authority.LiveDevice(r.Context(), deviceID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	conn, err := m.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	source, err := m.attach(device, fps, maxSide)
	if err != nil {
		_ = conn.WriteJSON(map[string]any{"kind": "error", "error": err.Error()})
		return
	}
	defer m.detach(source)

	// WebSocket reads surface client disconnects; watchers never send
	// payloads, so every received frame is discarded.
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				_ = conn.Close()
				return
			}
		}
	}()

	meta := map[string]any{"kind": "mode", "mode": "screenshots"}
	if source.platform == "android" {
		meta["mode"] = "h264"
	}
	if err := conn.WriteJSON(meta); err != nil {
		return
	}
	writeBinary := func(payload []byte) bool {
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return conn.WriteMessage(websocket.BinaryMessage, payload) == nil
	}
	for {
		select {
		case frame, ok := <-source.frames:
			if !ok {
				source.errMu.Lock()
				producerErr := source.err
				source.errMu.Unlock()
				if producerErr != nil {
					_ = conn.WriteJSON(map[string]any{"kind": "error", "error": producerErr.Error()})
				}
				return
			}
			if frame.binary {
				head, err := json.Marshal(frame.packet)
				if err != nil {
					return
				}
				payload := make([]byte, 4+len(head)+len(frame.packet.Data))
				payload[0] = byte(len(head) >> 24)
				payload[1] = byte(len(head) >> 16)
				payload[2] = byte(len(head) >> 8)
				payload[3] = byte(len(head))
				copy(payload[4:], head)
				copy(payload[4+len(head):], frame.packet.Data)
				if !writeBinary(payload) {
					return
				}
			} else if !writeBinary(frame.jpeg) {
				return
			}
		case <-readDone:
			return
		case <-source.finished:
			return
		}
	}
}

// attach registers one watcher and starts the device producer on the first
// registration. detach stops the producer when the count reaches zero.
func (m *Media) attach(device contracts.Device, fps, maxSide int) (*screenSource, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if source, ok := m.sources[device.DeviceID]; ok {
		source.watchers++
		return source, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	source := &screenSource{
		deviceID: device.DeviceID,
		platform: device.Platform,
		done:     ctx.Done(),
		close:    cancel,
		watchers: 1,
		frames:   make(chan sourceFrame, 4),
		finished: make(chan struct{}),
	}
	go m.produce(ctx, device, fps, maxSide, source)
	m.sources[device.DeviceID] = source
	return source, nil
}

func (m *Media) detach(source *screenSource) {
	m.mu.Lock()
	defer m.mu.Unlock()
	source.watchers--
	if source.watchers <= 0 {
		source.close()
	}
}

func (m *Media) produce(ctx context.Context, device contracts.Device, fps, maxSide int, source *screenSource) {
	var err error
	if device.Platform == "android" {
		err = m.streamH264(ctx, device, source)
	} else {
		err = m.streamJPEG(ctx, device, fps, maxSide, source)
	}
	source.errMu.Lock()
	source.err = err
	source.errMu.Unlock()
	close(source.frames)
	m.mu.Lock()
	if current, ok := m.sources[source.deviceID]; ok && current == source {
		delete(m.sources, source.deviceID)
	}
	m.mu.Unlock()
	close(source.finished)
}

func (m *Media) streamH264(ctx context.Context, device contracts.Device, source *screenSource) error {
	videoProvider, ok := m.Authority.providers[device.Platform].(interface {
		Video(context.Context, contracts.Device, string) (*providers.VideoReader, error)
	})
	if !ok {
		return errors.New("DEVICE_PREVIEW_UNSUPPORTED")
	}
	reader, err := videoProvider.Video(ctx, device, m.ScrcpyArtifact)
	if err != nil {
		return err
	}
	defer reader.Close()
	for {
		packet, err := reader.Next()
		if err != nil {
			return err
		}
		if packet.Session {
			continue
		}
		select {
		case source.frames <- sourceFrame{binary: true, packet: packet}:
		case <-source.done:
			return nil
		}
	}
}

// streamJPEG relays the native continuous screenshot stream. The native
// runner captures a frame as soon as the previous one returns and keeps at
// most one in flight per connection; it stops capturing when the connection
// closes, so an unwatched device takes no screenshots.
func (m *Media) streamJPEG(ctx context.Context, device contracts.Device, fps, maxSide int, source *screenSource) error {
	streamer, ok := m.Authority.providers[device.Platform].(interface {
		MJPEG(context.Context, contracts.Device, int, int) (io.ReadCloser, error)
	})
	if !ok {
		return errors.New("DEVICE_MJPEG_UNSUPPORTED")
	}
	stream, err := streamer.MJPEG(ctx, device, fps, maxSide)
	if err != nil {
		return err
	}
	defer stream.Close()
	reader := multipart.NewReader(stream, "vilox")
	for {
		part, err := reader.NextPart()
		if err != nil {
			return err
		}
		frame, err := io.ReadAll(io.LimitReader(part, 8<<20))
		if err != nil {
			return err
		}
		if len(frame) == 0 {
			continue
		}
		select {
		case source.frames <- sourceFrame{jpeg: frame}:
		case <-source.done:
			return nil
		}
	}
}

func (m *Media) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	for id, source := range m.sources {
		source.close()
		delete(m.sources, id)
	}
	m.mu.Unlock()
	if m.server != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := m.server.Shutdown(ctx); err != nil {
			_ = m.server.Close()
		}
	}
}
