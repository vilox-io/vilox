package network

import (
	"errors"
	"github.com/elazarl/goproxy"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type trackedResponseBody struct {
	io.Reader
	closes int
}

func (body *trackedResponseBody) Close() error { body.closes++; return nil }

type failingResponseReader struct{}

func (failingResponseReader) Read([]byte) (int, error) { return 0, errors.New("upstream disconnected") }
func TestPatchResponseTransfersBodyOwnership(t *testing.T) {
	for _, protocol := range []string{"json", "pb"} {
		for _, failure := range []string{"status", "content-type", "encoding", "read"} {
			t.Run(protocol+"/"+failure, func(t *testing.T) {
				body := &trackedResponseBody{Reader: strings.NewReader(`{}`)}
				response := &http.Response{StatusCode: 200, Header: make(http.Header), Body: body, Trailer: make(http.Header)}
				content := "application/json"
				if protocol == "pb" {
					content = "application/grpc"
				}
				response.Header.Set("Content-Type", content)
				switch failure {
				case "status":
					response.StatusCode = 500
				case "content-type":
					response.Header.Set("Content-Type", "text/plain")
				case "encoding":
					response.Header.Set("Content-Encoding", "unsupported")
				case "read":
					body.Reader = failingResponseReader{}
				}
				service := &Service{}
				tx := &transaction{flow: &Flow{}}
				ctx := &goproxy.ProxyCtx{Req: httptest.NewRequest("GET", "http://fixture.invalid/item", nil)}
				var result *http.Response
				if protocol == "json" {
					result = service.patchJSONResponse(response, tx, ctx)
				} else {
					result = service.patchPBResponse(response, tx, ctx)
				}
				defer result.Body.Close()
				if result.StatusCode != 502 || body.closes != 1 {
					t.Fatalf("status=%d original body closes=%d", result.StatusCode, body.closes)
				}
			})
		}
	}
}
