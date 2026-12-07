package resources

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"
)

type RemoteCatalog struct {
	SourceID   string
	Repository string
	Ref        string
	CacheRoot  string
	cache      *gitCache
}

func NewRemoteCatalog(sourceID, repository, ref, cacheRoot string) (*RemoteCatalog, error) {
	catalog := &RemoteCatalog{
		SourceID:   strings.TrimSpace(sourceID),
		Repository: strings.TrimSpace(repository),
		Ref:        strings.TrimSpace(ref),
		CacheRoot:  strings.TrimSpace(cacheRoot),
		cache:      &gitCache{root: strings.TrimSpace(cacheRoot)},
	}
	if !resourceIDPattern.MatchString(catalog.SourceID) {
		return nil, errors.New("RESOURCE_CATALOG_SOURCE_INVALID")
	}
	if !validGitArgument(catalog.Repository) {
		return nil, errors.New("RESOURCE_CATALOG_REPOSITORY_INVALID")
	}
	if catalog.Ref != "" && (strings.HasPrefix(catalog.Ref, "-") || strings.ContainsAny(catalog.Ref, " \t\x00\r\n")) {
		return nil, errors.New("RESOURCE_CATALOG_REF_INVALID")
	}
	if catalog.CacheRoot == "" {
		return nil, errors.New("RESOURCE_CATALOG_CACHE_REQUIRED")
	}
	return catalog, nil
}

func (catalog *RemoteCatalog) Read(ctx context.Context) (Catalog, error) {
	if catalog == nil || catalog.cache == nil {
		return Catalog{}, errors.New("RESOURCE_CATALOG_NOT_CONFIGURED")
	}
	key := "catalog-" + catalog.SourceID
	var revision string
	var err error
	if catalog.Ref == "" {
		revision, err = catalog.cache.resolveTrack(ctx, key, catalog.Repository, "")
	} else {
		revision, err = catalog.cache.resolveBranch(ctx, key, catalog.Repository, catalog.Ref, "")
	}
	if err != nil {
		return Catalog{}, err
	}
	files, err := catalog.cache.files(ctx, key, catalog.Repository, revision, "")
	if err != nil {
		return Catalog{}, err
	}
	entries := []Reference{}
	seen := map[string]bool{}
	for _, name := range files {
		assetEntry := path.Base(name) == "asset.json" && path.Dir(path.Dir(name)) == "."
		referenceEntry := path.Ext(name) == ".json" && path.Dir(name) == "resources"
		if !assetEntry && !referenceEntry {
			continue
		}
		raw, err := catalog.cache.read(ctx, key, catalog.Repository, revision, name)
		if err != nil {
			return Catalog{}, err
		}
		reference, err := decodeReference([]byte(raw))
		if err != nil {
			return Catalog{}, fmt.Errorf("RESOURCE_CATALOG_ENTRY_INVALID: %s: %w", name, err)
		}
		if assetEntry && reference.ID != path.Base(path.Dir(name)) {
			return Catalog{}, fmt.Errorf("RESOURCE_CATALOG_ENTRY_INVALID: %s: id does not match directory", name)
		}
		digest := sha256.Sum256([]byte(raw))
		reference.Revision = "sha256:" + hex.EncodeToString(digest[:])
		if seen[reference.ID] {
			return Catalog{}, fmt.Errorf("RESOURCE_CATALOG_ENTRY_DUPLICATE: %s", reference.ID)
		}
		seen[reference.ID] = true
		entries = append(entries, reference)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].ID < entries[j].ID })
	return Catalog{SourceID: catalog.SourceID, Revision: revision, Entries: entries}, nil
}

func decodeReference(body []byte) (Reference, error) {
	var reference Reference
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&reference); err != nil {
		return Reference{}, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return Reference{}, errors.New("RESOURCE_REFERENCE_TRAILING_DATA")
	}
	if err := reference.Validate(); err != nil {
		return Reference{}, err
	}
	if reference.hasInlineContent() {
		reference.DefaultVersionPolicy = VersionFixed
	}
	return reference, nil
}
