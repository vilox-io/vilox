package extensions

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const CatalogHostVilox = "vilox"

// catalogResourceKinds is the closed set of asset kinds a vilox-assets entry
// may declare. It mirrors the resource group of the contract component-type
// enum so a typo fails at scan time instead of producing a component the
// frontend cannot render.
var catalogResourceKinds = map[string]bool{
	"protocol":                true,
	"code":                    true,
	"knowledge":               true,
	"protobuf-descriptor-set": true,
	"mock-rules":              true,
}

type viloxPluginCatalogManifest struct {
	ID          string      `json:"id"`
	Name        string      `json:"name"`
	Version     string      `json:"version"`
	Kind        string      `json:"kind"`
	Description string      `json:"description"`
	Commands    []Command   `json:"commands,omitempty"`
	Actions     []Action    `json:"actions,omitempty"`
	Operations  []Operation `json:"operations,omitempty"`
}

type viloxAssetCatalogManifest struct {
	ID          string          `json:"id"`
	Kind        string          `json:"kind"`
	Name        string          `json:"name"`
	Version     string          `json:"version"`
	Description string          `json:"description"`
	Content     json.RawMessage `json:"content"`
}

func ReadViloxSourceCatalog(root, sourceID, kind string) ([]CatalogEntry, bool, error) {
	switch {
	case sourceID == "vilox-plugins" && kind == "plugin":
		entries, err := readViloxPluginCatalog(root, sourceID)
		return entries, true, err
	case sourceID == "vilox-assets" && kind == "resource":
		entries, err := readViloxAssetCatalog(root, sourceID)
		return entries, true, err
	default:
		return nil, false, nil
	}
}

func readViloxPluginCatalog(root, sourceID string) ([]CatalogEntry, error) {
	items, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("VILOX_PLUGIN_DIRECTORY_NOT_FOUND")
		}
		return nil, fmt.Errorf("VILOX_PLUGIN_DIRECTORY_UNREADABLE: %w", err)
	}
	entries := []CatalogEntry{}
	seen := map[string]bool{}
	for _, item := range items {
		if !item.IsDir() || strings.HasPrefix(item.Name(), ".") {
			continue
		}
		entryID := item.Name()
		if !validCatalogEntryID(entryID) {
			continue
		}
		if seen[entryID] {
			return nil, fmt.Errorf("VILOX_PLUGIN_ID_INVALID: %s", entryID)
		}
		relativeDirectory := filepath.ToSlash(entryID)
		packageRoot, err := resolveCatalogPackage(root, relativeDirectory)
		if err != nil {
			return nil, err
		}
		manifest, err := readViloxPluginCatalogManifest(packageRoot)
		if err != nil {
			return nil, fmt.Errorf("VILOX_PLUGIN_MANIFEST_INVALID: %s: %w", entryID, err)
		}
		if manifest.ID != entryID {
			return nil, fmt.Errorf("VILOX_PLUGIN_ID_MISMATCH: %s: %s", entryID, manifest.ID)
		}
		if !version.MatchString(manifest.Version) {
			return nil, fmt.Errorf("VILOX_PLUGIN_VERSION_INVALID: %s: %s", entryID, manifest.Version)
		}
		digest, err := catalogDirectoryDigest(packageRoot)
		if err != nil {
			return nil, fmt.Errorf("VILOX_PLUGIN_DIGEST_FAILED: %s: %w", entryID, err)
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
		finalizeCatalogEntry(&entry)
		seen[entryID] = true
		entries = append(entries, entry)
	}
	sortCatalogEntries(entries)
	return entries, nil
}

func readViloxPluginCatalogManifest(packageRoot string) (viloxPluginCatalogManifest, error) {
	body, err := os.ReadFile(filepath.Join(packageRoot, "plugin.json"))
	if err != nil {
		return viloxPluginCatalogManifest{}, err
	}
	var manifest viloxPluginCatalogManifest
	decoder := json.NewDecoder(bytes.NewReader(body))
	if err := decoder.Decode(&manifest); err != nil {
		return viloxPluginCatalogManifest{}, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return viloxPluginCatalogManifest{}, errors.New("trailing data")
	}
	if !validCatalogEntryID(manifest.ID) || strings.TrimSpace(manifest.Name) == "" || manifest.Kind == "" {
		return viloxPluginCatalogManifest{}, errors.New("incomplete manifest")
	}
	return manifest, nil
}

func catalogManifestComponents(manifest viloxPluginCatalogManifest) []CatalogComponent {
	components := []CatalogComponent{}
	if len(manifest.Operations) > 0 {
		for _, operation := range manifest.Operations {
			components = append(components, CatalogComponent{
				Kind: "operation",
				Name: operation.Name,
				Path: operation.ID,
			})
		}
		return components
	}
	if len(manifest.Actions) > 0 {
		for _, action := range manifest.Actions {
			components = append(components, CatalogComponent{
				Kind: "command",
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

func readViloxAssetCatalog(root, sourceID string) ([]CatalogEntry, error) {
	items, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("VILOX_ASSET_DIRECTORY_UNREADABLE: %w", err)
	}
	entries := []CatalogEntry{}
	seen := map[string]bool{}
	for _, item := range items {
		if !item.IsDir() || strings.HasPrefix(item.Name(), ".") {
			continue
		}
		relativePath := filepath.ToSlash(filepath.Join(item.Name(), "asset.json"))
		body, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(relativePath)))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("VILOX_ASSET_UNREADABLE: %s: %w", relativePath, err)
		}
		var manifest viloxAssetCatalogManifest
		decoder := json.NewDecoder(bytes.NewReader(body))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&manifest); err != nil {
			return nil, fmt.Errorf("VILOX_ASSET_INVALID: %s: %w", relativePath, err)
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			return nil, fmt.Errorf("VILOX_ASSET_INVALID: %s: trailing data", relativePath)
		}
		if !validCatalogEntryID(manifest.ID) || manifest.ID != item.Name() || seen[manifest.ID] {
			return nil, fmt.Errorf("VILOX_ASSET_ID_INVALID: %s: %s", relativePath, manifest.ID)
		}
		if strings.TrimSpace(manifest.Name) == "" || manifest.Kind == "" || len(manifest.Content) == 0 || bytes.Equal(manifest.Content, []byte("null")) {
			return nil, fmt.Errorf("VILOX_ASSET_INCOMPLETE: %s", relativePath)
		}
		if !catalogResourceKinds[manifest.Kind] {
			return nil, fmt.Errorf("VILOX_ASSET_KIND_INVALID: %s: %s", relativePath, manifest.Kind)
		}
		if !version.MatchString(manifest.Version) {
			return nil, fmt.Errorf("VILOX_ASSET_VERSION_INVALID: %s: %s", relativePath, manifest.Version)
		}
		digest := sha256.Sum256(body)
		seen[manifest.ID] = true
		entries = append(entries, CatalogEntry{
			CatalogEntryRef: CatalogEntryRef{
				SourceID: sourceID,
				Kind:     "resource",
				EntryID:  manifest.ID,
			},
			Revision:    "sha256:" + hex.EncodeToString(digest[:]),
			Name:        manifest.Name,
			Description: manifest.Description,
			Category:    manifest.Kind,
			Version:     manifest.Version,
			Components: []CatalogComponent{{
				Kind: manifest.Kind,
				Name: manifest.Name,
				Path: relativePath,
			}},
		})
	}
	sortCatalogEntries(entries)
	return entries, nil
}

func (catalog Catalog) CheckVersioned(baseline CatalogBaseline, installedVersion string) CatalogCheckResult {
	if baseline.Kind != "resource" {
		return catalog.Check(baseline)
	}
	var current *CatalogEntry
	for i := range catalog.Entries {
		if catalog.Entries[i].SourceID == baseline.SourceID &&
			catalog.Entries[i].Kind == baseline.Kind &&
			catalog.Entries[i].EntryID == baseline.EntryID {
			current = &catalog.Entries[i]
			break
		}
	}
	if current == nil {
		return catalog.Check(baseline)
	}
	checkBaseline := baseline
	checkBaseline.Revision = current.Revision
	result := catalog.Check(checkBaseline)
	if result.Status != CatalogCheckCurrent {
		return result
	}
	result.Baseline = baseline.Revision
	if installedVersion == "" {
		result.Status = CatalogCheckUnreadable
		result.Reason = "installed resource baseline is missing version"
		return result
	}
	if current.Version == "" {
		result.Status = CatalogCheckUnreadable
		result.Reason = "resource catalog entry is missing version"
		return result
	}
	if current.Version != installedVersion {
		result.Status = CatalogCheckUpdate
		result.Reason = fmt.Sprintf("resource version changed from %s to %s", installedVersion, current.Version)
		return result
	}
	result.Status = CatalogCheckCurrent
	result.Reason = "resource version matches the installed baseline"
	return result
}
