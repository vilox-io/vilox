package extensions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/vilox-io/vilox/engine/internal/casepkg"
	"github.com/vilox-io/vilox/engine/internal/resources"
)

const CatalogHostVilox = "vilox"

var catalogResourceKinds = map[string]bool{
	"protocol":                true,
	"code":                    true,
	"knowledge":               true,
	"protobuf-descriptor-set": true,
	"mock-rules":              true,
	"dataset":                 true,
}

type catalogScan struct {
	Entries  []CatalogEntry
	Problems []CatalogSourceProblem
}

func (scan *catalogScan) reject(entryID, path string, err error) {
	scan.Problems = append(scan.Problems, CatalogSourceProblem{
		EntryID: entryID,
		Path:    filepath.ToSlash(path),
		Problem: err.Error(),
	})
}

func CatalogManifestPath(kind, directory, id string) string {
	switch kind {
	case "plugin":
		return path.Join(directory, id, "plugin.json")
	case "case":
		return path.Join(directory, id, casepkg.ManifestName)
	case "resource":
		return path.Join(directory, id, "asset.json")
	default:
		return ""
	}
}

func readViloxPluginCatalog(ctx context.Context, root, sourceID string) (catalogScan, error) {
	items, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return catalogScan{}, errors.New("VILOX_PLUGIN_DIRECTORY_NOT_FOUND")
		}
		return catalogScan{}, fmt.Errorf("VILOX_PLUGIN_DIRECTORY_UNREADABLE: %w", err)
	}
	scan := catalogScan{}
	for _, item := range items {
		if !item.IsDir() || strings.HasPrefix(item.Name(), ".") {
			continue
		}
		entryID := item.Name()
		if !validCatalogEntryID(entryID) {
			scan.reject(entryID, entryID, fmt.Errorf("VILOX_PLUGIN_ENTRY_ID_INVALID: %s", entryID))
			continue
		}
		relativeDirectory := filepath.ToSlash(entryID)
		packageRoot, err := resolveCatalogPackage(root, relativeDirectory)
		if err != nil {
			scan.reject(entryID, relativeDirectory, err)
			continue
		}
		manifest, err := ReadSourceManifest(packageRoot)
		if errors.Is(err, os.ErrNotExist) {
			scan.reject(entryID, path.Join(relativeDirectory, "plugin.json"), errors.New("VILOX_PLUGIN_MANIFEST_NOT_FOUND"))
			continue
		}
		if err != nil {
			scan.reject(entryID, path.Join(relativeDirectory, "plugin.json"), fmt.Errorf("VILOX_PLUGIN_MANIFEST_INVALID: %s: %w", entryID, err))
			continue
		}
		if manifest.ID != entryID {
			scan.reject(entryID, path.Join(relativeDirectory, "plugin.json"), fmt.Errorf("VILOX_PLUGIN_ID_MISMATCH: %s: %s", entryID, manifest.ID))
			continue
		}
		if !version.MatchString(manifest.Version) {
			scan.reject(entryID, path.Join(relativeDirectory, "plugin.json"), fmt.Errorf("VILOX_PLUGIN_VERSION_INVALID: %s: %s", entryID, manifest.Version))
			continue
		}
		digest, err := catalogTrackedDirectoryDigest(ctx, packageRoot)
		if err != nil {
			scan.reject(entryID, relativeDirectory, fmt.Errorf("VILOX_PLUGIN_DIGEST_FAILED: %s: %w", entryID, err))
			continue
		}
		entry := CatalogEntry{
			CatalogEntryRef: CatalogEntryRef{
				SourceID: sourceID,
				Kind:     "plugin",
				EntryID:  entryID,
			},
			Name:        manifest.Name,
			Description: manifest.Description,
			Category:    manifest.Kind,
			Version:     manifest.Version,
			Variants: []CatalogVariant{{
				Host:      CatalogHostVilox,
				Manifest:  filepath.ToSlash(filepath.Join(relativeDirectory, "plugin.json")),
				Directory: relativeDirectory,
				Digest:    digest,
			}},
			Components: catalogManifestComponents(manifest),
		}
		if manifest.Requires != nil || len(manifest.Settings) > 0 {
			entry.Metadata = map[string]any{"requires": manifest.Requires, "settings": manifest.Settings}
		}
		finalizeCatalogEntry(&entry)
		scan.Entries = append(scan.Entries, entry)
	}
	sortCatalogEntries(scan.Entries)
	return scan, nil
}

func catalogManifestComponents(manifest Manifest) []CatalogComponent {
	components := []CatalogComponent{}
	if len(manifest.Actions) > 0 {
		for _, action := range manifest.Actions {
			components = append(components, CatalogComponent{
				Kind: "action",
				Name: action.Name,
				Path: action.ID,
			})
		}
		return components
	}
	for _, command := range manifest.Commands {
		components = append(components, CatalogComponent{
			Kind: "command",
			Name: command.Name,
			Path: command.Name,
		})
	}
	return components
}

func readCaseCatalog(root, sourceID string) (catalogScan, error) {
	caseDirs, err := os.ReadDir(root)
	if err != nil {
		return catalogScan{}, fmt.Errorf("CATALOG_SOURCE_CASE_DIRECTORY_UNREADABLE: %w", err)
	}
	scan := catalogScan{}
	for _, item := range caseDirs {
		if !item.IsDir() || strings.HasPrefix(item.Name(), ".") {
			continue
		}
		entryID := item.Name()
		if !validCatalogEntryID(entryID) {
			scan.reject(entryID, entryID, fmt.Errorf("CATALOG_SOURCE_CASE_ID_INVALID: %s", entryID))
			continue
		}
		relativeDirectory := filepath.ToSlash(entryID)
		packageRoot, err := resolveCatalogPackage(root, relativeDirectory)
		if err != nil {
			scan.reject(entryID, relativeDirectory, err)
			continue
		}
		manifest, err := casepkg.LoadManifest(packageRoot)
		if errors.Is(err, os.ErrNotExist) {
			scan.reject(entryID, path.Join(relativeDirectory, casepkg.ManifestName), errors.New("CATALOG_SOURCE_CASE_MANIFEST_NOT_FOUND"))
			continue
		}
		if err != nil {
			scan.reject(entryID, path.Join(relativeDirectory, casepkg.ManifestName), fmt.Errorf("CATALOG_SOURCE_CASE_INVALID: %s: %w", relativeDirectory, err))
			continue
		}
		if manifest.ID != entryID {
			scan.reject(entryID, path.Join(relativeDirectory, casepkg.ManifestName), fmt.Errorf("CATALOG_SOURCE_CASE_ID_MISMATCH: %s: %s", relativeDirectory, manifest.ID))
			continue
		}
		digest, err := casepkg.ContentDigest(packageRoot)
		if err != nil {
			scan.reject(entryID, relativeDirectory, fmt.Errorf("CATALOG_SOURCE_CASE_DIGEST_FAILED: %s: %w", relativeDirectory, err))
			continue
		}
		components := []CatalogComponent{{
			Kind: casepkg.KindCase,
			Name: casepkg.ManifestName,
			Path: relativeDirectory + "/" + casepkg.ManifestName,
		}}
		for _, file := range manifest.Files {
			components = append(components, CatalogComponent{
				Kind: file.Kind,
				Name: filepath.Base(file.Path),
				Path: relativeDirectory + "/" + file.Path,
			})
		}
		name := manifest.ID
		if manifest.App.Name != "" {
			name = manifest.App.Name + " · " + manifest.ID
		}
		scan.Entries = append(scan.Entries, CatalogEntry{
			CatalogEntryRef: CatalogEntryRef{
				SourceID: sourceID,
				Kind:     "case",
				EntryID:  manifest.ID,
			},
			Revision:     digest,
			Name:         name,
			CaseAppID:    manifest.App.ID,
			Description:  "Vilox case for " + manifest.App.ID,
			Category:     "case",
			Components:   components,
			Requirements: append([]casepkg.Dependency(nil), manifest.Dependencies...),
			Metadata: map[string]any{
				"apps":      []string{manifest.App.ID},
				"platforms": manifest.App.Platforms,
			},
		})
	}
	sortCatalogEntries(scan.Entries)
	return scan, nil
}

// Keep embedded credentials and signed URL parameters out of catalog responses.
func displayRepository(remote string) string {
	if !strings.Contains(remote, "://") {
		return remote
	}
	u, err := url.Parse(remote)
	if err != nil {
		return ""
	}
	u.User, u.RawQuery, u.Fragment = nil, "", ""
	return u.String()
}

func readViloxAssetCatalog(root, sourceID string) (catalogScan, error) {
	items, err := os.ReadDir(root)
	if err != nil {
		return catalogScan{}, fmt.Errorf("VILOX_ASSET_DIRECTORY_UNREADABLE: %w", err)
	}
	scan := catalogScan{}
	seen := map[string]bool{}
	assetRoot, err := os.OpenRoot(root)
	if err != nil {
		return catalogScan{}, err
	}
	defer assetRoot.Close()
	for _, item := range items {
		if !item.IsDir() || strings.HasPrefix(item.Name(), ".") {
			continue
		}
		relativePath := filepath.ToSlash(filepath.Join(item.Name(), "asset.json"))
		body, err := assetRoot.ReadFile(filepath.FromSlash(relativePath))
		if errors.Is(err, os.ErrNotExist) {
			scan.reject(item.Name(), relativePath, errors.New("VILOX_ASSET_MANIFEST_NOT_FOUND"))
			continue
		}
		if err != nil {
			scan.reject(item.Name(), relativePath, fmt.Errorf("VILOX_ASSET_UNREADABLE: %s: %w", relativePath, err))
			continue
		}
		reference, err := resources.DecodeReference(body)
		if err != nil {
			scan.reject(item.Name(), relativePath, fmt.Errorf("VILOX_ASSET_INVALID: %s: %w", relativePath, err))
			continue
		}
		if strings.TrimSpace(string(reference.Content)) == "null" {
			scan.reject(item.Name(), relativePath, fmt.Errorf("VILOX_ASSET_INCOMPLETE: %s", relativePath))
			continue
		}
		if !validCatalogEntryID(reference.ID) || reference.ID != item.Name() || seen[reference.ID] {
			scan.reject(item.Name(), relativePath, fmt.Errorf("VILOX_ASSET_ID_INVALID: %s: %s", relativePath, reference.ID))
			continue
		}
		if !catalogResourceKinds[reference.Kind] {
			scan.reject(item.Name(), relativePath, fmt.Errorf("VILOX_ASSET_KIND_INVALID: %s: %s", relativePath, reference.Kind))
			continue
		}
		if !version.MatchString(reference.Version) {
			scan.reject(item.Name(), relativePath, fmt.Errorf("VILOX_ASSET_VERSION_INVALID: %s: %s", relativePath, reference.Version))
			continue
		}
		digest := sha256.Sum256(body)
		seen[reference.ID] = true
		scan.Entries = append(scan.Entries, CatalogEntry{
			CatalogEntryRef: CatalogEntryRef{
				SourceID: sourceID,
				Kind:     "resource",
				EntryID:  reference.ID,
			},
			Revision:    "sha256:" + hex.EncodeToString(digest[:]),
			Name:        reference.Name,
			Description: reference.Description,
			Category:    reference.Kind,
			Version:     reference.Version,
			Asset:       body,
			Metadata: map[string]any{
				"inline":               len(reference.Content) > 0,
				"defaultVersionPolicy": reference.DefaultVersionPolicy,
				"repository":           displayRepository(reference.Repository),
				"directory":            reference.Directory,
				"branch":               reference.Branch,
			},
			Components: []CatalogComponent{{
				Kind: reference.Kind,
				Name: reference.Name,
				Path: relativePath,
			}},
		})
	}
	sortCatalogEntries(scan.Entries)
	return scan, nil
}
