package publish

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/vilox-io/vilox/engine/internal/extensions"
	"github.com/vilox-io/vilox/engine/internal/resources"
)

var localResourceVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[a-zA-Z0-9.-]+)?$`)

func LocalPluginDirectoryInput(ctx context.Context, root string) (Input, error) {
	if !filepath.IsAbs(root) {
		return Input{}, errors.New("PUBLISH_LOCAL_PATH_INVALID")
	}
	info, err := os.Stat(root)
	if err != nil {
		return Input{}, fmt.Errorf("PUBLISH_LOCAL_PATH_INVALID: %w", err)
	}
	if !info.IsDir() {
		return Input{}, errors.New("PUBLISH_LOCAL_PATH_INVALID")
	}
	return pluginDirectoryInput(ctx, filepath.Clean(root), "")
}

func PluginDirectoryInput(ctx context.Context, entry extensions.CatalogEntry) (Input, error) {
	digest := entry.PluginDigest()
	if digest == "" {
		return Input{}, errors.New("CATALOG_PACKAGE_DIGEST_MISMATCH")
	}
	input, err := pluginDirectoryInput(ctx, entry.PackageRoot, digest)
	if err != nil {
		return Input{}, err
	}
	if input.EntryID != entry.EntryID {
		return Input{}, errors.New("PUBLISH_ENTRY_ID_MISMATCH")
	}
	return input, nil
}

func pluginDirectoryInput(ctx context.Context, root, digest string) (Input, error) {
	temp, err := os.MkdirTemp("", "vilox-publish-plugin-")
	if err != nil {
		return Input{}, err
	}
	defer os.RemoveAll(temp)
	snapshot := filepath.Join(temp, "source")
	manager := extensions.Manager{Root: temp}
	pkg, err := manager.PreparePlugin(ctx, root, snapshot, digest, nil)
	if err != nil {
		return Input{}, err
	}
	manifest, err := extensions.ReadManifest(pkg)
	if err != nil {
		return Input{}, err
	}
	files, err := directoryFiles(snapshot)
	if err != nil {
		return Input{}, err
	}
	return Input{Kind: KindPlugin, EntryID: manifest.ID, Files: files}, nil
}

// LocalResourceInput reads a first-publish resource from a local asset.json:
// either the file itself or a directory containing it. The validation is the
// resources package's own reference contract plus the catalog's version
// shape; the catalog's kind whitelist stays a scan-side admission concern of
// the extensions package, so no kind list is duplicated here.
func LocalResourceInput(root string) (Input, error) {
	if !filepath.IsAbs(root) {
		return Input{}, errors.New("PUBLISH_LOCAL_PATH_INVALID")
	}
	root = filepath.Clean(root)
	info, err := os.Stat(root)
	if err != nil {
		return Input{}, fmt.Errorf("PUBLISH_LOCAL_PATH_INVALID: %w", err)
	}
	file := root
	if info.IsDir() {
		file = filepath.Join(root, "asset.json")
		info, err = os.Stat(file)
		if err != nil {
			return Input{}, fmt.Errorf("PUBLISH_MANIFEST_INVALID: %w", err)
		}
	}
	if !info.Mode().IsRegular() || filepath.Base(file) != "asset.json" {
		return Input{}, errors.New("PUBLISH_LOCAL_PATH_INVALID")
	}
	body, err := os.ReadFile(file)
	if err != nil {
		return Input{}, fmt.Errorf("PUBLISH_MANIFEST_INVALID: %w", err)
	}
	reference, err := resources.DecodeReference(body)
	if err != nil {
		return Input{}, fmt.Errorf("PUBLISH_MANIFEST_INVALID: %w", err)
	}
	if !localResourceVersion.MatchString(reference.Version) {
		return Input{}, errors.New("PUBLISH_MANIFEST_INVALID: RESOURCE_VERSION_INVALID")
	}
	return Input{
		Kind:    KindResource,
		EntryID: reference.ID,
		Files:   []File{contentFile("asset.json", body)},
	}, nil
}
