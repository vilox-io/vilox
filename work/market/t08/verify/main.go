package main

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/orchestrator"
	"dev.vilox/engine/internal/protocolsource"
	"dev.vilox/engine/internal/resources"
	"dev.vilox/engine/internal/rundir"
	"dev.vilox/engine/internal/store"
)

type verification struct {
	RuntimeRoot         string                `json:"runtimeRoot"`
	BindingsFile        string                `json:"bindingsFile"`
	ResolvedBindings    contracts.RunBindings `json:"resolvedBindings"`
	WriteReadEqual      bool                  `json:"writeReadEqual"`
	ReplayRunID         string                `json:"replayRunId"`
	ReplayMissing       []string              `json:"replayMissing"`
	MissingAfterRemove  []string              `json:"missingAfterRemove"`
	StrictDependency    string                `json:"strictDependency"`
	RunDirectoryCreated bool                  `json:"runDirectoryCreated"`
	ExportPath          string                `json:"exportPath"`
	ExportContainsFile  bool                  `json:"exportContainsBindings"`
	ImportedBindings    contracts.RunBindings `json:"importedBindings"`
	ImportBindingsEqual bool                  `json:"importBindingsEqual"`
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
	database, err := store.Open(stateRoot)
	if err != nil {
		return err
	}
	defer database.Close()
	pluginSource := filepath.Join(runtimeRoot, "plugin-source")
	if err = writePlugin(pluginSource, "binding-plugin", "1.0.0", "binding-plugin"); err != nil {
		return err
	}
	manager := extensions.Manager{Root: stateRoot, WorkspaceStore: database, Kind: "cli"}
	if _, err = manager.Install(ctx, pluginSource, contracts.CommandNamespaces()); err != nil {
		return err
	}
	pluginRef := contracts.CatalogEntryRef{
		SourceID: "source-plugin", Kind: "plugin", EntryID: "binding-plugin",
		Revision: "plugin-revision", DisplayName: "Binding Plugin", Version: "1.0.0",
	}
	caseRef := contracts.CatalogEntryRef{
		SourceID: "source-case", Kind: "case", EntryID: "binding-case",
		Revision: "case-revision", DisplayName: "Binding Case", Version: "case-version",
	}
	resourceRef := contracts.CatalogEntryRef{
		SourceID: "source-resource", Kind: "resource", EntryID: "binding-resource",
		Revision: "resource-catalog-revision", DisplayName: "Binding Resource", Version: "resource-version",
	}
	resourceBinding := contracts.ResourceBinding{
		Input: "binding-plugin:decode/schema", EntryRef: resourceRef,
		VersionPolicy: resources.VersionFixed, ResolvedRevision: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	}
	successRoot := filepath.Join(runtimeRoot, "workspace-success")
	if err = writeCasePackage(successRoot, "binding-case", pluginRef, resourceRef); err != nil {
		return err
	}
	selection := extensions.WorkspaceSelection{
		WorkspaceID: "workspace-bindings",
		Entries: []extensions.WorkspaceEntry{
			{Entry: pluginRef, PluginID: "binding-plugin", Enabled: true},
			{Entry: caseRef, Enabled: true},
		},
		Bindings: []contracts.ResourceBinding{resourceBinding},
	}
	if err = createWorkspace(ctx, database, successRoot, "workspace-bindings", selection); err != nil {
		return err
	}
	resourceRoot := filepath.Join(runtimeRoot, "resource-state")
	if err = writeResourceState(resourceRoot, "workspace-bindings", resourceBinding); err != nil {
		return err
	}
	orch := &orchestrator.Orchestrator{
		Store: database,
		Protocol: &protocolsource.Manager{
			Resources: resources.New(resourceRoot, nil, nil),
		},
	}
	bindings, err := orch.ResolveRunBindings(ctx, "workspace-bindings", []string{"cases/binding-case/binding-case.vilox.ts"}, orchestrator.RunApp{Platform: "android", Build: "build-42"})
	if err != nil {
		return err
	}
	run, err := rundir.Create(successRoot, rundir.Plan{
		Kind: "run", Cases: []rundir.Case{{
			CaseID: "cases/binding-case/binding-case.vilox.ts", Path: "cases/binding-case/binding-case.vilox.ts",
		}},
		Devices: []string{"device-t08"}, App: rundir.App{Platform: "android", Build: "build-42"},
	})
	if err != nil {
		return err
	}
	if err = rundir.WriteBindings(run, bindings); err != nil {
		return err
	}
	read, err := rundir.ReadBindings(successRoot, run.ID())
	if err != nil {
		return err
	}
	writeReadEqual := reflect.DeepEqual(bindings, read)
	if err = run.Finish(rundir.StatusPassed); err != nil {
		return err
	}
	replay, err := orch.ResolveReplayBindings(ctx, "workspace-bindings", run.ID())
	if err != nil {
		return err
	}
	archive, err := orch.ExportFileRun(ctx, "workspace-bindings", run.ID(), nil)
	if err != nil {
		return err
	}
	containsBindings, err := zipContains(archive, rundir.BindingsFile)
	if err != nil {
		return err
	}
	imported, err := orch.ImportFileRun(ctx, "workspace-bindings", archive)
	if err != nil {
		return err
	}
	importedRunID, ok := imported["runId"].(string)
	if !ok {
		return fmt.Errorf("IMPORTED_RUN_ID_MISSING")
	}
	importedRaw, err := os.ReadFile(filepath.Join(successRoot, "imported", importedRunID[:8], rundir.BindingsFile))
	if err != nil {
		return err
	}
	importedBindings, err := rundir.DecodeBindings(importedRaw)
	if err != nil {
		return err
	}
	if err = manager.Remove("binding-plugin"); err != nil {
		return err
	}
	missingReplay, err := orch.ResolveReplayBindings(ctx, "workspace-bindings", run.ID())
	if err != nil {
		return err
	}
	strictRoot := filepath.Join(runtimeRoot, "workspace-strict")
	missingPlugin := contracts.CatalogEntryRef{
		SourceID: "source-plugin", Kind: "plugin", EntryID: "missing-plugin",
		Revision: "missing-revision", Version: "9.9.9",
	}
	if err = writeCasePackage(strictRoot, "missing-dependency", missingPlugin, resourceRef); err != nil {
		return err
	}
	strictCase := contracts.CatalogEntryRef{
		SourceID: "source-case", Kind: "case", EntryID: "missing-dependency",
		Revision: "case-revision", Version: "case-version",
	}
	if err = createWorkspace(ctx, database, strictRoot, "workspace-strict", extensions.WorkspaceSelection{
		WorkspaceID: "workspace-strict",
		Entries: []extensions.WorkspaceEntry{
			{Entry: strictCase, Enabled: true},
		},
		Bindings: []contracts.ResourceBinding{},
	}); err != nil {
		return err
	}
	_, strictErr := orch.ResolveRunBindings(ctx, "workspace-strict", []string{"cases/missing-dependency/missing-dependency.vilox.ts"}, orchestrator.RunApp{Platform: "android", Build: "build-42"})
	if strictErr == nil {
		return fmt.Errorf("STRICT_DEPENDENCY_NOT_REJECTED")
	}
	_, statErr := os.Stat(filepath.Join(strictRoot, "runs"))
	runDirectoryCreated := statErr == nil
	result := verification{
		RuntimeRoot:         runtimeRoot,
		BindingsFile:        filepath.Join(run.Dir(), rundir.BindingsFile),
		ResolvedBindings:    bindings,
		WriteReadEqual:      writeReadEqual,
		ReplayRunID:         replay.RunID,
		ReplayMissing:       replay.Missing,
		MissingAfterRemove:  missingReplay.Missing,
		StrictDependency:    strictErr.Error(),
		RunDirectoryCreated: runDirectoryCreated,
		ExportPath:          archive,
		ExportContainsFile:  containsBindings,
		ImportedBindings:    importedBindings,
		ImportBindingsEqual: reflect.DeepEqual(bindings, importedBindings),
	}
	raw, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(raw))
	return nil
}

func createWorkspace(ctx context.Context, database *store.Store, root, workspaceID string, selection extensions.WorkspaceSelection) error {
	workspace := contracts.Workspace{
		WorkspaceID: workspaceID, Name: workspaceID, Root: root,
		Apps: map[string]string{}, AllowedApps: map[string][]string{}, BackendOrigins: []string{},
		Policy: map[string]any{"extensionSelection": selection}, CreatedAt: store.Now(),
	}
	return database.Put(ctx, "workspace", workspaceID, workspaceID, workspace)
}

func writePlugin(directory, id, version, command string) error {
	if err := os.MkdirAll(directory, 0700); err != nil {
		return err
	}
	manifest := map[string]any{
		"schemaVersion": 1, "id": id, "name": id, "version": version,
		"kind": "cli", "description": "T08 verification plugin", "command": command,
		"entrypoint": "run.sh", "commands": []map[string]string{{
			"name": command + " run", "description": "T08 verification",
		}},
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(directory, "vilox-plugin.json"), raw, 0600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(directory, "run.sh"), []byte("#!/bin/sh\nexit 0\n"), 0700)
}

func writeCasePackage(root, id string, dependencies ...contracts.CatalogEntryRef) error {
	directory := filepath.Join(root, "cases", id)
	if err := os.MkdirAll(directory, 0755); err != nil {
		return err
	}
	entry := id + ".vilox.ts"
	manifest := map[string]any{
		"schemaVersion": 1,
		"id":            id,
		"app":           map[string]any{"id": "tv.example.t08", "platforms": []string{"android"}},
		"entries":       []string{entry},
		"dependencies":  dependencies,
		"files": []map[string]string{{
			"path": entry, "target": "cases/" + id + "/" + entry, "kind": "case",
		}},
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(directory, "case.json"), raw, 0644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(directory, entry), []byte("import { test } from \"@vilox/test\";\ntest(\"binding\", async () => {});\n"), 0644)
}

func writeResourceState(root, workspace string, binding contracts.ResourceBinding) error {
	directory := filepath.Join(root, "workspaces", workspace)
	if err := os.MkdirAll(directory, 0700); err != nil {
		return err
	}
	state := map[string]any{"mounts": []map[string]any{{
		"binding": binding,
		"reference": map[string]any{
			"id": binding.EntryRef.EntryID, "kind": "protocol", "name": "Binding Resource",
			"repository": "https://example.invalid/resource.git", "defaultVersionPolicy": binding.VersionPolicy,
			"description": "T08 verification resource",
		},
	}}}
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(directory, "resources.json"), raw, 0600)
}

func zipContains(path, name string) (bool, error) {
	reader, err := zip.OpenReader(path)
	if err != nil {
		return false, err
	}
	defer reader.Close()
	for _, file := range reader.File {
		if file.Name == name {
			return true, nil
		}
	}
	return false, nil
}
