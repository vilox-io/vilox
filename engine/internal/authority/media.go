package authority

import (
	"bytes"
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

const (
	// Keep the H.264 watcher queue larger than the cached GOP plus config so
	// late joiners can hydrate in one non-blocking burst without resetting on
	// short main-thread jitters.
	h264WatcherCapacity = 64
	h264MaxGOPFrames    = 60
	h264MaxGOPBytes     = 2 << 20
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

func (m *Media) resolveMode(device contracts.Device, requested string) (string, error) {
	switch requested {
	case "":
		if m.usesH264(device) {
			return "h264", nil
		}
		return "screenshots", nil
	case "h264":
		if !m.usesH264(device) {
			return "", errors.New("DEVICE_PREVIEW_MODE_UNSUPPORTED")
		}
		return "h264", nil
	case "screenshots":
		if device.Platform != "ios" && device.Platform != "harmony" {
			return "", errors.New("DEVICE_PREVIEW_MODE_UNSUPPORTED")
		}
		return "screenshots", nil
	default:
		return "", errors.New("DEVICE_PREVIEW_MODE_INVALID")
	}
}

func (m *Media) Ticket(ctx context.Context, deviceID string, fps, maxSide int, requestedMode string, sameOrigin bool) (ScreenTicket, error) {
	device, err := m.Authority.LiveDevice(ctx, deviceID)
	if err != nil {
		return ScreenTicket{}, err
	}
	mode, err := m.resolveMode(device, requestedMode)
	if err != nil {
		return ScreenTicket{}, err
	}
	if device.Platform == "android" && m.ScrcpyArtifact == "" {
		return ScreenTicket{}, errors.New("DEVICE_PREVIEW_ARTIFACT_UNAVAILABLE")
	}
	query := url.Values{"deviceId": []string{deviceID}, "mode": []string{mode}}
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
	h264     bool
	cancel   context.CancelFunc
	finished chan struct{}
	err      error // published by closing each watcher's queue

	// Media.mu protects membership, the current H.264 configuration/GOP,
	// latest JPEG frame and all queue writes. A socket only reads its own queue.
	watchers  map[*screenWatcher]struct{}
	replays   map[*ReplayRecorder]struct{}
	config    []byte
	configSPS []byte
	configPPS []byte
	configDim [4]int
	gop       [][]byte
	gopBytes  int
	lastJPEG  []byte
}

func (s *screenSource) hasConsumers() bool {
	return len(s.watchers) > 0 || len(s.replays) > 0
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

func (m *Media) defaultJPEGFPS(device contracts.Device) int {
	// iOS Simulators run natively on the host Mac with ample headroom when idle,
	// while occupied runs and physical/wireless devices stay at 10fps to avoid
	// contending with test execution or draining battery/bandwidth.
	if device.Platform == "ios" && device.Kind == "simulator" && m.Authority.OccupiedBy(device.DeviceID) == "" {
		return 24
	}
	return 10
}

func (m *Media) ServeVideo(w http.ResponseWriter, r *http.Request) {
	deviceID := r.URL.Query().Get("deviceId")
	if deviceID == "" {
		http.Error(w, "deviceId required", http.StatusBadRequest)
		return
	}
	fps, _ := strconv.Atoi(r.URL.Query().Get("fps"))
	maxSide, _ := strconv.Atoi(r.URL.Query().Get("maxSide"))
	requestedMode := r.URL.Query().Get("mode")
	if maxSide <= 0 {
		maxSide = 1280
	}
	device, err := m.Authority.LiveDevice(r.Context(), deviceID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	mode, err := m.resolveMode(device, requestedMode)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if fps <= 0 {
		fps = m.defaultJPEGFPS(device)
	}
	conn, err := m.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	watcher, err := m.attach(r.Context(), device, mode == "h264", fps, maxSide)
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
	if watcher.source.h264 {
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

func mediaSourceKey(deviceID string, h264 bool) string {
	if h264 {
		return deviceID + ":h264"
	}
	return deviceID + ":screenshots"
}

// Preview and failure replay share a single producer per device and mode.
// Caller holds Media.mu and registers its consumer before releasing the lock.
func (m *Media) sourceLocked(ctx context.Context, device contracts.Device, h264 bool, fps, maxSide int) (*screenSource, error) {
	key := mediaSourceKey(device.DeviceID, h264)
	source := m.sources[key]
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
		source = m.sources[key]
	}
	if m.sources == nil {
		return nil, errors.New("DEVICE_PREVIEW_CLOSED")
	}
	if source == nil {
		producerCtx, cancel := context.WithCancel(context.Background())
		source = &screenSource{
			h264:   h264,
			cancel: cancel, finished: make(chan struct{}),
			watchers: make(map[*screenWatcher]struct{}),
			replays:  make(map[*ReplayRecorder]struct{}),
		}
		m.sources[key] = source
		go m.produce(producerCtx, key, device, fps, maxSide, source)
	}
	return source, nil
}

func (m *Media) attach(ctx context.Context, device contracts.Device, h264 bool, fps, maxSide int) (*screenWatcher, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	source, err := m.sourceLocked(ctx, device, h264, fps, maxSide)
	if err != nil {
		return nil, err
	}
	capacity := 1
	if source.h264 {
		capacity = h264WatcherCapacity
	}
	watcher := &screenWatcher{source: source, frames: make(chan []byte, capacity)}
	if source.h264 {
		if source.config != nil {
			watcher.frames <- source.config
			if len(source.gop) > 0 {
				for _, frame := range source.gop {
					watcher.frames <- frame
				}
				watcher.synced = true
			}
		}
	} else if source.lastJPEG != nil {
		watcher.frames <- source.lastJPEG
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
	source, err := m.sourceLocked(ctx, device, true, 0, 0)
	if err != nil {
		return nil, err
	}
	rec := &ReplayRecorder{
		media:         m,
		source:        source,
		windowSeconds: windowSeconds,
		window:        time.Duration(windowSeconds) * time.Second,
	}
	rec.onConfig(source.configDim[0], source.configDim[1], source.configSPS, source.configPPS)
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

func (m *Media) produce(ctx context.Context, key string, device contracts.Device, fps, maxSide int, source *screenSource) {
	var err error
	if source.h264 {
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
	delete(m.sources, key)
	close(source.finished)
}

func encodeScreenPacket(header screenHeader, data []byte) ([]byte, error) {
	head, err := json.Marshal(header)
	if err != nil {
		return nil, err
	}
	payload := make([]byte, 4+len(head)+len(data))
	binary.BigEndian.PutUint32(payload, uint32(len(head)))
	copy(payload[4:], head)
	copy(payload[4+len(head):], data)
	return payload, nil
}

func (s *screenSource) clearH264State() {
	s.config = nil
	s.configSPS = nil
	s.configPPS = nil
	s.configDim = [4]int{}
	s.gop = nil
	s.gopBytes = 0
}

func (m *Media) publishH264Config(source *screenSource, header screenHeader, data []byte) error {
	sps, pps := extractRawParameterSets(data)
	dim := [4]int{header.Width, header.Height, header.InputWidth, header.InputHeight}

	m.mu.Lock()
	defer m.mu.Unlock()
	if source.configDim != dim {
		source.clearH264State()
		source.configDim = dim
		for rec := range source.replays {
			rec.onSessionReset()
		}
	}
	if sps != nil {
		source.configSPS = sps
	}
	if pps != nil {
		source.configPPS = pps
	}
	if source.configSPS == nil || source.configPPS == nil {
		return nil
	}
	var combined []byte
	for _, unit := range [][]byte{source.configSPS, source.configPPS} {
		combined = append(combined, 0, 0, 0, 1)
		combined = append(combined, unit...)
	}
	for rec := range source.replays {
		rec.onConfig(header.Width, header.Height, source.configSPS, source.configPPS)
	}
	payload, err := encodeScreenPacket(header, combined)
	if err != nil {
		return err
	}
	source.config = payload
	source.gop = nil
	source.gopBytes = 0
	for watcher := range source.watchers {
		watcher.discardPending()
		watcher.synced = false
		watcher.frames <- payload
	}
	return nil
}

func (m *Media) publish(source *screenSource, header screenHeader, data []byte) error {
	if header.Codec == "h264" && header.Config {
		return m.publishH264Config(source, header, data)
	}
	payload, err := encodeScreenPacket(header, data)
	if err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if header.Codec == "jpeg" {
		if bytes.Equal(payload, source.lastJPEG) {
			return nil
		}
		source.lastJPEG = payload
	} else if header.Session {
		source.clearH264State()
		for rec := range source.replays {
			rec.onSessionReset()
		}
	} else if header.Codec == "h264" && source.config != nil {
		now := time.Now()
		for rec := range source.replays {
			rec.onFrame(header, data, now)
		}
		if header.Key {
			if len(payload) <= h264MaxGOPBytes {
				source.gop = [][]byte{payload}
				source.gopBytes = len(payload)
			} else {
				source.gop = nil
				source.gopBytes = 0
			}
		} else if len(source.gop) > 0 {
			if len(source.gop) < h264MaxGOPFrames && source.gopBytes+len(payload) <= h264MaxGOPBytes {
				source.gop = append(source.gop, payload)
				source.gopBytes += len(payload)
			} else {
				source.gop = nil
				source.gopBytes = 0
			}
		}
	}
	for watcher := range source.watchers {
		if header.Codec == "jpeg" || header.Session {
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
	var frameBuf bytes.Buffer
	for {
		part, err := reader.NextPart()
		if err != nil {
			return err
		}
		if frameBuf.Cap() > 4<<20 {
			frameBuf = bytes.Buffer{}
		} else {
			frameBuf.Reset()
		}
		if _, err := io.Copy(&frameBuf, io.LimitReader(part, 8<<20)); err != nil {
			return err
		}
		frame := frameBuf.Bytes()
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
