package main

import (
	"bufio"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

const testGateToken = "0123456789abcdef0123456789abcdef"

func testGate(t *testing.T) (string, string) {
	t.Helper()
	name := filepath.Join(t.TempDir(), "gate")
	write(t, name, []byte("vela-files-gate-v1 "+testGateToken+" active\n"))
	info, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	return name, fileIdentity(info)
}

func TestGateAdmissionAndMonotonicRevocation(t *testing.T) {
	name, identity := testGate(t)
	reader, err := lockGate(name, identity, testGateToken, gateRead)
	if err != nil {
		t.Fatal(err)
	}
	_ = reader.Close()
	drainer, err := lockGate(name, identity, testGateToken, gateDrain)
	if err != nil {
		t.Fatal(err)
	}
	_ = drainer.Close()
	reader, err = lockGate(name, identity, testGateToken, gateRead)
	if err != nil {
		t.Fatal("normal drain must retain preparation", err)
	}
	_ = reader.Close()
	for i := 0; i < 2; i++ {
		revoker, err := lockGate(name, identity, testGateToken, gateRevoke)
		if err != nil {
			t.Fatal(err)
		}
		_ = revoker.Close()
		if _, err := lockGate(name, identity, testGateToken, gateRead); !errors.Is(err, errGateRevoked) {
			t.Fatal("revoked gate admitted a reader", err)
		}
	}
	if _, err := lockGate(name, identity, strings.Repeat("f", 32), gateRevoke); err == nil {
		t.Fatal("foreign revocation admitted")
	}
}

func TestGateRefusesReplacementLinksModeAndMalformedState(t *testing.T) {
	for _, change := range []string{"replacement", "symlink", "hardlink", "mode", "state", "fifo"} {
		t.Run(change, func(t *testing.T) {
			name, identity := testGate(t)
			other := name + "-original"
			switch change {
			case "replacement", "symlink", "fifo":
				if err := os.Rename(name, other); err != nil {
					t.Fatal(err)
				}
				if change == "replacement" {
					write(t, name, []byte("vela-files-gate-v1 "+testGateToken+" active\n"))
				} else if change == "symlink" {
					if err := os.Symlink(other, name); err != nil {
						t.Fatal(err)
					}
				} else {
					if err := syscall.Mkfifo(name, 0600); err != nil {
						t.Fatal(err)
					}
				}
			case "hardlink":
				if err := os.Link(name, other); err != nil {
					t.Fatal(err)
				}
			case "mode":
				if err := os.Chmod(name, 0644); err != nil {
					t.Fatal(err)
				}
			case "state":
				write(t, name, []byte("vela-files-gate-v1 "+testGateToken+" active\ntrailing"))
			}
			if file, err := lockGate(name, identity, testGateToken, gateRead); err == nil {
				_ = file.Close()
				t.Fatal("invalid gate admitted")
			}
		})
	}
}

// Independent kernel process, used only by the test binary. No production hooks.
func TestGateProcess(t *testing.T) {
	if os.Getenv("VELA_TEST_GATE_CHILD") != "1" {
		return
	}
	gate, err := lockGate(os.Getenv("VELA_TEST_GATE"), os.Getenv("VELA_TEST_GATE_ID"), testGateToken, gateRead)
	if err != nil {
		os.Exit(2)
	}
	fmt.Println("locked")
	time.Sleep(time.Hour)
	runtime.KeepAlive(gate)
	os.Exit(0)
}

func TestGateProtocolDrainsReadersAndRefusesDelayedLaunch(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "app-files")
	if output, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %s %v", output, err)
	}
	name, identity := testGate(t)
	root := t.TempDir()
	write(t, filepath.Join(root, "file"), []byte("owned fixture"))
	info, _ := os.Stat(root)
	args := []string{binary, "--root", root, "--owner", "unit_delayed", "--request-b64", base64.StdEncoding.EncodeToString([]byte(`{"operation":"read","path":"file","maxBytes":100,"timeoutMs":5000}`)), "--root-id", fileIdentity(info), "--gate", name, "--gate-id", identity, "--gate-token", testGateToken}
	if output, err := exec.Command(args[0], args[1:]...).Output(); err != nil || !strings.Contains(string(output), `"data"`) {
		t.Fatal("active gate query", string(output), err)
	}
	child := exec.Command(os.Args[0], "-test.run=^TestGateProcess$")
	child.Env = append(os.Environ(), "VELA_TEST_GATE_CHILD=1", "VELA_TEST_GATE="+name, "VELA_TEST_GATE_ID="+identity)
	stdout, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
	if line, err := bufio.NewReader(stdout).ReadString('\n'); err != nil || line != "locked\n" {
		t.Fatal("reader admission", line, err)
	}
	type completion struct {
		data []byte
		err  error
	}
	revoker := exec.Command(binary, "--revoke-gate", name, "--gate-id", identity, "--gate-token", testGateToken, "--owner", "unit_revoke")
	done := make(chan completion, 1)
	// The delayed command is already launched but has no native owner frame.
	command := exec.Command("sh", append([]string{"-c", `sleep 0.8; exec "$@"`, "sh"}, args...)...)
	var delayedOutput strings.Builder
	command.Stdout = &delayedOutput
	if err = command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = command.Process.Kill(); _ = command.Wait() })
	go func() { data, err := revoker.Output(); done <- completion{data, err} }()
	select {
	case result := <-done:
		t.Fatal("revocation completed with an admitted reader still alive", string(result.data), result.err)
	case <-time.After(100 * time.Millisecond):
	}
	_ = child.Process.Kill()
	_ = child.Wait()
	select {
	case result := <-done:
		if result.err != nil || !strings.Contains(string(result.data), `"state":"revoked"`) {
			t.Fatal("missing drain receipt", string(result.data), result.err)
		}
	case <-time.After(3 * time.Second):
		_ = revoker.Process.Kill()
		t.Fatal("revocation did not drain exited reader")
	}
	err = command.Wait()
	if err == nil || !strings.Contains(delayedOutput.String(), "GATE_REVOKED") || strings.Contains(delayedOutput.String(), `"data"`) {
		t.Fatal("delayed native launch read after revoke", delayedOutput.String(), err)
	}
}
