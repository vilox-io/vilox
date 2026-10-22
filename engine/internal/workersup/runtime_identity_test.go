package workersup

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func runtimeTestFile(t *testing.T, root, path string, value any) {
	t.Helper()
	var b []byte
	switch v := value.(type) {
	case string:
		b = []byte(v)
	case []byte:
		b = v
	default:
		var err error
		b, err = json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
	}
	full := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, b, 0600); err != nil {
		t.Fatal(err)
	}
}
func runtimeTestManifest(t *testing.T, root string) runtimeManifest {
	t.Helper()
	meta, err := readRuntimeMetadata(root, root)
	if err != nil {
		t.Fatal(err)
	}
	sdk, err := actualSDKFiles(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	bootstrap, err := actualBootstrapFiles(context.Background(), root, sdk, meta)
	if err != nil {
		t.Fatal(err)
	}
	m := runtimeManifest{Format: runtimeManifestFormat, Version: meta.Version, ProtocolVersion: "1.0.0", SDKHash: runtimeFilesHash(sdk), BootstrapFilesHash: runtimeFilesHash(bootstrap), SDKFiles: sdk, BootstrapFiles: bootstrap}
	runtimeTestFile(t, root, "dist/runtime.json", m)
	return m
}
func runtimeFixture(t *testing.T) (string, *Supervisor) {
	t.Helper()
	root := t.TempDir()
	runtimeTestFile(t, root, "package.json", map[string]any{"name": "@vilox/wright", "version": "0.0.1", "dependencies": map[string]string{"alpha": "1"}, "optionalDependencies": map[string]string{"optional": "1", "absent": "1"}, "devDependencies": map[string]string{"developer": "1"}})
	for path, content := range map[string]string{"dist/index.js": "export const sdk=1;", "dist/agent.js": "export const agent=1;", "dist/generated/schema.json": `{"const":1}`, "dist/runner.js": "console.log('worker');", "node_modules/alpha/index.js": "export const alpha=1;", "node_modules/alpha/node_modules/beta/data.wasm": "\x00\x01\x02\xff"} {
		runtimeTestFile(t, root, path, content)
	}
	runtimeTestFile(t, root, "node_modules/alpha/package.json", map[string]any{"name": "alpha", "version": "1", "dependencies": map[string]string{"beta": "1"}, "peerDependencies": map[string]string{"peer": "1", "absentPeer": "1"}, "peerDependenciesMeta": map[string]any{"absentPeer": map[string]bool{"optional": true}}})
	runtimeTestFile(t, root, "node_modules/alpha/node_modules/beta/package.json", map[string]string{"name": "beta", "version": "1"})
	for _, name := range []string{"optional", "peer", "developer"} {
		runtimeTestFile(t, root, "node_modules/"+name+"/package.json", map[string]string{"name": name, "version": "1"})
		runtimeTestFile(t, root, "node_modules/"+name+"/index.js", "export const value=1;")
	}
	node := filepath.Join(t.TempDir(), "node")
	if err := os.WriteFile(node, []byte("#!/bin/sh\nprintf 'v24.3.0\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	runtimeTestManifest(t, root)
	return root, &Supervisor{Node: node, Bootstrap: filepath.Join(root, "dist", "runner.js")}
}

func TestRuntimeIdentityFullClosureAndNodeBytes(t *testing.T) {
	root, s := runtimeFixture(t)
	identity, err := s.Identity(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	manifest := runtimeTestManifest(t, root)
	var paths []string
	for _, f := range manifest.BootstrapFiles {
		paths = append(paths, f.Path)
	}
	for _, path := range []string{"node_modules/alpha/node_modules/beta/data.wasm", "node_modules/peer/index.js", "node_modules/optional/index.js", "dist/generated/schema.json"} {
		if !strings.Contains(strings.Join(paths, "\n"), path) {
			t.Fatalf("missing runtime file %s", path)
		}
	}
	if strings.Contains(strings.Join(paths, "\n"), "developer") {
		t.Fatal("dev-only package included")
	}
	runtimeTestFile(t, root, "node_modules/developer/index.js", "development file changed")
	if got, e := s.Identity(context.Background()); e != nil || got != identity {
		t.Fatalf("development installation changed runtime: %+v %v", got, e)
	}
	if err = os.WriteFile(s.Node, []byte("#!/bin/sh\nprintf 'v24.3.0\\n'\n# different executable, identical version\n"), 0700); err != nil {
		t.Fatal(err)
	}
	changedNode, err := s.Identity(context.Background())
	if err != nil || changedNode.NodeVersion != identity.NodeVersion || changedNode.SDKHash != identity.SDKHash || changedNode.BootstrapHash == identity.BootstrapHash {
		t.Fatalf("actual Node bytes were not bound: %+v %v", changedNode, err)
	}
	if _, err = s.ExecuteAttempt(context.Background(), Definition{Runtime: identity}, "test", "attempt", "token", time.Second); err == nil || err.Error() != "DEFINITION_RUNTIME_MISMATCH" {
		t.Fatalf("changed Node admitted a frozen attempt: %v", err)
	}
}

func TestRuntimeIdentityMutationAndRegeneration(t *testing.T) {
	for _, kind := range []string{"sdk-module", "schema", "dependency", "additional-dependency-file", "removed-file", "missing-required", "new-sdk-data", "runner"} {
		t.Run(kind, func(t *testing.T) {
			root, s := runtimeFixture(t)
			old, err := s.Identity(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			sdkChange := false
			switch kind {
			case "sdk-module":
				runtimeTestFile(t, root, "dist/agent.js", "export const agent=2;")
				sdkChange = true
			case "schema":
				runtimeTestFile(t, root, "dist/generated/schema.json", `{"const":2}`)
				sdkChange = true
			case "dependency":
				runtimeTestFile(t, root, "node_modules/alpha/node_modules/beta/data.wasm", "different binary")
			case "additional-dependency-file":
				runtimeTestFile(t, root, "node_modules/alpha/new.js", "extra file")
			case "removed-file":
				if err = os.Remove(filepath.Join(root, "node_modules/alpha/index.js")); err != nil {
					t.Fatal(err)
				}
			case "missing-required":
				if err = os.RemoveAll(filepath.Join(root, "node_modules/peer")); err != nil {
					t.Fatal(err)
				}
			case "new-sdk-data":
				runtimeTestFile(t, root, "dist/generated/extra.json", `{}`)
				sdkChange = true
			case "runner":
				runtimeTestFile(t, root, "dist/runner.js", "console.log('changed worker');")
			}
			if _, err = s.Identity(context.Background()); err == nil {
				t.Fatal("changed runtime accepted original manifest")
			}
			if kind == "missing-required" {
				return
			}
			runtimeTestManifest(t, root)
			next, err := s.Identity(context.Background())
			if err != nil || next.BootstrapHash == old.BootstrapHash || (next.SDKHash != old.SDKHash) != sdkChange {
				t.Fatalf("regeneration failed to change identity: old=%+v next=%+v err=%v", old, next, err)
			}
			if _, err = s.ExecuteAttempt(context.Background(), Definition{Runtime: old}, "test", "attempt", "token", time.Second); err == nil || err.Error() != "DEFINITION_RUNTIME_MISMATCH" {
				t.Fatalf("regenerated runtime admitted the old frozen attempt: %v", err)
			}
		})
	}
}

func TestRuntimeIdentityRejectsSymlinksAndManifestPaths(t *testing.T) {
	for _, kind := range []string{"package-link", "internal-link", "escaped-entry", "missing-entry", "extra-entry", "unsorted-entry", "old-format"} {
		t.Run(kind, func(t *testing.T) {
			root, s := runtimeFixture(t)
			manifest := runtimeTestManifest(t, root)
			switch kind {
			case "package-link":
				if err := os.RemoveAll(filepath.Join(root, "node_modules/peer")); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join(root, "node_modules/optional"), filepath.Join(root, "node_modules/peer")); err != nil {
					t.Fatal(err)
				}
			case "internal-link":
				if err := os.Symlink(filepath.Join(root, "dist/index.js"), filepath.Join(root, "node_modules/peer/link.js")); err != nil {
					t.Fatal(err)
				}
			case "escaped-entry":
				manifest.SDKFiles[0].Path = "../../outside"
				runtimeTestFile(t, root, "dist/runtime.json", manifest)
			case "missing-entry":
				manifest.BootstrapFiles = manifest.BootstrapFiles[:len(manifest.BootstrapFiles)-1]
				runtimeTestFile(t, root, "dist/runtime.json", manifest)
			case "extra-entry":
				manifest.BootstrapFiles = append(manifest.BootstrapFiles, runtimeFile{Path: "z-extra", SHA256: Hash(nil)})
				runtimeTestFile(t, root, "dist/runtime.json", manifest)
			case "unsorted-entry":
				manifest.SDKFiles[0], manifest.SDKFiles[1] = manifest.SDKFiles[1], manifest.SDKFiles[0]
				runtimeTestFile(t, root, "dist/runtime.json", manifest)
			case "old-format":
				runtimeTestFile(t, root, "dist/runtime.json", map[string]string{"sdkHash": manifest.SDKHash, "protocolVersion": "1.0.0"})
			}
			if _, err := s.Identity(context.Background()); err == nil {
				t.Fatal("unbound runtime layout accepted")
			}
		})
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
			t.Skip("Node unavailable for actual Worker manifest check")
		}
	}
	if _, err = os.Stat(filepath.Join(root, "dist/runtime-identity.js")); err != nil {
		t.Skip("compiled Worker runtime unavailable; run npm run build in worker")
	}
	return root, node, filepath.Join(root, "dist/runner.js")
}

func TestRuntimeIdentityAgreesWithActualWorkerManifest(t *testing.T) {
	root, node, bootstrap := actualWorkerRuntime(t)
	started := time.Now()
	identity, err := (&Supervisor{Node: node, Bootstrap: bootstrap}).Identity(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("actual Identity elapsed %s", time.Since(started))
	script := `import {readFile} from 'node:fs/promises';import {createHash} from 'node:crypto';import {verifyRuntimeManifest,runtimeBootstrapHash} from './dist/runtime-identity.js';const m=await verifyRuntimeManifest(process.cwd());const nodeHash=createHash('sha256').update(await readFile(process.execPath)).digest('hex');console.log(JSON.stringify({nodeVersion:process.version,sdkHash:m.sdkHash,bootstrapHash:runtimeBootstrapHash(m.bootstrapFilesHash,nodeHash),protocolVersion:m.protocolVersion}));`
	cmd := exec.Command(node, "--input-type=module", "-e", script)
	cmd.Dir = root
	b, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Worker verification: %s %v", b, err)
	}
	var js RuntimeIdentity
	if err = json.Unmarshal(b, &js); err != nil {
		t.Fatalf("%s %v", b, err)
	}
	if !reflect.DeepEqual(js, identity) {
		t.Fatalf("Go/JS diverged: Go=%+v JS=%+v", identity, js)
	}
}

func TestRuntimeIdentityCancelledDoesNotExecuteNode(t *testing.T) {
	_, s := runtimeFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Identity(ctx); err != context.Canceled {
		t.Fatalf("got %v", err)
	}
}

func BenchmarkActualRuntimeIdentity(b *testing.B) {
	_, node, bootstrap := actualWorkerRuntime(b)
	s := &Supervisor{Node: node, Bootstrap: bootstrap}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.Identity(context.Background()); err != nil {
			b.Fatal(err)
		}
	}
}
