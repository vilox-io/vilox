package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"dev.vilox/engine/internal/api"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/publish"
	"dev.vilox/engine/internal/store"
)

func main() {
	repository := flag.String("repo", "", "GitLab repository URL")
	flag.Parse()
	if *repository == "" {
		fail(fmt.Errorf("PUBLISH_TARGET_REQUIRED"))
	}
	if err := run(context.Background(), *repository); err != nil {
		fail(err)
	}
}

func run(ctx context.Context, repository string) error {
	root, err := os.MkdirTemp("", "vilox-w2-publish-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	workspaceRoot := filepath.Join(root, "workspace")
	if err = os.MkdirAll(workspaceRoot, 0755); err != nil {
		return err
	}
	db, err := store.Open(filepath.Join(root, "state"))
	if err != nil {
		return err
	}
	defer db.Close()
	workspaceID := "workspace_w2_preview"
	err = db.Put(ctx, "workspace", workspaceID, workspaceID, contracts.Workspace{
		WorkspaceID: workspaceID,
		Name:        "w2 publish preview",
		Root:        workspaceRoot,
		Policy:      map[string]any{},
	})
	if err != nil {
		return err
	}
	pluginRoot := filepath.Join(root, "plugin")
	if err = os.MkdirAll(pluginRoot, 0755); err != nil {
		return err
	}
	err = os.WriteFile(filepath.Join(pluginRoot, "README.md"), []byte("W2 catalog.apply publish preview\n"), 0644)
	if err != nil {
		return err
	}
	input, err := publish.PluginDirectoryInput("w2-publish-preview", pluginRoot)
	if err != nil {
		return err
	}
	input.TargetSource = contracts.CatalogSource{
		SourceID:     "vilox-market-w2",
		Kind:         "vilox-native",
		Repository:   repository,
		Branch:       "main",
		ManifestPath: input.ManifestPath,
		Enabled:      true,
	}
	preview, err := api.PreviewPublishInput(ctx, &api.Server{Store: db}, workspaceID, input)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(preview)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
