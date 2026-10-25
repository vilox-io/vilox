package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/extensions"
)

func pluginCLIOutput(t *testing.T, args ...string) (int, string) {
	t.Helper()
	beforeArgs, beforeOut := os.Args, os.Stdout
	f, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	defer func() { os.Args, os.Stdout = beforeArgs, beforeOut }()
	os.Args = append([]string{"vilox"}, args...)
	os.Stdout = f
	code := run()
	if _, err = f.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	return code, string(body)
}

func TestExtensionProcessHelper(t *testing.T) {
	if os.Getenv("VILOX_EXTENSION_HELPER") != "1" {
		return
	}
	_, code := runExtension(os.Getenv("VILOX_EXTENSION_STATE"), []string{"company"})
	os.Exit(code)
}

func TestCLIExtensionRetiresOwnedChildren(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"exit", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			root, source := t.TempDir(), t.TempDir()
			ready := filepath.Join(t.TempDir(), "ready")
			manifest := extensions.Manifest{SchemaVersion: 1, ID: "company-platform", Name: "Company", Version: "0.1.0", Kind: "cli", Command: "company", Entrypoint: "launch.py", Runtime: filepath.Base(python)}
			raw, _ := json.Marshal(manifest)
			if err := os.WriteFile(filepath.Join(source, "vilox-plugin.json"), raw, 0600); err != nil {
				t.Fatal(err)
			}
			script := `import os,subprocess,sys,time
assert sys.stdin.readline().strip() == 'caller input'
child=subprocess.Popen([sys.executable,'-c','import time; time.sleep(60)'])
with open(os.environ['VILOX_EXTENSION_READY'],'w') as f: f.write(str(child.pid))
if os.environ['VILOX_EXTENSION_MODE']=='cancel': time.sleep(60)
`
			if err := os.WriteFile(filepath.Join(source, "launch.py"), []byte(script), 0600); err != nil {
				t.Fatal(err)
			}
			m := extensions.Manager{Root: root}
			if _, err := m.Install(context.Background(), source, nil); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(os.Args[0], "-test.run=^TestExtensionProcessHelper$")
			cmd.Env = append(os.Environ(), "VILOX_EXTENSION_HELPER=1", "VILOX_EXTENSION_STATE="+root, "VILOX_EXTENSION_READY="+ready, "VILOX_EXTENSION_MODE="+mode)
			cmd.Stdin = strings.NewReader("caller input\n")
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			var childPID int
			t.Cleanup(func() {
				if childPID > 0 {
					_ = syscall.Kill(childPID, syscall.SIGKILL)
				}
				_ = cmd.Process.Kill()
			})
			deadline := time.Now().Add(10 * time.Second)
			for childPID == 0 && time.Now().Before(deadline) {
				if body, err := os.ReadFile(ready); err == nil {
					childPID, _ = strconv.Atoi(string(body))
				}
				if childPID == 0 {
					time.Sleep(5 * time.Millisecond)
				}
			}
			if childPID == 0 {
				t.Fatal("extension did not start")
			}
			if mode == "cancel" {
				if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case err := <-done:
				if mode == "exit" && err != nil {
					t.Fatal(err)
				}
			case <-time.After(15 * time.Second):
				t.Fatal("extension did not finish")
			}
			if err := syscall.Kill(childPID, 0); err == nil {
				t.Fatal("extension returned with its child still running", childPID)
			}
			if err := m.Remove("company-platform"); err != nil {
				t.Fatal("retired command retained its package", err)
			}
		})
	}
}

func TestCLIPluginDispatchDoesNotStartEngineAndPreservesArgumentsAndExit(t *testing.T) {
	root, source := t.TempDir(), t.TempDir()
	manifest := extensions.Manifest{SchemaVersion: 1, ID: "company-platform", Name: "Company", Version: "0.1.0", Kind: "cli", Command: "company", Entrypoint: "main.sh", Runtime: "sh", Description: "Example service", Commands: []extensions.Command{{Name: "inspect", Description: "Inspect service"}}}
	raw, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(source, "vilox-plugin.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "main.sh"), []byte("printf '%s' \"$1\"\nexit 17\n"), 0600); err != nil {
		t.Fatal(err)
	}
	m := extensions.Manager{Root: root}
	if _, err := m.Install(context.Background(), source, contracts.CommandNamespaces()); err != nil {
		t.Fatal(err)
	}
	code, out := pluginCLIOutput(t, "--state", root, "company", `{"complete":true,"value":"$(unused)"}`)
	if code != 17 || out != `{"complete":true,"value":"$(unused)"}` {
		t.Fatal("arguments/exit changed", code, out)
	}
	if _, err := os.Stat(filepath.Join(root, "state.sqlite")); !os.IsNotExist(err) {
		t.Fatal("platform command started Test storage", err)
	}
	code, out = pluginCLIOutput(t, "--state", root, "help", "company")
	if code != 0 || !strings.Contains(out, "company inspect") {
		t.Fatal("offline plugin metadata missing", code, out)
	}
	if _, err := m.Enable("company-platform", false); err != nil {
		t.Fatal(err)
	}
	code, out = pluginCLIOutput(t, "--state", root, "company", "inspect")
	if code == 0 || out != "" {
		t.Fatal("disabled plugin executed", code, out)
	}
}
