package extensions

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func testPackage(t *testing.T, kind, id, command string) string {
	t.Helper()
	dir := t.TempDir()
	m := Manifest{SchemaVersion: 1, ID: id, Name: id, Version: "0.1.0", Kind: kind, Description: "Example"}
	if kind == "testing" {
		m.Templates = []Template{{ID: "example", Title: "Example", Source: "case.yaml", SourceKind: "flow"}}
		if err := os.WriteFile(filepath.Join(dir, "case.yaml"), []byte("case: Example\nrequires: {}\nsteps: []\n"), 0600); err != nil {
			t.Fatal(err)
		}
	} else {
		m.Command, m.Entrypoint = command, "main.py"
		if err := os.WriteFile(filepath.Join(dir, "main.py"), []byte("print('example')"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := json.Marshal(m)
	if err := os.WriteFile(filepath.Join(dir, "vilox-plugin.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestConcurrentAcquireAndRemoveKeepTheSelectedPackageAlive(t *testing.T) {
	for iteration := 0; iteration < 20; iteration++ {
		m := Manager{Root: t.TempDir()}
		p, err := m.Install(context.Background(), testPackage(t, "testing", "sample-tests", ""), nil)
		if err != nil {
			t.Fatal(err)
		}
		start := make(chan struct{})
		var selected Installed
		var release func()
		var acquireErr, removeErr error
		var work sync.WaitGroup
		work.Add(2)
		go func() { defer work.Done(); <-start; selected, release, acquireErr = m.Acquire(p.ID, p.Version) }()
		go func() { defer work.Done(); <-start; removeErr = m.Remove(p.ID) }()
		close(start)
		work.Wait()
		if acquireErr != nil {
			if acquireErr.Error() != "PLUGIN_NOT_INSTALLED" || removeErr != nil {
				t.Fatal(acquireErr, removeErr)
			}
			continue
		}
		if removeErr == nil || removeErr.Error() != "PLUGIN_BUSY" {
			release()
			t.Fatal("uninstall crossed a live lease", removeErr)
		}
		_, readErr := os.ReadFile(filepath.Join(selected.Directory, "case.yaml"))
		release()
		if readErr != nil {
			t.Fatal("leased source disappeared", readErr)
		}
		if err := m.Remove(p.ID); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAcquireRechecksStateAfterCatalogSelection(t *testing.T) {
	m := Manager{Root: t.TempDir(), Kind: "testing"}
	p, err := m.Install(context.Background(), testPackage(t, "testing", "sample-tests", ""), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Enable(p.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.Acquire(p.ID, p.Version); err == nil || err.Error() != "PLUGIN_DISABLED" {
		t.Fatal(err)
	}
	if _, err := m.Enable(p.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.Acquire(p.ID, "0.0.1"); err == nil || err.Error() != "PLUGIN_VERSION_CHANGED" {
		t.Fatal(err)
	}
}

func TestTemplateRequiresExecutableFlowContract(t *testing.T) {
	dir := testPackage(t, "testing", "sample-tests", "")
	m, err := ReadManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Case TypeScript collection consumes actual project entry modules. Raw
	// code must not be silently saved as that entry-point list by a template.
	m.Templates[0].SourceKind = "typescript"
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "vilox-plugin.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = ReadManifest(dir); err == nil || err.Error() != "PLUGIN_TEMPLATE_INVALID" {
		t.Fatal("unsupported template pipeline advertised", err)
	}
}

func TestInstallationIsolationAndProjectAssetsSurviveRemoval(t *testing.T) {
	ctx := context.Background()
	m := Manager{Root: t.TempDir()}
	source := testPackage(t, "testing", "sample-tests", "")
	p, err := m.Install(ctx, source, nil)
	if err != nil {
		t.Fatal(err)
	}
	project := t.TempDir()
	owned := filepath.Join(project, "my-case.yaml")
	if err = os.WriteFile(owned, []byte("user edited case"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(source, "case.yaml"), []byte("source directory changed"), 0600); err != nil {
		t.Fatal(err)
	}
	installed, err := os.ReadFile(filepath.Join(p.Directory, "case.yaml"))
	if err != nil || string(installed) == "source directory changed" {
		t.Fatal("installed bytes changed with source", err)
	}
	_, release, err := m.Acquire(p.ID, p.Version)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.Remove(p.ID); err == nil || err.Error() != "PLUGIN_BUSY" {
		t.Fatal("active command/template lost its package", err)
	}
	release()
	if err = m.Remove(p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(p.Directory); !os.IsNotExist(err) {
		t.Fatal("uninstalled package left behind", err)
	}
	if data, err := os.ReadFile(owned); err != nil || string(data) != "user edited case" {
		t.Fatal("project data removed", err)
	}
	if _, err = m.Install(ctx, source, nil); err != nil {
		t.Fatal("uninstalled version cannot be installed again", err)
	}
}

func TestTestingHostCannotInstallOrManageCliCode(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	all := Manager{Root: root}
	testingOnly := Manager{Root: root, Kind: "testing"}
	source := testPackage(t, "cli", "private-platform", "company")
	if _, err := testingOnly.Install(ctx, source, nil); err == nil || err.Error() != "PLUGIN_KIND_NOT_ALLOWED" {
		t.Fatal("Test installed platform code", err)
	}
	p, err := all.Install(ctx, source, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := testingOnly.List(); err != nil || len(got) != 0 {
		t.Fatal("CLI code exposed in Test center", got, err)
	}
	if _, err = testingOnly.Enable(p.ID, false); err == nil {
		t.Fatal("Test changed platform plugin")
	}
	if err = testingOnly.Remove(p.ID); err == nil {
		t.Fatal("Test removed platform plugin")
	}
	if got, err := all.Get(p.ID); err != nil || !got.Enabled {
		t.Fatal("platform plugin modified", err)
	}
}

func TestCommandCollisionsAndCancelledInstallLeaveNoRegistration(t *testing.T) {
	ctx := context.Background()
	m := Manager{Root: t.TempDir()}
	if _, err := m.Install(ctx, testPackage(t, "cli", "first", "device"), []string{"device"}); err == nil {
		t.Fatal("core command replaced")
	}
	if _, err := m.Install(ctx, testPackage(t, "cli", "first", "company"), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Install(ctx, testPackage(t, "cli", "second", "company"), nil); err == nil {
		t.Fatal("extension command replaced")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := m.Install(cancelled, testPackage(t, "testing", "cancelled", ""), nil); err == nil {
		t.Fatal("cancelled package installed")
	}
	all, err := m.List()
	if err != nil || len(all) != 1 {
		t.Fatal("failed installs changed catalog", all, err)
	}
}

func TestBrokenPluginDoesNotHideOtherExtensionsAndCanBeRemoved(t *testing.T) {
	m := Manager{Root: t.TempDir()}
	ctx := context.Background()
	broken, err := m.Install(ctx, testPackage(t, "testing", "broken", ""), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.Install(ctx, testPackage(t, "testing", "working", ""), nil); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(filepath.Join(broken.Directory, "case.yaml")); err != nil {
		t.Fatal(err)
	}
	all, err := m.List()
	if err != nil || len(all) != 2 {
		t.Fatal("damaged package hid unrelated extensions", all, err)
	}
	if all[0].ID != "broken" || all[0].Problem == "" || all[0].Enabled || !all[1].Enabled {
		t.Fatal("unavailable package claimed ready", all)
	}
	if err = m.Remove("broken"); err != nil {
		t.Fatal("cannot uninstall damaged package", err)
	}
	if _, err = m.Get("working"); err != nil {
		t.Fatal("working package changed", err)
	}
}
