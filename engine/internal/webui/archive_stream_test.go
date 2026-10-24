package webui

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/client"
)

type archiveBody struct {
	io.Reader
	close func()
}

func (b *archiveBody) Close() error { b.close(); return nil }

func TestArchiveDownloadRelaysBeforeWholeArchiveAndCancelsUpstream(t *testing.T) {
	var handler http.Handler
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handler.ServeHTTP(w, r) }))
	defer server.Close()
	c := client.New("unused", "private-operator-token")
	closed := make(chan struct{})
	var once sync.Once
	c.HTTP.Transport = budgetTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/report/archive" || r.URL.Query().Get("workspace") != "w" || r.URL.Query().Get("archive") != "archive-a" {
			t.Error("wrong original archive scope", r.URL)
		}
		if r.Header.Get("Authorization") != "Bearer private-operator-token" {
			t.Error("upstream identity missing")
		}
		reader, writer := io.Pipe()
		context.AfterFunc(r.Context(), func() { _ = reader.CloseWithError(r.Context().Err()) })
		go func() { _, _ = writer.Write(bytes.Repeat([]byte("x"), 8192)); <-closed; _ = writer.Close() }()
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/zip"}, "Content-Disposition": {"attachment; filename=report.zip"}}, Body: &archiveBody{Reader: reader, close: func() { once.Do(func() { close(closed) }); _ = reader.Close() }}}, nil
	})
	var err error
	handler, err = Handler(c, server.URL, "/__vilox", nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	request, _ := http.NewRequestWithContext(ctx, "GET", server.URL+"/__vilox/report-download?workspace=w&archive=archive-a", nil)
	request.Header.Set("Origin", server.URL)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data := make([]byte, 8192)
	if _, err = io.ReadFull(response.Body, data); err != nil {
		t.Fatal("buffered entire upstream instead of streaming", err)
	}
	if response.StatusCode != 200 || !strings.Contains(response.Header.Get("Content-Disposition"), "attachment") {
		t.Fatal(response.StatusCode, response.Header)
	}
	cancel()
	_ = response.Body.Close()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("browser cancellation left upstream archive reader alive")
	}
}

func TestArchiveDownloadRejectsForeignOriginAndDuplicateScopeBeforeUpstream(t *testing.T) {
	const origin = "http://127.0.0.1:5123"
	c := client.New("unused", "")
	var calls atomic.Int32
	c.HTTP.Transport = budgetTransport(func(*http.Request) (*http.Response, error) { calls.Add(1); return nil, io.EOF })
	handler, err := Handler(c, origin, "/__vilox", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		origin, url string
		code        int
	}{
		{"http://other.invalid", "?workspace=w&archive=a", 403},
		{origin, "?workspace=w&workspace=x&archive=a", 400},
	} {
		request := httptest.NewRequest("GET", origin+"/__vilox/report-download"+test.url, nil)
		request.Header.Set("Origin", test.origin)
		writer := httptest.NewRecorder()
		handler.ServeHTTP(writer, request)
		if writer.Code != test.code {
			t.Fatal(writer.Code, test)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("rejected download touched archive", calls.Load())
	}
}
