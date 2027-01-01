// Package webui exposes the Studio UI over an exact local browser origin.
// The browser never sets the Engine's local client identity directly.
package webui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/vilox-io/vilox-device/providers"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/client"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strings"
)

func Handler(c *client.Client, origin, prefix string, assets fs.FS, screen http.Handler,
	importHarmonySigning func(context.Context, string, string, providers.HarmonySigningConfig) error) (http.Handler, error) {
	parsedOrigin, err := ParseOrigin(origin)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	authorize := func(w http.ResponseWriter, r *http.Request) bool {
		if !AllowsRequest(origin, parsedOrigin, r) {
			http.Error(w, "origin denied", 403)
			return false
		}
		return true
	}
	mux.HandleFunc("POST "+prefix+"/harmony-signing", func(w http.ResponseWriter, r *http.Request) {
		if !authorize(w, r) {
			return
		}
		var input struct {
			DeviceID string                         `json:"deviceId"`
			BundleID string                         `json:"bundleId,omitempty"`
			Signing  providers.HarmonySigningConfig `json:"signing"`
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
		if err != nil || contracts.DecodeJSON(body, &input) != nil || input.DeviceID == "" {
			http.Error(w, "HARMONY_SIGNING_CONFIG_INVALID", http.StatusBadRequest)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if err := importHarmonySigning(r.Context(), input.DeviceID, input.BundleID, input.Signing); err != nil {
			code, _, _ := strings.Cut(err.Error(), ":")
			if !strings.HasPrefix(code, "HARMONY_") {
				code = "HARMONY_SIGNING_IMPORT_FAILED"
			}
			http.Error(w, code, http.StatusUnprocessableEntity)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET "+prefix+"/report-download", func(w http.ResponseWriter, r *http.Request) {
		if !authorize(w, r) {
			return
		}
		query := r.URL.Query()
		if len(query) != 2 || len(query["workspace"]) != 1 || len(query["archive"]) != 1 || query.Get("workspace") == "" || query.Get("archive") == "" {
			http.Error(w, "invalid archive scope", 400)
			return
		}
		up, err := http.NewRequestWithContext(r.Context(), "GET", "http://vilox/report/archive?"+query.Encode(), nil)
		if err != nil {
			http.Error(w, "invalid archive scope", 400)
			return
		}
		if c.Kind != "" {
			up.Header.Set("X-Vilox-Client", c.Kind)
		}
		transport := *c.HTTP
		transport.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		response, err := transport.Do(up)
		if err != nil {
			http.Error(w, "archive unavailable", 502)
			return
		}
		defer response.Body.Close()
		for _, name := range []string{"Content-Type", "Content-Length", "Content-Disposition", "Cache-Control", "X-Content-Type-Options"} {
			if value := response.Header.Get(name); value != "" {
				w.Header().Set(name, value)
			}
		}
		w.WriteHeader(response.StatusCode)
		// One bounded relay buffer; downstream backpressure/cancellation reaches
		// the archive owner. The browser receives bytes rather than RPC/base64.
		buffer := make([]byte, 32<<10)
		first := true
		for {
			n, readErr := response.Body.Read(buffer)
			if n > 0 {
				written, writeErr := w.Write(buffer[:n])
				if writeErr != nil || written != n {
					return
				}
				if first {
					if flusher, ok := w.(http.Flusher); ok {
						flusher.Flush()
					}
					first = false
				}
			}
			if readErr != nil {
				return
			}
		}
	})
	mux.HandleFunc("POST "+prefix+"/rpc", func(w http.ResponseWriter, r *http.Request) {
		if !authorize(w, r) {
			return
		}
		body, e := io.ReadAll(io.LimitReader(r.Body, contracts.RPCRequestBytes+1))
		if e != nil || len(body) > contracts.RPCRequestBytes {
			http.Error(w, "budget", 413)
			return
		}
		var req contracts.APIRequest
		if json.Unmarshal(body, &req) != nil {
			http.Error(w, "invalid", 400)
			return
		}
		_, known := contracts.Methods[req.Method]
		if !known || req.Method == "attempt.op" {
			http.Error(w, "invalid", 400)
			return
		}
		ctx, cancel := client.WithRPCBudget(r.Context(), req.Method)
		defer cancel()
		up, e := http.NewRequestWithContext(ctx, "POST", "http://vilox/rpc", bytes.NewReader(body))
		if e != nil {
			return
		}
		if c.Kind != "" {
			up.Header.Set("X-Vilox-Client", c.Kind)
		}
		up.Header.Set("Content-Type", "application/json")
		if req.Method == "mock.select" {
			const header = "X-Vilox-Mock-Selection"
			for _, value := range r.Header.Values(header) {
				up.Header.Add(header, value)
			}
		}
		transport := *c.HTTP
		// A redirect could resend this exact mutation.
		transport.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		response, e := transport.Do(up)
		if e != nil {
			http.Error(w, "host unavailable", 503)
			return
		}
		defer response.Body.Close()
		body, e = io.ReadAll(io.LimitReader(response.Body, contracts.RPCResponseBytes+1))
		if e != nil || len(body) > contracts.RPCResponseBytes {
			http.Error(w, "Engine response budget exceeded", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(response.StatusCode)
		_, _ = w.Write(body)
	})
	events := func(w http.ResponseWriter, r *http.Request) {
		if !authorize(w, r) {
			return
		}
		response, e := c.OpenEvents(r.Context(), r.URL.RawQuery, r.Header.Get("Last-Event-ID"))
		if e != nil {
			http.Error(w, "host unavailable", 503)
			return
		}
		defer response.Body.Close()
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		flusher, ok := w.(http.Flusher)
		if !ok {
			return
		}
		buffer := make([]byte, 4096)
		for {
			n, e := response.Body.Read(buffer)
			if n > 0 {
				if _, err := w.Write(buffer[:n]); err != nil {
					return
				}
				flusher.Flush()
			}
			if e != nil {
				return
			}
		}
	}
	mux.HandleFunc("GET "+prefix+"/events", events)
	mux.HandleFunc("GET /v1/events", events)

	operatorProxy := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: "vilox"})
	operatorProxy.Transport = c.HTTP.Transport
	operatorProxy.Director = func(request *http.Request) {
		request.URL.Scheme = "http"
		request.URL.Host = "vilox"
		if c.Kind != "" {
			request.Header.Set("X-Vilox-Client", c.Kind)
		}
	}
	mux.HandleFunc("GET /v1/files", func(w http.ResponseWriter, r *http.Request) {
		if !authorize(w, r) {
			return
		}
		operatorProxy.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /v1/logs", func(w http.ResponseWriter, r *http.Request) {
		if !authorize(w, r) {
			return
		}
		operatorProxy.ServeHTTP(w, r)
	})
	mux.HandleFunc("POST /v1/uploads", func(w http.ResponseWriter, r *http.Request) {
		if !authorize(w, r) {
			return
		}
		operatorProxy.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /v1/video", func(w http.ResponseWriter, r *http.Request) {
		if !authorize(w, r) {
			return
		}
		screen.ServeHTTP(w, r)
	})

	if assets != nil {
		if index, err := fs.Stat(assets, "index.html"); err != nil || !index.Mode().IsRegular() {
			return nil, errors.New("STUDIO_WEB_ASSETS_REQUIRED")
		}
		files := http.FileServerFS(assets)
		mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
			if r.Host != parsedOrigin.Host {
				http.Error(w, "host denied", 403)
				return
			}
			name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
			if name == "" {
				name = "index.html"
			}
			info, err := fs.Stat(assets, name)
			if err != nil || info.IsDir() {
				apiPath := strings.TrimPrefix(prefix, "/")
				if path.Ext(name) != "" || apiPath != "" && (name == apiPath || strings.HasPrefix(name, apiPath+"/")) {
					http.NotFound(w, r)
					return
				}
				copy := r.Clone(r.Context())
				copy.URL.Path = "/"
				r = copy
			}
			w.Header().Set("X-Content-Type-Options", "nosniff")
			if strings.HasPrefix(name, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "no-cache")
			}
			w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; connect-src 'self' ws://127.0.0.1:*; object-src 'none'; frame-ancestors 'none'; base-uri 'self'")
			files.ServeHTTP(w, r)
		})
	}
	return mux, nil
}
func ParseOrigin(raw string) (*url.URL, error) {
	origin, err := url.Parse(raw)
	if err != nil || origin.Scheme != "http" || origin.User != nil || origin.RawQuery != "" || origin.Fragment != "" || origin.Path != "" || net.ParseIP(origin.Hostname()) == nil || !net.ParseIP(origin.Hostname()).IsLoopback() {
		return nil, errors.New("exact loopback UI origin required")
	}
	return origin, nil
}
func AllowsRequest(raw string, origin *url.URL, request *http.Request) bool {
	return origin != nil && request.Host == origin.Host && (request.Header.Get("Origin") == raw || request.Method == "GET" && request.Header.Get("Origin") == "" && request.Header.Get("Sec-Fetch-Site") == "same-origin")
}
