package api

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/resources"
)

// catalogSourceSpec is one configured catalog source. Presets ship the two
// upstream skill marketplaces plus the team case and resource repositories;
// deployments may override with VILOX_CATALOG_SOURCES as a comma-separated
// list of id=host/path:ref triples.
type catalogSourceSpec struct {
	ID         string
	Name       string
	Kind       string
	Repository string
	Ref        string
	Publishes  []string
}

func presetCatalogSources() []catalogSourceSpec {
	if raw := strings.TrimSpace(os.Getenv("VILOX_CATALOG_SOURCES")); raw != "" {
		var specs []catalogSourceSpec
		for _, part := range strings.Split(raw, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			id, rest, ok := strings.Cut(part, "=")
			if !ok {
				continue
			}
			repo, ref, _ := strings.Cut(rest, ":")
			specs = append(specs, catalogSourceSpec{
				ID:         strings.TrimSpace(id),
				Name:       strings.TrimSpace(id),
				Kind:       "plugin",
				Repository: "https://" + strings.TrimSpace(repo),
				Ref:        strings.TrimSpace(ref),
			})
		}
		return specs
	}
	return []catalogSourceSpec{
		{ID: "personal-skills", Name: "Personal Skills", Kind: "plugin", Repository: "https://git.bilibili.co/ai-marketplace/personal.git", Ref: "main"},
		{ID: "business-ad-skills", Name: "Business Ad Skills", Kind: "plugin", Repository: "https://git.bilibili.co/business-marketplace/business-ad.git", Ref: "main"},
		{ID: "vilox-cases", Name: "Vilox Cases", Kind: "case", Repository: "https://git.bilibili.co/cm-mobile/vilox-cases.git", Ref: "main", Publishes: []string{"case"}},
		{ID: "vilox-plugins", Name: "Vilox Plugins", Kind: "plugin", Repository: "https://git.bilibili.co/cm-mobile/vilox-plugins.git", Ref: "main", Publishes: []string{"plugin"}},
		{ID: "vilox-assets", Name: "Vilox Assets", Kind: "resource", Repository: "https://git.bilibili.co/cm-mobile/vilox-assets.git", Ref: "main", Publishes: []string{"resource"}},
	}
}

func NewPresetResourceCatalog(stateRoot string) (*resources.RemoteCatalog, error) {
	for _, spec := range presetCatalogSources() {
		if spec.Kind != "resource" {
			continue
		}
		ref := spec.Ref
		if ref == "" {
			ref = "main"
		}
		return resources.NewRemoteCatalog(spec.ID, spec.Repository, ref, filepath.Join(stateRoot, "resource-cache"))
	}
	return nil, nil
}

func (s *Server) catalogCacheRoot() string {
	return filepath.Join(s.Store.Root, "catalog-cache")
}

func (s *Server) buildCatalog(ctx context.Context) (extensions.Catalog, error) {
	var sources []*extensions.GitLabSource
	for _, spec := range presetCatalogSources() {
		ref := spec.Ref
		if ref == "" {
			ref = "main"
		}
		source, err := extensions.NewGitLabSource(spec.ID, spec.Name, spec.Kind, spec.Repository, ref, s.catalogCacheRoot())
		if err != nil {
			continue
		}
		sources = append(sources, source)
	}
	return extensions.BuildCatalog(ctx, sources)
}

// catalog loads the unified catalog, building it on first use. The build
// result (success or error) is cached for the process so one unreachable
// source does not retry on every call; catalog.check forces a refresh.
func (s *Server) catalog(ctx context.Context) (extensions.Catalog, error) {
	s.catalogMu.Lock()
	defer s.catalogMu.Unlock()
	if s.catalogBuilt {
		return s.catalogCache, s.catalogErr
	}
	catalog, err := s.buildCatalog(ctx)
	s.catalogCache = catalog
	s.catalogErr = err
	s.catalogBuilt = true
	return catalog, err
}

// refreshCatalog discards the cached catalog so the next read rebuilds it.
func (s *Server) refreshCatalog() {
	s.catalogMu.Lock()
	defer s.catalogMu.Unlock()
	s.catalogBuilt = false
	s.catalogCache = extensions.Catalog{}
	s.catalogErr = nil
}

func variantsToContract(variants []extensions.CatalogVariant) []map[string]any {
	out := []map[string]any{}
	for _, v := range variants {
		m := map[string]any{"host": v.Host, "path": v.Directory}
		if v.Digest != "" {
			m["digest"] = v.Digest
		}
		if v.Manifest != "" {
			m["manifest"] = v.Manifest
		}
		out = append(out, m)
	}
	return out
}

func componentsToContract(components []extensions.CatalogComponent) []map[string]any {
	out := []map[string]any{}
	for _, c := range components {
		out = append(out, map[string]any{"type": c.Kind, "name": c.Name, "path": c.Path})
	}
	return out
}

func entryToDetail(entry extensions.CatalogEntry) contracts.CatalogEntryDetail {
	return contracts.CatalogEntryDetail{
		SourceID:     entry.SourceID,
		Kind:         entry.Kind,
		EntryID:      entry.EntryID,
		Revision:     entry.Revision,
		DisplayName:  entry.Name,
		Version:      entry.Version,
		Description:  entry.Description,
		Variants:     variantsToContract(entry.Variants),
		Components:   componentsToContract(entry.Components),
		Dependencies: []map[string]any{},
		Requires:     []map[string]any{},
	}
}

// catalogList answers catalog.list: entries across sources filtered by
// sourceId/kind and matched against the search text.
func (s *Server) catalogList(ctx context.Context, r contracts.APIRequest) (any, error) {
	catalog, err := s.catalog(ctx)
	if err != nil {
		return nil, err
	}
	x := r.Params
	sourceID := str(x, "sourceId")
	kind := str(x, "kind")
	search := strings.ToLower(str(x, "search"))
	out := []contracts.CatalogEntryDetail{}
	for _, entry := range catalog.Entries {
		if sourceID != "" && entry.SourceID != sourceID {
			continue
		}
		if kind != "" && entry.Kind != kind {
			continue
		}
		if search != "" {
			haystack := strings.ToLower(entry.Name + " " + entry.EntryID + " " + entry.Description)
			matched := strings.Contains(haystack, search)
			if !matched {
				for _, component := range entry.Components {
					if strings.Contains(strings.ToLower(component.Name), search) {
						matched = true
						break
					}
				}
			}
			if !matched {
				continue
			}
		}
		out = append(out, entryToDetail(entry))
	}
	return out, nil
}

// catalogSources answers catalog.sources: every configured source with its
// reachability state and the entry kinds it accepts as publish targets. The
// publish capability comes from the static preset (upstream marketplaces are
// read-only; vilox-owned repositories accept writes).
func (s *Server) catalogSources(ctx context.Context, r contracts.APIRequest) (any, error) {
	catalog, err := s.catalog(ctx)
	if err != nil {
		return nil, err
	}
	publishes := map[string][]string{}
	for _, spec := range presetCatalogSources() {
		publishes[spec.ID] = spec.Publishes
	}
	out := []contracts.CatalogSourceInfo{}
	for _, source := range catalog.Sources {
		out = append(out, contracts.CatalogSourceInfo{
			SourceID:   source.ID,
			Kind:       source.Kind,
			Name:       source.Name,
			Repository: source.Repository,
			Ref:        source.Ref,
			Revision:   source.Revision,
			Error:      source.Error,
			Publishes:  publishes[source.ID],
		})
	}
	return out, nil
}

// catalogGet answers catalog.get: one exact entry by identity.
func (s *Server) catalogGet(ctx context.Context, r contracts.APIRequest) (any, error) {
	catalog, err := s.catalog(ctx)
	if err != nil {
		return nil, err
	}
	x := r.Params
	sourceID := str(x, "sourceId")
	kind := str(x, "kind")
	entryID := str(x, "entryId")
	for _, entry := range catalog.Entries {
		if entry.SourceID == sourceID && entry.Kind == kind && entry.EntryID == entryID {
			return entryToDetail(entry), nil
		}
	}
	return nil, errors.New("CATALOG_ENTRY_NOT_FOUND")
}

// catalogCheck answers catalog.check: compare installed baselines in the
// workspace selection against current catalog content. Always refreshes the
// catalog so a check reflects the latest upstream state.
func (s *Server) catalogCheck(ctx context.Context, r contracts.APIRequest) (any, error) {
	s.refreshCatalog()
	catalog, err := s.catalog(ctx)
	if err != nil {
		return nil, err
	}
	x := r.Params
	sourceID := str(x, "sourceId")
	kind := str(x, "kind")
	entryID := str(x, "entryId")

	var baselines []extensions.CatalogBaseline
	installedVersions := map[string]string{}
	if r.WorkspaceID != "" {
		m := extensions.Manager{Root: s.Store.Root, WorkspaceStore: s.Store}
		selection, selErr := m.WorkspaceSelection(ctx, r.WorkspaceID)
		if selErr == nil {
			for _, entry := range selection.Entries {
				baselines = append(baselines, extensions.CatalogBaseline{
					SourceID: entry.Entry.SourceID,
					Kind:     entry.Entry.Kind,
					EntryID:  entry.Entry.EntryID,
					Revision: entry.InstallBaseline,
				})
				installedVersions[entry.Entry.SourceID+"/"+entry.Entry.Kind+"/"+entry.Entry.EntryID] = entry.Entry.Version
			}
		}
	}
	if len(baselines) == 0 {
		for _, entry := range catalog.Entries {
			baselines = append(baselines, extensions.CatalogBaseline{
				SourceID: entry.SourceID,
				Kind:     entry.Kind,
				EntryID:  entry.EntryID,
				Revision: entry.Revision,
			})
			installedVersions[entry.SourceID+"/"+entry.Kind+"/"+entry.EntryID] = entry.Version
		}
	}

	out := []map[string]any{}
	for _, baseline := range baselines {
		if sourceID != "" && baseline.SourceID != sourceID {
			continue
		}
		if kind != "" && baseline.Kind != kind {
			continue
		}
		if entryID != "" && baseline.EntryID != entryID {
			continue
		}
		result := catalog.CheckVersioned(baseline, installedVersions[baseline.SourceID+"/"+baseline.Kind+"/"+baseline.EntryID])
		out = append(out, map[string]any{
			"entry": contracts.CatalogEntryRef{
				SourceID: result.SourceID,
				Kind:     result.Kind,
				EntryID:  result.EntryID,
				Revision: baseline.Revision,
			},
			"status": result.Status,
			"reason": result.Reason,
		})
	}
	return out, nil
}
