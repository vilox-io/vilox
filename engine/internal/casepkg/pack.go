package casepkg

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

type PackageResult struct {
	Dir      string   `json:"dir"`
	Digest   string   `json:"digest"`
	Manifest Manifest `json:"manifest"`
}

func BuildPackage(collection Collection, packageDir string) (PackageResult, error) {
	manifest := collection.Manifest()
	if err := ValidateManifest(manifest); err != nil {
		return PackageResult{}, err
	}
	absolute, err := filepath.Abs(packageDir)
	if err != nil {
		return PackageResult{}, err
	}
	if _, err := os.Lstat(absolute); err == nil {
		return PackageResult{}, invalid("CASE_PACKAGE_EXISTS", absolute)
	} else if !errors.Is(err, os.ErrNotExist) {
		return PackageResult{}, err
	}
	parent := filepath.Dir(absolute)
	if err := os.MkdirAll(parent, 0755); err != nil {
		return PackageResult{}, err
	}
	temp, err := os.MkdirTemp(parent, ".case-package-*")
	if err != nil {
		return PackageResult{}, err
	}
	complete := false
	defer func() {
		if !complete {
			_ = os.RemoveAll(temp)
		}
	}()

	files := append([]CollectedFile(nil), collection.Files...)
	seenPaths := map[string]bool{}
	seenTargets := map[string]bool{}
	for _, item := range files {
		if seenPaths[item.Path] {
			return PackageResult{}, invalid("CASE_FILE_PATH_DUPLICATE", item.Path)
		}
		if seenTargets[item.Target] {
			return PackageResult{}, invalid("CASE_FILE_TARGET_DUPLICATE", item.Target)
		}
		seenPaths[item.Path] = true
		seenTargets[item.Target] = true
		raw, err := os.ReadFile(item.Source)
		if err != nil {
			return PackageResult{}, err
		}
		target := filepath.Join(temp, filepath.FromSlash(item.Path))
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return PackageResult{}, err
		}
		if err := os.WriteFile(target, raw, 0644); err != nil {
			return PackageResult{}, err
		}
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return PackageResult{}, err
	}
	raw = append(raw, '\n')
	if err := os.WriteFile(filepath.Join(temp, ManifestName), raw, 0644); err != nil {
		return PackageResult{}, err
	}
	loaded, err := LoadManifest(temp)
	if err != nil {
		return PackageResult{}, err
	}
	digest, err := ContentDigest(temp)
	if err != nil {
		return PackageResult{}, err
	}
	if err := os.MkdirAll(parent, 0755); err != nil {
		return PackageResult{}, err
	}
	if err := os.Rename(temp, absolute); err != nil {
		return PackageResult{}, err
	}
	complete = true
	return PackageResult{
		Dir: absolute, Digest: digest,
		Manifest: loaded,
	}, nil
}
