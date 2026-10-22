package harmony

import (
	"archive/zip"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func recoveryHAPFixture(t *testing.T, path, module string, schema, code []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	addBridgeFixture(t, z)
	kind := "entry"
	if module == "entry_test" {
		kind = "feature"
	}
	manifest, _ := json.Marshal(map[string]any{"app": map[string]any{"bundleName": "dev.vilox.mobile", "minAPIVersion": 60100023, "compileSdkType": "HarmonyOS"}, "module": map[string]any{"name": module, "type": kind}})
	for _, file := range []struct {
		name string
		raw  []byte
	}{{"module.json", manifest}, {"resources/rawfile/schema.json", schema}, {"ets/modules.abc", code}} {
		w, e := z.Create(file.name)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = w.Write(file.raw); e != nil {
			t.Fatal(e)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
}
func recoveryMaterialFixture(t *testing.T) (*Provider, contracts.Device, providers.Preparation, []byte, []byte) {
	t.Helper()
	schema, err := os.ReadFile("../../contracts/schema.json")
	if err != nil {
		t.Fatal(err)
	}
	code := []byte(contracts.SchemaHash + "\x00" + contracts.NativeSourceHashes["harmony"])
	root := t.TempDir()
	main, test := filepath.Join(root, "main", "mobile.hap"), filepath.Join(root, "test", "mobile-test.hap")
	recoveryHAPFixture(t, main, "entry", schema, code)
	recoveryHAPFixture(t, test, "entry_test", schema, code)
	r := providers.NewRegistry()
	r.Root = filepath.Join(root, "state")
	r.Workspace = func(context.Context, string) (contracts.Workspace, error) {
		return contracts.Workspace{WorkspaceID: "w", Apps: map[string]string{"harmony": "dev.vilox.demo"}}, nil
	}
	hardware := strings.Repeat("A", 64)
	tool := fakeTool(t, fmt.Sprintf(`case "$4" in
 "'uname' '-m'") printf 'aarch64\n';;
 "'bm' 'get' '--udid'") printf '%s\n';;
 "'param' 'get' 'const.ohos.apiversion'") printf '23\n';;
 "'param' 'get' 'const.product.os.dist.apiversion'") printf '60100\n';;
 "'cat' '/proc/sys/kernel/random/boot_id'") exit 9;;
 *) exit 9;;
esac`, hardware))
	p := New(tool, r)
	d := contracts.Device{DeviceID: "fixture-device", Platform: "harmony", Kind: "simulator", DebugTarget: "127.0.0.1:13580", PlatformIdentityRef: "harmony:" + hardware}
	return p, d, providers.Preparation{WorkspaceID: "w", Artifact: main, TestArtifact: test}, schema, code
}
func TestHarmonyRecoveryMaterialFreezesBothRolesAndVerifiesOffline(t *testing.T) {
	p, d, prep, _, _ := recoveryMaterialFixture(t)
	material, err := p.PlanRuntimeRecoveryMaterial(context.Background(), d, prep)
	if err != nil {
		t.Fatal(err)
	}
	if len(material.Products) != 2 || material.RunnerHash != material.TestArtifactHash || material.Products[0].Path != "artifact.hap" || material.Products[1].Path != "test-artifact.hap" {
		t.Fatal(material)
	}
	frozen, err := p.FreezeRuntimeRecoveryMaterial(context.Background(), d, "runtime_recovery_fixture", material)
	if err != nil {
		t.Fatal(err)
	}
	if frozen.FrozenTestArtifact == "" || frozen.FrozenTestHash != material.TestArtifactHash || !reflect.DeepEqual(frozen.FrozenProducts, material.Products) {
		t.Fatal(frozen)
	}
	// Verify after shutdown must not consult HDC or mutable source products.
	p.Tool = "nonexistent-offline-hdc"
	if err := os.Remove(prep.Artifact); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(prep.TestArtifact); err != nil {
		t.Fatal(err)
	}
	if err := p.VerifyRuntimeRecoveryMaterial(context.Background(), d, frozen); err != nil {
		t.Fatal("frozen pair depended on unavailable original/target", err)
	}
	if err := os.WriteFile(frozen.FrozenTestArtifact, []byte("changed runner"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := p.VerifyRuntimeRecoveryMaterial(context.Background(), d, frozen); err == nil {
		t.Fatal("tampered frozen test HAP accepted")
	}
}
func TestHarmonyRecoveryMaterialRejectsObsoleteAndWrongRoleBeforeSnapshot(t *testing.T) {
	for _, which := range []string{"main-source", "test-source", "schema", "role", "missing-test", "alias"} {
		t.Run(which, func(t *testing.T) {
			p, d, prep, schema, code := recoveryMaterialFixture(t)
			switch which {
			case "main-source":
				recoveryHAPFixture(t, prep.Artifact, "entry", schema, []byte(contracts.SchemaHash))
			case "test-source":
				recoveryHAPFixture(t, prep.TestArtifact, "entry_test", schema, []byte(contracts.SchemaHash))
			case "schema":
				recoveryHAPFixture(t, prep.TestArtifact, "entry_test", []byte("{}"), code)
			case "role":
				recoveryHAPFixture(t, prep.TestArtifact, "entry", schema, code)
			case "missing-test":
				prep.TestArtifact = ""
			case "alias":
				prep.TestArtifact = prep.Artifact
			}
			if _, err := p.PlanRuntimeRecoveryMaterial(context.Background(), d, prep); err == nil {
				t.Fatal("incomplete/stale pair accepted")
			}
			if _, err := os.Stat(filepath.Join(p.Registry.Root, "preparations")); !os.IsNotExist(err) {
				t.Fatal("preflight created snapshot", err)
			}
		})
	}
}
func TestHarmonyRecoveryMaterialHalfSnapshotNeverCompletesOnRetry(t *testing.T) {
	p, d, prep, _, _ := recoveryMaterialFixture(t)
	m, err := p.PlanRuntimeRecoveryMaterial(context.Background(), d, prep)
	if err != nil {
		t.Fatal(err)
	}
	id := "runtime_recovery_interrupted"
	r := contracts.PreparationRecord{PreparationID: id, Parameters: map[string]any{"artifact": prep.Artifact, "artifactHash": m.ArtifactHash}}
	main, err := providers.FreezeFile(p.Registry, r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.FreezeRuntimeRecoveryMaterial(context.Background(), d, id, m); err == nil {
		t.Fatal("half snapshot silently repaired")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(main), "test-artifact.hap")); !os.IsNotExist(err) {
		t.Fatal("retry wrote missing half", err)
	}
	got, err := providers.ArtifactHash(main)
	if err != nil || got != m.ArtifactHash {
		t.Fatal("retry overwrote owned first half", got, err)
	}
}
func TestHarmonyPreparationRecordsExactRecoveryPair(t *testing.T) {
	p, d, prep, _, _ := recoveryMaterialFixture(t)
	host := newRecoveryHost(t)
	reader := host.reader()
	p.emulatorTool, p.processTool, p.socketTool, p.runtimeReader = host.p.emulatorTool, host.p.processTool, host.p.socketTool, &reader
	m, err := p.PlanRuntimeRecoveryMaterial(context.Background(), d, prep)
	if err != nil {
		t.Fatal(err)
	}
	frozen, err := p.FreezeRuntimeRecoveryMaterial(context.Background(), d, "runtime_recovery_preparation", m)
	if err != nil {
		t.Fatal(err)
	}
	r := contracts.PreparationRecord{PreparationID: "new-preparation", WorkspaceID: "w", Kind: "boot", DeviceID: d.DeviceID, BaseDevice: d, Parameters: map[string]any{}, BindingProof: map[string]any{}}
	r, err = p.PlanPreparation(context.Background(), r, providers.Preparation{Artifact: frozen.FrozenArtifact, TestArtifact: frozen.FrozenTestArtifact, WorkspaceID: "w"})
	if runtime.GOOS == "darwin" && err != nil || runtime.GOOS != "darwin" && (err == nil || !strings.Contains(err.Error(), "HARMONY_VM_DURABLE_SOURCE_UNSUPPORTED")) {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(r.Parameters["productEntries"])
	var products []providers.ProductEntry
	if json.Unmarshal(raw, &products) != nil || !reflect.DeepEqual(products, frozen.FrozenProducts) || providers.Parameter(r, "testArtifactHash") != frozen.FrozenTestHash {
		t.Fatal("new preparation lost paired provenance", r.Parameters)
	}
	if runtime.GOOS == "darwin" {
		source, err := providers.PreparationRuntimeSource(r, false)
		if err != nil || source.Runtime != host.runtime() || !source.Disk.Valid() {
			t.Fatal("production preflight omitted source", source, err)
		}
	}
}

func TestHarmonyRecoverySnapshotRejectsUnsafeDirectoryBeforeCopy(t *testing.T) {
	for _, kind := range []string{"owner-file", "owner-symlink", "parent-file", "parent-symlink"} {
		t.Run(kind, func(t *testing.T) {
			p, d, prep, _, _ := recoveryMaterialFixture(t)
			m, err := p.PlanRuntimeRecoveryMaterial(context.Background(), d, prep)
			if err != nil {
				t.Fatal(err)
			}
			id := "runtime_recovery_unsafe"
			base := filepath.Join(p.Registry.Root, "preparations")
			target := base
			if strings.HasPrefix(kind, "owner-") {
				if err := os.MkdirAll(base, 0700); err != nil {
					t.Fatal(err)
				}
				target = filepath.Join(base, id)
			} else if err := os.MkdirAll(p.Registry.Root, 0700); err != nil {
				t.Fatal(err)
			}
			outside := t.TempDir()
			if strings.HasSuffix(kind, "-file") {
				err = os.WriteFile(target, []byte("not a snapshot directory"), 0600)
			} else {
				err = os.Symlink(outside, target)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err = p.FreezeRuntimeRecoveryMaterial(context.Background(), d, id, m); err == nil || err.Error() != "RUNTIME_RECOVERY_SNAPSHOT_DIRECTORY_UNCONFIRMED" {
				t.Fatal("unsafe snapshot directory accepted", err)
			}
			entries, err := os.ReadDir(outside)
			if err != nil || len(entries) != 0 {
				t.Fatal("snapshot wrote through unowned directory", entries, err)
			}
		})
	}
}

func TestHarmonyRecoverySnapshotReusesOnlyItsRealOwnedDirectory(t *testing.T) {
	p, d, prep, _, _ := recoveryMaterialFixture(t)
	m, err := p.PlanRuntimeRecoveryMaterial(context.Background(), d, prep)
	if err != nil {
		t.Fatal(err)
	}
	id := "runtime_recovery_owned"
	frozen, err := p.FreezeRuntimeRecoveryMaterial(context.Background(), d, id, m)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(filepath.Dir(frozen.FrozenArtifact))
	if err != nil {
		t.Fatal(err)
	}
	again, err := p.FreezeRuntimeRecoveryMaterial(context.Background(), d, id, m)
	latest, statErr := os.Lstat(filepath.Dir(frozen.FrozenArtifact))
	if err != nil || statErr != nil || !os.SameFile(info, latest) || !reflect.DeepEqual(again, frozen) {
		t.Fatal("valid complete owned snapshot was replaced", err, statErr)
	}
	outside := filepath.Join(t.TempDir(), id)
	if err := os.Rename(filepath.Dir(frozen.FrozenArtifact), outside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Dir(frozen.FrozenArtifact)); err != nil {
		t.Fatal(err)
	}
	if err := p.VerifyRuntimeRecoveryMaterial(context.Background(), d, frozen); err == nil {
		t.Fatal("valid HAP pair under symlinked owner accepted")
	}
	if _, err := p.FreezeRuntimeRecoveryMaterial(context.Background(), d, id, m); err == nil {
		t.Fatal("existing pair was adopted through symlink")
	}
	foreign := frozen
	foreign.FrozenArtifact, foreign.FrozenTestArtifact = filepath.Join(outside, "artifact.hap"), filepath.Join(outside, "test-artifact.hap")
	if err := p.VerifyRuntimeRecoveryMaterial(context.Background(), d, foreign); err == nil {
		t.Fatal("matching foreign pair accepted outside this Registry")
	}
}

func TestHarmonyRecoverySnapshotRejectsParentRedirectAndMismatchedPairDirectory(t *testing.T) {
	p, d, prep, _, _ := recoveryMaterialFixture(t)
	m, err := p.PlanRuntimeRecoveryMaterial(context.Background(), d, prep)
	if err != nil {
		t.Fatal(err)
	}
	frozen, err := p.FreezeRuntimeRecoveryMaterial(context.Background(), d, "runtime_recovery_parent", m)
	if err != nil {
		t.Fatal(err)
	}
	other, err := p.FreezeRuntimeRecoveryMaterial(context.Background(), d, "runtime_recovery_other", m)
	if err != nil {
		t.Fatal(err)
	}
	mixed := frozen
	mixed.FrozenTestArtifact = other.FrozenTestArtifact
	if err := p.VerifyRuntimeRecoveryMaterial(context.Background(), d, mixed); err == nil {
		t.Fatal("two separately owned snapshots formed one recovery pair")
	}
	base := filepath.Join(p.Registry.Root, "preparations")
	outside := filepath.Join(t.TempDir(), "moved-preparations")
	if err := os.Rename(base, outside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, base); err != nil {
		t.Fatal(err)
	}
	if err := p.VerifyRuntimeRecoveryMaterial(context.Background(), d, frozen); err == nil {
		t.Fatal("matching HAP pair accepted through escaped preparations parent")
	}
	if _, err := p.FreezeRuntimeRecoveryMaterial(context.Background(), d, "runtime_recovery_new", m); err == nil {
		t.Fatal("new snapshot wrote through escaped preparations parent")
	}
	if _, err := os.Lstat(filepath.Join(outside, "runtime_recovery_new")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unowned directory was created", err)
	}
}
