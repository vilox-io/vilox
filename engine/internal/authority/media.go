package authority

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"dev.vilox/engine/internal/contracts"
)

// Media serves the live MJPEG screen for Studio. It holds no device ownership
// and has no session state beyond the HTTP connection.
type Media struct {
	Authority      *Authority
	ScrcpyArtifact string
	address        string
	server         *http.Server
}

func NewMedia(a *Authority, artifact string) (*Media, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	m := &Media{Authority: a, ScrcpyArtifact: artifact, address: listener.Addr().String()}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /screen", m.ServeScreen)
	m.server = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 8192}
	go m.server.Serve(listener)
	return m, nil
}

func (m *Media) Screen(ctx context.Context, deviceID string, fps, maxSide int) (string, error) {
	if _, err := m.Authority.LiveDevice(ctx, deviceID); err != nil {
		return "", err
	}
	return "http://" + m.address + "/screen?" + screenQuery(deviceID, fps, maxSide), nil
}

func (m *Media) ScreenPath(ctx context.Context, deviceID string, fps, maxSide int) (string, error) {
	if _, err := m.Authority.LiveDevice(ctx, deviceID); err != nil {
		return "", err
	}
	return "/v1/screen?" + screenQuery(deviceID, fps, maxSide), nil
}

func screenQuery(deviceID string, fps, maxSide int) string {
	if fps <= 0 {
		fps = 10
	}
	if maxSide <= 0 {
		maxSide = 1280
	}
	values := url.Values{"deviceId": []string{deviceID}, "fps": []string{strconv.Itoa(fps)}, "maxSide": []string{strconv.Itoa(maxSide)}}
	return values.Encode()
}

func (m *Media) ServeScreen(w http.ResponseWriter, r *http.Request) {
	deviceID := r.URL.Query().Get("deviceId")
	fps, _ := strconv.Atoi(r.URL.Query().Get("fps"))
	maxSide, _ := strconv.Atoi(r.URL.Query().Get("maxSide"))
	if fps <= 0 {
		fps = 10
	}
	if maxSide <= 0 {
		maxSide = 1280
	}
	release, err := m.Authority.holdDevice(deviceID, "studio")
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
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary=frame")
	w.WriteHeader(http.StatusOK)
	writer := multipart.NewWriter(w)
	if err := writer.SetBoundary("frame"); err != nil {
		return
	}
	interval := time.Second / time.Duration(fps)
	source := m.Authority.providers[device.Platform]
	if device.Platform != "android" {
		streamer, ok := source.(interface {
			MJPEG(context.Context, contracts.Device, int, int) (io.ReadCloser, error)
		})
		if !ok {
			http.Error(w, "DEVICE_MJPEG_UNSUPPORTED", http.StatusNotImplemented)
			return
		}
		stream, err := streamer.MJPEG(r.Context(), device, fps, maxSide)
		if err != nil {
			return
		}
		defer stream.Close()
		reader := multipart.NewReader(stream, "vilox")
		for {
			part, err := reader.NextPart()
			if err != nil {
				return
			}
			frame, err := io.ReadAll(part)
			if err != nil || writeJPEGPart(writer, frame) != nil {
				return
			}
			flusher.Flush()
		}
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		observation, err := m.Authority.ObserveDevice(r.Context(), deviceID, false)
		if err != nil {
			return
		}
		if err = writeJPEGPart(writer, observation.Screenshot); err != nil {
			return
		}
		flusher.Flush()
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
		}
	}
}

func writeJPEGPart(writer *multipart.Writer, frame []byte) error {
	if len(frame) == 0 {
		return nil
	}
	part, err := writer.CreatePart(map[string][]string{"Content-Type": {"image/jpeg"}})
	if err != nil {
		return err
	}
	if _, err = io.Copy(part, bytes.NewReader(frame)); err != nil {
		return err
	}
	return nil
}

func (m *Media) Close() {
	if m != nil && m.server != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := m.server.Shutdown(ctx); err != nil {
			_ = m.server.Close()
		}
	}
}
