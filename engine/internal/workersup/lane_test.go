package workersup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/processgroup"
	"dev.vilox/engine/internal/store"
)

func persistentFixture(t *testing.T, author func(string) string) (*Supervisor, Definition, string) {
	t.Helper()
	packageRoot, node, bootstrap := actualWorkerRuntime(t)
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err = os.MkdirAll(filepath.Join(root, "node_modules/@vilox"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(packageRoot, filepath.Join(root, "node_modules/@vilox/test")); err != nil {
		t.Fatal(err)
	}
	runtimeTestFile(t, root, "case.vilox.ts", author(root))
	s := &Supervisor{Store: db, Node: node, Bootstrap: bootstrap}
	t.Cleanup(func() {
		if err := s.Close(context.Background()); err != nil {
			t.Error(err)
		}
		db.Close()
	})
	def, err := s.Collect(context.Background(), "w", root, []string{"case.vilox.ts"}, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Put(context.Background(), "run", "run", "w", contracts.Run{RunID: "run", WorkspaceID: "w"}); err != nil {
		t.Fatal(err)
	}
	if err = db.Put(context.Background(), "device", "device", "", contracts.Device{DeviceID: "device", Platform: "android"}); err != nil {
		t.Fatal(err)
	}
	return s, def, root
}

func runPersistentAttempt(t *testing.T, s *Supervisor, def Definition, title, id, device string, ctx context.Context) error {
	t.Helper()
	var testID string
	for _, test := range def.Manifest {
		if test.Title == title {
			testID = test.TestID
		}
	}
	if testID == "" {
		t.Fatal("missing collected test", title)
	}
	if err := s.Store.Put(context.Background(), "attempt", id, "w", contracts.Attempt{AttemptID: id, RunID: "run", DeviceID: device}); err != nil {
		t.Fatal(err)
	}
	result, err := s.ExecuteAttempt(ctx, def, testID, id, device, "token-"+id, 10*time.Second)
	if err == nil && result["status"] != "completed" {
		t.Fatal(result)
	}
	return err
}

func contextReceipt(t *testing.T, s *Supervisor, id string) (contracts.ResourceClosure, int, int) {
	t.Helper()
	var c contracts.ResourceClosure
	if _, err := s.Store.Get(context.Background(), "closure", id+":worker", &c); err != nil {
		t.Fatal(err)
	}
	pid, validPID := contracts.JSONInteger(c.Metadata["processGroupId"])
	thread, validThread := contracts.JSONInteger(c.Metadata["contextThreadId"])
	if c.Kind != "worker_context" || c.OwnerScope != "attempt" || c.OwnerID != id || !c.Critical || !c.RequiredForVerdict || c.Status != "closed" || c.ProofRef == "" || !validPID || pid <= 0 {
		t.Fatal("invalid context retirement receipt", c)
	}
	if !validThread {
		thread = 0
	}
	return c, int(pid), int(thread)
}

func TestActualLaneReusesPIDWithFreshAuthorStateAndContext(t *testing.T) {
	s, def, root := persistentFixture(t, func(root string) string {
		return fmt.Sprintf(`import {test} from '@vilox/test';import fs from 'node:fs';import {threadId} from 'node:worker_threads';
 test('isolated',{requires:{}},async context=>{
 if(globalThis.attemptLeak||process.env.ATTEMPT_LEAK||process.listenerCount('vilox-test-event'))throw Error('previous isolate survived');
 if(context.deviceId!=='device'||Reflect.set(context,'deviceId','forged'))throw Error('device binding changed');
 if(new Set(Array.from({length:50},()=>context.net.uniqueId())).size!==50)throw Error('duplicate identity');
 globalThis.attemptLeak=true;process.env.ATTEMPT_LEAK='changed';process.on('vilox-test-event',()=>{});
 setTimeout(()=>fs.appendFileSync(%q,'leaked'),150);
 fs.appendFileSync(%q,JSON.stringify({pid:process.pid,threadId,attempt:process.env.VILOX_ATTEMPT_ID})+'\n');
 console.log(JSON.stringify({testId:'forged',status:'completed'}));
 });`, filepath.Join(root, "timer-leak"), filepath.Join(root, "executions"))
	})
	for _, id := range []string{"first", "second"} {
		if err := runPersistentAttempt(t, s, def, "isolated", id, "device", context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	first, pid, thread := contextReceipt(t, s, "first")
	second, nextPID, nextThread := contextReceipt(t, s, "second")
	if pid != nextPID || thread == nextThread || thread == 0 || nextThread == 0 || !strings.HasPrefix(first.ProofRef, "worker-context-retired:") || !strings.HasPrefix(second.ProofRef, "worker-context-retired:") {
		t.Fatal("lane reuse/isolation was not proven", first, second)
	}
	if gone, err := processgroup.Gone(pid); err != nil || gone {
		t.Fatal("context receipt falsely retired the live lane", gone, err)
	}
	// The author-created timer must die with its isolate, while the OS PID stays.
	<-time.After(180 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(root, "timer-leak")); !os.IsNotExist(err) {
		t.Fatal("prior author timer survived", err)
	}
	raw, err := os.ReadFile(filepath.Join(root, "executions"))
	if err != nil || len(strings.Split(strings.TrimSpace(string(raw)), "\n")) != 2 {
		t.Fatal("attempt replayed or skipped", string(raw), err)
	}
	if _, err = os.Stat(filepath.Join(s.Store.Root, "attempt-workers", "first", "snapshot.json")); err != nil {
		t.Fatal("files removed before sealing", err)
	}
	if err = s.CleanupAttempt("first"); err == nil || err.Error() != "ATTEMPT_NOT_SEALED" {
		t.Fatal("unsealed context files removed", err)
	}
	var sealed contracts.Attempt
	if _, err = s.Store.Get(context.Background(), "attempt", "first", &sealed); err != nil {
		t.Fatal(err)
	}
	sealed.SealedAt = store.Now()
	if err = s.Store.Put(context.Background(), "attempt", "first", "w", sealed); err != nil {
		t.Fatal(err)
	}
	if err = s.CleanupAttempt("first"); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(s.Store.Root, "attempt-workers", "first")); !os.IsNotExist(err) {
		t.Fatal("sealed files retained", err)
	}
	if _, err = os.Stat(def.SnapshotPath); err != nil {
		t.Fatal("frozen definition removed with attempt", err)
	}
	if err = s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if gone, err := processgroup.Gone(pid); err != nil || !gone {
		t.Fatal("lane survived supervisor shutdown", gone, err)
	}
}

func TestActualCanceledOrCrashedContextCannotPolluteNextAttempt(t *testing.T) {
	for _, failure := range []string{"cancel", "crash", "kill-process"} {
		t.Run(failure, func(t *testing.T) {
			s, def, root := persistentFixture(t, func(root string) string {
				return fmt.Sprintf(`import {test} from '@vilox/test';import fs from 'node:fs';
 test.afterEach(async context=>{if(context.signal.aborted)fs.writeFileSync(%q,'cleaned')});
 test('cancel',{requires:{}},async context=>{fs.appendFileSync(%q,'run\n');await new Promise(resolve=>context.signal.addEventListener('abort',resolve,{once:true}));});
 test('crash',{requires:{}},async()=>{fs.appendFileSync(%q,'run\n');process.exit(17)});
 test('kill-process',{requires:{}},async()=>{fs.appendFileSync(%q,'run\n');process.kill(process.pid,'SIGKILL')});
 test('ok',{requires:{}},async context=>{if(context.signal.aborted||globalThis.attemptLeak)throw Error('dirty context')});`, filepath.Join(root, "cleaned"), filepath.Join(root, "cancel-runs"), filepath.Join(root, "crash-runs"), filepath.Join(root, "kill-process-runs"))
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var err error
			if failure == "cancel" {
				done := make(chan error, 1)
				go func() { done <- runPersistentAttempt(t, s, def, failure, "failed", "device", ctx) }()
				awaitWorkerCondition(t, "cancel author entry", func() bool { _, err := os.Stat(filepath.Join(root, "cancel-runs")); return err == nil })
				cancel()
				err = <-done
				if !errors.Is(err, context.Canceled) {
					t.Fatal("cancellation changed outcome", err)
				}
				if _, err = os.Stat(filepath.Join(root, "cleaned")); err != nil {
					t.Fatal("cancellation skipped afterEach", err)
				}
			} else {
				err = runPersistentAttempt(t, s, def, failure, "failed", "device", ctx)
				if err == nil {
					t.Fatal("crashed author passed")
				}
			}
			failed, oldPID, _ := contextReceipt(t, s, "failed")
			if failed.ProofRef != "worker-group-retired:failed" {
				t.Fatal("crash/cancellation did not retire producer", failed)
			}
			if gone, err := processgroup.Gone(oldPID); err != nil || !gone {
				t.Fatal("failed attempt still has a producer", gone, err)
			}
			if err = runPersistentAttempt(t, s, def, "ok", "after-failure", "device", context.Background()); err != nil {
				t.Fatal("failure polluted replacement", err)
			}
			_, nextPID, _ := contextReceipt(t, s, "after-failure")
			if nextPID == oldPID {
				t.Fatal("dead worker was reused")
			}
			runs, err := os.ReadFile(filepath.Join(root, failure+"-runs"))
			if err != nil || string(runs) != "run\n" {
				t.Fatal("failed test was replayed", string(runs), err)
			}
		})
	}
}

func TestActualAuthorSubprocessAPIsRetireTheirLaneBeforeReuse(t *testing.T) {
	for _, call := range []string{"cp.spawn", "namedSpawn", "require('node:child_process').spawn"} {
		t.Run(call, func(t *testing.T) {
			s, def, root := persistentFixture(t, func(root string) string {
				return fmt.Sprintf(`import {test} from '@vilox/test';import cp,{spawn as namedSpawn} from 'node:child_process';import fs from 'node:fs';
 test('child',{requires:{}},async()=>{const child=%s(process.execPath,['-e','setInterval(()=>{},1000)'],{stdio:'inherit'});fs.writeFileSync(%q,String(child.pid));child.unref();});
 test('next',{requires:{}},async()=>{});`, call, filepath.Join(root, "child"))
			})
			if err := runPersistentAttempt(t, s, def, "child", "child-attempt", "device", context.Background()); err != nil {
				t.Fatal(err)
			}
			c, pid, _ := contextReceipt(t, s, "child-attempt")
			if c.ProofRef != "worker-group-retired:child-attempt" {
				t.Fatal("subprocess source was reused", c)
			}
			if gone, err := processgroup.Gone(pid); err != nil || !gone {
				t.Fatal("child group survived completed context", gone, err)
			}
			if _, err := os.Stat(filepath.Join(root, "child")); err != nil {
				t.Fatal("child API never executed", err)
			}
			if err := runPersistentAttempt(t, s, def, "next", "next-attempt", "device", context.Background()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCleanupAttemptRejectsTraversal(t *testing.T) {
	s := &Supervisor{Store: &store.Store{Root: t.TempDir()}}
	for _, id := range []string{"", ".", "..", "../definitions", "/tmp/other"} {
		if err := s.CleanupAttempt(id); err == nil {
			t.Fatal(id)
		}
	}
}

func TestLaneFrameDecoderReadsFragmentedFramesAndRejectsOversize(t *testing.T) {
	var body strings.Builder
	if err := writeWorkerFrame(&body, map[string]any{"type": "result", "value": "正文"}); err != nil {
		t.Fatal(err)
	}
	got, err := readWorkerFrame(iotest.OneByteReader(strings.NewReader(body.String())))
	if err != nil || got["value"] != "正文" {
		t.Fatal(got, err)
	}
	if _, err = readWorkerFrame(strings.NewReader("\xff\xff\xff\xff")); err == nil {
		t.Fatal("oversized IPC frame admitted")
	}
	raw, _ := json.Marshal(got)
	if !json.Valid(raw) {
		t.Fatal(string(raw))
	}
}

func TestActualNestedAuthorWorkerCannotLeaveAProcessAcrossAttempts(t *testing.T) {
	s, def, root := persistentFixture(t, func(root string) string {
		child := `const fs=require('node:fs');const timer=setInterval(()=>{if(fs.existsSync(process.argv[1])){fs.writeFileSync(process.argv[2],'alive-after-context-exit');clearInterval(timer)}},5);`
		nested := fmt.Sprintf(`const {parentPort}=require('node:worker_threads');const {spawn}=require('node:child_process');const child=spawn(process.execPath,['-e',%q,%q,%q],{stdio:'inherit'});parentPort.postMessage(child.pid);setInterval(()=>{},1000);`, child, filepath.Join(root, "release-child"), filepath.Join(root, "leaked-child"))
		return fmt.Sprintf(`import {test} from '@vilox/test';import {Worker} from 'node:worker_threads';import fs from 'node:fs';test('nested',{requires:{}},async()=>{const childWorker=new Worker(%q,{eval:true});const pid=await new Promise(resolve=>childWorker.once('message',resolve));fs.writeFileSync(%q,String(pid));});test('next',{requires:{}},async()=>{});`, nested, filepath.Join(root, "nested-child-pid"))
	})
	if err := runPersistentAttempt(t, s, def, "nested", "nested-attempt", "device", context.Background()); err != nil {
		t.Fatal(err)
	}
	receipt, pid, _ := contextReceipt(t, s, "nested-attempt")
	if receipt.ProofRef != "worker-group-retired:nested-attempt" {
		if err := os.WriteFile(filepath.Join(root, "release-child"), []byte("release after real isolate exit"), 0600); err != nil {
			t.Fatal(err)
		}
		awaitWorkerCondition(t, "nested child alive after parent isolate exit", func() bool { _, err := os.Stat(filepath.Join(root, "leaked-child")); return err == nil })
		t.Fatal("nested author Worker left a live child after context receipt", receipt)
	}
	if gone, err := processgroup.Gone(pid); err != nil || !gone {
		t.Fatal("nested author child group survived", gone, err)
	}
	if err := runPersistentAttempt(t, s, def, "next", "after-nested", "device", context.Background()); err != nil {
		t.Fatal(err)
	}
}
