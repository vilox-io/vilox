package providers

import (
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"testing"
	"time"
)

func TestManagedProcessHelper(t *testing.T) {
	if len(os.Args) < 2 || os.Args[len(os.Args)-2] != "--vilox-owned-stop-test" {
		return
	}
	signal.Ignore(os.Interrupt)
	if err := os.WriteFile(os.Args[len(os.Args)-1], []byte("ready"), 0600); err != nil {
		os.Exit(7)
	}
	select {}
}

func TestOwnedHostLauncherThatIgnoresInterruptIsReapedWithinBudget(t *testing.T) {
	m := NewProcesses()
	ready := filepath.Join(t.TempDir(), "ready")
	if err := m.Start("owned", os.Args[0], []string{"-test.run=^TestManagedProcessHelper$", "-test.timeout=30s", "--", "--vilox-owned-stop-test", ready}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = m.StopAndWait(ctx, "owned")
	})
	deadline := time.After(3 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		select {
		case <-deadline:
			t.Fatal("helper never started")
		case <-time.After(5 * time.Millisecond):
		}
	}
	start := time.Now()
	if err := m.StopAndWait(context.Background(), "owned"); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < 4*time.Second || elapsed > 8*time.Second {
		t.Fatal("host shutdown ignored its fixed grace", elapsed)
	}
	m.mu.Lock()
	child := m.children["owned"]
	m.mu.Unlock()
	if child != nil {
		t.Fatal("host launcher closure returned before reaping")
	}
	if err := m.StopAndWait(context.Background(), "owned"); err != nil {
		t.Fatal("already-reaped child should stay closed", err)
	}
}
