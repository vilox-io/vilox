package protocolsource

import (
	"context"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/protodescriptor"
)

func TestUpdateClonesFetchesAndCompilesProtoDirectory(t *testing.T) {
	ctx := context.Background()
	repository := testRepository(t, map[string]string{
		"bilibili/alpha/alpha.proto": `syntax = "proto3";
package alpha;
import "bilibili/common/common.proto";
message Alpha { common.Common common = 1; }
`,
		"bilibili/common/common.proto": `syntax = "proto3";
package common;
message Common { string value = 1; }
`,
		"outside/ignored.proto": `syntax = "proto3";
package ignored;
message Ignored { string value = 1; }
`,
	})
	manager, pluginID := testManager(t, repository)

	source, err := manager.Update(ctx, "bapis", "master")
	if err != nil {
		t.Fatal(err)
	}
	if source.State != "ready" || source.SourceID != "bapis" || source.PluginID != pluginID || source.Commit == "" || source.CompiledAt == "" {
		t.Fatalf("source = %#v", source)
	}
	if strings.Join(source.Branches, ",") != "master" {
		t.Fatalf("branches = %#v", source.Branches)
	}
	list, err := manager.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].State != "ready" || list[0].Commit != source.Commit || strings.Join(list[0].Branches, ",") != "master" {
		t.Fatalf("list = %#v", list)
	}
	root := manager.Root
	report(t, filepath.Join(root, pluginID, "bapis.git"), filepath.Join(root, pluginID, "bapis.json"), filepath.Join(root, pluginID, "descriptors", source.Commit+".desc"))
	current, err := manager.Current(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if current.Commits["bapis"] != source.Commit {
		t.Fatalf("current = %#v", current)
	}
	raw, err := base64.StdEncoding.DecodeString(current.Base64)
	if err != nil {
		t.Fatal(err)
	}
	files, err := protodescriptor.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := files.FindDescriptorByName("alpha.Alpha"); err != nil {
		t.Fatal(err)
	}
	if _, err := files.FindDescriptorByName("ignored.Ignored"); err == nil {
		t.Fatal("compiled proto outside the declared directory")
	}
	message, err := manager.DescriptorForMessage(ctx, "alpha.Alpha")
	if err != nil {
		t.Fatal(err)
	}
	messageRaw, err := base64.StdEncoding.DecodeString(message)
	if err != nil {
		t.Fatal(err)
	}
	messageFiles, err := protodescriptor.Parse(messageRaw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := messageFiles.FindDescriptorByName("alpha.Alpha"); err != nil {
		t.Fatal(err)
	}
	if _, err := messageFiles.FindDescriptorByName("common.Common"); err != nil {
		t.Fatalf("import dependency missing: %v", err)
	}
	if _, err := messageFiles.FindDescriptorByName("ignored.Ignored"); err == nil {
		t.Fatal("message subset includes unrelated proto")
	}

	if err := os.WriteFile(filepath.Join(repository, "bilibili/common/common.proto"), []byte(`syntax = "proto3";
package common;
message Common { string value = 1; }
message Extra { string value = 1; }
`), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, repository, "add", ".")
	git(t, repository, "commit", "-m", "update")
	git(t, repository, "branch", "dev")
	updated, err := manager.Update(ctx, "bapis", "master")
	if err != nil {
		t.Fatal(err)
	}
	if updated.State != "ready" || updated.Commit == source.Commit {
		t.Fatalf("updated = %#v", updated)
	}
	if strings.Join(updated.Branches, ",") != "dev,master" {
		t.Fatalf("branches = %#v", updated.Branches)
	}
}

func TestUpdateReportsCompilePosition(t *testing.T) {
	ctx := context.Background()
	repository := testRepository(t, map[string]string{
		"bilibili/good.proto": `syntax = "proto3";
package good;
message Good { string value = 1; }
`,
	})
	manager, _ := testManager(t, repository)
	if _, err := manager.Update(ctx, "bapis", "master"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repository, "bilibili/broken.proto"), []byte(`syntax = "proto3";
package broken;
message Broken { string value = ; }
`), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, repository, "add", ".")
	git(t, repository, "commit", "-m", "broken")
	source, err := manager.Update(ctx, "bapis", "master")
	if err != nil {
		t.Fatal(err)
	}
	if source.State != "failed" || !strings.HasSuffix(source.Error.File, "broken.proto") || source.Error.Line != 3 || source.Error.Message == "" {
		t.Fatalf("source = %#v", source)
	}
}

// TestLocalBapisCompile is the explicit local integration run. It is skipped
// unless a local bapis repository URL is supplied.
func TestLocalBapisCompile(t *testing.T) {
	repository := os.Getenv("VILOX_BAPIS_REPOSITORY")
	if repository == "" {
		t.Skip("VILOX_BAPIS_REPOSITORY is not set")
	}
	manager, _ := testManager(t, repository)
	started := time.Now()
	source, err := manager.Update(context.Background(), "bapis", "master")
	elapsed := time.Since(started)
	if err != nil {
		t.Fatal(err)
	}
	if source.State != "ready" {
		t.Fatalf("source = %#v", source)
	}
	info, err := os.Stat(filepath.Join(manager.Root, source.PluginID, "descriptors", source.Commit+".desc"))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("bapis master %s compiled in %s, descriptor=%d bytes", source.Commit, elapsed, info.Size())
	if message := os.Getenv("VILOX_BAPIS_MESSAGE"); message != "" {
		subset, err := manager.DescriptorForMessage(context.Background(), message)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := base64.StdEncoding.DecodeString(subset)
		if err != nil || len(raw) == 0 {
			t.Fatalf("message %s subset error=%v size=%d", message, err, len(raw))
		}
		if _, err := protodescriptor.Parse(raw); err != nil {
			t.Fatal(err)
		}
		t.Logf("message %s subset=%d bytes", message, len(raw))
	}
}

func testManager(t *testing.T, repository string) (*Manager, string) {
	t.Helper()
	pluginRoot := t.TempDir()
	packageRoot := t.TempDir()
	manifest := `{
  "schemaVersion": 1,
  "id": "vilox-test-plugin",
  "name": "Protocol source test",
  "version": "1.0.0",
  "kind": "cli",
  "command": "protocol-test",
  "entrypoint": "run.sh",
  "commands": [{"name": "probe", "description": "test"}],
  "descriptorSources": [{"id":"bapis","name":"bapis","repository":"` + repository + `","defaultBranch":"master","directory":"bilibili"}]
}`
	if err := os.WriteFile(filepath.Join(packageRoot, "vilox-plugin.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(packageRoot, "run.sh"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	plugins := extensions.Manager{Root: pluginRoot, Kind: "cli"}
	if _, err := plugins.Install(context.Background(), packageRoot, nil); err != nil {
		t.Fatal(err)
	}
	return New(t.TempDir(), plugins), "vilox-test-plugin"
}

func testRepository(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	git(t, root, "init", "-b", "master")
	git(t, root, "config", "user.email", "test@example.com")
	git(t, root, "config", "user.name", "test")
	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git(t, root, "add", ".")
	git(t, root, "commit", "-m", "initial")
	return root
}

func git(t *testing.T, directory string, args ...string) {
	t.Helper()
	command := exec.Command("git", append([]string{"-C", directory}, args...)...)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
}

func report(t *testing.T, paths ...string) {
	t.Helper()
	for _, name := range paths {
		if info, err := os.Stat(name); err != nil {
			t.Fatalf("%s: %v", name, err)
		} else if info.Size() == 0 {
			t.Fatalf("%s is empty", name)
		}
	}
}
