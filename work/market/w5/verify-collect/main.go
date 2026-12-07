package main

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/orchestrator"
	"dev.vilox/engine/internal/rundir"
	"dev.vilox/engine/internal/store"
)

type verification struct {
	RuntimeRoot      string   `json:"runtimeRoot"`
	ExportPath       string   `json:"exportPath"`
	OldCollectorSet  []string `json:"oldCollectorSet"`
	ArchiveSourceSet []string `json:"archiveSourceSet"`
	Equal            bool     `json:"equal"`
	ExtraSources     []string `json:"extraSources"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	ctx := context.Background()
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	runtimeRoot, err := os.MkdirTemp(cwd, "run-")
	if err != nil {
		return err
	}
	stateRoot := filepath.Join(runtimeRoot, "state")
	workspaceRoot := filepath.Join(runtimeRoot, "workspace")
	if err = copyFixture(filepath.Join(cwd, "../../t07/example-cases"), workspaceRoot); err != nil {
		return err
	}
	if err = copyFile(
		filepath.Join(workspaceRoot, "cases/market-example/mocks/market-feed.mock.json"),
		filepath.Join(workspaceRoot, "mocks/market-feed.mock.json"),
	); err != nil {
		return err
	}
	database, err := store.Open(stateRoot)
	if err != nil {
		return err
	}
	defer database.Close()
	workspace := contracts.Workspace{
		WorkspaceID: "workspace-collect", Name: "workspace-collect", Root: workspaceRoot,
		Apps: map[string]string{}, AllowedApps: map[string][]string{}, BackendOrigins: []string{},
		Policy: map[string]any{}, CreatedAt: store.Now(),
	}
	if err = database.Put(ctx, "workspace", workspace.WorkspaceID, workspace.WorkspaceID, workspace); err != nil {
		return err
	}
	casePath := "cases/market-example/feed.vilox.ts"
	run, err := rundir.Create(workspaceRoot, rundir.Plan{
		Kind: "run", Cases: []rundir.Case{{CaseID: casePath, Path: casePath}},
		Devices: []string{"device-w5"}, App: rundir.App{Platform: "android"},
	})
	if err != nil {
		return err
	}
	if err = rundir.WriteBindings(run, contracts.RunBindings{
		Plugins: []contracts.CatalogEntryRef{}, Resources: []contracts.ResourceBinding{}, Cases: []contracts.CatalogEntryRef{},
	}); err != nil {
		return err
	}
	if err = run.Finish(rundir.StatusPassed); err != nil {
		return err
	}
	orch := &orchestrator.Orchestrator{Store: database}
	exportPath, err := orch.ExportFileRun(ctx, workspace.WorkspaceID, run.ID(), nil)
	if err != nil {
		return err
	}
	archiveSet, err := sourceFiles(exportPath)
	if err != nil {
		return err
	}
	oldCollectorSet := []string{
		"cases/market-example/data/feed.json",
		"cases/market-example/feed.vilox.ts",
		"cases/market-example/helpers/feed.ts",
		"mocks/market-feed.mock.json",
	}
	sort.Strings(oldCollectorSet)
	expected := map[string]bool{}
	for _, path := range oldCollectorSet {
		expected[path] = true
	}
	extra := []string{}
	for _, path := range archiveSet {
		if !expected[path] {
			extra = append(extra, path)
		}
	}
	result := verification{
		RuntimeRoot: runtimeRoot, ExportPath: exportPath,
		OldCollectorSet: oldCollectorSet, ArchiveSourceSet: archiveSet,
		Equal: reflect.DeepEqual(oldCollectorSet, archiveSet), ExtraSources: extra,
	}
	body, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(body))
	return nil
}

func sourceFiles(path string) ([]string, error) {
	reader, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	files := []string{}
	for _, file := range reader.File {
		if strings.HasSuffix(file.Name, "/") {
			continue
		}
		if strings.HasPrefix(file.Name, "cases/market-example/") ||
			strings.HasPrefix(file.Name, "mocks/") {
			files = append(files, file.Name)
		}
	}
	sort.Strings(files)
	return files, nil
}

func copyFixture(source, target string) error {
	return filepath.WalkDir(source, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		destination := filepath.Join(target, relative)
		if entry.IsDir() {
			return os.MkdirAll(destination, 0755)
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(destination, body, 0644)
	})
}

func copyFile(source, target string) error {
	body, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		return err
	}
	return os.WriteFile(target, body, 0644)
}
