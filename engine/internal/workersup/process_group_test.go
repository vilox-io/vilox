package workersup

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/processgroup"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestWorkerProcessGroupClosesChildrenAfterParentExitAndCancellation(t *testing.T) {
	for _, mode := range []string{"normal", "cancel", "kill"} {
		t.Run(mode, func(t *testing.T) {
			f := newAuthorProcessFixture(t)
			child := `const fs=require('node:fs');process.on('SIGTERM',()=>{if(process.argv[2]!=='kill')process.exit(0)});fs.writeFileSync(process.argv[1]+'.tmp',String(process.pid));fs.renameSync(process.argv[1]+'.tmp',process.argv[1]);setInterval(()=>{},1000);`
			script := fmt.Sprintf(`import fs from 'node:fs';import path from 'node:path';import {spawn} from 'node:child_process';
const [kind,id,root]=process.argv.slice(2);const childFile=path.join(root,'child-'+id);
spawn(process.execPath,['-e',%q,childFile,id],{stdio:'inherit'});
process.on('SIGTERM',()=>{writeWorkerResult(JSON.stringify({ok:true,id}));process.exit(0)});
let published=false;const startedFile=path.join(root,'started-'+id);
const timer=setInterval(()=>{if(!fs.existsSync(childFile))return;if(!published){fs.writeFileSync(startedFile+'.tmp',String(process.pid));fs.renameSync(startedFile+'.tmp',startedFile);published=true}if(fs.existsSync(path.join(root,'release-'+id))){clearInterval(timer);writeWorkerResult(JSON.stringify({ok:true,id}));process.exit(0)}},5);`, child)
			runtimeTestFile(t, f.root, "worker.mjs", script)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := f.run(ctx, "attempt", mode, 20*time.Second)
			f.started(mode)
			readPID := func(name string) int {
				raw, err := os.ReadFile(filepath.Join(f.root, name))
				if err != nil {
					t.Fatal(err)
				}
				pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
				if err != nil || pid <= 0 {
					t.Fatal("invalid process identity", string(raw), err)
				}
				return pid
			}
			parentPID, childPID := readPID("started-"+mode), readPID("child-"+mode)
			pgid, err := syscall.Getpgid(childPID)
			if err != nil || pgid != parentPID || pgid == syscall.Getpgrp() {
				t.Fatal("author did not get an exclusive actual group", parentPID, childPID, pgid, err)
			}
			want := error(nil)
			if mode == "cancel" {
				cancel()
				want = context.Canceled
			} else {
				f.release(mode)
			}
			authorResult(t, done, want)
			if gone, err := processgroup.Gone(parentPID); err != nil || !gone {
				t.Fatal("parent Wait left its actual child group alive", parentPID, childPID, gone, err)
			}
			var closure contracts.ResourceClosure
			closure = processFixtureClosure(t, f.s.Store, parentPID)
			groupID, validID := contracts.JSONInteger(closure.Metadata["processGroupId"])
			if err != nil || closure.Status != "closed" || closure.ProofRef != "worker-group-retired:"+closure.OwnerID || !validID || groupID != int64(parentPID) {
				t.Fatal("missing actual group retirement receipt", closure, err)
			}
			f.s.admission.mu.Lock()
			active := f.s.admission.active
			f.s.admission.mu.Unlock()
			if active != 0 {
				t.Fatal("retired group retained capacity", active)
			}
		})
	}
}

func TestWorkerProcessGroupUnconfirmedProbeCannotCloseReceipt(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node runtime unavailable")
	}
	cmd := exec.Command(node, "-e", "setInterval(()=>{},1000)")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = processgroup.Signal(cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
	})
	// A real live group cannot be called retired merely because an unrelated
	// parent ProcessState exists or a bounded probe reached its deadline.
	parent := exec.Command(node, "-e", "process.exit(0)")
	if err := parent.Run(); err != nil {
		t.Fatal(err)
	}
	err = processgroup.Wait(cmd.Process.Pid, time.Now())
	if !errors.Is(err, processgroup.ErrExitUnconfirmed) {
		t.Fatal("live group unexpectedly retired", err)
	}
	closure, err := workerRetirementClosure(contracts.ResourceClosure{OwnerID: "attempt", Status: "pending"}, nil, parent.ProcessState, err)
	if !errors.Is(err, ErrWorkerGroupUnconfirmed) || closure.Status != "unresolved" || closure.ProofRef != "" {
		t.Fatal("unconfirmed group was given a close receipt", closure, err)
	}
	if gone, err := processgroup.Gone(cmd.Process.Pid); err != nil || gone {
		t.Fatal("read-only probe changed the real process", gone, err)
	}
}

func TestWorkerProcessGroupDarwinZombieRequiresActualReaping(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Darwin killpg1 zombie filtering")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node runtime unavailable")
	}
	cmd := exec.Command(node, "-e", "process.exit(0)")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	defer func() {
		if !waited {
			_ = cmd.Wait()
		}
	}()
	awaitWorkerCondition(t, "owned zombie group", func() bool {
		_, err := processgroup.Gone(cmd.Process.Pid)
		return errors.Is(err, syscall.EPERM)
	})
	done := make(chan error, 1)
	go func() { done <- processgroup.Wait(cmd.Process.Pid, time.Now().Add(time.Second)) }()
	select {
	case err := <-done:
		t.Fatal("EPERM was mistaken for group exit", err)
	case <-time.After(20 * time.Millisecond):
	}
	err = cmd.Wait()
	waited = true
	if err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal("actual reap did not retire group", err)
		}
	case <-time.After(time.Second):
		t.Fatal("group reaping was not observed")
	}
}

func TestWorkerProcessGroupFailureKeepsPublicCodeAndInternalCauses(t *testing.T) {
	failure := &workerGroupError{cause: errors.Join(ErrWorkerGroupUnconfirmed, ErrWorkerOutputUnconfirmed, syscall.EPERM, context.Canceled)}
	if failure.Error() != "WORKER_GROUP_EXIT_UNCONFIRMED" || len(failure.Error()) > 80 || strings.ContainsAny(failure.Error(), " \n\r/") {
		t.Fatal("group failure cannot retain its actionable RPC code", failure.Error())
	}
	for _, cause := range []error{ErrWorkerGroupUnconfirmed, ErrWorkerOutputUnconfirmed, syscall.EPERM, context.Canceled} {
		if !errors.Is(failure, cause) {
			t.Fatal("group failure lost internal cause", cause)
		}
	}
}

func TestWorkerProcessGroupUnconfirmedOutputRetainsActualAdmission(t *testing.T) {
	f := newAuthorProcessFixture(t)
	original, err := os.ReadFile(f.s.Bootstrap)
	if err != nil {
		t.Fatal(err)
	}
	childFile := filepath.Join(f.root, "detached-child")
	// This deliberately detached, test-owned child is outside the parent group
	// and retains stdout. It proves conservative unresolved accounting, not a
	// sandbox guarantee for arbitrary setsid descendants.
	child := `const fs=require('node:fs');fs.writeFileSync(process.argv[1]+'.tmp',String(process.pid));fs.renameSync(process.argv[1]+'.tmp',process.argv[1]);setInterval(()=>{},1000);`
	script := fmt.Sprintf(`import fs from 'node:fs';import path from 'node:path';import {spawn} from 'node:child_process';
const [kind,id,root]=process.argv.slice(2);const childFile=%q;
const child=spawn(process.execPath,['-e',%q,childFile],{stdio:'inherit',detached:true});child.unref();
const timer=setInterval(()=>{if(!fs.existsSync(childFile))return;clearInterval(timer);const startedFile=path.join(root,'started-'+id);fs.writeFileSync(startedFile+'.tmp',String(process.pid));fs.renameSync(startedFile+'.tmp',startedFile);writeWorkerResult(JSON.stringify({ok:true,id}));process.exit(0)},5);`, childFile, child)
	runtimeTestFile(t, f.root, "worker.mjs", script)
	t.Cleanup(func() {
		data, err := os.ReadFile(childFile)
		if err != nil {
			return
		}
		pid, err := strconv.Atoi(string(data))
		if err != nil || pid <= 0 {
			t.Error("cannot identify test-owned detached child", string(data), err)
			return
		}
		// This exact child was created above and published its own PID. Never
		// use an inherited/restart PGID as authority to terminate a source.
		process, err := os.FindProcess(pid)
		if err == nil {
			err = process.Kill()
		}
		if err != nil && !errors.Is(err, os.ErrProcessDone) {
			t.Error("could not close test-owned detached source", err)
		}
	})
	done := f.run(context.Background(), "attempt", "unconfirmed", 30*time.Second)
	f.started("unconfirmed")
	childData, err := os.ReadFile(childFile)
	if err != nil {
		t.Fatal(err)
	}
	childPID, err := strconv.Atoi(string(childData))
	if err != nil {
		t.Fatal(err)
	}
	if group, err := syscall.Getpgid(childPID); err != nil || group != childPID {
		t.Fatal("fixture child was not actually detached", childPID, group, err)
	}
	authorResult(t, done, ErrWorkerOutputUnconfirmed)
	var closure contracts.ResourceClosure
	parentData, _ := os.ReadFile(filepath.Join(f.root, "started-unconfirmed"))
	parentPID, _ := strconv.Atoi(string(parentData))
	closure = processFixtureClosure(t, f.s.Store, parentPID)
	if closure.Status != "unresolved" || closure.ProofRef != "" || closure.Reason != ErrWorkerOutputUnconfirmed.Error() {
		t.Fatal("unconfirmed output source received a retirement receipt", closure)
	}
	f.s.admission.mu.Lock()
	active := f.s.admission.active
	f.s.admission.mu.Unlock()
	if active != 1 {
		t.Fatal("unconfirmed source released its real quota", active)
	}
	if err := syscall.Kill(childPID, 0); err != nil {
		t.Fatal("test fixture ended before the unresolved boundary", err)
	}
	if err := os.WriteFile(f.s.Bootstrap, original, 0600); err != nil {
		t.Fatal(err)
	}
	one := f.run(context.Background(), "attempt", "remaining-one", 10*time.Second)
	two := f.run(context.Background(), "attempt", "remaining-two", 10*time.Second)
	f.started("remaining-one")
	f.started("remaining-two")
	third := f.run(context.Background(), "attempt", "independent-third", 10*time.Second)
	f.started("independent-third")
	f.release("independent-third")
	authorResult(t, third, nil)
	var originalClosure contracts.ResourceClosure
	originalClosure = processFixtureClosure(t, f.s.Store, parentPID)
	if originalClosure.Status != "unresolved" || originalClosure.ProofRef != "" {
		t.Fatal("independent work fabricated retirement of an unknown group")
	}
	f.release("remaining-one")
	f.release("remaining-two")
	authorResult(t, one, nil)
	authorResult(t, two, nil)
}

func processFixtureClosure(t *testing.T, db *store.Store, pid int) contracts.ResourceClosure {
	t.Helper()
	rows, err := db.List(context.Background(), "closure", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range rows {
		var c contracts.ResourceClosure
		if err = json.Unmarshal(raw, &c); err != nil {
			t.Fatal(err)
		}
		group, valid := contracts.JSONInteger(c.Metadata["processGroupId"])
		if c.Kind == "worker_process" && ((pid == 0 && len(rows) == 1) || (valid && group == int64(pid))) {
			return c
		}
	}
	t.Fatal("process fixture closure not found", pid, len(rows))
	return contracts.ResourceClosure{}
}
