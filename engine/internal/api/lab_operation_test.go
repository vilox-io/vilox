package api

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/authz"
	"github.com/vilox-io/vilox/engine/internal/orchestrator"
	"github.com/vilox-io/vilox/engine/internal/store"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

const labTestCaseSource = "// custom user case\nexport {};\n"

type labTestArchiveSpec struct {
	platform string
	appID    string
	artifact string
}

type labTestRelease struct {
	server   *httptest.Server
	mu       sync.Mutex
	requests []string
}

func (r *labTestRelease) recordedRequests() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string{}, r.requests...)
}

func archiveConfig(platform, appID, artifact string) string {
	var block string
	switch platform {
	case "android":
		block = fmt.Sprintf("    android: { id, artifact: { simulator: '%s' } },", jsSingleQuoted(artifact))
	case "ios":
		block = fmt.Sprintf("    ios: { id, artifact: { simulator: '%s' } },", jsSingleQuoted(artifact))
	case "harmony":
		block = fmt.Sprintf("    harmony: {\n      id,\n      abilityName: 'EntryAbility',\n      launchType: 'singleton',\n      artifact: { simulator: '%s' },\n    },", jsSingleQuoted(artifact))
	}
	return fmt.Sprintf("import { defineConfig } from '@vilox/test';\n\nconst id = '%s';\n\nexport default defineConfig({\n  app: {\n%s\n  },\n});\n", jsSingleQuoted(appID), block)
}

func makeLabTestArchive(t *testing.T, spec labTestArchiveSpec) ([]byte, labReleaseArchive) {
	t.Helper()
	example, err := encodeLabJSON(labExampleDocument{
		Name: labWorkspaceName,
		Case: labExampleCase,
		Apps: map[string]string{spec.platform: spec.appID},
	})
	if err != nil {
		t.Fatalf("encode archive example: %v", err)
	}
	var buffer bytes.Buffer
	gzipWriter := gzip.NewWriter(&buffer)
	tarWriter := tar.NewWriter(gzipWriter)
	addFile := func(name string, data []byte) {
		t.Helper()
		header := &tar.Header{
			Name:     spec.platform + "/" + name,
			Mode:     0644,
			Size:     int64(len(data)),
			Typeflag: tar.TypeReg,
		}
		if err := tarWriter.WriteHeader(header); err != nil {
			t.Fatalf("write archive header %s: %v", name, err)
		}
		if _, err := tarWriter.Write(data); err != nil {
			t.Fatalf("write archive file %s: %v", name, err)
		}
	}
	addFile(labExampleManifest, example)
	addFile(labExampleConfig, []byte(archiveConfig(spec.platform, spec.appID, spec.artifact)))
	addFile(labExampleCase, []byte(labTestCaseSource))
	artifactData := []byte("archived-" + spec.platform + "-" + spec.artifact)
	if spec.platform == "ios" {
		addFile(spec.artifact+"/Info.plist", artifactData)
	} else {
		addFile(spec.artifact, artifactData)
	}
	if err := tarWriter.Close(); err != nil {
		t.Fatalf("close archive tar: %v", err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatalf("close archive gzip: %v", err)
	}
	raw := buffer.Bytes()
	sum := sha256.Sum256(raw)
	return raw, labReleaseArchive{
		Name:   spec.platform + ".tar.gz",
		Format: "tar.gz",
		Root:   spec.platform,
		Size:   int64(len(raw)),
		SHA256: hex.EncodeToString(sum[:]),
	}
}

func newLabTestRelease(t *testing.T, version string, specs ...labTestArchiveSpec) *labTestRelease {
	t.Helper()
	release := &labTestRelease{}
	assets := map[string][]byte{}
	metadata := labReleaseMetadata{
		SchemaVersion: 1,
		Version:       version,
		Tag:           "lab-v" + version,
		Platforms:     map[string]labReleasePlatform{},
	}
	for _, spec := range specs {
		var meta labReleasePlatform
		meta.Platform = spec.platform
		meta.Kind = "simulator"
		meta.AppID = spec.appID
		meta.Workspace = labReleaseWorkspace{
			Name:     labWorkspaceName,
			Manifest: labExampleManifest,
			Config:   labExampleConfig,
			Case:     labExampleCase,
		}
		meta.Artifact = spec.artifact
		raw, archive := makeLabTestArchive(t, spec)
		meta.Archive = archive
		metadata.Platforms[spec.platform] = meta
		assets["/"+archive.Name] = raw
	}
	metadataRaw, err := encodeLabJSON(metadata)
	if err != nil {
		t.Fatalf("encode release metadata: %v", err)
	}
	release.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		release.mu.Lock()
		release.requests = append(release.requests, r.URL.Path)
		release.mu.Unlock()
		if r.URL.Path == "/release.json" {
			_, _ = w.Write(metadataRaw)
			return
		}
		if raw, ok := assets[r.URL.Path]; ok {
			_, _ = w.Write(raw)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(release.server.Close)
	t.Setenv("VILOX_LAB_RELEASE_BASE", release.server.URL)
	return release
}

func (r *labTestRelease) archiveRequests() []string {
	requests := r.recordedRequests()
	out := []string{}
	for _, request := range requests {
		if strings.HasSuffix(request, ".tar.gz") {
			out = append(out, strings.TrimPrefix(request, "/"))
		}
	}
	return out
}

func newLabTestServer(t *testing.T) *Server {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open state store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatalf("node unavailable for worker TypeScript AST: %v", err)
	}
	_, current, _, _ := runtime.Caller(0)
	bootstrap := filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(current)))), "worker", "dist", "runner.js")
	if _, err := os.Stat(bootstrap); err != nil {
		t.Fatalf("worker not built at %s; run npm run -s build in worker first: %v", bootstrap, err)
	}
	orch := &orchestrator.Orchestrator{Workers: &workersup.Supervisor{Node: node, Bootstrap: bootstrap}}
	return &Server{Store: db, Orchestrator: orch}
}

func seedLabWorkspace(t *testing.T, server *Server, appID string, apps map[string]string, files map[string][]byte, record *labInstallRecord) contracts.Workspace {
	t.Helper()
	managed := managedWorkspaceRoot(server.Store.Root)
	if err := os.MkdirAll(managed, 0700); err != nil {
		t.Fatalf("create managed root: %v", err)
	}
	root, err := os.MkdirTemp(managed, "lab-test-")
	if err != nil {
		t.Fatalf("create managed lab root: %v", err)
	}
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatalf("chmod managed lab root: %v", err)
	}
	for relative, data := range files {
		target := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			t.Fatalf("create directory for %s: %v", relative, err)
		}
		if err := os.WriteFile(target, data, 0644); err != nil {
			t.Fatalf("write %s: %v", relative, err)
		}
	}
	if record != nil {
		raw, err := renderLabInstallRecord(*record)
		if err != nil {
			t.Fatalf("render install record: %v", err)
		}
		target := filepath.Join(root, filepath.FromSlash(labInstallRecordPath))
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			t.Fatalf("create record directory: %v", err)
		}
		if err := os.WriteFile(target, raw, 0600); err != nil {
			t.Fatalf("write install record: %v", err)
		}
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve lab root: %v", err)
	}
	workspace, err := putWorkspace(context.Background(), server.Store, map[string]any{
		"name":  labWorkspaceName,
		"appId": appID,
		"apps":  apps,
	}, resolved, true, labExampleCase)
	if err != nil {
		t.Fatalf("put lab workspace: %v", err)
	}
	return workspace
}

func testLabInstallRecord(version string, platforms ...string) labInstallRecord {
	record := labInstallRecord{
		Version:   version,
		Tag:       "lab-v" + version,
		Case:      labExampleCase,
		Platforms: map[string]labInstalledPlatform{},
	}
	for _, platform := range platforms {
		entry := labInstalledPlatform{AppID: "dev.vilox.fixture"}
		switch platform {
		case "android":
			entry.Artifact = "apps/existing-android.apk"
		case "ios":
			entry.Artifact = "apps/FixtureApp.app"
		case "harmony":
			entry.Artifact = "apps/existing-harmony.hap"
		}
		record.Platforms[platform] = entry
	}
	return record
}

func setOldFileModTime(t *testing.T, relative, root string) time.Time {
	t.Helper()
	old := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(filepath.Join(root, filepath.FromSlash(relative)), old, old); err != nil {
		t.Fatalf("set old modtime for %s: %v", relative, err)
	}
	return old
}

func assertFileUnchanged(t *testing.T, relative, root string, want []byte, old time.Time) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(relative))
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", relative, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s content changed:\n%s", relative, got)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", relative, err)
	}
	if !info.ModTime().Equal(old) {
		t.Fatalf("%s was rewritten: modtime %s, want %s", relative, info.ModTime(), old)
	}
}

func labInstallViaDispatch(t *testing.T, server *Server, workspaceID string, params map[string]any) contracts.LabInstallResult {
	t.Helper()
	raw, err := server.dispatch(context.Background(), authz.Operator(), contracts.APIRequest{
		Method:      "lab.install",
		WorkspaceID: workspaceID,
		Params:      params,
	})
	if err != nil {
		t.Fatalf("lab.install: %v", err)
	}
	result, ok := raw.(contracts.LabInstallResult)
	if !ok {
		t.Fatalf("lab.install result type = %T", raw)
	}
	return result
}

func listWorkspacesViaDispatch(t *testing.T, server *Server) []contracts.Workspace {
	t.Helper()
	raw, err := server.dispatch(context.Background(), authz.Operator(), contracts.APIRequest{
		Method: "workspace.list",
		Params: map[string]any{},
	})
	if err != nil {
		t.Fatalf("workspace.list: %v", err)
	}
	workspaces, ok := raw.([]contracts.Workspace)
	if !ok {
		t.Fatalf("workspace.list result type = %T", raw)
	}
	return workspaces
}

func listedWorkspace(t *testing.T, workspaces []contracts.Workspace, workspaceID string) contracts.Workspace {
	t.Helper()
	for _, workspace := range workspaces {
		if workspace.WorkspaceID == workspaceID {
			return workspace
		}
	}
	t.Fatalf("workspace %s missing from list %#v", workspaceID, workspaces)
	return contracts.Workspace{}
}

func TestLabInstallMergesUserEditsWhenAddingPlatform(t *testing.T) {
	release := newLabTestRelease(t, "1.0.0", labTestArchiveSpec{
		platform: "ios",
		appID:    "dev.vilox.fixture",
		artifact: "apps/lab-ios.app",
	})
	server := newLabTestServer(t)
	existingArtifact := []byte("existing android artifact")
	customCase := []byte("// user edited first-run case\nexport default 1;\n")
	runsFile := []byte("existing run evidence")
	customExample := []byte(`{
  "name": "My Lab",
  "case": "cases/first-run.vilox.ts",
  "note": "keep this user field",
  "apps": {
    "android": "dev.vilox.fixture",
    "android:simulator": "com.example.sim"
  }
}
`)
	customConfig := []byte("import { defineConfig } from '@vilox/test';\n\nconst id = 'dev.vilox.fixture';\n\n// user config note\nexport default defineConfig({\n  run: { timeoutMs: 12345 },\n  app: {\n    android: {\n      id,\n      artifact: { simulator: 'apps/existing-android.apk' },\n      webviewPort: 9222,\n    },\n  },\n});\n")
	record := testLabInstallRecord("1.0.0", "android")
	workspace := seedLabWorkspace(t, server, labApplicationID, map[string]string{
		"android":           "dev.vilox.fixture",
		"android:simulator": "com.example.sim",
	}, map[string][]byte{
		"apps/existing-android.apk": existingArtifact,
		labExampleManifest:          customExample,
		labExampleConfig:            customConfig,
		labExampleCase:              customCase,
		"runs/keep/result.json":     runsFile,
	}, &record)
	oldArtifact := setOldFileModTime(t, "apps/existing-android.apk", workspace.Root)
	oldCase := setOldFileModTime(t, labExampleCase, workspace.Root)
	oldRun := setOldFileModTime(t, "runs/keep/result.json", workspace.Root)

	result := labInstallViaDispatch(t, server, workspace.WorkspaceID, map[string]any{
		"platforms": []string{"ios"},
	})
	if result.Version != "1.0.0" {
		t.Fatalf("installed version = %q, want 1.0.0", result.Version)
	}
	if got := strings.Join(result.Platforms, ","); got != "android,ios" {
		t.Fatalf("platforms = %s, want android,ios", got)
	}
	if got := strings.Join(release.archiveRequests(), ","); got != "ios.tar.gz" {
		t.Fatalf("archive downloads = %s, want only ios.tar.gz", got)
	}
	assertFileUnchanged(t, "apps/existing-android.apk", workspace.Root, existingArtifact, oldArtifact)
	assertFileUnchanged(t, labExampleCase, workspace.Root, customCase, oldCase)
	assertFileUnchanged(t, "runs/keep/result.json", workspace.Root, runsFile, oldRun)

	if result.Workspace.AppID != labApplicationID {
		t.Fatalf("appId = %q, want %q", result.Workspace.AppID, labApplicationID)
	}
	if result.Workspace.Apps["android"] != "dev.vilox.fixture" ||
		result.Workspace.Apps["ios"] != "dev.vilox.fixture" ||
		result.Workspace.Apps["android:simulator"] != "com.example.sim" {
		t.Fatalf("workspace apps not merged: %#v", result.Workspace.Apps)
	}

	exampleRaw, err := os.ReadFile(filepath.Join(workspace.Root, labExampleManifest))
	if err != nil {
		t.Fatalf("read merged example: %v", err)
	}
	var example map[string]any
	if err := json.Unmarshal(exampleRaw, &example); err != nil {
		t.Fatalf("decode merged example: %v", err)
	}
	if example["name"] != "My Lab" || example["note"] != "keep this user field" {
		t.Fatalf("example user fields lost: %#v", example)
	}
	apps, ok := example["apps"].(map[string]any)
	if !ok || apps["android"] != "dev.vilox.fixture" || apps["ios"] != "dev.vilox.fixture" ||
		apps["android:simulator"] != "com.example.sim" {
		t.Fatalf("example apps not merged: %#v", example["apps"])
	}

	configRaw, err := os.ReadFile(filepath.Join(workspace.Root, labExampleConfig))
	if err != nil {
		t.Fatalf("read merged config: %v", err)
	}
	config := string(configRaw)
	for _, want := range []string{"// user config note", "timeoutMs: 12345", "webviewPort: 9222", "existing-android.apk", "ios:", "apps/lab-ios.app"} {
		if !strings.Contains(config, want) {
			t.Fatalf("merged config missing %q:\n%s", want, config)
		}
	}
	if _, err := os.Stat(filepath.Join(workspace.Root, "apps/lab-ios.app/Info.plist")); err != nil {
		t.Fatalf("ios artifact not installed: %v", err)
	}
}

func TestLabInstallCreatesSingleManagedLabWorkspace(t *testing.T) {
	release := newLabTestRelease(t, "3.0.0",
		labTestArchiveSpec{platform: "android", appID: "dev.vilox.fixture", artifact: "apps/lab-android.apk"},
		labTestArchiveSpec{platform: "harmony", appID: "dev.vilox.fixture", artifact: "apps/lab-harmony.hap"},
	)
	server := newLabTestServer(t)
	result := labInstallViaDispatch(t, server, "", map[string]any{
		"platforms": []string{"harmony", "android"},
	})
	if result.Version != "3.0.0" || result.Tag != "lab-v3.0.0" {
		t.Fatalf("fresh install version = %q / %q", result.Version, result.Tag)
	}
	if got := strings.Join(result.Platforms, ","); got != "android,harmony" {
		t.Fatalf("fresh install platforms = %s", got)
	}
	if !result.Workspace.Managed || result.Workspace.ExampleCase != labExampleCase ||
		result.Workspace.AppID != labApplicationID {
		t.Fatalf("fresh install workspace = %#v", result.Workspace)
	}
	if result.Workspace.Apps["android"] != "dev.vilox.fixture" ||
		result.Workspace.Apps["harmony"] != "dev.vilox.fixture" {
		t.Fatalf("fresh install apps = %#v", result.Workspace.Apps)
	}
	if got := strings.Join(release.archiveRequests(), ","); got != "android.tar.gz,harmony.tar.gz" {
		t.Fatalf("fresh install archives = %s", got)
	}
	workspaces, err := server.Store.List(context.Background(), "workspace", "")
	if err != nil {
		t.Fatalf("list workspaces: %v", err)
	}
	if len(workspaces) != 1 {
		t.Fatalf("fresh install created %d workspaces, want 1", len(workspaces))
	}
	record, found, err := readLabInstallRecord(result.Workspace.Root)
	if err != nil || !found || record.Version != "3.0.0" || len(record.Platforms) != 2 {
		t.Fatalf("fresh install record: found=%v record=%#v err=%v", found, record, err)
	}
	configRaw, err := os.ReadFile(filepath.Join(result.Workspace.Root, labExampleConfig))
	if err != nil {
		t.Fatalf("read fresh config: %v", err)
	}
	if !strings.Contains(string(configRaw), "android:") ||
		!strings.Contains(string(configRaw), "harmony:") ||
		!strings.Contains(string(configRaw), "apps/lab-android.apk") ||
		!strings.Contains(string(configRaw), "apps/lab-harmony.hap") {
		t.Fatalf("fresh config missing platform entries:\n%s", configRaw)
	}
}

func TestLabInstallLegacyWorkspaceWithoutRecordAddsOnlyRequestedPlatform(t *testing.T) {
	release := newLabTestRelease(t, "1.1.0", labTestArchiveSpec{
		platform: "ios",
		appID:    "dev.vilox.fixture",
		artifact: "apps/lab-ios.app",
	})
	server := newLabTestServer(t)
	existingArtifact := []byte("legacy android artifact")
	customCase := []byte("// legacy custom case\n")
	customExample := []byte(`{
  "name": "Legacy Lab",
  "case": "cases/first-run.vilox.ts",
  "apps": { "android": "dev.vilox.fixture" }
}
`)
	customConfig := []byte("import { defineConfig } from '@vilox/test';\n\nconst id = 'dev.vilox.fixture';\n\nexport default defineConfig({\n  app: {\n    android: {\n      id,\n      artifact: { simulator: 'apps/legacy-android.apk' },\n      webviewPort: 9333,\n    },\n  },\n});\n")
	workspace := seedLabWorkspace(t, server, labApplicationID, map[string]string{
		"android": "dev.vilox.fixture",
	}, map[string][]byte{
		"apps/legacy-android.apk": existingArtifact,
		labExampleManifest:        customExample,
		labExampleConfig:          customConfig,
		labExampleCase:            customCase,
		"runs/legacy/run.json":    []byte("legacy run"),
	}, nil)
	oldArtifact := setOldFileModTime(t, "apps/legacy-android.apk", workspace.Root)
	oldCase := setOldFileModTime(t, labExampleCase, workspace.Root)
	oldRun := setOldFileModTime(t, "runs/legacy/run.json", workspace.Root)

	result := labInstallViaDispatch(t, server, workspace.WorkspaceID, map[string]any{
		"platforms": []string{"ios"},
	})
	if got := strings.Join(release.archiveRequests(), ","); got != "ios.tar.gz" {
		t.Fatalf("legacy add downloaded %s, want only ios.tar.gz", got)
	}
	if result.Version != "" || result.Tag != "" {
		t.Fatalf("legacy mixed Lab reported fabricated version %q / %q", result.Version, result.Tag)
	}
	if result.Workspace.ExampleVersion != "" {
		t.Fatalf("legacy mixed Lab fabricated workspace source version %q", result.Workspace.ExampleVersion)
	}
	if got := strings.Join(result.Platforms, ","); got != "android,ios" {
		t.Fatalf("platforms = %s, want android,ios", got)
	}
	assertFileUnchanged(t, "apps/legacy-android.apk", workspace.Root, existingArtifact, oldArtifact)
	assertFileUnchanged(t, labExampleCase, workspace.Root, customCase, oldCase)
	assertFileUnchanged(t, "runs/legacy/run.json", workspace.Root, []byte("legacy run"), oldRun)
	if _, err := os.Stat(filepath.Join(workspace.Root, filepath.FromSlash(labInstallRecordPath))); !os.IsNotExist(err) {
		t.Fatalf("legacy incremental add fabricated install record: %v", err)
	}
	configRaw, err := os.ReadFile(filepath.Join(workspace.Root, labExampleConfig))
	if err != nil {
		t.Fatalf("read merged config: %v", err)
	}
	if !strings.Contains(string(configRaw), "webviewPort: 9333") ||
		!strings.Contains(string(configRaw), "apps/legacy-android.apk") ||
		!strings.Contains(string(configRaw), "apps/lab-ios.app") {
		t.Fatalf("legacy config not merged:\n%s", configRaw)
	}
	exampleRaw, err := os.ReadFile(filepath.Join(workspace.Root, labExampleManifest))
	if err != nil {
		t.Fatalf("read merged example: %v", err)
	}
	if !strings.Contains(string(exampleRaw), `"Legacy Lab"`) ||
		!strings.Contains(string(exampleRaw), `"ios": "dev.vilox.fixture"`) {
		t.Fatalf("legacy example not merged:\n%s", exampleRaw)
	}
	if result.Workspace.Apps["android"] != "dev.vilox.fixture" || result.Workspace.Apps["ios"] != "dev.vilox.fixture" {
		t.Fatalf("legacy workspace apps not merged: %#v", result.Workspace.Apps)
	}

	second := labInstallViaDispatch(t, server, workspace.WorkspaceID, map[string]any{
		"platforms": []string{"ios"},
	})
	if got := strings.Join(release.archiveRequests(), ","); got != "ios.tar.gz" {
		t.Fatalf("repeat ready install downloaded %s", got)
	}
	if second.Version != "" || strings.Join(second.Platforms, ",") != "android,ios" {
		t.Fatalf("repeat ready install changed state: %#v", second)
	}
	if second.Workspace.ExampleVersion != "" {
		t.Fatalf("repeat legacy install fabricated workspace source version %q", second.Workspace.ExampleVersion)
	}
	listed := listedWorkspace(t, listWorkspacesViaDispatch(t, server), workspace.WorkspaceID)
	if listed.ExampleVersion != "" {
		t.Fatalf("legacy workspace list fabricated source version %q", listed.ExampleVersion)
	}
	raw, err := json.Marshal(listed)
	if err != nil {
		t.Fatalf("marshal legacy workspace: %v", err)
	}
	if bytes.Contains(raw, []byte(`"exampleVersion"`)) {
		t.Fatalf("legacy workspace JSON contains exampleVersion: %s", raw)
	}
}

func TestLabInstallExplicitVersionReplacesWholeLegacyLab(t *testing.T) {
	release := newLabTestRelease(t, "2.0.0",
		labTestArchiveSpec{platform: "android", appID: "dev.vilox.fixture", artifact: "apps/lab-android-v2.apk"},
		labTestArchiveSpec{platform: "ios", appID: "dev.vilox.fixture", artifact: "apps/lab-ios-v2.app"},
	)
	server := newLabTestServer(t)
	customConfig := []byte("import { defineConfig } from '@vilox/test';\n\nconst id = 'dev.vilox.fixture';\n\nexport default defineConfig({\n  app: {\n    android: {\n      id,\n      artifact: { simulator: 'apps/legacy-android.apk' },\n      webviewPort: 9444,\n    },\n  },\n});\n")
	workspace := seedLabWorkspace(t, server, labApplicationID, map[string]string{
		"android": "dev.vilox.fixture",
	}, map[string][]byte{
		"apps/legacy-android.apk": []byte("legacy android"),
		labExampleManifest:        []byte(`{"name":"Lab","case":"cases/first-run.vilox.ts","apps":{"android":"dev.vilox.fixture"}}`),
		labExampleConfig:          customConfig,
		labExampleCase:            []byte("// old case\n"),
	}, nil)

	result := labInstallViaDispatch(t, server, workspace.WorkspaceID, map[string]any{
		"platforms": []string{"ios"},
		"version":   "2.0.0",
	})
	if result.Version != "2.0.0" {
		t.Fatalf("version = %q, want 2.0.0", result.Version)
	}
	if got := strings.Join(release.archiveRequests(), ","); got != "android.tar.gz,ios.tar.gz" {
		t.Fatalf("explicit version update downloaded %s, want both installed and requested platforms", got)
	}
	record, found, err := readLabInstallRecord(workspace.Root)
	if err != nil || !found {
		t.Fatalf("read upgraded record: found=%v err=%v", found, err)
	}
	if record.Version != "2.0.0" || len(record.Platforms) != 2 {
		t.Fatalf("upgraded record = %#v", record)
	}
	configRaw, err := os.ReadFile(filepath.Join(workspace.Root, labExampleConfig))
	if err != nil {
		t.Fatalf("read upgraded config: %v", err)
	}
	config := string(configRaw)
	if !strings.Contains(config, "webviewPort: 9444") ||
		!strings.Contains(config, "apps/lab-android-v2.apk") ||
		!strings.Contains(config, "apps/lab-ios-v2.app") {
		t.Fatalf("explicit version config not updated correctly:\n%s", config)
	}
	if got, err := os.ReadFile(filepath.Join(workspace.Root, "apps/lab-android-v2.apk")); err != nil ||
		!bytes.Equal(got, []byte("archived-android-apps/lab-android-v2.apk")) {
		t.Fatalf("android v2 artifact mismatch: %v %q", err, got)
	}
	caseRaw, err := os.ReadFile(filepath.Join(workspace.Root, labExampleCase))
	if err != nil || string(caseRaw) != labTestCaseSource {
		t.Fatalf("explicit version did not update case: %v %q", err, caseRaw)
	}
}

func TestLabInstallNoDownloadRepairsWorkspaceProjection(t *testing.T) {
	server := newLabTestServer(t)
	requests := 0
	release := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		http.Error(w, "unexpected download", http.StatusInternalServerError)
	}))
	t.Cleanup(release.Close)
	t.Setenv("VILOX_LAB_RELEASE_BASE", release.URL)

	record := testLabInstallRecord("1.0.0", "android")
	workspace := seedLabWorkspace(t, server, "other", map[string]string{
		"android":           "com.wrong.app",
		"android:simulator": "dev.vilox.fixture.sim",
	}, map[string][]byte{
		"apps/existing-android.apk": []byte("android artifact"),
		labExampleManifest:          []byte(`{"name":"Lab","case":"cases/first-run.vilox.ts","apps":{"android":"dev.vilox.fixture"}}`),
		labExampleConfig:            []byte(archiveConfig("android", "dev.vilox.fixture", "apps/existing-android.apk")),
		labExampleCase:              []byte(labTestCaseSource),
	}, &record)
	oldExample := setOldFileModTime(t, labExampleManifest, workspace.Root)
	oldConfig := setOldFileModTime(t, labExampleConfig, workspace.Root)
	oldCase := setOldFileModTime(t, labExampleCase, workspace.Root)

	result := labInstallViaDispatch(t, server, workspace.WorkspaceID, map[string]any{
		"platforms": []string{"android"},
	})
	if requests != 0 {
		t.Fatalf("no-download repair fetched release %d times", requests)
	}
	if result.Workspace.AppID != labApplicationID {
		t.Fatalf("appId = %q, want %q", result.Workspace.AppID, labApplicationID)
	}
	if result.Workspace.Apps["android"] != "dev.vilox.fixture" ||
		result.Workspace.Apps["android:simulator"] != "dev.vilox.fixture.sim" {
		t.Fatalf("apps not repaired: %#v", result.Workspace.Apps)
	}
	persisted, err := server.workspace(context.Background(), workspace.WorkspaceID)
	if err != nil {
		t.Fatalf("load persisted workspace: %v", err)
	}
	if persisted.AppID != labApplicationID || persisted.Apps["android"] != "dev.vilox.fixture" ||
		persisted.Apps["android:simulator"] != "dev.vilox.fixture.sim" {
		t.Fatalf("repaired projection not persisted: %#v", persisted.Apps)
	}
	assertFileUnchanged(t, labExampleManifest, workspace.Root, []byte(`{"name":"Lab","case":"cases/first-run.vilox.ts","apps":{"android":"dev.vilox.fixture"}}`), oldExample)
	assertFileUnchanged(t, labExampleConfig, workspace.Root, []byte(archiveConfig("android", "dev.vilox.fixture", "apps/existing-android.apk")), oldConfig)
	assertFileUnchanged(t, labExampleCase, workspace.Root, []byte(labTestCaseSource), oldCase)
}

func TestApplyLabWorkspaceUpdateRollsBackFilesWhenStoreWriteFails(t *testing.T) {
	server := newLabTestServer(t)
	originalArtifact := []byte("original artifact")
	originalExample := []byte(`{"name":"Lab","case":"cases/first-run.vilox.ts","apps":{"android":"dev.vilox.fixture"}}`)
	originalConfig := []byte(archiveConfig("android", "dev.vilox.fixture", "apps/existing-android.apk"))
	originalCase := []byte(labTestCaseSource)
	workspace := seedLabWorkspace(t, server, labApplicationID, map[string]string{
		"android": "dev.vilox.fixture",
	}, map[string][]byte{
		"apps/existing-android.apk": originalArtifact,
		labExampleManifest:          originalExample,
		labExampleConfig:            originalConfig,
		labExampleCase:              originalCase,
	}, nil)
	staged := filepath.Join(t.TempDir(), "new-artifact.apk")
	if err := os.WriteFile(staged, []byte("replacement artifact"), 0644); err != nil {
		t.Fatalf("write staged artifact: %v", err)
	}
	if err := server.Store.Close(); err != nil {
		t.Fatalf("close store to force commit failure: %v", err)
	}
	updated := workspace
	updated.Apps = map[string]string{"android": "dev.vilox.fixture"}
	_, err := server.applyLabWorkspaceUpdate(
		context.Background(),
		workspace,
		updated,
		[]labPreparedPlatform{{
			platform:     "android",
			entry:        labInstalledPlatform{AppID: "dev.vilox.fixture", Artifact: "apps/existing-android.apk"},
			artifactPath: staged,
		}},
		[]byte("replacement case"),
		[]byte(`{"name":"Changed","case":"cases/first-run.vilox.ts","apps":{"android":"dev.vilox.fixture"}}`),
		[]byte(archiveConfig("android", "dev.vilox.fixture", "apps/existing-android.apk")+"// changed\n"),
		[]byte(`{"version":"1.0.0","tag":"lab-v1.0.0","case":"cases/first-run.vilox.ts","platforms":{"android":{"appId":"dev.vilox.fixture","artifact":"apps/existing-android.apk"}}}`),
	)
	if err == nil {
		t.Fatal("applyLabWorkspaceUpdate succeeded with a closed store")
	}
	for relative, want := range map[string][]byte{
		"apps/existing-android.apk": originalArtifact,
		labExampleManifest:          originalExample,
		labExampleConfig:            originalConfig,
		labExampleCase:              originalCase,
	} {
		got, readErr := os.ReadFile(filepath.Join(workspace.Root, filepath.FromSlash(relative)))
		if readErr != nil {
			t.Fatalf("read restored %s: %v", relative, readErr)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("restored %s = %q, want %q", relative, got, want)
		}
	}
	backups, err := filepath.Glob(filepath.Join(managedWorkspaceRoot(server.Store.Root), ".lab-backup-*"))
	if err != nil {
		t.Fatalf("glob backups: %v", err)
	}
	if len(backups) != 0 {
		t.Fatalf("rollback left backup directories: %v", backups)
	}
}

func TestLabInstallProjectsExampleVersionAcrossWorkspaceReads(t *testing.T) {
	newLabTestRelease(t, "2.4.1", labTestArchiveSpec{
		platform: "android",
		appID:    "dev.vilox.fixture",
		artifact: "apps/lab-android.apk",
	})
	server := newLabTestServer(t)
	ctx := context.Background()
	result := labInstallViaDispatch(t, server, "", map[string]any{
		"platforms": []string{"android"},
	})
	workspaceID := result.Workspace.WorkspaceID
	if result.Version != "2.4.1" || result.Workspace.ExampleVersion != "2.4.1" {
		t.Fatalf("fresh install versions = %q / %q, want 2.4.1", result.Version, result.Workspace.ExampleVersion)
	}
	read := func(target *Server, label string) (contracts.Workspace, contracts.Workspace) {
		t.Helper()
		got, err := target.workspace(ctx, workspaceID)
		if err != nil {
			t.Fatalf("%s workspace read: %v", label, err)
		}
		listed := listedWorkspace(t, listWorkspacesViaDispatch(t, target), workspaceID)
		return got, listed
	}
	got, listed := read(server, "fresh install")
	if got.ExampleVersion != "2.4.1" || listed.ExampleVersion != "2.4.1" {
		t.Fatalf("fresh install projections = %q / %q, want 2.4.1", got.ExampleVersion, listed.ExampleVersion)
	}

	var stored contracts.Workspace
	if _, err := server.Store.Get(ctx, "workspace", workspaceID, &stored); err != nil {
		t.Fatalf("read stored workspace: %v", err)
	}
	stored.ExampleVersion = ""
	if err := server.Store.Put(ctx, "workspace", workspaceID, workspaceID, stored); err != nil {
		t.Fatalf("clear stored exampleVersion: %v", err)
	}
	got, listed = read(server, "recorded workspace without stored version")
	if got.ExampleVersion != "2.4.1" || listed.ExampleVersion != "2.4.1" {
		t.Fatalf("record projection = %q / %q, want 2.4.1", got.ExampleVersion, listed.ExampleVersion)
	}
	stored.ExampleVersion = "9.9.9"
	if err := server.Store.Put(ctx, "workspace", workspaceID, workspaceID, stored); err != nil {
		t.Fatalf("write fake stored exampleVersion: %v", err)
	}
	got, listed = read(server, "recorded workspace with stale stored version")
	if got.ExampleVersion != "2.4.1" || listed.ExampleVersion != "2.4.1" {
		t.Fatalf("stale stored version leaked: %q / %q, want 2.4.1", got.ExampleVersion, listed.ExampleVersion)
	}

	second := newLabTestRelease(t, "2.5.0",
		labTestArchiveSpec{platform: "android", appID: "dev.vilox.fixture", artifact: "apps/lab-android.apk"},
		labTestArchiveSpec{platform: "ios", appID: "dev.vilox.fixture", artifact: "apps/lab-ios.app"},
	)
	upgraded := labInstallViaDispatch(t, server, workspaceID, map[string]any{
		"platforms": []string{"ios"},
		"version":   "2.5.0",
	})
	if upgraded.Version != "2.5.0" || upgraded.Workspace.ExampleVersion != "2.5.0" {
		t.Fatalf("upgraded install versions = %q / %q, want 2.5.0", upgraded.Version, upgraded.Workspace.ExampleVersion)
	}
	got, listed = read(server, "after whole-Lab upgrade")
	if got.ExampleVersion != "2.5.0" || listed.ExampleVersion != "2.5.0" {
		t.Fatalf("upgraded projections = %q / %q, want 2.5.0", got.ExampleVersion, listed.ExampleVersion)
	}
	downloads := len(second.archiveRequests())
	repeated := labInstallViaDispatch(t, server, workspaceID, map[string]any{
		"platforms": []string{"ios"},
	})
	if repeated.Version != "2.5.0" || repeated.Workspace.ExampleVersion != "2.5.0" {
		t.Fatalf("ready install versions = %q / %q, want 2.5.0", repeated.Version, repeated.Workspace.ExampleVersion)
	}
	if len(second.archiveRequests()) != downloads {
		t.Fatalf("ready install downloaded %d archives again", len(second.archiveRequests())-downloads)
	}

	stateRoot := server.Store.Root
	if err := server.Store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	reopened, err := store.Open(stateRoot)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	fresh := &Server{Store: reopened}
	got, listed = read(fresh, "reopened store")
	if got.ExampleVersion != "2.5.0" || listed.ExampleVersion != "2.5.0" {
		t.Fatalf("refreshed projections = %q / %q, want 2.5.0", got.ExampleVersion, listed.ExampleVersion)
	}
}
