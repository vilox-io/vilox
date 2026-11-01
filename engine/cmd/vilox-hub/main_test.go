package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/hub"
)

func TestHubServeProcessHelper(t *testing.T) {
	config := os.Getenv("VILOX_HUB_TEST_SERVE_CONFIG")
	if config == "" {
		return
	}
	if err := run([]string{"serve", "--config", config}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func privateJSON(t *testing.T, dir, name string, value any) string {
	t.Helper()
	b, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err = os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestServeActuallyBindsOnlyExplicitLoopbackAndPersistsOriginalRequest(t *testing.T) {
	dir := t.TempDir()
	schema, err := filepath.Abs("../../../contracts/hub.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	cfg := hub.Config{Root: filepath.Join(dir, "state"), OwnerID: "explicit-owner", OwnerToken: strings.Repeat("K", 40), Schema: schema, Listen: "127.0.0.1:0", LeaseSeconds: 10, HeartbeatSeconds: 20, MaxArtifactBytes: 1024}
	path := privateJSON(t, dir, "serve.json", cfg)
	start := func() (*exec.Cmd, string) {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestHubServeProcessHelper$")
		cmd.Env = append(os.Environ(), "VILOX_HUB_TEST_SERVE_CONFIG="+path)
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err = cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if cmd.ProcessState == nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}
		})
		type receipt struct {
			Protocol string `json:"protocol"`
			Address  string `json:"address"`
			TLS      bool   `json:"tls"`
		}
		received := make(chan receipt, 1)
		go func() {
			var r receipt
			s := bufio.NewScanner(stdout)
			if s.Scan() {
				_ = json.Unmarshal(s.Bytes(), &r)
			}
			received <- r
		}()
		select {
		case r := <-received:
			if r.Protocol != hub.Protocol || r.TLS || !hub.IsLoopback(r.Address) {
				t.Fatalf("bad private listener receipt: %+v", r)
			}
			return cmd, "http://" + r.Address
		case <-time.After(15 * time.Second):
			t.Fatal("owned Hub subprocess did not start: " + stderr.String())
		}
		return nil, ""
	}
	stop := func(cmd *exec.Cmd) {
		t.Helper()
		if err := cmd.Process.Signal(os.Interrupt); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(15 * time.Second):
			t.Fatal("owned Hub did not stop after SIGINT")
		}
	}
	cmd, address := start()
	client, err := hub.NewClient(address, cfg.OwnerToken, schema)
	if err != nil {
		t.Fatal(err)
	}
	original := hub.Request{Protocol: hub.Protocol, RequestID: "original-creation", Method: "teams.create", Params: json.RawMessage(`{"name":"Local process team"}`)}
	var first json.RawMessage
	if err = client.Call(context.Background(), original, &first); err != nil {
		t.Fatal(err)
	}
	stop(cmd)
	cmd, address = start()
	client, err = hub.NewClient(address, cfg.OwnerToken, schema)
	if err != nil {
		t.Fatal(err)
	}
	var repeated json.RawMessage
	if err = client.Call(context.Background(), original, &repeated); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, repeated) {
		t.Fatal("real process restart did not preserve original mutation result")
	}
	stop(cmd)
}

func TestExplicitPrivateConfigurationAndCredentialAreRequiredBeforeServing(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name    string
		value   any
		message string
	}{
		{"public-cleartext", hub.Config{Listen: "0.0.0.0:8080"}, "requires an explicit TLS"},
		{"no-listener", hub.Config{}, "listen is required"},
		{"no-owner", hub.Config{Listen: "127.0.0.1:0"}, "HUB_CONFIG_REQUIRED"},
		{"unknown-option", map[string]any{"listen": "127.0.0.1:0", "publicFallback": true}, "unknown field"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := privateJSON(t, dir, c.name+".json", c.value)
			err := run([]string{"serve", "--config", path})
			if err == nil || !strings.Contains(err.Error(), c.message) {
				t.Fatal(err)
			}
		})
	}
	path := privateJSON(t, dir, "token", map[string]any{})
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := privateFile(path); err == nil {
		t.Fatal("world-readable token accepted")
	}
	if _, err := privateFile("relative-token"); err == nil {
		t.Fatal("implicit relative credential location accepted")
	}
}
