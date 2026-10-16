package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNetworkWorkerLifetime(t *testing.T) {
	if os.Getenv("VILOX_LIFETIME_CHILD") == "1" {
		flag.CommandLine = flag.NewFlagSet("vilox-network", flag.ContinueOnError)
		os.Args = []string{"vilox-network", "--data", os.Getenv("VILOX_LIFETIME_DATA")}
		run()
		os.Exit(0)
	}
	for _, stop := range []string{"parent-eof", "authenticated-shutdown"} {
		t.Run(stop, func(t *testing.T) {
			root := t.TempDir()
			id := "network_" + strings.Repeat("a", 32)
			token := strings.Repeat("b", 64)
			receipt := filepath.Join(root, id+".json")
			cmd := exec.Command(os.Args[0], "-test.run=^TestNetworkWorkerLifetime$")
			cmd.Env = append(os.Environ(), "VILOX_LIFETIME_CHILD=1", "VILOX_LIFETIME_DATA="+root, "VILOX_NETWORK_TOKEN="+token, "VILOX_NETWORK_WORKER_ID="+id, "VILOX_NETWORK_OWNER_PID=1234", "VILOX_NETWORK_LIFECYCLE="+receipt, "VILOX_NETWORK_PARENT_PIPE=1")
			input, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			output, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if err = cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				_ = input.Close()
				if cmd.ProcessState == nil {
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
				}
			}()
			ready := make(chan string, 1)
			go func() {
				scanner := bufio.NewScanner(output)
				if scanner.Scan() {
					ready <- scanner.Text()
				}
			}()
			var line string
			select {
			case line = <-ready:
			case <-time.After(15 * time.Second):
				t.Fatalf("no readiness: %s", stderr.String())
			}
			var info map[string]string
			if err = json.Unmarshal([]byte(line), &info); err != nil {
				t.Fatal(err)
			}
			if info["workerId"] != id {
				t.Fatal(info)
			}
			client := &http.Client{Timeout: 2 * time.Second}
			request, _ := http.NewRequest("POST", "http://"+info["admin"]+"/shutdown", nil)
			request.Header.Set("Authorization", "Bearer wrong")
			denied, err := client.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			denied.Body.Close()
			if denied.StatusCode != 401 {
				t.Fatal("unauthenticated shutdown accepted")
			}
			if stop == "parent-eof" {
				input.Close()
			} else {
				request.Header.Set("Authorization", "Bearer "+token)
				response, err := client.Do(request)
				if err != nil {
					t.Fatal(err)
				}
				value, _ := io.ReadAll(response.Body)
				response.Body.Close()
				if response.StatusCode != 200 || !bytes.Contains(value, []byte(id)) {
					t.Fatalf("shutdown identity unavailable: %s", value)
				}
			}
			exited := make(chan error, 1)
			go func() { exited <- cmd.Wait() }()
			select {
			case err = <-exited:
				if err != nil {
					t.Fatalf("worker exit: %v %s", err, stderr.String())
				}
			case <-time.After(7 * time.Second):
				t.Fatal("worker survived owner shutdown")
			}
			var life workerLifetime
			raw, err := os.ReadFile(receipt)
			if err != nil {
				t.Fatal(err)
			}
			if err = json.Unmarshal(raw, &life); err != nil {
				t.Fatal(err)
			}
			if life.State != "closed" || life.WorkerID != id || life.PID != cmd.Process.Pid {
				t.Fatalf("wrong lifecycle receipt: %s", raw)
			}
			stat, _ := os.Stat(receipt)
			if stat.Mode().Perm() != 0600 {
				t.Fatal("receipt is not private")
			}
		})
	}
}
