package appsdk_test

import (
	"context"
	"encoding/json"
	"os/exec"
	"syscall"
	"testing"

	"dev.vilox/engine/internal/appsdk"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicestream"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/processgroup"
	"dev.vilox/engine/internal/providers"
)

func TestRecoveryRequiresOriginalBridgeRetirementAndNeverUsesSocketAbsence(t *testing.T) {
	f := sdkSetup(t, "socket")
	ctx := context.Background()
	s, err := f.m.Connect(ctx, "w", f.h.HoldID, "", sdkConnect(""))
	if err != nil {
		t.Fatal(err)
	}
	if s.ProcessOwner == nil || s.ProcessOwner.PID <= 1 {
		t.Fatal("actual bridge identity missing", s)
	}
	peer := appsdk.New(f.db, f.a, f.streams, extensions.Manager{})
	if err = peer.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	var persisted appsdk.Session
	if _, err = f.db.Get(ctx, "app_sdk_session", s.SessionID, &persisted); err != nil || persisted.State != "unresolved" {
		t.Fatal("live producer was retired", persisted, err)
	}
	var c contracts.ResourceClosure
	if _, err = f.db.Get(ctx, "closure", s.SessionID+":app_sdk_session", &c); err != nil || c.Status != "unresolved" || c.ProofRef != "" {
		t.Fatal(c, err)
	}
	if err = f.m.CloseHold(ctx, "w", f.h.HoldID); err != nil {
		t.Fatal(err)
	}
	// A crash after actual reap but before its durable completion must be
	// recoverable from the exact original process birth, without any signal.
	persisted.State = "ready"
	c.Status, c.ProofRef = "pending", ""
	if err = f.db.Put(ctx, "app_sdk_session", s.SessionID, "w", persisted); err != nil {
		t.Fatal(err)
	}
	if err = f.db.Put(ctx, "closure", c.ResourceID, "w", c); err != nil {
		t.Fatal(err)
	}
	if err = peer.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = f.db.Get(ctx, "closure", c.ResourceID, &c); err != nil || c.Status != "closed" || c.ProofRef == "" {
		t.Fatal(c, err)
	}
}

func TestRecoveryDoesNotCloseWhenRetiredBridgeLeaderLeftItsOwnedGroup(t *testing.T) {
	f := sdkSetup(t, "socket")
	ctx := context.Background()
	command := exec.Command("python3", "-c", `import subprocess,sys,json
child=subprocess.Popen([sys.executable,'-c','import time;time.sleep(30)'])
print(json.dumps({'child':child.pid}),flush=True)
sys.stdin.readline()
`)
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	stdout, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdin, err := command.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stdin.Close()
		processgroup.Signal(command.Process.Pid, syscall.SIGKILL)
		if command.ProcessState == nil {
			command.Wait()
		}
	})
	var ready struct{ Child int }
	if err = json.NewDecoder(stdout).Decode(&ready); err != nil {
		t.Fatal(err)
	}
	process, exists, err := providers.ReadRuntimeProcess(command.Process.Pid)
	if err != nil || !exists {
		t.Fatal(process, err)
	}
	boot, err := providers.ReadHostRuntimeBoot()
	if err != nil {
		t.Fatal(err)
	}
	stdin.Close()
	if err = command.Wait(); err != nil {
		t.Fatal(err)
	}
	if gone, err := processgroup.Gone(command.Process.Pid); err != nil || gone {
		t.Fatal("fixture did not leave its own group", gone, err)
	}
	s := appsdk.Session{SessionID: "retired-leader-with-child", WorkspaceID: "w", HoldID: f.h.HoldID, DeviceID: f.h.DeviceID, OwnerKind: f.h.OwnerKind, OwnerID: f.h.OwnerID, State: "ready", ProcessOwner: &devicestream.HostOwner{HostBoot: boot, PID: process.PID, UID: process.UID, StartSeconds: process.Seconds, StartMicros: process.Microseconds, Executable: process.Executable}}
	c := contracts.ResourceClosure{ResourceID: s.SessionID + ":app_sdk_session", Kind: "app_sdk_session", OwnerScope: f.h.OwnerKind, OwnerID: f.h.OwnerID, DeviceID: f.h.DeviceID, Status: "pending", Critical: true, RequiredForVerdict: true}
	if err = f.db.Put(ctx, "app_sdk_session", s.SessionID, "w", s); err != nil {
		t.Fatal(err)
	}
	if err = f.db.Put(ctx, "closure", c.ResourceID, "w", c); err != nil {
		t.Fatal(err)
	}
	if err = f.m.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = f.db.Get(ctx, "closure", c.ResourceID, &c); err != nil || c.Status != "unresolved" || c.ProofRef != "" {
		t.Fatal("live descendant was declared closed", c, err)
	}
	if err = syscall.Kill(ready.Child, 0); err != nil {
		t.Fatal("recovery signalled unowned child", err)
	}
}
func TestRecoveryCannotCloseUnprovenBridgeOrMissingStreamRecord(t *testing.T) {
	for _, mode := range []string{"unknown-process", "unknown-stream"} {
		t.Run(mode, func(t *testing.T) {
			f := sdkSetup(t, "socket")
			ctx := context.Background()
			s, err := f.m.Connect(ctx, "w", f.h.HoldID, "", sdkConnect(""))
			if err != nil {
				t.Fatal(err)
			}
			if err = f.m.CloseHold(ctx, "w", f.h.HoldID); err != nil {
				t.Fatal(err)
			}
			if mode == "unknown-process" {
				s.ProcessOwner = nil
			} else {
				s.StreamID = "missing-stream"
				s.StreamAttempted = true
			}
			s.State = "ready"
			c := contracts.ResourceClosure{ResourceID: s.SessionID + ":app_sdk_session", Kind: "app_sdk_session", OwnerScope: "manual", OwnerID: f.h.OwnerID, DeviceID: f.h.DeviceID, Critical: true, RequiredForVerdict: true, Status: "pending"}
			if err = f.db.Put(ctx, "app_sdk_session", s.SessionID, "w", s); err != nil {
				t.Fatal(err)
			}
			if err = f.db.Put(ctx, "closure", c.ResourceID, "w", c); err != nil {
				t.Fatal(err)
			}
			peer := appsdk.New(f.db, f.a, f.streams, extensions.Manager{})
			if err = peer.Recover(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err = f.db.Get(ctx, "closure", c.ResourceID, &c); err != nil || c.Status != "unresolved" || c.ProofRef != "" {
				t.Fatal("unproven source became closed", c, err)
			}
		})
	}
}
