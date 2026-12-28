package casepkg

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg"
	"image/png"
	"path"
	"slices"
	"strings"
)

// SaveReference commits the PNG and its package entry under the same lock and
// rollback rules as an installation. Creation never replaces an existing image.
func SaveReference(ctx context.Context, workspace, casePath, key, platform, expectedVersion string, pixels []byte, authoring bool) (string, string, error) {
	target, err := ReferencePath(casePath, key, platform)
	if err != nil {
		return "", "", err
	}
	pkgDir := path.Dir(path.Dir(target))
	packageID := path.Base(pkgDir)
	lock, err := LockFiles(workspace)
	if err != nil {
		return "", "", err
	}
	defer lock.Close()
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	if authoring {
		if installed, err := IsInstalled(workspace, packageID); err != nil {
			return "", "", err
		} else if installed {
			return "", "", errors.New("CASE_REFERENCE_INSTALLED_PACKAGE")
		}
	}
	manifestPath, err := safePackageDestination(workspace, path.Join(pkgDir, ManifestName))
	if err != nil {
		return "", "", err
	}
	manifest, err := captureFileSnapshot(manifestPath)
	if err != nil {
		return "", "", err
	}
	var pkg Manifest
	if !manifest.existed || json.Unmarshal(manifest.raw, &pkg) != nil || pkg.ID != packageID {
		return "", "", errors.New("CASE_REFERENCE_PACKAGE_INVALID")
	}
	if err := ValidateManifest(pkg); err != nil {
		return "", "", err
	}
	if platform != "" && !slices.Contains(pkg.App.Platforms, platform) {
		return "", "", errors.New("CASE_REFERENCE_PLATFORM_INVALID")
	}
	if !slices.ContainsFunc(pkg.Files, func(f File) bool {
		return f.Kind == KindCase && f.Target == casePath && slices.Contains(pkg.Entries, f.Path)
	}) {
		return "", "", errors.New("CASE_REFERENCE_CASE_NOT_IN_MANIFEST")
	}
	destination, err := safePackageDestination(workspace, target)
	if err != nil {
		return "", "", err
	}
	existing, err := captureFileSnapshot(destination)
	if err != nil {
		return "", "", err
	}
	if existing.existed && expectedVersion == "" {
		return "", "", errors.New("CASE_REFERENCE_EXISTS")
	}
	if existing.existed != (expectedVersion != "") || existing.existed && fileDigest(existing.raw) != "sha256:"+expectedVersion {
		return "", "", errors.New("CASE_REFERENCE_VERSION_MISMATCH")
	}
	decoded, format, err := image.Decode(bytes.NewReader(pixels))
	if err != nil {
		return "", "", errors.New("CASE_REFERENCE_IMAGE_INVALID")
	}
	if format != "png" {
		var buf bytes.Buffer
		if err := png.Encode(&buf, decoded); err != nil {
			return "", "", err
		}
		pixels = buf.Bytes()
	}
	writes := []fileWrite{{destination: destination, snapshot: existing, raw: pixels}}
	item := File{Kind: KindData, Path: strings.TrimPrefix(target, pkgDir+"/"), Target: target}
	if !slices.ContainsFunc(pkg.Files, func(f File) bool { return f.Path == item.Path && f.Target == item.Target && f.Kind == item.Kind }) {
		pkg.Files = append(pkg.Files, item)
		if err := ValidateManifest(pkg); err != nil {
			return "", "", err
		}
		var doc map[string]json.RawMessage
		if err := json.Unmarshal(manifest.raw, &doc); err != nil {
			return "", "", err
		}
		var files []json.RawMessage
		if err := json.Unmarshal(doc["files"], &files); err != nil {
			return "", "", err
		}
		entry, err := json.Marshal(item)
		if err != nil {
			return "", "", err
		}
		doc["files"], err = json.Marshal(append(files, entry))
		if err != nil {
			return "", "", err
		}
		updated, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return "", "", err
		}
		writes = append(writes, fileWrite{destination: manifestPath, snapshot: manifest, raw: append(updated, '\n')})
	}
	tx := batchTransaction{root: workspace, snapshots: map[string]fileSnapshot{destination: existing, manifestPath: manifest}, touched: map[string]bool{}}
	if err := tx.apply(writes, nil, nil, nil); err != nil {
		return "", "", withRollbackError(err, tx.rollback())
	}
	return target, strings.TrimPrefix(fileDigest(pixels), "sha256:"), nil
}
