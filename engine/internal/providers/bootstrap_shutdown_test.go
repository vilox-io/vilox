package providers

import (
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestShutdownChildHelper(t *testing.T) {
	if len(os.Args) < 5 || os.Args[len(os.Args)-4] != "--vilox-shutdown-check-test" {
		return
	}
	ready, release, signalled := os.Args[len(os.Args)-3], os.Args[len(os.Args)-2], os.Args[len(os.Args)-1]
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	if err := os.WriteFile(ready, []byte("ready"), 0600); err != nil {
		os.Exit(7)
	}
	timer := time.NewTicker(5 * time.Millisecond)
	defer timer.Stop()
	for {
		select {
		case <-signals:
			_ = os.WriteFile(signalled, []byte("unexpected signal"), 0600)
		case <-timer.C:
			if _, err := os.Stat(release); err == nil {
				return
			}
		}
	}
}

func TestShutdownCheckDoesNotSignalOwnedChild(t *testing.T) {
	m := NewProcesses()
	base := t.TempDir()
	ready, release, signalled := filepath.Join(base, "ready"), filepath.Join(base, "release"), filepath.Join(base, "signalled")
	if err := m.Start("owned", os.Args[0], []string{"-test.run=^TestShutdownChildHelper$", "-test.timeout=20s", "--", "--vilox-shutdown-check-test", ready, release, signalled}); err != nil {
		t.Fatal(err)
	}
	finish := func() {
		if err := os.WriteFile(release, []byte("exit"), 0600); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(finish)
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		select {
		case <-deadline.C:
			t.Fatal("owned child did not become ready")
		case <-time.After(5 * time.Millisecond):
		}
	}
	m.mu.Lock()
	child := m.children["owned"]
	m.mu.Unlock()
	if child == nil {
		t.Fatal("owned child exited before shutdown check")
	}
	if err := m.CheckShutdown(); err == nil || err.Error() != "OWNED_PREPARATION_PROCESS_STILL_ACTIVE" {
		t.Fatal(err)
	}
	select {
	case <-child.Done:
		t.Fatal("shutdown check ended the owned child")
	default:
	}
	finish()
	select {
	case <-child.Done:
	case <-time.After(5 * time.Second):
		t.Fatal("child did not acknowledge its explicit release")
	}
	if _, err := os.Stat(signalled); !os.IsNotExist(err) {
		t.Fatal("shutdown check signalled the child", err)
	}
	if err := m.CheckShutdown(); err != nil {
		t.Fatal("reaped child still blocks shutdown", err)
	}
}
