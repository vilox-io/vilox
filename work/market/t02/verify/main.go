package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/extensions"
	corestore "dev.vilox/engine/internal/store"
)

type result struct {
	Versions          []string              `json:"versions"`
	A                 workspaceResult       `json:"a"`
	B                 workspaceResult       `json:"b"`
	AfterBDisable     workspaceResult       `json:"afterBDisable"`
	ConcurrentReads   int                   `json:"concurrentReads"`
	ConcurrentWrites  int                   `json:"concurrentWrites"`
	LegacyPlan        contracts.CatalogPlan `json:"legacyPlan"`
	ConflictPlan      contracts.CatalogPlan `json:"conflictPlan"`
	GlobalActive      string                `json:"globalActive"`
	FailureError      string                `json:"failureError"`
	FailureSelections int                   `json:"failureSelections"`
	AfterRuntimeReset workspaceResult       `json:"afterRuntimeReset"`
}

type workspaceResult struct {
	ResolvedVersion string `json:"resolvedVersion"`
	AcquiredVersion string `json:"acquiredVersion"`
	Enabled         bool   `json:"enabled"`
	AcquireError    string `json:"acquireError,omitempty"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	ctx := context.Background()
	root, err := os.MkdirTemp("", "vilox-t02-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	stateRoot := filepath.Join(root, "state")
	database, err := corestore.Open(stateRoot)
	if err != nil {
		return err
	}
	defer database.Close()
	manager := extensions.Manager{Root: stateRoot, WorkspaceStore: database}
	packageRoot := filepath.Join(root, "packages")
	for _, workspaceID := range []string{
		"workspace-a",
		"workspace-b",
		"workspace-c",
		"workspace-d",
		"workspace-conflict",
		"workspace-failure",
	} {
		if err = createWorkspace(ctx, database, root, workspaceID, nil); err != nil {
			return err
		}
	}
	if err = createWorkspace(ctx, database, root, "workspace-legacy", []string{"plugin-x"}); err != nil {
		return err
	}
	v1Source := filepath.Join(packageRoot, "v1")
	v2Source := filepath.Join(packageRoot, "v2")
	if err = writePlugin(v1Source, "plugin-x", "1.0.0", "plugin-x"); err != nil {
		return err
	}
	if err = writePlugin(v2Source, "plugin-x", "2.0.0", "plugin-x"); err != nil {
		return err
	}
	v1 := extensions.WorkspaceCatalogPackage{
		Entry: contracts.CatalogEntryRef{
			SourceID:    "test-source",
			Kind:        "plugin",
			EntryID:     "plugin-x",
			Revision:    "revision-v1",
			DisplayName: "Plugin X 1",
			Version:     "1.0.0",
		},
		PluginID: "plugin-x",
		Version:  "1.0.0",
		Source:   v1Source,
	}
	v2 := extensions.WorkspaceCatalogPackage{
		Entry: contracts.CatalogEntryRef{
			SourceID:    "test-source",
			Kind:        "plugin",
			EntryID:     "plugin-x",
			Revision:    "revision-v2",
			DisplayName: "Plugin X 2",
			Version:     "2.0.0",
		},
		PluginID: "plugin-x",
		Version:  "2.0.0",
		Source:   v2Source,
	}
	if err = apply(ctx, manager, "workspace-a", v1); err != nil {
		return err
	}
	if err = apply(ctx, manager, "workspace-b", v2); err != nil {
		return err
	}
	a, err := inspect(ctx, manager, "workspace-a", "plugin-x")
	if err != nil {
		return err
	}
	b, err := inspect(ctx, manager, "workspace-b", "plugin-x")
	if err != nil {
		return err
	}
	remove := contracts.CatalogPlan{
		Items: []contracts.CatalogPlanItem{{
			Entry:              v2.Entry,
			Action:             "remove",
			Conflicts:          []map[string]any{},
			MissingPermissions: []string{},
		}},
		Bindings: []contracts.ResourceBinding{},
	}
	if _, err = manager.CatalogApply(ctx, "workspace-b", remove, nil); err != nil {
		return err
	}
	selectionB, err := manager.WorkspaceSelection(ctx, "workspace-b")
	if err != nil {
		return err
	}
	if len(selectionB.Entries) != 1 || selectionB.Entries[0].Enabled {
		return fmt.Errorf("workspace B did not retain a disabled selection")
	}
	afterDisable, err := inspect(ctx, manager, "workspace-a", "plugin-x")
	if err != nil {
		return err
	}
	_, release, err := manager.AcquireWorkspace(ctx, "workspace-b", "plugin-x")
	if err == nil {
		release()
		return fmt.Errorf("disabled workspace B acquired plugin-x")
	}
	afterDisable.AcquireError = err.Error()
	installed, err := manager.Versions("plugin-x")
	if err != nil {
		return err
	}
	versions := make([]string, 0, len(installed))
	for _, value := range installed {
		versions = append(versions, value.Version)
	}
	if len(versions) != 2 {
		return fmt.Errorf("expected two local versions, got %v", versions)
	}
	var wait sync.WaitGroup
	readErrors := make(chan error, 40)
	for index := 0; index < 20; index++ {
		for _, workspaceID := range []string{"workspace-a", "workspace-b"} {
			wait.Add(1)
			go func(id string) {
				defer wait.Done()
				_, readErr := manager.WorkspaceSelection(ctx, id)
				readErrors <- readErr
			}(workspaceID)
		}
	}
	wait.Wait()
	close(readErrors)
	for readErr := range readErrors {
		if readErr != nil {
			return readErr
		}
	}
	writeErrors := make(chan error, 2)
	wait = sync.WaitGroup{}
	for workspaceID, value := range map[string]extensions.WorkspaceCatalogPackage{
		"workspace-c": v1,
		"workspace-d": v2,
	} {
		wait.Add(1)
		go func(id string, catalogPackage extensions.WorkspaceCatalogPackage) {
			defer wait.Done()
			writeErrors <- apply(ctx, manager, id, catalogPackage)
		}(workspaceID, value)
	}
	wait.Wait()
	close(writeErrors)
	for writeErr := range writeErrors {
		if writeErr != nil {
			return writeErr
		}
	}
	c, err := inspect(ctx, manager, "workspace-c", "plugin-x")
	if err != nil {
		return err
	}
	d, err := inspect(ctx, manager, "workspace-d", "plugin-x")
	if err != nil {
		return err
	}
	if c.AcquiredVersion != "1.0.0" || d.AcquiredVersion != "2.0.0" {
		return fmt.Errorf("concurrent workspace writes crossed versions: c=%s d=%s", c.AcquiredVersion, d.AcquiredVersion)
	}
	legacy, err := manager.CatalogPlan(ctx, "workspace-legacy", contracts.CatalogPlan{
		Items: []contracts.CatalogPlanItem{{
			Entry:              v2.Entry,
			Action:             "install",
			Conflicts:          []map[string]any{},
			MissingPermissions: []string{},
		}},
		Bindings: []contracts.ResourceBinding{},
	}, extensions.WorkspaceCatalogInput{
		Packages: []extensions.WorkspaceCatalogPackage{v2},
	})
	if err != nil {
		return err
	}
	if legacy.Items[0].Action != "mount" {
		return fmt.Errorf("legacy current version preview was %s", legacy.Items[0].Action)
	}
	caseOne := contracts.CatalogEntryRef{SourceID: "cases", Kind: "case", EntryID: "case-one", Revision: "case-rev-one"}
	caseTwo := contracts.CatalogEntryRef{SourceID: "cases", Kind: "case", EntryID: "case-two", Revision: "case-rev-two"}
	conflict, err := manager.CatalogPlan(ctx, "workspace-conflict", contracts.CatalogPlan{
		Items: []contracts.CatalogPlanItem{{
			Entry:              v2.Entry,
			Action:             "install",
			Conflicts:          []map[string]any{},
			MissingPermissions: []string{},
		}},
		Bindings: []contracts.ResourceBinding{},
	}, extensions.WorkspaceCatalogInput{
		Packages: []extensions.WorkspaceCatalogPackage{v2},
		Requirements: []extensions.WorkspacePluginRequirement{
			{PluginID: "plugin-x", Version: "1.0.0", Entry: caseOne},
			{PluginID: "plugin-x", Version: "2.0.0", Entry: caseTwo},
		},
	})
	if err != nil {
		return err
	}
	if len(conflict.Items[0].Conflicts) == 0 {
		return fmt.Errorf("conflicting Case requirements produced no conflict")
	}
	zSource := filepath.Join(packageRoot, "z")
	failureSource := filepath.Join(packageRoot, "failure")
	if err = writePlugin(zSource, "plugin-z", "1.0.0", "plugin-z"); err != nil {
		return err
	}
	if err = writePlugin(failureSource, "plugin-failure", "1.0.0", "plugin-x"); err != nil {
		return err
	}
	z := extensions.WorkspaceCatalogPackage{
		Entry: contracts.CatalogEntryRef{
			SourceID: "test-source",
			Kind:     "plugin",
			EntryID:  "plugin-z",
			Revision: "revision-z",
			Version:  "1.0.0",
		},
		PluginID: "plugin-z",
		Version:  "1.0.0",
		Source:   zSource,
	}
	broken := extensions.WorkspaceCatalogPackage{
		Entry: contracts.CatalogEntryRef{
			SourceID: "test-source",
			Kind:     "plugin",
			EntryID:  "plugin-failure",
			Revision: "revision-failure",
			Version:  "1.0.0",
		},
		PluginID: "plugin-failure",
		Version:  "1.0.0",
		Source:   failureSource,
	}
	_, failureErr := manager.CatalogApply(ctx, "workspace-failure", contracts.CatalogPlan{
		Items: []contracts.CatalogPlanItem{
			{Entry: z.Entry, Action: "install", Conflicts: []map[string]any{}, MissingPermissions: []string{}},
			{Entry: broken.Entry, Action: "install", Conflicts: []map[string]any{}, MissingPermissions: []string{}},
		},
		Bindings: []contracts.ResourceBinding{},
	}, []extensions.WorkspaceCatalogPackage{z, broken})
	if failureErr == nil {
		return fmt.Errorf("conflicting command install unexpectedly succeeded")
	}
	failureSelection, err := manager.WorkspaceSelection(ctx, "workspace-failure")
	if err != nil {
		return err
	}
	if len(failureSelection.Entries) != 0 {
		return fmt.Errorf("failed apply changed workspace selection")
	}
	if err = database.ResetRuntimeState(ctx); err != nil {
		return err
	}
	afterRuntimeReset, err := inspect(ctx, manager, "workspace-a", "plugin-x")
	if err != nil {
		return err
	}
	active, release, err := manager.Acquire("plugin-x")
	if err != nil {
		return err
	}
	defer release()
	output := result{
		Versions:          versions,
		A:                 a,
		B:                 b,
		AfterBDisable:     afterDisable,
		ConcurrentReads:   40,
		ConcurrentWrites:  2,
		LegacyPlan:        legacy,
		ConflictPlan:      conflict,
		GlobalActive:      active.Version,
		FailureError:      failureErr.Error(),
		FailureSelections: len(failureSelection.Entries),
		AfterRuntimeReset: afterRuntimeReset,
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(output)
}

func apply(ctx context.Context, manager extensions.Manager, workspaceID string, value extensions.WorkspaceCatalogPackage) error {
	_, err := manager.CatalogApply(ctx, workspaceID, contracts.CatalogPlan{
		Items: []contracts.CatalogPlanItem{{
			Entry:              value.Entry,
			Action:             "install",
			Conflicts:          []map[string]any{},
			MissingPermissions: []string{},
		}},
		Bindings: []contracts.ResourceBinding{},
	}, []extensions.WorkspaceCatalogPackage{value})
	return err
}

func inspect(ctx context.Context, manager extensions.Manager, workspaceID, entryID string) (workspaceResult, error) {
	entry, err := manager.ResolveWorkspace(ctx, workspaceID, entryID)
	if err != nil {
		return workspaceResult{}, err
	}
	installed, release, err := manager.AcquireWorkspace(ctx, workspaceID, entryID)
	if err != nil {
		return workspaceResult{}, err
	}
	defer release()
	return workspaceResult{
		ResolvedVersion: entry.Entry.Version,
		AcquiredVersion: installed.Version,
		Enabled:         entry.Enabled,
	}, nil
}

func createWorkspace(ctx context.Context, database *corestore.Store, root, workspaceID string, plugins []string) error {
	workspace := contracts.Workspace{
		WorkspaceID: workspaceID,
		Name:        workspaceID,
		Root:        filepath.Join(root, "workspaces", workspaceID),
		Apps:        map[string]string{},
		Plugins:     plugins,
		Policy:      map[string]any{},
		CreatedAt:   corestore.Now(),
	}
	return database.Put(ctx, "workspace", workspaceID, workspaceID, workspace)
}

func writePlugin(directory, id, version, command string) error {
	if err := os.MkdirAll(directory, 0700); err != nil {
		return err
	}
	manifest := map[string]any{
		"schemaVersion": 1,
		"id":            id,
		"name":          id,
		"version":       version,
		"kind":          "cli",
		"description":   "Workspace isolation fixture",
		"command":       command,
		"entrypoint":    "run.sh",
		"commands": []map[string]string{{
			"name":        command + " run",
			"description": "Run fixture",
		}},
	}
	body, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(directory, "vilox-plugin.json"), body, 0600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(directory, "run.sh"), []byte("#!/bin/sh\nexit 0\n"), 0700)
}
