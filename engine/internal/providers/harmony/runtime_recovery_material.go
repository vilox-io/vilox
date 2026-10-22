package harmony

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
)

// A runtime replacement needs both the Mobile UI and its UiTest executable.
// Checking only the first HAP would allow a reset followed by an old producer.
func recoveryHAP(path, module, role string) (providers.ProductEntry, error) {
	var product providers.ProductEntry
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsAny(path, "\x00\r\n") {
		return product, errors.New("HARMONY_RECOVERY_ABSOLUTE_HAP_REQUIRED")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return product, errors.New("HARMONY_RECOVERY_REGULAR_HAP_REQUIRED")
	}
	before, err := providers.ArtifactHash(path)
	if err != nil {
		return product, err
	}
	meta, err := hapMetadata(path)
	wantType := "entry"
	if module == "entry_test" {
		wantType = "feature"
	}
	if err != nil || meta.App.BundleName != "dev.vilox.mobile" || meta.Module.Name != module || meta.Module.Type != wantType {
		return product, errors.New("HARMONY_RECOVERY_HAP_ROLE_MISMATCH")
	}
	z, err := zip.OpenReader(path)
	if err != nil {
		return product, err
	}
	defer z.Close()
	seen := map[string]bool{}
	schemaFound, codeFound := false, false
	for _, entry := range z.File {
		if seen[entry.Name] {
			return product, errors.New("HARMONY_RECOVERY_HAP_ENTRY_AMBIGUOUS")
		}
		seen[entry.Name] = true
		var budget uint64
		switch entry.Name {
		case "resources/rawfile/schema.json":
			budget = 8 << 20
		case "ets/modules.abc":
			budget = 128 << 20
		default:
			continue
		}
		if entry.UncompressedSize64 > budget {
			return product, errors.New("HARMONY_RECOVERY_HAP_ENTRY_BUDGET")
		}
		r, e := entry.Open()
		if e != nil {
			return product, e
		}
		raw, e := io.ReadAll(io.LimitReader(r, int64(budget)+1))
		closeErr := r.Close()
		if e != nil || closeErr != nil || uint64(len(raw)) > budget {
			return product, errors.New("HARMONY_RECOVERY_HAP_ENTRY_UNCONFIRMED")
		}
		if entry.Name == "resources/rawfile/schema.json" {
			hash := sha256.Sum256(raw)
			schemaFound = hex.EncodeToString(hash[:]) == contracts.SchemaHash
		} else {
			codeFound = len(contracts.SchemaHash) == 64 && len(contracts.NativeSourceHashes["harmony"]) == 64 && bytes.Contains(raw, []byte(contracts.SchemaHash)) && bytes.Contains(raw, []byte(contracts.NativeSourceHashes["harmony"]))
		}
	}
	if !schemaFound || !codeFound {
		return product, errors.New("RUNTIME_RECOVERY_CURRENT_EXECUTOR_REQUIRED")
	}
	after, err := providers.ArtifactHash(path)
	latest, e := os.Lstat(path)
	if err != nil || e != nil || !os.SameFile(info, latest) || !latest.Mode().IsRegular() || before != after || latest.Mode().Perm() != info.Mode().Perm() {
		return product, errors.New("RUNTIME_RECOVERY_SOURCE_CHANGED")
	}
	return providers.ProductEntry{Path: role, Hash: before, Mode: uint32(info.Mode().Perm() & 0700)}, nil
}

func recoveryHAPPair(main, test string) ([]providers.ProductEntry, error) {
	if main == test || main == "" || test == "" {
		return nil, errors.New("HARMONY_RECOVERY_MAIN_AND_TEST_HAP_REQUIRED")
	}
	a, err := recoveryHAP(main, "entry", "artifact.hap")
	if err != nil {
		return nil, err
	}
	b, err := recoveryHAP(test, "entry_test", "test-artifact.hap")
	if err != nil {
		return nil, err
	}
	x, e := os.Stat(main)
	y, ee := os.Stat(test)
	if e != nil || ee != nil || os.SameFile(x, y) {
		return nil, errors.New("HARMONY_RECOVERY_HAP_ROLE_MISMATCH")
	}
	return []providers.ProductEntry{a, b}, nil
}

func (p *Provider) PlanRuntimeRecoveryMaterial(ctx context.Context, d contracts.Device, prep providers.Preparation) (providers.RuntimeRecoveryMaterial, error) {
	var result providers.RuntimeRecoveryMaterial
	if _, err := harmonyRecoveryTarget(d); err != nil {
		return result, err
	}
	if prep.Artifact == "" || prep.TestArtifact == "" {
		return result, errors.New("HARMONY_RECOVERY_MAIN_AND_TEST_HAP_REQUIRED")
	}
	main, err := filepath.Abs(prep.Artifact)
	if err != nil {
		return result, err
	}
	test, err := filepath.Abs(prep.TestArtifact)
	if err != nil {
		return result, err
	}
	products, err := recoveryHAPPair(main, test)
	if err != nil {
		return result, err
	}
	// The live target's API/ABI is checked before the runtime can be stopped.
	for _, artifact := range []string{main, test} {
		if err := p.ValidateInstallArtifact(ctx, d, "dev.vilox.mobile", artifact); err != nil {
			return result, err
		}
	}
	again, err := recoveryHAPPair(main, test)
	if err != nil || !reflect.DeepEqual(products, again) {
		return result, errors.New("RUNTIME_RECOVERY_SOURCE_CHANGED")
	}
	return providers.RuntimeRecoveryMaterial{Artifact: main, ArtifactHash: products[0].Hash, TestArtifact: test, TestArtifactHash: products[1].Hash, Products: products, RunnerHash: products[1].Hash}, nil
}

type recoverySnapshotDirectory struct {
	path    string
	info    os.FileInfo
	created bool
}

// Every snapshot directory is a real child of this Registry's preparations
// directory. In particular, MkdirAll and valid HAP hashes must not turn a
// symlinked parent or a foreign existing directory into an owned snapshot.
func (p *Provider) recoverySnapshotDir(id string, create bool) (recoverySnapshotDirectory, error) {
	var result recoverySnapshotDirectory
	reject := errors.New("RUNTIME_RECOVERY_SNAPSHOT_DIRECTORY_UNCONFIRMED")
	if !strings.HasPrefix(id, "runtime_recovery_") || filepath.Base(id) != id || strings.ContainsAny(id, "\x00\r\n") || p.Registry.Root == "" {
		return result, reject
	}
	root, err := filepath.Abs(p.Registry.Root)
	if err != nil {
		return result, reject
	}
	if create {
		if err := os.MkdirAll(root, 0700); err != nil {
			return result, err
		}
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return result, reject
	}
	base := filepath.Join(root, "preparations")
	if create {
		if err := os.Mkdir(base, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return result, err
		}
	}
	baseInfo, err := os.Lstat(base)
	resolvedBase, resolveErr := filepath.EvalSymlinks(base)
	if err != nil || !baseInfo.IsDir() || baseInfo.Mode()&os.ModeSymlink != 0 || resolveErr != nil || resolvedBase != filepath.Join(resolvedRoot, "preparations") {
		return result, reject
	}
	result.path = filepath.Join(base, id)
	if create {
		if err := os.Mkdir(result.path, 0700); err == nil {
			result.created = true
		} else if !errors.Is(err, os.ErrExist) {
			return result, err
		}
	}
	result.info, err = os.Lstat(result.path)
	resolved, resolveErr := filepath.EvalSymlinks(result.path)
	if err != nil || !result.info.IsDir() || result.info.Mode()&os.ModeSymlink != 0 || resolveErr != nil || resolved != filepath.Join(resolvedBase, id) {
		return recoverySnapshotDirectory{}, reject
	}
	return result, nil
}

func (p *Provider) FreezeRuntimeRecoveryMaterial(ctx context.Context, d contracts.Device, id string, m providers.RuntimeRecoveryMaterial) (providers.RuntimeRecoveryMaterial, error) {
	if !strings.HasPrefix(id, "runtime_recovery_") || filepath.Base(id) != id || strings.ContainsAny(id, "\x00\r\n") {
		return m, errors.New("RUNTIME_RECOVERY_OWNER_REQUIRED")
	}
	fresh, err := p.PlanRuntimeRecoveryMaterial(ctx, d, providers.Preparation{Artifact: m.Artifact, TestArtifact: m.TestArtifact})
	if err != nil || fresh.ArtifactHash != m.ArtifactHash || fresh.TestArtifactHash != m.TestArtifactHash || fresh.RunnerHash != m.RunnerHash || !reflect.DeepEqual(fresh.Products, m.Products) {
		return m, errors.New("RUNTIME_RECOVERY_SOURCE_CHANGED")
	}
	r := contracts.PreparationRecord{PreparationID: id, Parameters: map[string]any{"artifact": m.Artifact, "artifactHash": m.ArtifactHash, "testArtifact": m.TestArtifact, "testArtifactHash": m.TestArtifactHash}}
	directory, err := p.recoverySnapshotDir(id, true)
	if err != nil {
		return m, err
	}
	main := filepath.Join(directory.path, "artifact"+filepath.Ext(m.Artifact))
	test := filepath.Join(directory.path, "test-artifact"+filepath.Ext(m.TestArtifact))
	if directory.created {
		if _, err = providers.FreezeNamedFile(p.Registry, r, "artifact", "artifactHash", "artifact"); err != nil {
			return m, err
		}
		if _, err = providers.FreezeNamedFile(p.Registry, r, "testArtifact", "testArtifactHash", "test-artifact"); err != nil {
			return m, err
		}
	}
	confirmed, err := p.recoverySnapshotDir(id, false)
	if err != nil || !os.SameFile(directory.info, confirmed.info) {
		return m, errors.New("RUNTIME_RECOVERY_SNAPSHOT_DIRECTORY_UNCONFIRMED")
	}
	// An interrupted half snapshot is never filled in or overwritten on retry.
	products, err := recoveryHAPPair(main, test)
	if err != nil || !reflect.DeepEqual(products, m.Products) {
		return m, errors.New("RUNTIME_RECOVERY_SNAPSHOT_INCOMPLETE")
	}
	m.FrozenArtifact, m.FrozenHash, m.FrozenTestArtifact, m.FrozenTestHash, m.FrozenProducts = main, m.ArtifactHash, test, m.TestArtifactHash, products
	return m, p.VerifyRuntimeRecoveryMaterial(ctx, d, m)
}

func (p *Provider) VerifyRuntimeRecoveryMaterial(_ context.Context, d contracts.Device, m providers.RuntimeRecoveryMaterial) error {
	if _, err := harmonyRecoveryTarget(d); err != nil {
		return err
	}
	if m.FrozenArtifact == "" || m.FrozenTestArtifact == "" || m.FrozenHash == "" || m.FrozenTestHash == "" {
		return errors.New("RUNTIME_RECOVERY_FROZEN_SOURCE_REQUIRED")
	}
	dir := filepath.Dir(m.FrozenArtifact)
	directory, err := p.recoverySnapshotDir(filepath.Base(dir), false)
	if err != nil || directory.path != dir || m.FrozenArtifact != filepath.Join(dir, "artifact"+filepath.Ext(m.Artifact)) || m.FrozenTestArtifact != filepath.Join(dir, "test-artifact"+filepath.Ext(m.TestArtifact)) {
		return errors.New("RUNTIME_RECOVERY_SNAPSHOT_DIRECTORY_UNCONFIRMED")
	}
	products, err := recoveryHAPPair(m.FrozenArtifact, m.FrozenTestArtifact)
	if err != nil || products[0].Hash != m.FrozenHash || products[1].Hash != m.FrozenTestHash || products[1].Hash != m.RunnerHash || !reflect.DeepEqual(products, m.FrozenProducts) {
		return errors.New("RUNTIME_RECOVERY_FROZEN_SOURCE_CHANGED")
	}
	confirmed, err := p.recoverySnapshotDir(filepath.Base(dir), false)
	if err != nil || !os.SameFile(directory.info, confirmed.info) {
		return errors.New("RUNTIME_RECOVERY_SNAPSHOT_DIRECTORY_UNCONFIRMED")
	}
	return nil
}
