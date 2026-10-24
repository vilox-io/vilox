package runtimecontrol

import (
	"context"
	"dev.vilox/engine/internal/payload"
	"os"
	"path/filepath"
	"testing"
)

func publishInstalledEngine(t *testing.T, paths Paths, installed Installed) string {
	t.Helper()
	m, err := payload.Load(installed.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	binary, err := paths.publishExecutable(context.Background(), filepath.Dir(installed.Manifest), m.Files["bin/vilox-engine"].Size)
	if err != nil {
		t.Fatal(err)
	}
	return binary
}

func TestEngineExecutableKeepsPathAndPreservesRunningAndOldPayloads(t *testing.T) {
	paths := Paths{Root: filepath.Join(t.TempDir(), "runtime")}
	oldSource, newSource := t.TempDir(), t.TempDir()
	installFixture(t, oldSource, "old")
	installFixture(t, newSource, "new")
	old, err := paths.Install(context.Background(), oldSource)
	if err != nil {
		t.Fatal(err)
	}
	binary := publishInstalledEngine(t, paths, old)
	before, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := paths.Lock(context.Background(), "engine", false)
	if err != nil {
		t.Fatal(err)
	}
	_, err = paths.publishExecutable(context.Background(), newSource, int64(len("bin/vilox-enginenew")))
	lock.Close()
	if err == nil || err.Error() != "RUNTIME_IN_USE" {
		t.Fatal("running executable replacement accepted", err)
	}
	after, _ := os.ReadFile(binary)
	if string(before) != string(after) {
		t.Fatal("running executable changed")
	}
	next, err := paths.Install(context.Background(), newSource)
	if err != nil {
		t.Fatal(err)
	}
	nextBinary := publishInstalledEngine(t, paths, next)
	if nextBinary != binary || filepath.Base(binary) != "Vilox Engine" {
		t.Fatal("privacy identity path changed", binary, nextBinary)
	}
	current, _ := os.ReadFile(binary)
	oldPayload, _ := os.ReadFile(filepath.Join(filepath.Dir(old.Manifest), "bin/vilox-engine"))
	if string(current) != "bin/vilox-enginenew" || string(oldPayload) != string(before) {
		t.Fatal("old payload not preserved")
	}
	info, err := os.Lstat(binary)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0500 {
		t.Fatal(info, err)
	}
	if _, err = paths.publishExecutable(context.Background(), oldSource, 1); err == nil {
		t.Fatal("truncated source accepted")
	}
	current, _ = os.ReadFile(binary)
	if string(current) != "bin/vilox-enginenew" {
		t.Fatal("failed staging replaced executable")
	}
}

func TestEngineExecutableRejectsSymlinkDestination(t *testing.T) {
	paths := Paths{Root: filepath.Join(t.TempDir(), "runtime")}
	source := t.TempDir()
	installFixture(t, source, "new")
	if err := os.MkdirAll(paths.Root, 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "unchanged")
	if err := os.WriteFile(target, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(paths.Root, "Vilox Engine")); err != nil {
		t.Fatal(err)
	}
	if _, err := paths.publishExecutable(context.Background(), source, int64(len("bin/vilox-enginenew"))); err == nil {
		t.Fatal("symlink destination accepted")
	}
	value, _ := os.ReadFile(target)
	if string(value) != "keep" {
		t.Fatal("unrelated target changed")
	}
}
