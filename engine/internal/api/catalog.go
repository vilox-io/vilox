package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/extensions"
	"github.com/vilox-io/vilox/engine/internal/resources"
)

type catalogSourceConfig struct {
	Sources      []extensions.GitSource `json:"sources"`
	CaseSourceID string                 `json:"caseSourceId,omitempty"`
}

type CatalogSources struct {
	stateRoot  string
	operations sync.Mutex
	mu         sync.RWMutex
	config     catalogSourceConfig
	batches    map[string]extensions.CatalogBatch
}

func catalogCacheRoot(stateRoot string) string {
	return filepath.Join(stateRoot, "catalog-cache")
}

// configureSources validates every configured source and rejects duplicate
// ids. It mutates the copies it is given so each source carries its cache
// root; callers pass a fresh slice rather than shared state.
func configureSources(stateRoot string, list []extensions.GitSource) error {
	seen := map[string]bool{}
	for index := range list {
		source := &list[index]
		if err := source.Configure(catalogCacheRoot(stateRoot)); err != nil {
			return fmt.Errorf("CATALOG_CONFIG_INVALID: source %q: %w", source.ID, err)
		}
		if seen[source.ID] {
			return fmt.Errorf("CATALOG_SOURCE_DUPLICATE: %s", source.ID)
		}
		seen[source.ID] = true
	}
	return nil
}

func NewCatalogSources(stateRoot string) (*CatalogSources, error) {
	sources := &CatalogSources{stateRoot: stateRoot}
	file, err := os.Open(filepath.Join(stateRoot, "catalog-sources.json"))
	if errors.Is(err, os.ErrNotExist) {
		return sources, nil
	}
	if err != nil {
		return nil, fmt.Errorf("CATALOG_CONFIG_UNREADABLE: %w", err)
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&sources.config); err != nil {
		return nil, fmt.Errorf("CATALOG_CONFIG_INVALID: %w", err)
	}
	if decoder.Decode(new(any)) != io.EOF {
		return nil, errors.New("CATALOG_CONFIG_TRAILING_DATA")
	}
	if err := configureSources(stateRoot, sources.config.Sources); err != nil {
		return nil, err
	}
	if id := sources.config.CaseSourceID; id != "" && !validCaseSourceBinding(sources.config.Sources, id) {
		return nil, errors.New("CATALOG_WORKSPACE_CASE_SOURCE_INVALID")
	}
	return sources, nil
}

func (sources *CatalogSources) source(id string) (extensions.GitSource, bool) {
	sources.mu.RLock()
	defer sources.mu.RUnlock()
	for _, source := range sources.config.Sources {
		if source.ID == id {
			return source, true
		}
	}
	return extensions.GitSource{}, false
}

func (sources *CatalogSources) supportsKind(id, kind string) bool {
	source, exists := sources.source(id)
	return exists && source.Supports(kind)
}

func (sources *CatalogSources) caseSource() string {
	sources.mu.RLock()
	defer sources.mu.RUnlock()
	return sources.config.CaseSourceID
}

// Each source owns a pinned snapshot. A scoped read or refresh must not
// fetch unrelated repositories, including after an Engine restart.
func (sources *CatalogSources) read(ctx context.Context, sourceID string, refresh bool) (extensions.Catalog, error) {
	sources.mu.Lock()
	defer sources.mu.Unlock()
	var pending []extensions.GitSource
	var batches []extensions.CatalogBatch
	for _, source := range sources.config.Sources {
		if sourceID != "" && source.ID != sourceID {
			continue
		}
		if batch, ok := sources.batches[source.ID]; ok && !refresh {
			batches = append(batches, batch)
		} else {
			pending = append(pending, source)
		}
	}
	if len(pending) > 0 {
		fresh := extensions.BuildCatalogBatches(ctx, pending)
		if err := ctx.Err(); err != nil {
			return extensions.Catalog{}, err
		}
		if sources.batches == nil {
			sources.batches = make(map[string]extensions.CatalogBatch)
		}
		for _, batch := range fresh {
			sources.batches[batch.Source.ID] = batch
		}
		batches = append(batches, fresh...)
	}
	return extensions.MergeCatalogBatches(batches)
}

// writeConfig atomically persists the catalog source configuration. The file
// is written to a temporary sibling and renamed so a crash never leaves a
// truncated configuration behind.
func writeCatalogSourceConfig(stateRoot string, config catalogSourceConfig) error {
	raw, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return fmt.Errorf("CATALOG_CONFIG_INVALID: %w", err)
	}
	raw = append(raw, '\n')
	if err := os.MkdirAll(stateRoot, 0700); err != nil {
		return fmt.Errorf("CATALOG_CONFIG_UNWRITABLE: %w", err)
	}
	temp, err := os.CreateTemp(stateRoot, ".catalog-sources-*.json")
	if err != nil {
		return fmt.Errorf("CATALOG_CONFIG_UNWRITABLE: %w", err)
	}
	tempName := temp.Name()
	defer os.Remove(tempName)
	if _, err := temp.Write(raw); err != nil {
		temp.Close()
		return fmt.Errorf("CATALOG_CONFIG_UNWRITABLE: %w", err)
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return fmt.Errorf("CATALOG_CONFIG_UNWRITABLE: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("CATALOG_CONFIG_UNWRITABLE: %w", err)
	}
	if err := os.Chmod(tempName, 0600); err != nil {
		return fmt.Errorf("CATALOG_CONFIG_UNWRITABLE: %w", err)
	}
	if err := os.Rename(tempName, filepath.Join(stateRoot, "catalog-sources.json")); err != nil {
		return fmt.Errorf("CATALOG_CONFIG_UNWRITABLE: %w", err)
	}
	return nil
}

// catalogSourceSpec is the operator-facing shape of one Git catalog source as
// accepted by catalog.source.add. It mirrors extensions.GitSource's persisted
// fields so the configuration round-trips losslessly.
type catalogSourceSpec struct {
	ID         string `json:"sourceId"`
	Name       string `json:"name,omitempty"`
	Kind       string `json:"kind"`
	Repository string `json:"repository"`
	Ref        string `json:"ref"`
	Directory  string `json:"directory,omitempty"`
	Publish    string `json:"publish,omitempty"`
}

// catalogSourceIDFromRepository derives the default source id from the last
// path segment of a repository URL or local path.
func catalogSourceIDFromRepository(repository string) (string, bool) {
	if repository == "" || strings.TrimSpace(repository) != repository {
		return "", false
	}
	raw := strings.TrimRight(repository, `/\`)
	if raw == "" {
		return "", false
	}
	if scheme := strings.Index(raw, "://"); scheme >= 0 {
		rest := raw[scheme+3:]
		slash := strings.IndexByte(rest, '/')
		if slash < 0 {
			return "", false
		}
		raw = strings.Trim(rest[slash+1:], `/\`)
	} else if colon := strings.LastIndex(raw, ":"); colon >= 0 && !strings.ContainsAny(raw[:colon], `/\`) {
		raw = raw[colon+1:]
	}
	raw = strings.TrimRight(raw, `/\`)
	if slash := strings.LastIndexAny(raw, `/\`); slash >= 0 {
		raw = raw[slash+1:]
	}
	raw = strings.TrimSuffix(strings.ToLower(raw), ".git")
	if raw == "" {
		return "", false
	}
	return sanitizeCatalogSourceID(raw)
}

func sanitizeCatalogSourceID(name string) (string, bool) {
	var out strings.Builder
	separator := byte(0)
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			if out.Len() > 0 && separator != 0 {
				out.WriteByte(separator)
			}
			separator = 0
			out.WriteRune(r)
			continue
		}
		if r == '.' && separator == 0 {
			separator = '.'
		} else {
			separator = '-'
		}
	}
	if out.Len() == 0 {
		return "", false
	}
	return out.String(), true
}

// Add persists an explicit replacement only if it preserves the configured
// default publishing capability. Removing the source clears that choice.
func (sources *CatalogSources) Add(spec catalogSourceSpec) error {
	_, err := sources.add(spec)
	return err
}

func configuredSource(stateRoot string, spec catalogSourceSpec) (extensions.GitSource, error) {
	kind := spec.Kind
	if kind == "" {
		kind = "repository"
	}
	ref := spec.Ref
	if ref == "" {
		ref = "main"
	}
	id := spec.ID
	if id == "" {
		validation := extensions.GitSource{
			ID:         "source",
			Kind:       kind,
			Repository: spec.Repository,
			Ref:        ref,
			Directory:  spec.Directory,
			Publish:    spec.Publish,
		}
		if err := validation.Configure(catalogCacheRoot(stateRoot)); err != nil {
			return extensions.GitSource{}, fmt.Errorf("CATALOG_CONFIG_INVALID: source %q: %w", spec.ID, err)
		}
		derived, ok := catalogSourceIDFromRepository(spec.Repository)
		if !ok {
			return extensions.GitSource{}, fmt.Errorf("CATALOG_CONFIG_INVALID: source %q: %w", spec.ID, errors.New("CATALOG_SOURCE_ID_INVALID"))
		}
		id = derived
	}
	next := extensions.GitSource{
		ID:         id,
		Name:       spec.Name,
		Kind:       kind,
		Repository: spec.Repository,
		Ref:        ref,
		Directory:  spec.Directory,
		Publish:    spec.Publish,
	}
	if err := next.Configure(catalogCacheRoot(stateRoot)); err != nil {
		return extensions.GitSource{}, fmt.Errorf("CATALOG_CONFIG_INVALID: source %q: %w", next.ID, err)
	}
	return next, nil
}

// proposedSource validates a private copy under the caller's read or write lock.
func (sources *CatalogSources) proposedSource(spec catalogSourceSpec) (catalogSourceConfig, extensions.GitSource, bool, error) {
	next, err := configuredSource(sources.stateRoot, spec)
	if err != nil {
		return catalogSourceConfig{}, extensions.GitSource{}, false, err
	}
	list := append([]extensions.GitSource(nil), sources.config.Sources...)
	existing := -1
	for index := range list {
		if list[index].ID == next.ID {
			existing = index
			break
		}
	}
	if existing >= 0 && spec.ID == "" {
		return catalogSourceConfig{}, extensions.GitSource{}, false, fmt.Errorf("CATALOG_SOURCE_DUPLICATE: %s", next.ID)
	}
	if next.ID == sources.config.CaseSourceID {
		if err := validateCaseTarget(next); err != nil {
			return catalogSourceConfig{}, extensions.GitSource{}, false, err
		}
	}
	for index := range list {
		if index == existing {
			continue
		}
		if list[index].Repository != next.Repository || list[index].Ref != next.Ref {
			continue
		}
		return catalogSourceConfig{}, extensions.GitSource{}, false, fmt.Errorf("CATALOG_SOURCE_DUPLICATE: %s#%s is already configured as %s", next.Repository, next.Ref, list[index].ID)
	}
	replaces := existing >= 0
	if replaces {
		list[existing] = next
	} else {
		list = append(list, next)
		existing = len(list) - 1
	}
	if err := configureSources(sources.stateRoot, list); err != nil {
		return catalogSourceConfig{}, extensions.GitSource{}, false, err
	}
	config := catalogSourceConfig{Sources: list, CaseSourceID: sources.config.CaseSourceID}
	return config, list[existing], replaces, nil
}

func (sources *CatalogSources) add(spec catalogSourceSpec) (extensions.GitSource, error) {
	sources.mu.Lock()
	defer sources.mu.Unlock()
	config, next, _, err := sources.proposedSource(spec)
	if err != nil {
		return extensions.GitSource{}, err
	}
	if err := writeCatalogSourceConfig(sources.stateRoot, config); err != nil {
		return extensions.GitSource{}, err
	}
	sources.config = config
	delete(sources.batches, next.ID)
	return next, nil
}

// Older configurations can name a read-only case source. Keep them editable
// and check publish capability when selecting, replacing or using a target.
func validCaseSourceBinding(list []extensions.GitSource, sourceID string) bool {
	for _, source := range list {
		if source.ID == sourceID {
			return source.Supports("case")
		}
	}
	return false
}

// Remove deletes one configured source and persists the result. It reports
// whether the source existed.
func (sources *CatalogSources) Remove(id string) (bool, error) {
	sources.mu.Lock()
	defer sources.mu.Unlock()
	list := []extensions.GitSource{}
	found := false
	for _, source := range sources.config.Sources {
		if source.ID == id {
			found = true
			continue
		}
		list = append(list, source)
	}
	if !found {
		return false, nil
	}
	config := catalogSourceConfig{Sources: list}
	if validCaseSourceBinding(list, sources.config.CaseSourceID) {
		config.CaseSourceID = sources.config.CaseSourceID
	}
	if err := writeCatalogSourceConfig(sources.stateRoot, config); err != nil {
		return false, err
	}
	sources.config = config
	delete(sources.batches, id)
	return true, nil
}

func validateCaseTarget(source extensions.GitSource) error {
	if !source.Supports("case") {
		return errors.New("CATALOG_CASE_SOURCE_KIND_INVALID")
	}
	if source.Publish == "" {
		return errors.New("PUBLISH_TARGET_SOURCE_READ_ONLY")
	}
	return nil
}

// SetCaseSource selects the default publishing destination for this workspace.
func (sources *CatalogSources) SetCaseSource(sourceID string) error {
	sources.mu.Lock()
	defer sources.mu.Unlock()
	if sourceID != "" {
		found := false
		for _, source := range sources.config.Sources {
			if source.ID == sourceID {
				if err := validateCaseTarget(source); err != nil {
					return err
				}
				found = true
				break
			}
		}
		if !found {
			return errors.New("CATALOG_CASE_SOURCE_NOT_FOUND")
		}
	}
	config := sources.config
	config.CaseSourceID = sourceID
	if err := writeCatalogSourceConfig(sources.stateRoot, config); err != nil {
		return err
	}
	sources.config = config
	return nil
}

func (sources *CatalogSources) Read(ctx context.Context, sourceID string) (resources.Catalog, error) {
	catalog, err := sources.read(ctx, sourceID, false)
	if err != nil {
		return resources.Catalog{}, err
	}
	for _, source := range catalog.Sources {
		if source.ID != sourceID || !sources.supportsKind(sourceID, "resource") {
			continue
		}
		if source.Error != "" {
			return resources.Catalog{}, fmt.Errorf("RESOURCE_CATALOG_UNREADABLE: %s", source.Error)
		}
		result := resources.Catalog{SourceID: sourceID, Revision: source.Revision, Entries: []resources.Reference{}}
		for _, entry := range catalog.Entries {
			if entry.SourceID != sourceID || entry.Kind != "resource" {
				continue
			}
			reference, err := resources.DecodeReference(entry.Asset)
			if err != nil {
				return resources.Catalog{}, fmt.Errorf("RESOURCE_CATALOG_ENTRY_INVALID: %s: %w", entry.EntryID, err)
			}
			reference.Revision = entry.Revision
			result.Entries = append(result.Entries, reference)
		}
		return result, nil
	}
	return resources.Catalog{}, errors.New("RESOURCE_CATALOG_SOURCE_MISMATCH")
}

func variantsToContract(variants []extensions.CatalogVariant, version string) []map[string]any {
	out := []map[string]any{}
	for _, v := range variants {
		m := map[string]any{"host": v.Host, "path": v.Directory}
		if version != "" {
			m["version"] = version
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

func sourceProblemsToContract(problems []extensions.CatalogSourceProblem) []contracts.CatalogSourceProblem {
	out := make([]contracts.CatalogSourceProblem, 0, len(problems))
	for _, problem := range problems {
		out = append(out, contracts.CatalogSourceProblem{
			EntryID: problem.EntryID,
			Path:    problem.Path,
			Problem: problem.Problem,
		})
	}
	return out
}

func catalogProblemMatchesKind(spec extensions.GitSource, kind string, problem extensions.CatalogSourceProblem) bool {
	if !spec.Supports(kind) {
		return false
	}
	if spec.Kind != "repository" {
		return true
	}
	directory := spec.DirectoryFor(kind)
	if directory == "" {
		return false
	}
	directory = path.Clean(directory)
	problemPath := path.Clean(problem.Path)
	return problemPath == directory || strings.HasPrefix(problemPath, directory+"/")
}

func catalogEntryProblem(spec extensions.GitSource, source extensions.CatalogSource, kind, entryID string) string {
	for _, problem := range source.Problems {
		if problem.EntryID != entryID || !catalogProblemMatchesKind(spec, kind, problem) {
			continue
		}
		if problem.Path == "" {
			return problem.Problem
		}
		return problem.Path + ": " + problem.Problem
	}
	return ""
}

func catalogForKindCheck(catalog extensions.Catalog, spec extensions.GitSource, sourceID, kind string) extensions.Catalog {
	sources := append([]extensions.CatalogSource(nil), catalog.Sources...)
	for index := range sources {
		if sources[index].ID != sourceID {
			continue
		}
		problems := make([]extensions.CatalogSourceProblem, 0, len(sources[index].Problems))
		for _, problem := range sources[index].Problems {
			if catalogProblemMatchesKind(spec, kind, problem) {
				problems = append(problems, problem)
			}
		}
		sources[index].Problems = problems
	}
	return extensions.Catalog{Sources: sources, Entries: catalog.Entries}
}

func catalogPublishes(source extensions.GitSource) []string {
	if source.Publish == "" {
		return nil
	}
	publishes := []string{}
	for _, kind := range []string{"plugin", "case", "resource"} {
		if source.Supports(kind) {
			publishes = append(publishes, kind)
		}
	}
	return publishes
}

func catalogSourceInfo(source extensions.CatalogSource, spec extensions.GitSource) contracts.CatalogSourceInfo {
	return contracts.CatalogSourceInfo{
		SourceID:   source.ID,
		Kind:       source.Kind,
		Name:       source.Name,
		Repository: source.Repository,
		Ref:        source.Ref,
		Directory:  spec.Directory,
		Publish:    spec.Publish,
		Revision:   source.Revision,
		Error:      source.Error,
		Problems:   sourceProblemsToContract(source.Problems),
		Publishes:  catalogPublishes(spec),
	}
}

func entryToDetail(entry extensions.CatalogEntry) contracts.CatalogEntryDetail {
	requires := make([]map[string]any, 0, len(entry.Requirements))
	for _, requirement := range entry.Requirements {
		requires = append(requires, map[string]any{
			"entry":       requirement.Reference(entry.SourceID),
			"requirement": requirement,
		})
	}
	return contracts.CatalogEntryDetail{
		SourceID:     entry.SourceID,
		Kind:         entry.Kind,
		EntryID:      entry.EntryID,
		Revision:     entry.Revision,
		DisplayName:  entry.Name,
		Version:      entry.Version,
		Description:  entry.Description,
		Variants:     variantsToContract(entry.Variants, entry.Version),
		Components:   componentsToContract(entry.Components),
		Dependencies: []map[string]any{},
		Requires:     requires,
		Metadata:     entry.Metadata,
	}
}

// catalogList answers catalog.list: entries across sources filtered by
// sourceId/kind and matched against the search text.
func (s *workspaceCatalog) catalogList(ctx context.Context, r contracts.APIRequest) (any, error) {
	catalog, err := s.sources.read(ctx, str(r.Params, "sourceId"), false)
	if err != nil {
		return nil, err
	}
	x := r.Params
	sourceID := str(x, "sourceId")
	kind := str(x, "kind")
	appID := str(x, "appId")
	var target contracts.Workspace
	if r.WorkspaceID != "" && (kind == "" || kind == "case") {
		target, err = s.workspace(ctx, r.WorkspaceID)
		if err != nil {
			return nil, err
		}
	}
	search := strings.ToLower(str(x, "search"))
	out := []contracts.CatalogEntryDetail{}
	for _, entry := range catalog.Entries {
		if sourceID != "" && entry.SourceID != sourceID {
			continue
		}
		if kind != "" && entry.Kind != kind {
			continue
		}
		if entry.Kind == "case" {
			if appID != "" && entry.CaseAppID != appID {
				continue
			}
			if r.WorkspaceID != "" && !entry.MatchesApplication(target) {
				continue
			}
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

func (s *workspaceCatalog) catalogSources(ctx context.Context, r contracts.APIRequest) (any, error) {
	catalog, err := s.sources.read(ctx, "", false)
	if err != nil {
		return nil, err
	}
	out := []contracts.CatalogSourceInfo{}
	for _, source := range catalog.Sources {
		spec, _ := s.sources.source(source.ID)
		out = append(out, catalogSourceInfo(source, spec))
	}
	return out, nil
}

func (s *workspaceCatalog) catalogSourcePreview(ctx context.Context, r contracts.APIRequest) (any, error) {
	spec, err := decodeParams[catalogSourceSpec](r.Params)
	if err != nil {
		return nil, err
	}
	s.sources.mu.RLock()
	_, source, replaces, err := s.sources.proposedSource(spec)
	s.sources.mu.RUnlock()
	if err != nil {
		return nil, err
	}
	batches := extensions.BuildCatalogBatches(ctx, []extensions.GitSource{source})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	catalog, err := extensions.MergeCatalogBatches(batches)
	if err != nil {
		return nil, err
	}
	preview := contracts.CatalogSourcePreview{
		Source: catalogSourceInfo(catalog.Sources[0], source), Replaces: replaces,
	}
	for _, entry := range catalog.Entries {
		switch entry.Kind {
		case "plugin":
			preview.Plugins++
		case "case":
			preview.Cases++
		case "resource":
			preview.Resources++
		}
	}
	return preview, nil
}

// catalogSourceAdd answers catalog.source.add: validate, upsert, persist and
// refresh one Git catalog source. The response is the source as catalog
// sources now reports it, including reachability after the refresh.
func (s *workspaceCatalog) catalogSourceAdd(ctx context.Context, r contracts.APIRequest) (any, error) {
	spec, err := decodeParams[catalogSourceSpec](r.Params)
	if err != nil {
		return nil, err
	}
	added, err := s.sources.add(spec)
	if err != nil {
		return nil, err
	}
	return s.catalogSourceInfoByID(ctx, added.ID)
}

// catalogSourceRemove answers catalog.source.remove: delete one configured
// source and report whether it existed.
func (s *workspaceCatalog) catalogSourceRemove(ctx context.Context, r contracts.APIRequest) (any, error) {
	removed, err := s.sources.Remove(str(r.Params, "sourceId"))
	if err != nil {
		return nil, err
	}
	return map[string]any{"removed": removed}, nil
}

func (s *workspaceCatalog) catalogCaseSourceGet(ctx context.Context, r contracts.APIRequest) (any, error) {
	return map[string]any{"sourceId": s.sources.caseSource()}, nil
}

func (s *workspaceCatalog) catalogCaseSourceSet(ctx context.Context, r contracts.APIRequest) (any, error) {
	sourceID := str(r.Params, "sourceId")
	if err := s.sources.SetCaseSource(sourceID); err != nil {
		return nil, err
	}
	return map[string]any{"sourceId": s.sources.caseSource()}, nil
}

// catalogSourceInfoByID reads the freshly rebuilt catalog entry for one
// source. An unreachable source is still reported, with its error field set.
func (s *workspaceCatalog) catalogSourceInfoByID(ctx context.Context, id string) (contracts.CatalogSourceInfo, error) {
	catalog, err := s.sources.read(ctx, id, false)
	if err != nil {
		return contracts.CatalogSourceInfo{}, err
	}
	for _, source := range catalog.Sources {
		if source.ID != id {
			continue
		}
		spec, _ := s.sources.source(source.ID)
		return catalogSourceInfo(source, spec), nil
	}
	return contracts.CatalogSourceInfo{}, errors.New("CATALOG_SOURCE_NOT_FOUND")
}

// catalogGet answers catalog.get: one exact entry by identity.
func (s *workspaceCatalog) catalogGet(ctx context.Context, r contracts.APIRequest) (any, error) {
	catalog, err := s.sources.read(ctx, str(r.Params, "sourceId"), false)
	if err != nil {
		return nil, err
	}
	x := r.Params
	sourceID := str(x, "sourceId")
	kind := str(x, "kind")
	entryID := str(x, "entryId")
	for _, entry := range catalog.Entries {
		if entry.SourceID == sourceID && entry.Kind == kind && entry.EntryID == entryID {
			if kind == "case" && r.WorkspaceID != "" {
				target, err := s.workspace(ctx, r.WorkspaceID)
				if err != nil {
					return nil, err
				}
				if !entry.MatchesApplication(target) {
					return nil, errors.New("CATALOG_CASE_APP_MISMATCH")
				}
			}
			if revision := str(x, "revision"); revision != "" && revision != entry.Revision {
				return nil, errors.New("CATALOG_ENTRY_REVISION_MISMATCH")
			}
			return entryToDetail(entry), nil
		}
	}
	for _, source := range catalog.Sources {
		if source.ID != sourceID || !s.sources.supportsKind(source.ID, kind) {
			continue
		}
		spec, _ := s.sources.source(source.ID)
		if problem := catalogEntryProblem(spec, source, kind, entryID); problem != "" {
			return nil, errors.New("CATALOG_ENTRY_UNREADABLE: " + problem)
		}
	}
	return nil, errors.New("CATALOG_ENTRY_NOT_FOUND")
}

// catalogCheck answers catalog.check: compare installed baselines in the
// workspace selection against freshly loaded catalog content.
func (s *workspaceCatalog) catalogCheck(ctx context.Context, r contracts.APIRequest) (any, error) {
	out := []map[string]any{}
	sourceID := str(r.Params, "sourceId")
	catalog, err := s.sources.read(ctx, sourceID, true)
	if err != nil {
		return nil, err
	}
	if r.WorkspaceID == "" {
		return out, nil
	}
	m := extensions.Manager{Root: s.Store.Root, WorkspaceStore: s.Store}
	selection, err := m.WorkspaceSelection(ctx, r.WorkspaceID)
	if err != nil {
		return nil, err
	}
	x := r.Params
	kind := str(x, "kind")
	entryID := str(x, "entryId")

	for _, item := range selection.Entries {
		entry := item.Entry
		if sourceID != "" && entry.SourceID != sourceID {
			continue
		}
		if kind != "" && entry.Kind != kind {
			continue
		}
		if entryID != "" && entry.EntryID != entryID {
			continue
		}
		// Direct installs use the version as their revision. Older local
		// selections may also have a package hash in the source baseline.
		if entry.Kind == "plugin" && entry.SourceID == "local" && entry.Revision == entry.Version {
			out = append(out, map[string]any{
				"entry": entry, "status": extensions.CatalogCheckUnreadable,
				"reason": "本地安装的插件成品没有目录源码修订，来源待确认。可从目录选择同版插件核对成品。",
			})
			continue
		}
		spec, _ := s.sources.source(entry.SourceID)
		checked := catalogForKindCheck(catalog, spec, entry.SourceID, entry.Kind)
		result := checked.CheckVersioned(extensions.CatalogBaseline{
			SourceID: entry.SourceID,
			Kind:     entry.Kind,
			EntryID:  entry.EntryID,
			Revision: item.InstallBaseline,
		}, entry.Version)
		out = append(out, map[string]any{
			"entry": contracts.CatalogEntryRef{
				SourceID: result.SourceID,
				Kind:     result.Kind,
				EntryID:  result.EntryID,
				Revision: item.InstallBaseline,
			},
			"status": result.Status,
			"reason": result.Reason,
		})
	}
	return out, nil
}
