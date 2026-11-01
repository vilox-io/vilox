package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Harmony's HttpProtocol.HTTP2 selects CURL_HTTP_VERSION_2_0. Unlike prior
// knowledge, this first sends HTTP/1.1 Upgrade: h2c. Check the actual transport,
// the application request journal and final gRPC trailers on the same listener.
func TestHarmonyHTTP2UpgradeAndPriorKnowledgeReachRealLab(t *testing.T) {
	lab := NewLab()
	server := newServer("", lab)
	var mu sync.Mutex
	var upgradePaths []string
	next := server.Handler
	server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") == "h2c" {
			if r.Proto != "HTTP/1.1" || r.Header.Get("HTTP2-Settings") == "" {
				t.Errorf("invalid initial Upgrade request: %s %v", r.Proto, r.Header)
			}
			mu.Lock()
			upgradePaths = append(upgradePaths, r.URL.Path)
			mu.Unlock()
		}
		next.ServeHTTP(w, r)
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })
	origin := "http://" + listener.Addr().String()
	curl, err := exec.LookPath("curl")
	if err != nil {
		t.Fatal("HTTP/2-enabled curl is required for the system-client protocol regression:", err)
	}
	for _, mode := range []struct{ name, option, proto, wireVersion string }{
		{"upgrade", "--http2", "HTTP/2.0", "2"},
		{"prior", "--http2-prior-knowledge", "HTTP/2.0", "2"},
		{"http1", "--http1.1", "HTTP/1.1", "1.1"},
	} {
		t.Run(mode.name, func(t *testing.T) {
			request := func(path string, body []byte) ([]byte, string) {
				t.Helper()
				dir := t.TempDir()
				output, headers := filepath.Join(dir, "body"), filepath.Join(dir, "headers")
				args := []string{"--silent", "--show-error", "--noproxy", "*", mode.option,
					"--output", output, "--dump-header", headers, "--write-out", "%{http_code} %{http_version}",
					"--header", "X-Lab-Client: harmony", "--header", "X-Lab-Run: " + mode.name,
					"--header", "X-Lab-Server-Instance: " + lab.instance}
				wantStatus := "200"
				if body != nil {
					args = append(args, "--header", "Content-Type: application/grpc", "--header", "TE: trailers", "--data-binary", "@-")
					if mode.name == "http1" {
						wantStatus = "505"
					}
				}
				cmd := exec.CommandContext(t.Context(), curl, append(args, origin+path)...)
				cmd.Stdin = bytes.NewReader(body)
				result, err := cmd.CombinedOutput()
				if err != nil || string(result) != wantStatus+" "+mode.wireVersion {
					t.Fatalf("curl %s %s: %v %q", mode.option, path, err, result)
				}
				data, err := os.ReadFile(output)
				if err != nil {
					t.Fatal(err)
				}
				raw, err := os.ReadFile(headers)
				if err != nil {
					t.Fatal(err)
				}
				if mode.name == "upgrade" && !strings.HasPrefix(string(raw), "HTTP/1.1 101 Switching Protocols\r\n") {
					t.Fatalf("missing real Upgrade receipt: %s", raw)
				}
				t.Logf("%s %s: transport=%s; headers=%q", mode.name, path, result, raw)
				return data, string(raw)
			}
			body, _ := request("/api/proto", nil)
			var protocol map[string]string
			if err := json.Unmarshal(body, &protocol); err != nil || protocol["proto"] != mode.proto {
				t.Fatalf("actual application protocol: %s %v", body, err)
			}
			body, headers := request("/vilox.lab.v1.Lab/Echo", frameGRPC(appendStringField(nil, 1, "hello")))
			if mode.name != "http1" {
				message, err := readGRPCMessage(bytes.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				text, err := decodeStringField1(message)
				if err != nil || text != "hello" || strings.Count(strings.ToLower(headers), "grpc-status: 0\r\n") != 1 {
					t.Fatalf("gRPC message=%q error=%v headers=%q", text, err, headers)
				}
			}
			response, err := http.Get(origin + "/qa/state?run=" + mode.name)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			data, err := io.ReadAll(response.Body)
			if err != nil {
				t.Fatal(err)
			}
			var state struct {
				Requests  []Request      `json:"requests"`
				Counts    map[string]int `json:"counts"`
				GRPCCalls int            `json:"grpcCalls"`
			}
			if err := json.Unmarshal(data, &state); err != nil {
				t.Fatal(err)
			}
			if len(state.Requests) != 2 || state.Counts["GET /api/proto"] != 1 || state.Counts["POST /vilox.lab.v1.Lab/Echo"] != 1 {
				t.Fatalf("duplicated, missing or foreign application requests: %s", data)
			}
			for _, request := range state.Requests {
				if request.Proto != mode.proto || request.Client != "harmony" || request.Run != mode.name {
					t.Fatalf("actual backend request: %+v", request)
				}
			}
			wantCalls := 2
			if mode.name == "upgrade" {
				wantCalls = 1
			}
			if state.GRPCCalls != wantCalls {
				t.Fatalf("gRPC actual server calls=%d, want=%d", state.GRPCCalls, wantCalls)
			}
			t.Logf("actual backend receipts: %s", data)
		})
	}
	mu.Lock()
	defer mu.Unlock()
	if len(upgradePaths) != 2 || upgradePaths[0] != "/api/proto" || upgradePaths[1] != "/vilox.lab.v1.Lab/Echo" {
		t.Fatalf("actual initial Upgrade requests: %v", upgradePaths)
	}
}
