package authority

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"encoding/hex"
	"errors"
	"github.com/gorilla/websocket"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"
)

type mediaTicket struct {
	Actor, Workspace, Device, Mode string
	Expires                        time.Time
}
type mediaSession struct {
	Actor, Workspace string
	Cancel           context.CancelFunc
}
type Media struct {
	Authority      *Authority
	ScrcpyArtifact string
	mu             sync.Mutex
	tickets        map[string]mediaTicket
	sessions       map[string]mediaSession
	mjpeg          map[string]*mjpegHub
	server         *http.Server
	address        string
	origins        map[string]bool
}

func NewMedia(a *Authority, artifact string, origins []string) (*Media, error) {
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		return nil, e
	}
	m := &Media{Authority: a, ScrcpyArtifact: artifact, tickets: map[string]mediaTicket{}, sessions: map[string]mediaSession{}, mjpeg: map[string]*mjpegHub{}, address: listener.Addr().String(), origins: map[string]bool{}}
	for _, origin := range origins {
		m.origins[origin] = true
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /frames", m.frames)
	m.server = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 8192}
	go m.server.Serve(listener)
	return m, nil
}
func (m *Media) Open(ctx context.Context, actor, workspace, device, mode string) (map[string]any, error) {
	d, e := m.Authority.Device(ctx, device)
	if e != nil {
		return nil, e
	}
	if d.HoldID != "" {
		h, e := m.Authority.Hold(ctx, d.HoldID, workspace)
		if e != nil || h.WorkspaceID != workspace {
			return nil, errors.New("MEDIA_WORKSPACE_BUSY")
		}
	}
	if mode != "h264" && mode != "screenshots" && mode != "mjpeg" {
		return nil, errors.New("MEDIA_MODE_REQUIRED")
	}
	if mode == "h264" {
		cap, ok := d.Capabilities["preview.h264"]
		if !ok || cap.Status != "available" {
			return nil, errors.New("MEDIA_H264_UNAVAILABLE")
		}
	} else if mode == "screenshots" {
		cap, ok := d.Capabilities["observe"]
		if !ok || cap.Status != "available" {
			return nil, errors.New("MEDIA_OBSERVE_UNAVAILABLE")
		}
	} else {
		if d.Platform != "ios" && d.Platform != "harmony" {
			return nil, errors.New("MEDIA_MJPEG_UNAVAILABLE")
		}
		cap, ok := d.Capabilities["observe"]
		if !ok || cap.Status != "available" {
			return nil, errors.New("MEDIA_OBSERVE_UNAVAILABLE")
		}
	}
	raw := make([]byte, 32)
	if _, e = rand.Read(raw); e != nil {
		return nil, e
	}
	secret := hex.EncodeToString(raw)
	hash := sha256.Sum256(raw)
	key := hex.EncodeToString(hash[:])
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, t := range m.tickets {
		if time.Now().After(t.Expires) {
			delete(m.tickets, k)
		}
	}
	if len(m.tickets) >= 64 {
		return nil, errors.New("MEDIA_TICKET_BUDGET")
	}
	m.tickets[key] = mediaTicket{Actor: actor, Workspace: workspace, Device: device, Mode: mode, Expires: time.Now().Add(30 * time.Second)}
	return map[string]any{"url": "ws://" + m.address + "/frames?ticket=" + secret, "expiresAt": time.Now().Add(30 * time.Second).UTC().Format(time.RFC3339Nano), "mode": mode, "evidence": false}, nil
}
func (m *Media) frames(w http.ResponseWriter, r *http.Request) {
	origin := r.Header.Get("Origin")
	if !m.origins[origin] {
		http.Error(w, "origin denied", 403)
		return
	}
	raw, e := hex.DecodeString(r.URL.Query().Get("ticket"))
	if e != nil || len(raw) != 32 {
		http.Error(w, "ticket denied", 403)
		return
	}
	hash := sha256.Sum256(raw)
	key := hex.EncodeToString(hash[:])
	m.mu.Lock()
	ticket, ok := m.tickets[key]
	if ok {
		delete(m.tickets, key)
	}
	m.mu.Unlock()
	if !ok || time.Now().After(ticket.Expires) {
		http.Error(w, "ticket expired or consumed", 403)
		return
	}
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return m.origins[r.Header.Get("Origin")] }, HandshakeTimeout: 5 * time.Second}
	socket, e := upgrader.Upgrade(w, r, nil)
	if e != nil {
		return
	}
	defer socket.Close()
	socket.SetReadLimit(1024)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	id := store.ID("preview")
	m.mu.Lock()
	m.sessions[id] = mediaSession{Actor: ticket.Actor, Workspace: ticket.Workspace, Cancel: cancel}
	m.mu.Unlock()
	defer func() { m.mu.Lock(); delete(m.sessions, id); m.mu.Unlock() }()
	go func() {
		for {
			if _, _, err := socket.ReadMessage(); err != nil {
				cancel()
				return
			}
		}
	}()
	_ = socket.WriteJSON(map[string]any{"sessionId": id, "previewOnly": true})
	d, e := m.Authority.Device(ctx, ticket.Device)
	if e != nil {
		return
	}
	provider := m.Authority.providers[d.Platform]
	if ticket.Mode == "mjpeg" {
		m.serveMJPEG(ctx, socket, d)
		return
	}
	if ticket.Mode == "h264" {
		video, ok := provider.(interface {
			Video(context.Context, contracts.Device, string) (*providers.VideoReader, error)
		})
		if !ok {
			return
		}
		stream, e := video.Video(ctx, d, m.ScrcpyArtifact)
		if e != nil {
			return
		}
		defer stream.Close()
		for {
			packet, e := stream.Next()
			if e != nil {
				return
			}
			packet.ReceivedAt = store.Now()
			socket.SetWriteDeadline(time.Now().Add(2 * time.Second))
			if e = socket.WriteJSON(packet); e != nil {
				return
			}
		}
	}
	if provider == nil {
		return
	}
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		releaseNative, e := m.Authority.nativeTurn(ctx, d.DeviceID)
		if e != nil {
			return
		}
		observation, e := provider.Observe(ctx, d, contracts.ObservePixels, providers.CaptureOptions{Keyboard: true})
		releaseNative()
		if e != nil {
			return
		}
		packet := providers.VideoPacket{Seq: observation.CaptureSeq, Codec: "png", PTS: strconv.FormatInt(time.Now().UnixMicro(), 10), Data: observation.Screenshot, ReceivedAt: store.Now()}
		socket.SetWriteDeadline(time.Now().Add(2 * time.Second))
		if e = socket.WriteJSON(packet); e != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
func (m *Media) Stop(actor, workspace, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	session, ok := m.sessions[id]
	if !ok {
		return nil
	}
	if session.Actor != actor || session.Workspace != workspace {
		return errors.New("FORBIDDEN")
	}
	session.Cancel()
	return nil
}
func (m *Media) Close() {
	m.mu.Lock()
	for _, session := range m.sessions {
		session.Cancel()
	}
	for _, hub := range m.mjpeg {
		hub.stop()
	}
	m.mu.Unlock()
	m.server.Close()
}
