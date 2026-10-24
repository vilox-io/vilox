package runtimecontrol

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dev.vilox/engine/internal/localipc"
)

func TestReadyNotificationObservesCancellationAndLauncherDisappearance(t *testing.T) {
	for _, mode := range []string{"cancelled", "disconnected"} {
		t.Run(mode, func(t *testing.T) {
			root, err := os.MkdirTemp("/tmp", "vilox-ready-")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(root)
			path := filepath.Join(root, "ready.sock")
			listener, err := localipc.Listen(path)
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			_ = listener.(*net.UnixListener).SetDeadline(time.Now().Add(5 * time.Second))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- NotifyReady(ctx, path, Instance{PID: os.Getpid()}) }()
			connection, err := listener.Accept()
			if err != nil {
				t.Fatal(err)
			}
			defer connection.Close()
			_ = connection.SetDeadline(time.Now().Add(5 * time.Second))
			var instance Instance
			if err := json.NewDecoder(connection).Decode(&instance); err != nil {
				t.Fatal(err)
			}
			if mode == "cancelled" {
				cancel()
			} else {
				connection.Close()
			}
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("missing acknowledgement was accepted")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("notification retained a disconnected launcher")
			}
		})
	}
}
