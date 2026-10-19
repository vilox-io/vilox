// vilox-dev-bridge is a localhost browser bridge for an explicitly fake-only host.
package main

import (
	"context"
	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

func main() {
	root := flag.String("state", "", "explicit fake-only state root")
	origin := flag.String("origin", "http://127.0.0.1:5123", "exact development UI origin")
	listen := flag.String("listen", "127.0.0.1:0", "loopback endpoint")
	flag.Parse()
	if *root == "" {
		panic("explicit fake state required")
	}
	token, e := client.Credentials(*root, "desktop", true)
	if e != nil {
		panic("fake-only credentials unavailable")
	}
	c := client.New(client.Socket(*root), token)
	status, e := c.Call(context.Background(), "studio.status", "", map[string]any{})
	var info map[string]any
	if e != nil || json.Unmarshal(status, &info) != nil || info["testMode"] != true {
		panic("development bridge only accepts a verified fake-only host")
	}
	host, _, e := net.SplitHostPort(*listen)
	if e != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		panic("loopback endpoint required")
	}
	mux := http.NewServeMux()
	authorize := func(w http.ResponseWriter, r *http.Request) bool {
		parsedOrigin, _ := url.Parse(*origin)
		sameOriginGet := r.Method == "GET" && r.Header.Get("Origin") == "" && r.Header.Get("Sec-Fetch-Site") == "same-origin" && parsedOrigin != nil && r.Host == parsedOrigin.Host
		if r.Header.Get("Origin") != *origin && !sameOriginGet {
			http.Error(w, "origin denied", 403)
			return false
		}
		return true
	}
	mux.HandleFunc("POST /rpc", func(w http.ResponseWriter, r *http.Request) {
		if !authorize(w, r) {
			return
		}
		body, e := io.ReadAll(io.LimitReader(r.Body, 16<<20+1))
		if e != nil || len(body) > 16<<20 {
			http.Error(w, "budget", 413)
			return
		}
		var req contracts.APIRequest
		if json.Unmarshal(body, &req) != nil || req.Method == "attempt.op" {
			http.Error(w, "invalid", 400)
			return
		}
		up, e := http.NewRequestWithContext(r.Context(), "POST", "http://vilox/rpc", strings.NewReader(string(body)))
		if e != nil {
			return
		}
		up.Header.Set("Authorization", "Bearer "+token)
		up.Header.Set("Content-Type", "application/json")
		response, e := c.HTTP.Do(up)
		if e != nil {
			http.Error(w, "host unavailable", 503)
			return
		}
		defer response.Body.Close()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(response.StatusCode)
		io.Copy(w, io.LimitReader(response.Body, 32<<20))
	})
	mux.HandleFunc("GET /events", func(w http.ResponseWriter, r *http.Request) {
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
	})
	ln, e := net.Listen("tcp", *listen)
	if e != nil {
		panic(e)
	}
	fmt.Println("http://" + ln.Addr().String())
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 1 << 16}
	if e = server.Serve(ln); e != nil && e != http.ErrServerClosed {
		fmt.Fprintln(os.Stderr, "development bridge stopped")
		os.Exit(1)
	}
}
