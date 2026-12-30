package authority

import (
	"context"
	"encoding/binary"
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

	"github.com/vilox-io/vilox-device/providers"
	"github.com/vilox-io/vilox/engine/contracts"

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
	cancel   context.CancelFunc
	finished chan struct{}
	err      error // published by closing each watcher's queue

	// Media.mu protects membership, the current H.264 configuration and
	// all queue writes. A socket only reads its own queue.
	watchers     map[*screenWatcher]struct{}
	replays      map[*ReplayRecorder]struct{}
	config       []byte
	configWidth  int
	configHeight int
	configSPS    []byte
	configPPS    []byte
}

func (s *screenSource) hasConsumers() bool {
	return len(s.watchers) > 0 || len(s.replays) > 0
}

func (m *Media) usesH264(device contracts.Device) bool {
	if device.Platform == "android" {
		return true
	}
	if videoCapable, ok := m.Authority.providers[device.Platform].(interface {
		SupportsVideo(contracts.Device) bool
	}); ok {
		return videoCapable.SupportsVideo(device)
	}
	return false
}

type screenWatcher struct {
	source *screenSource
	frames chan []byte
	synced bool
}

func (w *screenWatcher) discardPending() {
	for {
		select {
		case <-w.frames:
		default:
			return
		}
	}
}

// One immutable wire message per packet, shared by every watcher. Keep
// VideoPacket.Data out of JSON: it is the binary tail of this message.
type screenHeader struct {
	InputWidth  int    `json:"inputWidth"`
	InputHeight int    `json:"inputHeight"`
	Codec       string `json:"codec"`
	Seq         string `json:"seq,omitempty"`
	Width       int    `json:"width,omitempty"`
	Height      int    `json:"height,omitempty"`
	PTS         string `json:"pts,omitempty"`
	Session     bool   `json:"session,omitempty"`
	Config      bool   `json:"config,omitempty"`
	Key         bool   `json:"key,omitempty"`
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

	watcher, err := m.attach(r.Context(), device, fps, maxSide)
	if err != nil {
		_ = conn.WriteJSON(map[string]any{"kind": "error", "error": err.Error()})
		return
	}
	defer m.detach(watcher)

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
	if device.Platform == "android" {
		meta["mode"] = "h264"
	}
	if err := conn.WriteJSON(meta); err != nil {
		return
	}
	for {
		select {
		case payload, ok := <-watcher.frames:
			if !ok {
				if err := watcher.source.err; err != nil {
					_ = conn.WriteJSON(map[string]any{"kind": "error", "error": err.Error()})
				}
				return
			}
			_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := conn.WriteMessage(websocket.BinaryMessage, payload); err != nil {
				return
			}
		case <-readDone:
			return
		}
	}
}

func (m *Media) attach(ctx context.Context, device contracts.Device, fps, maxSide int) (*screenWatcher, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	source := m.sources[device.DeviceID]
	// A reconnect can race the last detach. Wait for that producer to
	// release its native stream before opening the same device again.
	for source != nil && !source.hasConsumers() {
		m.mu.Unlock()
		select {
		case <-source.finished:
		case <-ctx.Done():
		}
		m.mu.Lock()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		source = m.sources[device.DeviceID]
	}
	if m.sources == nil {
		return nil, errors.New("DEVICE_PREVIEW_CLOSED")
	}
	if source == nil {
		producerCtx, cancel := context.WithCancel(context.Background())
		source = &screenSource{
			cancel:   cancel,
			finished: make(chan struct{}),
			watchers: make(map[*screenWatcher]struct{}),
			replays:  make(map[*ReplayRecorder]struct{}),
		}
		m.sources[device.DeviceID] = source
		go m.produce(producerCtx, device, fps, maxSide, source)
	}
	capacity := 1
	if device.Platform == "android" {
		capacity = 4
	}
	watcher := &screenWatcher{source: source, frames: make(chan []byte, capacity)}
	if source.config != nil {
		watcher.frames <- source.config
	}
	source.watchers[watcher] = struct{}{}
	return watcher, nil
}

func (m *Media) detach(watcher *screenWatcher) {
	m.mu.Lock()
	defer m.mu.Unlock()
	source := watcher.source
	delete(source.watchers, watcher)
	if !source.hasConsumers() {
		source.cancel()
	}
}

func (m *Media) attachReplay(ctx context.Context, device contracts.Device, windowSeconds int) (*ReplayRecorder, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	source := m.sources[device.DeviceID]
	for source != nil && !source.hasConsumers() {
		m.mu.Unlock()
		select {
		case <-source.finished:
		case <-ctx.Done():
		}
		m.mu.Lock()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		source = m.sources[device.DeviceID]
	}
	if m.sources == nil {
		return nil, errors.New("DEVICE_PREVIEW_CLOSED")
	}
	if source == nil {
		producerCtx, cancel := context.WithCancel(context.Background())
		source = &screenSource{
			cancel:   cancel,
			finished: make(chan struct{}),
			watchers: make(map[*screenWatcher]struct{}),
			replays:  make(map[*ReplayRecorder]struct{}),
		}
		m.sources[device.DeviceID] = source
		go m.produce(producerCtx, device, 0, 0, source)
	}
	rec := &ReplayRecorder{
		media:         m,
		source:        source,
		windowSeconds: windowSeconds,
		window:        time.Duration(windowSeconds) * time.Second,
	}
	if len(source.configSPS) >= 4 && len(source.configPPS) > 0 && source.configWidth > 0 && source.configHeight > 0 {
		rec.onConfig(source.configWidth, source.configHeight, source.configSPS, source.configPPS)
	}
	source.replays[rec] = struct{}{}
	return rec, nil
}

func (m *Media) detachReplay(rec *ReplayRecorder) {
	m.mu.Lock()
	defer m.mu.Unlock()
	source := rec.source
	if source == nil {
		return
	}
	delete(source.replays, rec)
	if !source.hasConsumers() {
		source.cancel()
	}
}

func (m *Media) produce(ctx context.Context, device contracts.Device, fps, maxSide int, source *screenSource) {
	var err error
	if device.Platform == "android" {
		err = m.streamH264(ctx, device, source)
	} else {
		err = m.streamJPEG(ctx, device, fps, maxSide, source)
	}
	source.cancel()
	m.mu.Lock()
	defer m.mu.Unlock()
	source.err = err
	for watcher := range source.watchers {
		watcher.discardPending()
		close(watcher.frames)
	}
	delete(m.sources, device.DeviceID)
	close(source.finished)
}

func (m *Media) publish(source *screenSource, header screenHeader, data []byte) error {
	head, err := json.Marshal(header)
	if err != nil {
		return err
	}
	payload := make([]byte, 4+len(head)+len(data))
	binary.BigEndian.PutUint32(payload, uint32(len(head)))
	copy(payload[4:], head)
	copy(payload[4+len(head):], data)

	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	if header.Session {
		source.config = nil
		source.configWidth = 0
		source.configHeight = 0
		source.configSPS = nil
		source.configPPS = nil
		for rec := range source.replays {
			rec.onSessionReset()
		}
	} else if header.Config {
		source.config = payload
		if header.Codec == "h264" {
			sps, pps := extractRawParameterSets(data)
			if header.Width > 0 && header.Height > 0 {
				source.configWidth = header.Width
				source.configHeight = header.Height
			}
			if sps != nil {
				source.configSPS = sps
			}
			if pps != nil {
				source.configPPS = pps
			}
			if len(source.configSPS) >= 4 && len(source.configPPS) > 0 && source.configWidth > 0 && source.configHeight > 0 {
				for rec := range source.replays {
					rec.onConfig(source.configWidth, source.configHeight, source.configSPS, source.configPPS)
				}
			}
		}
	} else if header.Codec == "h264" {
		for rec := range source.replays {
			rec.onFrame(header, data, now)
		}
	}
	for watcher := range source.watchers {
		if header.Codec == "jpeg" || header.Config || header.Session {
			watcher.discardPending()
			watcher.synced = false
			watcher.frames <- payload
			continue
		}
		if source.config == nil {
			continue
		}
		// Losing any dependent packet breaks this watcher's decode chain.
		// A reset also invalidates the last touchable frame in Studio.
		if len(watcher.frames) == cap(watcher.frames) {
			watcher.discardPending()
			watcher.synced = false
			watcher.frames <- source.config
		}
		if header.Key {
			watcher.synced = true
		}
		if watcher.synced {
			watcher.frames <- payload
		}
	}
	return nil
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
		header := screenHeader{
			Codec: packet.Codec, Seq: packet.Seq, PTS: packet.PTS,
			Width: packet.Width, Height: packet.Height,
			InputWidth: packet.InputWidth, InputHeight: packet.InputHeight,
			Session: packet.Session, Config: packet.Config, Key: packet.Key,
		}
		if err := m.publish(source, header, packet.Data); err != nil {
			return err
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
		width, _ := strconv.Atoi(part.Header.Get("X-Vilox-Input-Width"))
		height, _ := strconv.Atoi(part.Header.Get("X-Vilox-Input-Height"))
		if err := m.publish(source, screenHeader{Codec: "jpeg", InputWidth: width, InputHeight: height}, frame); err != nil {
			return err
		}
	}
}

func (m *Media) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	for _, source := range m.sources {
		source.cancel()
	}
	m.sources = nil
	m.mu.Unlock()
	if m.server != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := m.server.Shutdown(ctx); err != nil {
			_ = m.server.Close()
		}
	}
}
