package extensions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
)

const (
	CatalogCheckCurrent    = "current"
	CatalogCheckUpdate     = "update"
	CatalogCheckUnreadable = "unreadable"
	CatalogCheckRemoved    = "removed"
)

type CatalogEntryRef struct {
	SourceID string `json:"sourceId"`
	Kind     string `json:"kind"`
	EntryID  string `json:"entryId"`
}

type CatalogVariant struct {
	Host       string `json:"host"`
	Manifest   string `json:"manifest"`
	Directory  string `json:"directory"`
	Digest     string `json:"digest,omitempty"`
	Unreadable string `json:"unreadable,omitempty"`
}

type CatalogComponent struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	Path string `json:"path"`
}

type CatalogEntry struct {
	CatalogEntryRef
	Revision    string             `json:"revision"`
	Name        string             `json:"name"`
	Description string             `json:"description,omitempty"`
	Category    string             `json:"category,omitempty"`
	Version     string             `json:"version,omitempty"`
	Variants    []CatalogVariant   `json:"variants"`
	Components  []CatalogComponent `json:"components"`
}

type CatalogSource struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	Name       string `json:"name"`
	Repository string `json:"repository"`
	Ref        string `json:"ref"`
	Revision   string `json:"revision,omitempty"`
	Error      string `json:"error,omitempty"`
}

type Catalog struct {
	Sources []CatalogSource `json:"sources"`
	Entries []CatalogEntry  `json:"entries"`
}

type CatalogBatch struct {
	Source  CatalogSource
	Entries []CatalogEntry
}

type CatalogBaseline struct {
	SourceID string `json:"sourceId"`
	Kind     string `json:"kind"`
	EntryID  string `json:"entryId"`
	Revision string `json:"revision"`
}

type CatalogCheckResult struct {
	CatalogEntryRef
	Status   string `json:"status"`
	Reason   string `json:"reason"`
	Baseline string `json:"baselineRevision,omitempty"`
	Current  string `json:"currentRevision,omitempty"`
}

func (entry CatalogEntry) Ref() CatalogEntryRef {
	return entry.CatalogEntryRef
}

func BuildCatalog(ctx context.Context, sources []*GitLabSource) (Catalog, error) {
	batches := make([]CatalogBatch, 0, len(sources))
	seen := map[string]bool{}
	for _, source := range sources {
		if source == nil {
			return Catalog{}, errors.New("CATALOG_SOURCE_REQUIRED")
		}
		if err := source.validate(); err != nil {
			return Catalog{}, err
		}
		if seen[source.ID] {
			return Catalog{}, fmt.Errorf("CATALOG_SOURCE_DUPLICATE: %s", source.ID)
		}
		seen[source.ID] = true
		snapshot, entries, err := source.Read(ctx)
		state := CatalogSource{
			ID:         snapshot.SourceID,
			Kind:       source.Kind,
			Name:       source.Name,
			Repository: source.URL,
			Ref:        source.Ref,
			Revision:   snapshot.Revision,
		}
		if err != nil {
			state.Error = err.Error()
		}
		batches = append(batches, CatalogBatch{Source: state, Entries: entries})
	}
	return MergeCatalogBatches(batches)
}

func MergeCatalogBatches(batches []CatalogBatch) (Catalog, error) {
	out := Catalog{Sources: []CatalogSource{}, Entries: []CatalogEntry{}}
	seenSources := map[string]bool{}
	seenEntries := map[CatalogEntryRef]bool{}
	for _, batch := range batches {
		if batch.Source.ID == "" || batch.Source.Kind == "" {
			return Catalog{}, errors.New("CATALOG_SOURCE_IDENTITY_REQUIRED")
		}
		if seenSources[batch.Source.ID] {
			return Catalog{}, fmt.Errorf("CATALOG_SOURCE_DUPLICATE: %s", batch.Source.ID)
		}
		seenSources[batch.Source.ID] = true
		out.Sources = append(out.Sources, batch.Source)
		for _, entry := range batch.Entries {
			if entry.SourceID != batch.Source.ID || entry.Kind != batch.Source.Kind || entry.EntryID == "" {
				return Catalog{}, fmt.Errorf("CATALOG_ENTRY_IDENTITY_INVALID: %s", entry.EntryID)
			}
			ref := entry.Ref()
			if seenEntries[ref] {
				return Catalog{}, fmt.Errorf("CATALOG_ENTRY_DUPLICATE: %s/%s/%s", ref.SourceID, ref.Kind, ref.EntryID)
			}
			seenEntries[ref] = true
			out.Entries = append(out.Entries, entry)
		}
	}
	sort.Slice(out.Sources, func(i, j int) bool {
		return out.Sources[i].ID < out.Sources[j].ID
	})
	sortCatalogEntries(out.Entries)
	return out, nil
}

func (catalog Catalog) Search(query string) []CatalogEntry {
	needle := strings.ToLower(strings.TrimSpace(query))
	results := []CatalogEntry{}
	for _, entry := range catalog.Entries {
		matched := needle == "" ||
			strings.Contains(strings.ToLower(entry.Name), needle) ||
			strings.Contains(strings.ToLower(entry.EntryID), needle)
		for _, component := range entry.Components {
			if strings.Contains(strings.ToLower(component.Name), needle) {
				matched = true
				break
			}
		}
		if matched {
			results = append(results, entry)
		}
	}
	sortCatalogEntries(results)
	return results
}

func (catalog Catalog) Check(baseline CatalogBaseline) CatalogCheckResult {
	result := CatalogCheckResult{
		CatalogEntryRef: CatalogEntryRef{
			SourceID: baseline.SourceID,
			Kind:     baseline.Kind,
			EntryID:  baseline.EntryID,
		},
		Baseline: baseline.Revision,
	}
	if baseline.SourceID == "" || baseline.Kind == "" || baseline.EntryID == "" || baseline.Revision == "" {
		result.Status = CatalogCheckUnreadable
		result.Reason = "installed baseline is missing sourceId, kind, entryId, or revision"
		return result
	}
	var source *CatalogSource
	for i := range catalog.Sources {
		if catalog.Sources[i].ID == baseline.SourceID && catalog.Sources[i].Kind == baseline.Kind {
			source = &catalog.Sources[i]
			break
		}
	}
	if source == nil {
		result.Status = CatalogCheckUnreadable
		result.Reason = "configured source is unavailable"
		return result
	}
	if source.Error != "" {
		result.Status = CatalogCheckUnreadable
		result.Reason = "source catalog is unreadable: " + source.Error
		return result
	}
	var current *CatalogEntry
	for i := range catalog.Entries {
		if catalog.Entries[i].Ref() == result.CatalogEntryRef {
			current = &catalog.Entries[i]
			break
		}
	}
	if current == nil {
		result.Status = CatalogCheckRemoved
		result.Reason = "entry is no longer declared by the source catalog"
		return result
	}
	if current.Revision == "" {
		result.Status = CatalogCheckUnreadable
		result.Reason = currentUnreadableReason(current)
		return result
	}
	currentRevision := baselineCurrentRevision(current, baseline)
	if currentRevision == "" {
		result.Status = CatalogCheckUnreadable
		result.Reason = currentUnreadableReason(current)
		return result
	}
	result.Current = currentRevision
	if currentRevision != baseline.Revision {
		result.Status = CatalogCheckUpdate
		result.Reason = "entry package content digest changed"
		return result
	}
	result.Status = CatalogCheckCurrent
	result.Reason = "entry package content digest matches the installed baseline"
	return result
}

// baselineCurrentRevision resolves what an installed baseline should be
// compared against. Plugin installs record the vilox variant content digest as
// their baseline, so the check compares against that same digest. Cases and
// resources record the composite entry revision, so they compare against it.
func baselineCurrentRevision(entry *CatalogEntry, baseline CatalogBaseline) string {
	if baseline.Kind == "plugin" {
		for _, variant := range entry.Variants {
			if variant.Host == CatalogHostVilox {
				return variant.Digest
			}
		}
		return ""
	}
	return entry.Revision
}

func sortCatalogEntries(entries []CatalogEntry) {
	sort.Slice(entries, func(i, j int) bool {
		left, right := entries[i], entries[j]
		if left.SourceID != right.SourceID {
			return left.SourceID < right.SourceID
		}
		if left.Kind != right.Kind {
			return left.Kind < right.Kind
		}
		if left.Name != right.Name {
			return strings.ToLower(left.Name) < strings.ToLower(right.Name)
		}
		return left.EntryID < right.EntryID
	})
}

func finalizeCatalogEntry(entry *CatalogEntry) {
	sort.Slice(entry.Variants, func(i, j int) bool {
		if entry.Variants[i].Host != entry.Variants[j].Host {
			return entry.Variants[i].Host < entry.Variants[j].Host
		}
		return entry.Variants[i].Manifest < entry.Variants[j].Manifest
	})
	entry.Components = deduplicateCatalogComponents(entry.Components)
	sort.Slice(entry.Components, func(i, j int) bool {
		if entry.Components[i].Kind != entry.Components[j].Kind {
			return entry.Components[i].Kind < entry.Components[j].Kind
		}
		if entry.Components[i].Name != entry.Components[j].Name {
			return entry.Components[i].Name < entry.Components[j].Name
		}
		return entry.Components[i].Path < entry.Components[j].Path
	})
	entry.Revision = catalogEntryRevision(entry.Variants)
}

func catalogEntryRevision(variants []CatalogVariant) string {
	if len(variants) == 0 {
		return ""
	}
	sort.Slice(variants, func(i, j int) bool {
		if variants[i].Host != variants[j].Host {
			return variants[i].Host < variants[j].Host
		}
		return variants[i].Manifest < variants[j].Manifest
	})
	hash := sha256.New()
	for _, variant := range variants {
		if variant.Unreadable != "" || variant.Digest == "" {
			return ""
		}
		fmt.Fprintf(hash, "%s\x00%s\x00%s\x00%s\x00", variant.Host, variant.Manifest, variant.Directory, variant.Digest)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func currentUnreadableReason(entry *CatalogEntry) string {
	for _, variant := range entry.Variants {
		if variant.Unreadable != "" {
			return variant.Unreadable
		}
	}
	return "entry package content digest is unavailable"
}
