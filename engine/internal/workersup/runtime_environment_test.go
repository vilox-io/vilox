package workersup

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func quotedRuntimeTestJSON(value string) string {
	b, _ := json.Marshal(value)
	return string(b)
}

func TestWorkerEnvironmentClosesInheritedRuntimeOverrides(t *testing.T) {
	_, node, _ := actualWorkerRuntime(t)
	root := t.TempDir()
	marker := filepath.Join(root, "preload-ran")
	preload := filepath.Join(root, "preload.cjs")
	runtimeTestFile(t, root, "preload.cjs", "require('node:fs').writeFileSync("+quotedRuntimeTestJSON(marker)+",'unverified');")
	runtimeTestFile(t, root, "node_modules/external-only/package.json", map[string]string{"name": "external-only", "version": "1", "main": "index.js"})
	runtimeTestFile(t, root, "node_modules/external-only/index.js", "module.exports='unverified';")
	t.Setenv("NODE_OPTIONS", "--require="+preload)
	t.Setenv("NODE_PATH", filepath.Join(root, "node_modules"))
	t.Setenv("NODE_ICU_DATA", root)
	t.Setenv("NODE_EXTRA_CA_CERTS", filepath.Join(root, "external-ca.pem"))
	t.Setenv("NODE_COMPILE_CACHE", filepath.Join(root, "cache"))
	t.Setenv("ESBUILD_BINARY_PATH", filepath.Join(root, "external-esbuild"))
	t.Setenv("ESBUILD_WORKER_THREADS", "0")
	t.Setenv("LD_PRELOAD", filepath.Join(root, "external-library"))
	t.Setenv("DYLD_INSERT_LIBRARIES", filepath.Join(root, "external-library"))
	t.Setenv("OPENSSL_CONF", filepath.Join(root, "external-openssl.conf"))
	t.Setenv("VILOX_ATTEMPT_TOKEN", "inherited-token")
	t.Setenv("VILOX_DEVICE_ID", "forged-inherited-device")
	t.Setenv("HTTPS_PROXY", "http://unused.invalid:8080")
	t.Setenv("NODE_ENV", "test-business-mode")
	t.Setenv("VILOX_BUSINESS_INPUT_TEST", "inherited-vilox-value")
	t.Setenv("BUSINESS_INPUT_TEST", "preserved")
	// Keep the script outside root: only the inherited NODE_PATH could make
	// external-only resolvable from this child process.
	isolated := t.TempDir()
	bootstrap := filepath.Join(isolated, "worker.mjs")
	runtimeTestFile(t, isolated, "worker.mjs", `import {createRequire} from 'node:module';const require=createRequire(import.meta.url);let external=false;try{require('external-only');external=true}catch{};writeWorkerResult(JSON.stringify({external,overrides:Object.keys(process.env).filter(k=>/^(NODE_OPTIONS|NODE_PATH|NODE_ICU_DATA|NODE_EXTRA_CA_CERTS|NODE_COMPILE_CACHE|ESBUILD_|LD_PRELOAD|DYLD_|OPENSSL_CONF)/i.test(k)),nodeEnv:process.env.NODE_ENV,business:process.env.BUSINESS_INPUT_TEST,token:process.env.VILOX_ATTEMPT_TOKEN,device:process.env.VILOX_DEVICE_ID,proxy:process.env.HTTPS_PROXY,inheritedVilox:process.env.VILOX_BUSINESS_INPUT_TEST}));`)
	s := &Supervisor{Node: node, Bootstrap: bootstrap}
	for _, value := range workerEnvironment(nil) {
		if strings.HasPrefix(value, "VILOX_DEVICE_ID=") {
			t.Fatal("inherited device identity reached worker", value)
		}
	}
	deviceValues := 0
	for _, value := range workerEnvironment([]string{"VILOX_DEVICE_ID=owned-device"}) {
		if strings.HasPrefix(value, "VILOX_DEVICE_ID=") {
			deviceValues++
			if value != "VILOX_DEVICE_ID=owned-device" {
				t.Fatal("worker received forged device identity", value)
			}
		}
	}
	if deviceValues != 1 {
		t.Fatal("worker does not have exactly one owned device identity", deviceValues)
	}
	result, err := s.execute(context.Background(), nil, []string{"VILOX_ATTEMPT_TOKEN=owned-token", "VILOX_DEVICE_ID=owned-device", "NODE_PATH=" + filepath.Join(root, "node_modules")}, time.Second)
	if err != nil || result["external"] != false || result["nodeEnv"] != "test-business-mode" || result["business"] != "preserved" || result["token"] != "owned-token" || result["device"] != "owned-device" || result["proxy"] != nil || result["inheritedVilox"] != nil || len(result["overrides"].([]any)) != 0 {
		t.Fatalf("runtime environment escaped boundary: %#v %v", result, err)
	}
	if _, err = os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("external preload executed: %v", err)
	}
}

func TestActualWorkerCannotSelectExternalEsbuildOrPreload(t *testing.T) {
	packageRoot, node, bootstrap := actualWorkerRuntime(t)
	root := t.TempDir()
	marker := filepath.Join(root, "external-executed")
	runtimeTestFile(t, root, "preload.cjs", "require('node:fs').writeFileSync("+quotedRuntimeTestJSON(marker)+",'preload');")
	fakeEsbuild := filepath.Join(root, "esbuild")
	if err := os.WriteFile(fakeEsbuild, []byte("#!/bin/sh\nexit 71\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NODE_OPTIONS", "--require="+filepath.Join(root, "preload.cjs"))
	t.Setenv("ESBUILD_BINARY_PATH", fakeEsbuild)
	if err := os.MkdirAll(filepath.Join(root, "node_modules/@vilox"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(packageRoot, filepath.Join(root, "node_modules/@vilox/test")); err != nil {
		t.Fatal(err)
	}
	runtimeTestFile(t, root, "case.vilox.ts", "import {test} from '@vilox/test';test('verified',{requires:{}},async()=>{});")
	input, snapshot := filepath.Join(root, "input.json"), filepath.Join(root, "snapshot.json")
	runtimeTestFile(t, root, "input.json", map[string]any{"root": root, "entryPoints": []string{"case.vilox.ts"}, "config": map[string]any{}})
	s := &Supervisor{Node: node, Bootstrap: bootstrap}
	if _, err := s.execute(context.Background(), []string{"collect", input, snapshot}, nil, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(snapshot); err != nil {
		t.Fatal("real esbuild did not collect", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("external runtime executed: %v", err)
	}
}
