package api

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/orchestrator"
	"github.com/vilox-io/vilox/engine/internal/providers"
	"github.com/vilox-io/vilox/engine/internal/store"
)

func ensureExampleWorkspace(ctx context.Context, db *store.Store, payloadDir string) (bool, error) {
	payload, err := os.OpenRoot(payloadDir)
	if err != nil {
		return false, err
	}
	defer payload.Close()
	source, err := payload.OpenRoot("examples/first-run")
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer source.Close()
	example, err := readExample(source)
	if err != nil {
		return false, err
	}
	// The bundled example is managed: the Engine copied its files into the
	// private tree, so removing the workspace may delete them outright.
	managed := managedWorkspaceRoot(db.Root)
	if err := os.MkdirAll(managed, 0700); err != nil {
		return false, err
	}
	root, err := os.MkdirTemp(managed, "first-run-")
	if err != nil {
		return false, err
	}
	if err = os.CopyFS(root, source.FS()); err == nil {
		var resolved string
		resolved, err = filepath.EvalSymlinks(root)
		if err == nil {
			_, err = putWorkspace(ctx, db, map[string]any{
				"name":  example.Name,
				"apps":  example.Apps,
				"appId": "lab",
			}, resolved, true, example.Case)
		}
	}
	if err != nil {
		return false, errors.Join(err, os.RemoveAll(root))
	}
	return true, nil
}

type exampleManifest struct {
	Name string            `json:"name"`
	Case string            `json:"case"`
	Apps map[string]string `json:"apps"`
}

func readExample(source *os.Root) (exampleManifest, error) {
	var example exampleManifest
	raw, err := source.ReadFile("example.json")
	if err != nil {
		return example, fmt.Errorf("EXAMPLE_MANIFEST_UNAVAILABLE: %w", err)
	}
	if err := contracts.DecodeJSON(raw, &example); err != nil {
		return example, fmt.Errorf("EXAMPLE_MANIFEST_INVALID: %w", err)
	}
	casePath, err := orchestrator.NormalizeCasePath(source.Name(), example.Case)
	if err != nil || casePath != example.Case || !strings.HasPrefix(casePath, "cases/") {
		return example, errors.New("CASE_PATH_INVALID")
	}
	example.Name = strings.TrimSpace(example.Name)
	if example.Name == "" || len(example.Apps) == 0 {
		return example, errors.New("EXAMPLE_WORKSPACE_INCOMPLETE")
	}
	for platform, app := range example.Apps {
		if (platform != "android" && platform != "ios" && platform != "harmony") || !providers.ValidAppID(app) {
			return example, fmt.Errorf("APP_ID_INVALID: %s", platform)
		}
	}
	return example, validateExampleFiles(source.FS(), casePath)
}

func validateExampleFiles(source fs.FS, casePath string) error {
	var hasCase, hasConfig, hasApp bool
	err := fs.WalkDir(source, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("EXAMPLE_FILE_TYPE_INVALID: %s", name)
		}
		switch {
		case name == casePath:
			hasCase = true
		case name == "vilox.config.ts":
			hasConfig = true
		case strings.HasPrefix(name, "apps/"):
			hasApp = true
		}
		return nil
	})
	if err != nil {
		return err
	}
	if !hasCase || !hasConfig || !hasApp {
		return errors.New("EXAMPLE_WORKSPACE_INCOMPLETE")
	}
	return nil
}
