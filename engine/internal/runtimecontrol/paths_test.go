package runtimecontrol

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

func TestRegistryRejectsAliasedStateAndRecordSymlinks(t *testing.T) {
	base := t.TempDir()
	p := Paths{Root: filepath.Join(base, "registry")}
	if err := p.Prepare(filepath.Join(base, "state")); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(p.Root, alias); err != nil {
		t.Fatal(err)
	}
	if err := p.Prepare(filepath.Join(alias, "state")); err == nil || err.Error() != "RUNTIME_STATE_PATH_OVERLAP" {
		t.Fatal(err)
	}
	want := Instance{RuntimeID: "record"}
	if err := p.Write("instance", want); err != nil {
		t.Fatal(err)
	}
	var got Instance
	if err := p.Read("instance", &got); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal(got, err)
	}
	if err := os.Rename(filepath.Join(p.Root, "instance.json"), filepath.Join(base, "external.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "external.json"), filepath.Join(p.Root, "instance.json")); err != nil {
		t.Fatal(err)
	}
	if err := p.Read("instance", &got); err == nil {
		t.Fatal("followed record symlink")
	}
}

func TestContendingBootstrapLockHonorsCancellationAndReleasesDescriptor(t *testing.T) {
	p := Paths{Root: filepath.Join(t.TempDir(), "runtime")}
	lock, err := p.Lock(context.Background(), "bootstrap", false)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = p.Lock(ctx, "bootstrap", true); !errors.Is(err, context.Canceled) {
		t.Fatal("lock ignored canceled startup", err)
	}
	if err = lock.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := p.Lock(context.Background(), "bootstrap", false)
	if err != nil {
		t.Fatal("canceled waiter retained the lock", err)
	}
	next.Close()
}
func TestStoppedReceiptRequiresReleasedEngineLock(t *testing.T) {
	p := Paths{Root: filepath.Join(t.TempDir(), "runtime")}
	lock, err := p.Lock(context.Background(), "engine", false)
	if err != nil {
		t.Fatal(err)
	}
	l := Launch{Paths: p, State: "/one-state"}
	if err = p.Write("instance", Instance{StateRoot: l.State, Phase: "stopped", ProtocolVersion: contracts.ProtocolVersion, SchemaHash: contracts.SchemaHash}); err != nil {
		t.Fatal(err)
	}
	if _, err = l.ReadStatus(context.Background()); err == nil || err.Error() != "RUNTIME_EXIT_UNCONFIRMED" {
		t.Fatal(err)
	}
	if err = lock.Close(); err != nil {
		t.Fatal(err)
	}
	if s, err := l.ReadStatus(context.Background()); err != nil || s.Phase != "stopped" {
		t.Fatal(s, err)
	}
}

// Detached Engine/tool children must not retain the parent process locks.
func TestRegistryLocksAreNotInheritedByChildProcesses(t *testing.T) {
	for _, name := range []string{"bootstrap", "engine"} {
		t.Run(name, func(t *testing.T) {
			p := Paths{Root: filepath.Join(t.TempDir(), "runtime")}
			lock, err := p.Lock(context.Background(), name, false)
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Close()
			command := exec.Command("/bin/sleep", "30")
			if err := command.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = command.Process.Kill(); _ = command.Wait() }()
			if err := lock.Close(); err != nil {
				t.Fatal(err)
			}
			next, err := p.Lock(context.Background(), name, false)
			if err != nil {
				t.Fatal("child inherited a released parent lock", err)
			}
			next.Close()
		})
	}
}
