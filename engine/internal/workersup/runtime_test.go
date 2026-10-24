package workersup

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runtimeTestFile(t *testing.T, root, path string, value any) {
	t.Helper()
	var raw []byte
	switch v := value.(type) {
	case string:
		raw = []byte(v)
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
	runtimeTestFile(t, root, "worker.mjs", `import fs from 'node:fs';import {createHash} from 'node:crypto';const hash=value=>createHash('sha256').update(value).digest('hex');if(process.argv[2]==='collect'){const value={version:'0.0.2',protocolVersion:'`+contracts.ProtocolVersion+`',bundle:'',bundleHash:hash(''),manifest:[{testId:'frozen-test',hash:'frozen-body'}],assets:{},config:{},sourceGraph:{},flowSelectors:[]};fs.writeFileSync(process.argv[4],JSON.stringify({...value,hash:hash(JSON.stringify(value))}));console.log(JSON.stringify({collected:true}));}else if(process.argv[2]==='attempt'){console.log(JSON.stringify({testId:'frozen-test',hash:'frozen-body',status:'completed',error:'',fenced:false}));}else process.exitCode=72;`)
	s := &Supervisor{Store: db, Node: wrapper, Bootstrap: bootstrap}
	// No installation manifest exists. Irrelevant runtime files must not alter
	// the frozen case identity or prevent its configured runtime from running.
	definition, err := s.Collect(context.Background(), "w", root, nil, nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	runtimeTestFile(t, root, "runtime.json", "not a manifest")
	runtimeTestFile(t, root, "node_modules/unused/index.js", "changed dependency bytes")
	again, err := s.Collect(context.Background(), "w", root, nil, nil, "", nil)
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
	if _, err = s.ExecuteAttempt(ctx, definition, "frozen-test", "attempt", "token", time.Second); err != nil {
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
	if _, err = s.ExecuteAttempt(ctx, changed, "frozen-test", "changed-attempt", "token", time.Second); err == nil || err.Error() != "DEFINITION_MISMATCH" {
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
