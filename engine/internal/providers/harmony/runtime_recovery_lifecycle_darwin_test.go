//go:build darwin && cgo

package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestHarmonyRecoveryInventoryParsersReadActualHostWithoutDeviceProbe(t *testing.T) {
	raw, err := providers.Run(context.Background(), providers.Command{Tool: "/bin/ps", Args: []string{"-axww", "-o", "uid=,pid=,args="}, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	processes, err := recoveryProcesses(raw)
	if err != nil || processes[os.Getpid()] == "" {
		t.Fatal("official ps inventory rejected", err, "bytes", len(raw))
	}
	raw, err = providers.Run(context.Background(), providers.Command{Tool: "/usr/sbin/lsof", Args: []string{"-nP", "-a", "-u", strconv.Itoa(os.Getuid()), "-FpunT"}, Timeout: 5 * time.Second, OutputLimit: runtimeFileInventoryLimit})
	if err != nil {
		t.Fatal(err)
	}
	files, err := recoveryFiles(raw)
	if err != nil || len(files[os.Getpid()].names) == 0 {
		fields := map[byte]int{}
		for _, line := range strings.Split(string(raw), "\n") {
			if len(line) > 0 {
				fields[line[0]]++
			}
		}
		t.Fatal("official lsof field contract rejected", err, fields)
	}
}

func TestHarmonyRuntimeProcessSurvivesCancelledBootAndUnrelatedPreparationCleanup(t *testing.T) {
	f := newRecoveryHost(t)
	old := f.runtime()
	f.state = "Shutdown"
	delete(f.processes, old.PID)
	reader := f.reader()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	file := filepath.Join(t.TempDir(), "fixture-vm-pid")
	key := ""
	pid := 0
	// Only an isolated sleep child is started. No emulator or device is used.
	reader.start = func(k, _ string, _ []string) error {
		key = k
		if err := f.p.runtimeRecoveryReader().start(k, "/bin/sh", []string{"-c", `echo "$$" > "$1"; exec sleep 60`, "fixture", file}); err != nil {
			return err
		}
		t.Cleanup(func() {
			cleanup, done := context.WithTimeout(context.Background(), 8*time.Second)
			defer done()
			if err := f.p.Registry.Processes.StopAndWait(cleanup, key); err != nil {
				t.Error(err)
			}
		})
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			raw, err := os.ReadFile(file)
			if err == nil {
				pid, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
				if pid > 1 {
					break
				}
			}
			time.Sleep(5 * time.Millisecond)
		}
		if pid <= 1 {
			t.Fatal("fixture child did not start")
		}
		cancel()
		return nil
	}
	reader.run = func(ctx context.Context, c providers.Command) ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return f.reader().run(ctx, c)
	}
	if err := f.p.bootRecoveryRuntime(ctx, f.d, old, reader); err == nil {
		t.Fatal("cancelled boot reported confirmed")
	}
	if !strings.HasPrefix(key, "runtime-recovery/"+f.d.DeviceID+"/") {
		t.Fatal("VM attached to preparation lifecycle", key)
	}
	assertAlive := func() {
		t.Helper()
		value, exists, err := providers.ReadRuntimeProcess(pid)
		if err != nil || !exists || value.UID != os.Getuid() {
			t.Fatal("runtime child killed by unrelated lifecycle", value, exists, err)
		}
	}
	assertAlive()
	for _, platform := range []string{"android", "ios", "harmony"} {
		unrelated := contracts.PreparationRecord{PreparationID: "unrelated-preparation", DeviceID: f.d.DeviceID, BaseDevice: contracts.Device{Platform: platform}}
		if err := f.p.Registry.Processes.StopAndWait(context.Background(), providers.ProcessKey(unrelated)); err != nil {
			t.Fatal(err)
		}
		assertAlive()
	}
}
