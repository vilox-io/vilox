package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/runtimecontrol"
	"dev.vilox/engine/internal/store"
)

type iosBundleFixture struct {
	root, manifest string
	files          map[string]map[string]any
	receipt        iosProxyComponentReceipt
	component      []byte
}

func newIOSBundle(t *testing.T, declared, hashes bool) *iosBundleFixture {
	t.Helper()
	f := &iosBundleFixture{root: t.TempDir(), files: map[string]map[string]any{}, component: []byte("#!/bin/sh\nexit 93\n")}
	f.manifest = filepath.Join(f.root, "manifest.json")
	for _, name := range []string{"bin/vilox-engine", "bin/vilox", "node/bin/node", "worker/dist/runner.js", "worker/dist/index.js", "native/vilox-device.apk", "native/scrcpy-server", "compliance/NOTICE.txt", "compliance/sbom.json"} {
		f.file(t, name, []byte("fixture"), hashes)
	}
	f.receipt = iosProxyComponentReceipt{Path: iosProxyComponentRelative, SHA256: hashIOSComponent(f.component), SourceHash: strings.Repeat("a", 64), Architectures: []string{"arm64", "x86_64"}, MinimumMacOS: "13.0", Signature: "ad-hoc"}
	if declared {
		f.file(t, iosProxyComponentRelative, f.component, hashes)
		f.setReceipt(t, f.receipt, hashes)
	}
	f.save(t)
	return f
}

func (f *iosBundleFixture) file(t *testing.T, name string, raw []byte, hashes bool) {
	t.Helper()
	path := filepath.Join(f.root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0700); err != nil {
		t.Fatal(err)
	}
	f.files[name] = map[string]any{"size": len(raw)}
	if hashes {
		f.files[name]["sha256"] = hashIOSComponent(raw)
	}
}

func (f *iosBundleFixture) setReceipt(t *testing.T, value any, hashes bool) {
	t.Helper()
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	f.file(t, iosProxyReceiptRelative, append(raw, '\n'), hashes)
}

func (f *iosBundleFixture) save(t *testing.T) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"version": "0.1.0", "protocolVersion": contracts.ProtocolVersion, "buildId": "ios-component-fixture", "missing": []string{}, "files": f.files})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.manifest, raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestIOSProxyPackagedComponentRequiresCompletePinnedDeclaration(t *testing.T) {
	for _, hashes := range []bool{false, true} {
		t.Run(map[bool]string{false: "installed-size-inventory", true: "build-hash-inventory"}[hashes], func(t *testing.T) {
			f := newIOSBundle(t, true, hashes)
			path, digest, err := iosProxyComponentSelection(config{payloadManifest: f.manifest})
			want, _ := filepath.EvalSymlinks(filepath.Join(f.root, iosProxyComponentRelative))
			if err != nil || path != want || digest != f.receipt.SHA256 {
				t.Fatal(path, digest, err)
			}
			cwd, err := os.Getwd()
			if err != nil {
				t.Fatal(err)
			}
			relative, err := filepath.Rel(cwd, f.manifest)
			if err != nil {
				t.Fatal(err)
			}
			if path, _, err := iosProxyComponentSelection(config{payloadManifest: relative}); err != nil || path != want {
				t.Fatal("relative manifest did not resolve its exact absolute component", path, err)
			}
		})
	}
	for _, tc := range []struct {
		name string
		edit func(*testing.T, *iosBundleFixture)
		code string
	}{
		{"missing-receipt-declaration", func(t *testing.T, f *iosBundleFixture) { delete(f.files, iosProxyReceiptRelative) }, "IOS_PROXY_COMPONENT_DECLARATION_INCOMPLETE"},
		{"missing-component-declaration", func(t *testing.T, f *iosBundleFixture) { delete(f.files, iosProxyComponentRelative) }, "IOS_PROXY_COMPONENT_DECLARATION_INCOMPLETE"},
		{"changed-component-same-size", func(t *testing.T, f *iosBundleFixture) {
			f.file(t, iosProxyComponentRelative, []byte(strings.Repeat("x", len(f.component))), false)
		}, "IOS_PROXY_COMPONENT_HASH_MISMATCH"},
		{"wrong-component-size", func(t *testing.T, f *iosBundleFixture) { f.files[iosProxyComponentRelative]["size"] = 1 }, "IOS_PROXY_COMPONENT_FILE_INVALID"},
		{"wrong-receipt-size", func(t *testing.T, f *iosBundleFixture) { f.files[iosProxyReceiptRelative]["size"] = 1 }, "IOS_PROXY_COMPONENT_FILE_INVALID"},
		{"wrong-manifest-component-hash", func(t *testing.T, f *iosBundleFixture) {
			f.files[iosProxyComponentRelative]["sha256"] = strings.Repeat("b", 64)
		}, "IOS_PROXY_COMPONENT_MANIFEST_HASH_MISMATCH"},
		{"wrong-manifest-receipt-hash", func(t *testing.T, f *iosBundleFixture) {
			f.files[iosProxyReceiptRelative]["sha256"] = strings.Repeat("b", 64)
		}, "IOS_PROXY_COMPONENT_MANIFEST_HASH_MISMATCH"},
		{"empty-manifest-hash", func(t *testing.T, f *iosBundleFixture) {
			f.files[iosProxyComponentRelative]["sha256"] = ""
		}, "IOS_PROXY_COMPONENT_MANIFEST_HASH_MISMATCH"},
		{"null-manifest-hash", func(t *testing.T, f *iosBundleFixture) {
			f.files[iosProxyComponentRelative]["sha256"] = nil
		}, "IOS_PROXY_COMPONENT_MANIFEST_HASH_MISMATCH"},
		{"non-executable", func(t *testing.T, f *iosBundleFixture) {
			if err := os.Chmod(filepath.Join(f.root, iosProxyComponentRelative), 0600); err != nil {
				t.Fatal(err)
			}
		}, "IOS_PROXY_COMPONENT_FILE_INVALID"},
		{"external-symlink", func(t *testing.T, f *iosBundleFixture) {
			outside := filepath.Join(t.TempDir(), "component")
			if err := os.WriteFile(outside, f.component, 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(f.root, iosProxyComponentRelative)
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, path); err != nil {
				t.Fatal(err)
			}
		}, "IOS_PROXY_COMPONENT_PATH_INVALID"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newIOSBundle(t, true, true)
			tc.edit(t, f)
			f.save(t)
			if _, _, err := iosProxyComponentSelection(config{payloadManifest: f.manifest}); err == nil || err.Error() != tc.code {
				t.Fatalf("got %v, want %s", err, tc.code)
			}
		})
	}
}

func TestIOSProxyComponentReceiptIsExactReadOnlyMaterial(t *testing.T) {
	f := newIOSBundle(t, true, false)
	raw, _ := json.Marshal(f.receipt)
	for _, tc := range []struct {
		name string
		edit func(map[string]any)
	}{
		{"absolute-path", func(v map[string]any) { v["path"] = "/tmp/component" }},
		{"wrong-source", func(v map[string]any) { v["sourceHash"] = "not-a-hash" }},
		{"missing-source", func(v map[string]any) { delete(v, "sourceHash") }},
		{"extra-field", func(v map[string]any) { v["buildPath"] = "/build" }},
		{"single-arch", func(v map[string]any) { v["architectures"] = []string{"arm64"} }},
		{"duplicate-arch", func(v map[string]any) { v["architectures"] = []string{"arm64", "arm64"} }},
		{"wrong-os", func(v map[string]any) { v["minimumMacOS"] = "14.0" }},
		{"wrong-signature", func(v map[string]any) { v["signature"] = "production-signed" }},
		{"system-write", func(v map[string]any) { v["systemWriteExecuted"] = true }},
		{"missing-write-fact", func(v map[string]any) { delete(v, "systemWriteExecuted") }},
		{"null-write-fact", func(v map[string]any) { v["systemWriteExecuted"] = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var value map[string]any
			_ = json.Unmarshal(raw, &value)
			tc.edit(value)
			f.setReceipt(t, value, false)
			f.save(t)
			if _, _, err := iosProxyComponentSelection(config{payloadManifest: f.manifest}); err == nil || err.Error() != "IOS_PROXY_COMPONENT_RECEIPT_INVALID" {
				t.Fatal("invalid receipt accepted", err)
			}
		})
	}
	for _, bad := range [][]byte{
		[]byte(strings.Replace(string(raw), `"path":`, `"path":"native/vilox-proxy-preferences","path":`, 1)),
		append(append([]byte{}, raw...), []byte(` {}`)...),
		[]byte(`null`),
	} {
		if _, err := decodeIOSProxyReceipt(bad); err == nil {
			t.Fatal("duplicate/trailing/null receipt accepted", string(bad))
		}
	}
}

func TestIOSProxyComponentSelectionHasNoFallbackOrImplicitOverride(t *testing.T) {
	undeclared := newIOSBundle(t, false, false)
	if path, digest, err := iosProxyComponentSelection(config{payloadManifest: undeclared.manifest}); err != nil || path != "" || digest != "" {
		t.Fatal(path, digest, err)
	}
	path := filepath.Join(t.TempDir(), "explicit")
	digest := strings.Repeat("a", 64)
	c := config{payloadManifest: undeclared.manifest, iosProxyComponent: path, iosProxyComponentSHA256: digest}
	if got, hash, err := iosProxyComponentSelection(c); err != nil || got != path || hash != digest {
		t.Fatal(got, hash, err)
	}
	declared := newIOSBundle(t, true, false)
	c.payloadManifest = declared.manifest
	if _, _, err := iosProxyComponentSelection(c); err == nil || err.Error() != "IOS_PROXY_COMPONENT_SELECTION_CONFLICT" {
		t.Fatal("explicit override hid declared component", err)
	}
	delete(declared.files, iosProxyReceiptRelative)
	declared.save(t)
	if _, _, err := iosProxyComponentSelection(c); err == nil || err.Error() != "IOS_PROXY_COMPONENT_DECLARATION_INCOMPLETE" {
		t.Fatal("explicit override hid broken declaration", err)
	}
}

func TestConfigureIOSPreparationInstallsReadOnlyCapabilityWithoutComponentExecution(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	n := netplane.New(db, ev)
	t.Cleanup(func() {
		if err := n.Close(); err != nil {
			t.Error(err)
		}
	})
	paths := runtimecontrol.Paths{Root: filepath.Join(t.TempDir(), "runtime")}
	c := config{paths: paths, root: db.Root}
	if err := configureIOSPreparation(ctx, n, nil, c, "engine-fixture"); err != nil || n.IOSPreparation != nil {
		t.Fatal("undeclared component became a capability", err)
	}
	marker := filepath.Join(t.TempDir(), "unexpected-execution")
	component := []byte("#!/bin/sh\necho executed > '" + marker + "'\nexit 93\n")
	c.iosProxyComponent = filepath.Join(t.TempDir(), "component")
	c.iosProxyComponentSHA256 = hashIOSComponent(component)
	if err := os.WriteFile(c.iosProxyComponent, component, 0700); err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := configureIOSPreparation(cancelled, n, nil, c, "engine-fixture"); !errors.Is(err, context.Canceled) || n.IOSPreparation != nil {
		t.Fatal("cancelled startup installed a component", err)
	}
	if err := configureIOSPreparation(ctx, n, nil, c, "engine-fixture"); err != nil || n.IOSPreparation == nil {
		t.Fatal("pinned component unavailable", err)
	}
	if _, err := n.IOSPreparation.RecoverReadOnly(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("configuration or inventory executed platform code", err)
	}
	if _, err := os.Stat(filepath.Join(paths.Root, "ios-proxy")); err != nil {
		t.Fatal("host lease not rooted in shared runtime registry", err)
	}
	if _, err := os.Stat(filepath.Join(db.Root, "ios-proxy")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("host lease leaked into Engine-private state", err)
	}
}

func TestConfigureIOSPreparationRejectsChangedOrMissingExplicitComponent(t *testing.T) {
	n := netplane.New(&store.Store{Root: filepath.Join(t.TempDir(), "state")}, nil)
	path := filepath.Join(t.TempDir(), "component")
	c := config{paths: runtimecontrol.Paths{Root: filepath.Join(t.TempDir(), "runtime")}, iosProxyComponent: path, iosProxyComponentSHA256: strings.Repeat("a", 64)}
	if err := configureIOSPreparation(context.Background(), n, nil, c, "engine-fixture"); err == nil || n.IOSPreparation != nil {
		t.Fatal("missing explicit component accepted", err)
	}
	if err := os.WriteFile(path, []byte("changed"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := configureIOSPreparation(context.Background(), n, nil, c, "engine-fixture"); err == nil || err.Error() != "IOS_PREPARATION_COMPONENT_CHANGED" || n.IOSPreparation != nil {
		t.Fatal("changed explicit component accepted", err)
	}
}
