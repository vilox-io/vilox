package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dev.vilox/engine/internal/extensions"
)

type verificationResult struct {
	PersonalEntries int                        `json:"personalEntries"`
	BusinessEntries int                        `json:"businessEntries"`
	Sources         []extensions.CatalogSource `json:"sources"`
	PackageSearch   []extensions.CatalogEntry  `json:"packageSearch"`
	SkillSearch     []extensions.CatalogEntry  `json:"skillSearch"`
	CommandSearch   []extensions.CatalogEntry  `json:"commandSearch"`
	MergedViloxDev  extensions.CatalogEntry    `json:"mergedViloxDev"`
	Checks          []checkScenario            `json:"checks"`
}

type checkScenario struct {
	Name   string                        `json:"name"`
	Result extensions.CatalogCheckResult `json:"result"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	root, err := filepath.Abs("..")
	if err != nil {
		return err
	}
	cacheRoot := filepath.Join(root, "cache")
	personal, err := extensions.NewGitLabSource(
		"personal-skills",
		"Personal Skills",
		"plugin",
		"https://git.bilibili.co/ai-marketplace/personal.git",
		"main",
		cacheRoot,
	)
	if err != nil {
		return err
	}
	business, err := extensions.NewGitLabSource(
		"business-ad-skills",
		"Business Ad Skills",
		"plugin",
		"https://git.bilibili.co/business-marketplace/business-ad.git",
		"main",
		cacheRoot,
	)
	if err != nil {
		return err
	}
	catalog, err := extensions.BuildCatalog(context.Background(), []*extensions.GitLabSource{personal, business})
	if err != nil {
		return err
	}
	for _, source := range catalog.Sources {
		if source.Error != "" {
			return fmt.Errorf("source %s: %s", source.ID, source.Error)
		}
	}
	personalEntries := sourceEntryCount(catalog, personal.ID)
	businessEntries := sourceEntryCount(catalog, business.ID)
	var merged extensions.CatalogEntry
	for _, entry := range catalog.Entries {
		if entry.SourceID == personal.ID && entry.EntryID == "vilox-dev" {
			merged = entry
			break
		}
	}
	currentBaseline := extensions.CatalogBaseline{
		SourceID: merged.SourceID,
		Kind:     merged.Kind,
		EntryID:  merged.EntryID,
		Revision: merged.Revision,
	}
	updateBaseline := currentBaseline
	updateBaseline.Revision = strings.Repeat("0", len(currentBaseline.Revision))
	removedBaseline := currentBaseline
	removedBaseline.EntryID = "not-declared-by-source"
	sourceMoveCatalog := catalog
	sourceMoveCatalog.Sources = append([]extensions.CatalogSource(nil), catalog.Sources...)
	for i := range sourceMoveCatalog.Sources {
		if sourceMoveCatalog.Sources[i].ID == personal.ID {
			sourceMoveCatalog.Sources[i].Revision = strings.Repeat("a", len(sourceMoveCatalog.Sources[i].Revision))
		}
	}
	unreadableCatalog := catalog
	unreadableCatalog.Sources = append([]extensions.CatalogSource(nil), catalog.Sources...)
	for i := range unreadableCatalog.Sources {
		if unreadableCatalog.Sources[i].ID == personal.ID {
			unreadableCatalog.Sources[i].Error = "manifest unavailable"
		}
	}
	checks := []checkScenario{
		{Name: "content-current", Result: catalog.Check(currentBaseline)},
		{Name: "content-update", Result: catalog.Check(updateBaseline)},
		{Name: "entry-removed", Result: catalog.Check(removedBaseline)},
		{Name: "unrelated-commit", Result: sourceMoveCatalog.Check(currentBaseline)},
		{Name: "source-unreadable", Result: unreadableCatalog.Check(currentBaseline)},
	}
	result := verificationResult{
		PersonalEntries: personalEntries,
		BusinessEntries: businessEntries,
		Sources:         catalog.Sources,
		PackageSearch:   catalog.Search("infographic"),
		SkillSearch:     catalog.Search("infographic-creation"),
		CommandSearch:   catalog.Search("create-infographic"),
		MergedViloxDev:  merged,
		Checks:          checks,
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(result)
}

func sourceEntryCount(catalog extensions.Catalog, sourceID string) int {
	count := 0
	for _, entry := range catalog.Entries {
		if entry.SourceID == sourceID {
			count++
		}
	}
	return count
}
