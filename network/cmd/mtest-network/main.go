package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"google.golang.org/protobuf/proto"
	"io"
	network "mtest.local/network"
	"mtest.local/network/providers/bsr"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

func main() {
	proxyAddr := flag.String("proxy", "127.0.0.1:0", "proxy bind address")
	adminAddr := flag.String("admin", "127.0.0.1:0", "admin bind address")
	archive := flag.String("archive", "", "run-specific full flow archive")
	data := flag.String("data", ".mtest/network", "private state directory")
	describe := flag.String("describe-schema", "", "read a local schema without starting a proxy")
	filter := flag.String("filter", "", "filter protocol symbol names")
	symbol := flag.String("symbol", "", "RPC method or message full name")
	offset := flag.Int("offset", 0, "schema result offset")
	limit := flag.Int("limit", 40, "schema result page size")
	flag.Parse()
	if *describe != "" {
		registry, err := network.LoadSchema(*describe)
		fatal(err)
		value, err := registry.Describe(*symbol, *offset, *limit, *filter)
		fatal(err)
		fatal(json.NewEncoder(os.Stdout).Encode(value))
		return
	}
	token := os.Getenv("MTEST_NETWORK_TOKEN")
	if len(token) < 24 {
		fmt.Fprintln(os.Stderr, "MTEST_NETWORK_TOKEN must be set")
		os.Exit(1)
	}
	ca, err := network.LoadCA(*data)
	fatal(err)
	s := network.NewService(ca)
	fatal(s.SetArchive(*archive))
	proxyListener, err := net.Listen("tcp", *proxyAddr)
	fatal(err)
	adminListener, err := net.Listen("tcp", *adminAddr)
	fatal(err)
	if !adminListener.Addr().(*net.TCPAddr).IP.IsLoopback() {
		fmt.Fprintln(os.Stderr, "admin must bind loopback")
		os.Exit(1)
	}
	mux := http.NewServeMux()
	write := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		write(w, 200, map[string]any{"ready": true, "proxy": proxyListener.Addr().String()})
	})
	mux.HandleFunc("GET /flows", func(w http.ResponseWriter, r *http.Request) { write(w, 200, s.Snapshot()) })
	mux.HandleFunc("GET /flows/full", func(w http.ResponseWriter, r *http.Request) { write(w, 200, s.SnapshotFull()) })
	mux.HandleFunc("POST /activate", func(w http.ResponseWriter, r *http.Request) {
		var scene network.Scene
		if e := json.NewDecoder(io.LimitReader(r.Body, 16<<20)).Decode(&scene); e != nil {
			write(w, 400, map[string]string{"error": e.Error()})
			return
		}
		if e := s.Activate(scene); e != nil {
			write(w, 409, map[string]string{"error": e.Error()})
			return
		}
		write(w, 200, map[string]string{"scenarioId": scene.ID})
	})
	mux.HandleFunc("POST /schema", func(w http.ResponseWriter, r *http.Request) {
		var v struct {
			Path string `json:"path"`
		}
		if e := json.NewDecoder(r.Body).Decode(&v); e != nil {
			write(w, 400, map[string]string{"error": e.Error()})
			return
		}
		if e := s.LoadSchema(v.Path); e != nil {
			write(w, 400, map[string]string{"error": e.Error()})
			return
		}
		write(w, 200, map[string]any{"loaded": true, "hash": s.SchemaHash()})
	})
	mux.HandleFunc("POST /decode", func(w http.ResponseWriter, r *http.Request) {
		var v struct {
			Method   string `json:"method"`
			Body     string `json:"body"`
			Encoding string `json:"encoding"`
			Request  bool   `json:"request"`
		}
		if e := json.NewDecoder(io.LimitReader(r.Body, 16<<20)).Decode(&v); e != nil {
			write(w, 400, map[string]string{"error": e.Error()})
			return
		}
		b, e := base64.StdEncoding.DecodeString(v.Body)
		if e != nil {
			write(w, 400, map[string]string{"error": e.Error()})
			return
		}
		decoded, e := s.Decode(v.Method, b, v.Encoding, v.Request)
		if e != nil {
			write(w, 400, map[string]string{"error": e.Error()})
			return
		}
		write(w, 200, map[string]any{"json": decoded})
	})
	mux.HandleFunc("POST /bsr/references", func(w http.ResponseWriter, r *http.Request) {
		var v struct {
			Host string `json:"host"`
		}
		if e := json.NewDecoder(r.Body).Decode(&v); e != nil {
			write(w, 400, map[string]string{"error": e.Error()})
			return
		}
		client, e := bsr.New(v.Host)
		if e != nil {
			write(w, 400, map[string]string{"error": e.Error()})
			return
		}
		refs, e := client.References(r.Context())
		if e != nil {
			write(w, 502, map[string]string{"error": e.Error()})
			return
		}
		write(w, 200, map[string]any{"references": refs})
	})
	mux.HandleFunc("POST /bsr/snapshot", func(w http.ResponseWriter, r *http.Request) {
		var v struct {
			Host      string `json:"host"`
			Owner     string `json:"owner"`
			Reference string `json:"reference"`
		}
		if e := json.NewDecoder(r.Body).Decode(&v); e != nil {
			write(w, 400, map[string]string{"error": e.Error()})
			return
		}
		client, e := bsr.New(v.Host)
		if e != nil {
			write(w, 400, map[string]string{"error": e.Error()})
			return
		}
		snapshot, e := client.Download(r.Context(), v.Owner, v.Reference)
		if e != nil {
			write(w, 502, map[string]string{"error": e.Error()})
			return
		}
		encoded, e := (proto.MarshalOptions{Deterministic: true}).Marshal(snapshot.Descriptors)
		if e != nil {
			write(w, 500, map[string]string{"error": e.Error()})
			return
		}
		sum := sha256.Sum256(encoded)
		hash := hex.EncodeToString(sum[:])
		dir := filepath.Join(*data, "schemas")
		if e = os.MkdirAll(dir, 0700); e != nil {
			write(w, 500, map[string]string{"error": e.Error()})
			return
		}
		filename := filepath.Join(dir, hash+".pb")
		file, e := os.OpenFile(filename, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e == nil {
			_, e = file.Write(encoded)
			file.Close()
		} else if os.IsExist(e) {
			e = nil
		}
		if e != nil {
			write(w, 500, map[string]string{"error": e.Error()})
			return
		}
		if _, e = network.LoadSchema(filename); e != nil {
			write(w, 422, map[string]string{"error": "Downloaded schema is incomplete: " + e.Error()})
			return
		}
		write(w, 200, map[string]any{"path": filename, "hash": hash, "snapshot": snapshot, "fileCount": len(snapshot.Descriptors.File)})
	})
	mux.HandleFunc("GET /ca", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, filepath.Join(*data, "ca.pem")) })
	admin := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			write(w, 401, map[string]string{"error": "unauthorized"})
			return
		}
		mux.ServeHTTP(w, r)
	}), ReadHeaderTimeout: 10 * time.Second}
	proxy := &http.Server{Handler: s.Proxy, ReadHeaderTimeout: 15 * time.Second}
	go func() {
		if e := proxy.Serve(proxyListener); e != nil && e != http.ErrServerClosed {
			fmt.Fprintln(os.Stderr, e)
		}
	}()
	go admin.Serve(adminListener)
	json.NewEncoder(os.Stdout).Encode(map[string]string{"proxy": proxyListener.Addr().String(), "admin": adminListener.Addr().String(), "ca": filepath.Join(*data, "ca.pem")})
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	proxy.Shutdown(ctx)
	admin.Shutdown(ctx)
}
func fatal(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
