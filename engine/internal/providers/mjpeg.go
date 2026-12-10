package providers

import (
	"bytes"
	"context"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/executiontrace"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"sync"
)

// Stream keeps the HTTP response body open for a long-lived native stream.
// Closing the returned body ends the binding call and releases the Agent.
func (a *Agent) Stream(ctx context.Context, method string, in any) (io.ReadCloser, error) {
	if method != "mjpeg" {
		return nil, &ProtocolError{Code: "NATIVE_STREAM_METHOD_INVALID"}
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil, &TransportError{Cause: errors.New("NATIVE_BINDING_CLOSED")}
	}
	a.calls.Add(1)
	a.mu.Unlock()
	bound, cancelBinding := context.WithCancel(ctx)
	stopBinding := context.AfterFunc(a.root, cancelBinding)
	body, err := json.Marshal(in)
	if err != nil {
		stopBinding()
		cancelBinding()
		a.calls.Done()
		return nil, &TransportError{Cause: err}
	}
	request, err := http.NewRequestWithContext(bound, http.MethodPost, a.BaseURL+"/v2/"+method, bytes.NewReader(body))
	if err != nil {
		stopBinding()
		cancelBinding()
		a.calls.Done()
		return nil, &TransportError{Cause: err}
	}
	request.Header.Set("Content-Type", "application/json")
	if a.AccessToken != "" {
		request.Header.Set("X-Vilox-Runner-Token", a.AccessToken)
	}
	if id := executiontrace.TraceID(ctx); id != "" {
		request.Header.Set("X-Vilox-Trace-ID", id)
	}
	response, err := a.Control.Do(request)
	if err != nil {
		stopBinding()
		cancelBinding()
		a.calls.Done()
		return nil, &TransportError{Written: true, Cause: err}
	}
	if response.StatusCode != http.StatusOK {
		defer response.Body.Close()
		stopBinding()
		cancelBinding()
		a.calls.Done()
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		return nil, &ProtocolError{Code: "NATIVE_HTTP_RESPONSE_INVALID"}
	}
	media, parameters, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || media != "multipart/x-mixed-replace" || parameters["boundary"] != "vilox" {
		_ = response.Body.Close()
		stopBinding()
		cancelBinding()
		a.calls.Done()
		return nil, &ProtocolError{Code: "NATIVE_STREAM_CONTENT_INVALID"}
	}
	return &agentStream{ReadCloser: response.Body, stop: stopBinding, cancel: cancelBinding, calls: &a.calls}, nil
}

type agentStream struct {
	io.ReadCloser
	stop   func() bool
	cancel context.CancelFunc
	calls  *sync.WaitGroup
	once   sync.Once
}

func (s *agentStream) Close() error {
	var err error
	s.once.Do(func() {
		err = s.ReadCloser.Close()
		s.stop()
		s.cancel()
		s.calls.Done()
	})
	return err
}

func (p *PlatformProvider) MJPEG(ctx context.Context, d contracts.Device, fps, maxSide int) (io.ReadCloser, error) {
	if p.Name != "ios" && p.Name != "harmony" {
		return nil, errors.New("DEVICE_MJPEG_UNSUPPORTED")
	}
	if fps < 1 || fps > 30 || maxSide < 64 || maxSide > 8192 {
		return nil, errors.New("DEVICE_MJPEG_PARAMETERS_INVALID")
	}
	agent, err := p.Registry.Get(d)
	if err != nil {
		return nil, err
	}
	return agent.Stream(ctx, "mjpeg", map[string]int{"fps": fps, "maxSide": maxSide})
}
