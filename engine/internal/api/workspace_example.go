package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/orchestrator"
	"github.com/vilox-io/vilox/engine/internal/providers"
	"github.com/vilox-io/vilox/engine/internal/store"
)

func ensureExampleWorkspace(ctx context.Context, db *store.Store, payloadDir string, workspaces []json.RawMessage) (bool, error) {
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
	raw, err := source.ReadFile("example.json")
	if err != nil {
		return false, err
	}
	var example struct {
		Name string            `json:"name"`
		Case string            `json:"case"`
		Apps map[string]string `json:"apps"`
	}
	if err := contracts.DecodeJSON(raw, &example); err != nil {
		return false, err
	}
	casePath, err := orchestrator.NormalizeCasePath(source.Name(), example.Case)
	if err != nil || casePath != example.Case || !strings.HasPrefix(casePath, "cases/") {
		return false, errors.New("CASE_PATH_INVALID")
	}
	names := make(map[string]bool, len(workspaces))
	for _, row := range workspaces {
		var workspace contracts.Workspace
		if err := contracts.DecodeJSON(row, &workspace); err != nil {
			return false, err
		}
		if workspace.ExampleCase == casePath {
			return true, nil
		}
		names[workspace.Name] = true
	}
	example.Name = strings.TrimSpace(example.Name)
	if example.Name == "" {
		return false, errors.New("WORKSPACE_NAME_REQUIRED")
	}
	for _, platform := range []string{"android", "ios", "harmony"} {
		if !providers.ValidAppID(example.Apps[platform]) {
			return false, fmt.Errorf("APP_ID_INVALID: %s", platform)
		}
	}
	if err := validateExampleFiles(source.FS(), casePath); err != nil {
		return false, err
	}
	root, err := os.MkdirTemp(db.Root, "first-run-")
	if err != nil {
		return false, err
	}
	if err = os.CopyFS(root, source.FS()); err == nil {
		_, err = createWorkspace(ctx, db, map[string]any{
			"name": exampleWorkspaceName(example.Name, names),
			"root": root,
			"apps": example.Apps,
		}, casePath)
	}
	if err != nil {
		return false, errors.Join(err, os.RemoveAll(root))
	}
	return true, nil
}

func exampleWorkspaceName(name string, used map[string]bool) string {
	if !used[name] {
		return name
	}
	candidate := name + "（示例）"
	for index := 2; used[candidate]; index++ {
		candidate = fmt.Sprintf("%s（示例 %d）", name, index)
	}
	return candidate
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
