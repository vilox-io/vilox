package workersup

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func framedWorkerFixture(source string) string {
	if !strings.Contains(source, "writeWorkerResult(") {
		return source
	}
	return `import {writeSync as __fixtureWrite} from 'node:fs';function writeWorkerResult(text){const b=Buffer.from(text),h=Buffer.alloc(4);h.writeUInt32BE(b.length);__fixtureWrite(4,Buffer.concat([h,b]));}
` + source
}

func runtimeTestFile(t *testing.T, root, path string, value any) {
	t.Helper()
	var raw []byte
	switch v := value.(type) {
	case string:
		raw = []byte(framedWorkerFixture(v))
	case []byte:
		raw = v
	default:
		var err error
		raw, err = json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
	}
	full := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func actualWorkerRuntime(t testing.TB) (string, string, string) {
	t.Helper()
	repo, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(repo, "worker")
	node := filepath.Join(repo, ".toolchains/node/bin/node")
	if _, err = os.Stat(node); err != nil {
		node, err = exec.LookPath("node")
		if err != nil {
			t.Skip("Node unavailable for actual Worker checks")
		}
	}
	bootstrap := filepath.Join(root, "dist/runner.js")
	if _, err = os.Stat(bootstrap); err != nil {
		t.Skip("compiled Worker unavailable; run npm run build in worker")
	}
	return root, node, bootstrap
}

func TestCollectionAndAttemptUseConfiguredRuntimeWithoutInstallationAttestation(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node runtime unavailable")
	}
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root := t.TempDir()
	calls, wrapper := filepath.Join(root, "node-calls"), filepath.Join(root, "node")
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'" }
	if err = os.WriteFile(wrapper, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" >> "+quote(calls)+"\nexec "+quote(node)+" \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	bootstrap := filepath.Join(root, "worker.mjs")
	runtimeTestFile(t, root, "worker.mjs", `import fs from 'node:fs';import {createHash} from 'node:crypto';const hash=value=>createHash('sha256').update(value).digest('hex');const canonical=v=>Array.isArray(v)?'['+v.map(canonical).join(',')+']':v&&typeof v==='object'?'{'+Object.keys(v).sort().map(k=>JSON.stringify(k)+':'+canonical(v[k])).join(',')+'}':JSON.stringify(v);if(process.argv[2]==='collect'){const value={version:'0.1.0',protocolVersion:'`+contracts.ProtocolVersion+`',bundle:'',bundleHash:hash(''),manifest:[{testId:'frozen-test',hash:'frozen-body'}],assets:{},config:{},sourceGraph:{},flowSelectors:[]};fs.writeFileSync(process.argv[4],JSON.stringify({...value,hash:hash(canonical(value))}));writeWorkerResult(JSON.stringify({collected:true}));}else if(process.argv[2]==='lane'){for await(const chunk of (await import('node:fs')).createReadStream('',{fd:3})){let b=chunk;while(b.length>=4){const n=b.readUInt32BE(0),f=JSON.parse(b.subarray(4,4+n));b=b.subarray(4+n);writeWorkerResult(JSON.stringify({type:'attemptResult',attemptId:f.attemptId,pid:process.pid,threadId:1,retireLane:false,result:{testId:'frozen-test',hash:'frozen-body',status:'completed',error:'',fenced:false}}));}}}else process.exitCode=72;`)
	s := &Supervisor{Store: db, Node: wrapper, Bootstrap: bootstrap}
	defer s.Close(context.Background())
	// No installation manifest exists. Irrelevant runtime files must not alter
	// the frozen case identity or prevent its configured runtime from running.
	definition, err := s.Collect(context.Background(), "w", root, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	runtimeTestFile(t, root, "runtime.json", "not a manifest")
	runtimeTestFile(t, root, "node_modules/unused/index.js", "changed dependency bytes")
	again, err := s.Collect(context.Background(), "w", root, nil, nil)
	if err != nil || definition.DefinitionHash != again.DefinitionHash {
		t.Fatal("installation state changed deterministic case identity", again, err)
	}
	ctx := context.Background()
	if err = db.Put(ctx, "run", "run", "w", contracts.Run{RunID: "run", WorkspaceID: "w"}); err != nil {
		t.Fatal(err)
	}
	if err = db.Put(ctx, "attempt", "attempt", "w", contracts.Attempt{AttemptID: "attempt", RunID: "run", DeviceID: "device"}); err != nil {
		t.Fatal(err)
	}
	if err = db.Put(ctx, "device", "device", "", contracts.Device{DeviceID: "device", Platform: "android"}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ExecuteAttempt(ctx, definition, "frozen-test", "attempt", "device", "token", time.Second); err != nil {
		t.Fatal("configured runtime did not execute frozen case", err)
	}
	invocations, err := os.ReadFile(calls)
	if err != nil || strings.Contains(string(invocations), "--version") || strings.Count(string(invocations), bootstrap+"\n") != 3 {
		t.Fatal("Node probe or unexpected dispatch", string(invocations), err)
	}
	var closure contracts.ResourceClosure
	if _, err = db.Get(ctx, "closure", "attempt:worker", &closure); err != nil || closure.Status != "closed" {
		t.Fatal("runtime simplification lost process retirement", closure, err)
	}
	changed := definition
	changed.SnapshotHash = Hash([]byte("other frozen bytes"))
	if _, err = s.ExecuteAttempt(ctx, changed, "frozen-test", "changed-attempt", "device", "token", time.Second); err == nil || err.Error() != "DEFINITION_MISMATCH" {
		t.Fatal("frozen case content identity was removed with installation attestation", err)
	}
	after, err := os.ReadFile(calls)
	if err != nil || string(after) != string(invocations) {
		t.Fatal("mismatched frozen input reached dispatch", string(after), err)
	}
}

func TestSnapshotRejectsUnsupportedProtocolWithoutRuntimeTreeScan(t *testing.T) {
	for _, protocol := range []string{contracts.ProtocolVersion, "unsupported", ""} {
		value := map[string]any{"protocolVersion": protocol, "manifest": []map[string]string{{"testId": "case"}}}
		body, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		raw := append(append([]byte{}, body[:len(body)-1]...), []byte(`,"hash":"`+Hash(body)+`"}`)...)
		_, err = VerifySnapshot(raw)
		if protocol == contracts.ProtocolVersion && err != nil {
			t.Fatal(err)
		}
		if protocol != contracts.ProtocolVersion && (err == nil || err.Error() != "WORKER_PROTOCOL_MISMATCH") {
			t.Fatal("unsupported Worker protocol admitted", protocol, err)
		}
	}
}

func TestActualAttemptContextUsesTheExplicitBoundDevice(t *testing.T) {
	packageRoot, node, bootstrap := actualWorkerRuntime(t)
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "node_modules/@vilox"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(packageRoot, filepath.Join(root, "node_modules/@vilox/test")); err != nil {
		t.Fatal(err)
	}
	runtimeTestFile(t, root, "identity.vilox.ts", `import {test,runtime} from '@vilox/test';
const r=runtime();
if(r.mode==='collect'&&(Object.hasOwn(r,'platform')||Object.hasOwn(r,'deviceId')))throw Error('collection invented a device');
test('bound identity',{requires:{}},async context=>{
  const expected={'opaque-0':'android','opaque-1':'ios','opaque-2':'harmony'}[context.deviceId];
  if(!expected||runtime().platform!==expected)throw Error('wrong actual platform: '+runtime().platform);
  if(runtime().projectConfig.selectedProject.platform!=='ios')throw Error('project selection changed');
  if(Reflect.set(context,'deviceId','forged'))throw Error('mutable device');
  if(runtime().deviceId!==context.deviceId)throw Error('device changed');
});`)
	t.Setenv("VILOX_DEVICE_ID", "forged-inherited-device")
	t.Setenv("VILOX_DEVICE_PLATFORM", "harmony")
	s := &Supervisor{Store: db, Node: node, Bootstrap: bootstrap}
	defer s.Close(context.Background())
	definition, err := s.Collect(context.Background(), "w", root, []string{"identity.vilox.ts"}, map[string]any{
		"projects": []map[string]any{{"name": "configured-ios", "platform": "ios"}}, "projectSelection": "configured-ios",
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := db.Put(ctx, "run", "run", "w", contracts.Run{RunID: "run", WorkspaceID: "w"}); err != nil {
		t.Fatal(err)
	}
	if len(definition.Manifest) != 1 {
		t.Fatal("identity case was not collected", definition.Manifest)
	}
	t.Log("actual Worker platform identity contract", contracts.SchemaHash)
	for i, platform := range []string{"android", "ios", "harmony"} {
		t.Run(platform, func(t *testing.T) {
			deviceID := fmt.Sprintf("opaque-%d", i)
			attemptID := "bound-" + platform
			if err := db.Put(ctx, "device", deviceID, "", contracts.Device{DeviceID: deviceID, Platform: platform}); err != nil {
				t.Fatal(err)
			}
			if err := db.Put(ctx, "attempt", attemptID, "w", contracts.Attempt{AttemptID: attemptID, RunID: "run", DeviceID: deviceID}); err != nil {
				t.Fatal(err)
			}
			result, err := s.ExecuteAttempt(ctx, definition, definition.Manifest[0].TestID, attemptID, deviceID, "token", 10*time.Second)
			if err != nil || result["status"] != "completed" {
				t.Fatal("actual context lost the Engine device binding", result, err)
			}
			contextReceipt(t, s, attemptID)
		})
	}
	for _, tc := range []struct {
		name   string
		device *contracts.Device
	}{
		{name: "missing"},
		{name: "no-platform", device: &contracts.Device{DeviceID: "no-platform"}},
		{name: "invalid-platform", device: &contracts.Device{DeviceID: "invalid-platform", Platform: "node"}},
		{name: "different-device", device: &contracts.Device{DeviceID: "other", Platform: "android"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := tc.name
			if tc.device != nil {
				if err := db.Put(ctx, "device", id, "", *tc.device); err != nil {
					t.Fatal(err)
				}
			}
			if err := db.Put(ctx, "attempt", id, "w", contracts.Attempt{AttemptID: id, RunID: "run", DeviceID: id}); err != nil {
				t.Fatal(err)
			}
			result, err := s.ExecuteAttempt(ctx, definition, definition.Manifest[0].TestID, id, id, "token", time.Second)
			if err == nil || result != nil || (tc.device != nil && err.Error() != "ATTEMPT_DEVICE_PLATFORM_REQUIRED") {
				t.Fatal("unproven platform reached an author context", result, err)
			}
			if _, err := os.Stat(filepath.Join(db.Root, "attempt-workers", id)); !os.IsNotExist(err) {
				t.Fatal("invalid platform dispatched an attempt", err)
			}
		})
	}
}
