package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func boolFlag(value bool) *bool { return &value }
func mkdirRequest(name string, parents bool) request {
	return request{Operation: "mkdir", Path: name, TimeoutMs: 5000, Parents: boolFlag(parents)}
}
func removeRequest(name string, recursive bool) request {
	return request{Operation: "remove", Path: name, TimeoutMs: 5000, Recursive: boolFlag(recursive)}
}

func TestMutationRequiresExplicitModeAndProtectsRoot(t *testing.T) {
	name, root := testRoot(t)
	write(t, filepath.Join(name, "sentinel"), []byte("untouched"))
	bad := []request{mkdirRequest(".", true), removeRequest(".", true), mkdirRequest("../outside", true), removeRequest("a/../sentinel", true), {Operation: "mkdir", Path: "dir", TimeoutMs: 5000}, {Operation: "remove", Path: "sentinel", TimeoutMs: 5000}}
	mkdir := mkdirRequest("dir", false)
	mkdir.Recursive = boolFlag(false)
	bad = append(bad, mkdir)
	remove := removeRequest("sentinel", false)
	remove.MaxBytes = 1
	bad = append(bad, remove)
	read := readRequest("sentinel", 10)
	read.Parents = boolFlag(false)
	bad = append(bad, read)
	for _, r := range bad {
		if r.validate() == nil {
			t.Fatal("ambiguous or unsafe request admitted", r)
		}
		if _, err := mutate(root, r); err == nil {
			t.Fatal("invalid mutation succeeded", r)
		}
	}
	if _, err := mutate(root, readRequest("sentinel", 10)); err == nil {
		t.Fatal("readonly request entered mutation path")
	}
	if _, err := query(root, removeRequest("sentinel", false)); err == nil {
		t.Fatal("mutation entered readonly query path")
	}
	bytes, err := os.ReadFile(filepath.Join(name, "sentinel"))
	if err != nil || string(bytes) != "untouched" {
		t.Fatal("rejected mutation touched sentinel", err)
	}
}

func TestMutationLiteralPathsParentsAndRemovalSemantics(t *testing.T) {
	name, root := testRoot(t)
	parent := "目录 ; $(literal)"
	if _, err := mutate(root, mkdirRequest(parent+"/child", false)); err == nil {
		t.Fatal("non-parent creation unexpectedly succeeded")
	}
	result, err := mutate(root, mkdirRequest(parent+"/child", true))
	if err != nil || !result.Completed || result.Atomic || result.Parents == nil || !*result.Parents {
		t.Fatal("parent creation contract", result, err)
	}
	info, err := os.Stat(filepath.Join(name, parent, "child"))
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		t.Fatal("directory type/mode", info, err)
	}
	write(t, filepath.Join(name, parent, "child", "fixture"), []byte("owned"))
	if _, err := mutate(root, removeRequest(parent, false)); err == nil {
		t.Fatal("nonrecursive removal silently deleted populated tree")
	}
	result, err = mutate(root, removeRequest(parent, true))
	if err != nil || !result.Completed || result.Recursive == nil || !*result.Recursive {
		t.Fatal("recursive removal contract", result, err)
	}
	if _, err := os.Stat(filepath.Join(name, parent)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("owned tree still exists", err)
	}
	if _, err := mutate(root, removeRequest("missing", false)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("nonrecursive missing target must fail", err)
	}
	if _, err := mutate(root, removeRequest("missing", true)); err != nil {
		t.Fatal("explicit recursive missing removal follows RemoveAll semantics", err)
	}
}

func TestMutationDescriptorContainmentAndExternalSymlink(t *testing.T) {
	name, root := testRoot(t)
	outside := t.TempDir()
	write(t, filepath.Join(outside, "sentinel"), []byte("outside"))
	if err := os.Symlink(outside, filepath.Join(name, "link")); err != nil {
		t.Fatal(err)
	}
	for _, r := range []request{mkdirRequest("link/child", true), removeRequest("link/sentinel", false), removeRequest("link/sentinel", true)} {
		if _, err := mutate(root, r); err == nil {
			t.Fatal("symlink escape admitted", r)
		}
	}
	if _, err := mutate(root, removeRequest("link", true)); err != nil {
		t.Fatal("recursive removal must unlink the symlink itself", err)
	}
	bytes, err := os.ReadFile(filepath.Join(outside, "sentinel"))
	if err != nil || string(bytes) != "outside" {
		t.Fatal("external symlink target touched", err)
	}
	// The already admitted descriptor remains bound to its original root.
	renamed := name + "-moved"
	if err := os.Rename(name, renamed); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(renamed) })
	if err := os.Symlink(outside, name); err != nil {
		t.Fatal(err)
	}
	if _, err := mutate(root, mkdirRequest("original", false)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(renamed, "original")); err != nil {
		t.Fatal("mutation did not use admitted root descriptor", err)
	}
	if _, err := os.Stat(filepath.Join(outside, "original")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("replacement root received mutation", err)
	}
}

func TestCanonicalRequestRejectsDuplicateCaseAndWrongTypes(t *testing.T) {
	for _, raw := range []string{`{"operation":"read","operation":"remove","path":"victim","recursive":true,"timeoutMs":5000}`, `{"operation":"remove","path":"a","path":"b","recursive":true,"timeoutMs":5000}`, `{"Operation":"remove","path":"victim","recursive":true,"timeoutMs":5000}`, `{"operation":"mkdir","path":"dir","parents":"false","timeoutMs":5000}`, `{"operation":"mkdir","path":"dir","parents":false,"timeoutMs":5000,"other":0}`, `{"operation":"mkdir","path":"dir","parents":false,"timeoutMs":5000} {}`} {
		if _, err := decodeRequest([]byte(raw)); err == nil {
			t.Fatal("noncanonical request decoded", raw)
		}
	}
	for _, raw := range []string{`{"operation":"mkdir","path":"dir","parents":false,"maxBytes":0,"timeoutMs":5000}`, `{"operation":"read","path":"file","maxBytes":1,"parents":null,"timeoutMs":5000}`, `{"operation":"remove","path":"\ud800","recursive":true,"timeoutMs":5000}`, `{"operation":"remove","path":"\udc00","recursive":true,"timeoutMs":5000}`} {
		if _, err := decodeRequest([]byte(raw)); err == nil {
			t.Fatal("ignored field or lossy path decoded", raw)
		}
	}
	if input, err := decodeRequest([]byte(`{"operation":"mkdir","path":"\ud83d\ude80","parents":false,"timeoutMs":5000}`)); err != nil || input.Path != "🚀" {
		t.Fatal("valid surrogate pair rejected", input, err)
	}
	input, err := decodeRequest([]byte(`{"operation":"mkdir","path":"dir","parents":false,"timeoutMs":5000}`))
	if err != nil || input.validate() != nil || input.Parents == nil || *input.Parents {
		t.Fatal("explicit false lost", input, err)
	}
}

func TestCancelledMutationWaitingOnGateNeverDispatches(t *testing.T) {
	binary := buildMutationBinary(t)
	name, _ := testRoot(t)
	write(t, filepath.Join(name, "sentinel"), []byte("owned"))
	gate, gateID := testGate(t)
	reader, err := lockGate(gate, gateID, testGateToken, gateRead)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	child := mutationCommand(binary, name, removeRequest("sentinel", true), gate, gateID)
	stdout, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	scanner := bufio.NewScanner(stdout)
	if !scanner.Scan() || !strings.Contains(scanner.Text(), `"owner":"mutation_test"`) {
		child.Process.Kill()
		child.Wait()
		t.Fatal("native process did not start")
	}
	if err := child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := child.Wait(); err == nil {
		t.Fatal("cancelled native process unexpectedly completed")
	}
	reader.Close()
	bytes, err := os.ReadFile(filepath.Join(name, "sentinel"))
	if err != nil || string(bytes) != "owned" {
		t.Fatal("cancelled blocked mutation changed data", err)
	}
	revoker, err := lockGate(gate, gateID, testGateToken, gateRevoke)
	if err != nil {
		t.Fatal(err)
	}
	revoker.Close()
	if mutation, err := lockGate(gate, gateID, testGateToken, gateMutation); !errors.Is(err, errGateRevoked) {
		if mutation != nil {
			mutation.Close()
		}
		t.Fatal("revocation admitted a future mutation", err)
	}
}

func buildMutationBinary(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "app-files")
	if output, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatal(string(output), err)
	}
	return binary
}
func mutationCommand(binary, root string, input request, gate, gateID string) *exec.Cmd {
	data, _ := json.Marshal(input)
	info, _ := os.Stat(root)
	args := []string{"--root", root, "--owner", "mutation_test", "--request-b64", base64.StdEncoding.EncodeToString(data), "--root-id", fileIdentity(info)}
	if gate != "" {
		args = append(args, "--gate", gate, "--gate-id", gateID, "--gate-token", testGateToken)
	}
	return exec.Command(binary, args...)
}

func TestNativeMutationDispatchFramesAndUnknownErrors(t *testing.T) {
	binary := buildMutationBinary(t)
	name, _ := testRoot(t)
	write(t, filepath.Join(name, "sentinel"), []byte("owned"))
	for _, r := range []request{mkdirRequest("dir", false), removeRequest("missing", false), removeRequest(".", true)} {
		output, err := mutationCommand(binary, name, r, "", "").Output()
		lines := strings.Split(strings.TrimSpace(string(output)), "\n")
		if r.Path == "." {
			if err == nil || len(lines) != 2 || !strings.Contains(lines[1], `"INVALID_REQUEST"`) {
				t.Fatal("root rejection must precede dispatch", string(output), err)
			}
			continue
		}
		if len(lines) != 3 || !strings.Contains(lines[1], `"dispatched":true`) {
			t.Fatal("mutation dispatch boundary missing", string(output), err)
		}
		if r.Operation == "mkdir" {
			if err != nil || !strings.Contains(lines[2], `"completed":true`) {
				t.Fatal("missing completion", string(output), err)
			}
		} else if err == nil || !strings.Contains(lines[2], `"MUTATION_OUTCOME_UNKNOWN"`) {
			t.Fatal("dispatched error masqueraded as no mutation", string(output), err)
		}
	}
}

func TestMutationExclusiveGateAndRevocationBeforeDispatch(t *testing.T) {
	binary := buildMutationBinary(t)
	name, _ := testRoot(t)
	write(t, filepath.Join(name, "sentinel"), []byte("owned"))
	gate, gateID := testGate(t)
	reader, err := lockGate(gate, gateID, testGateToken, gateRead)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	child := mutationCommand(binary, name, removeRequest("sentinel", false), gate, gateID)
	stdout, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { child.Process.Kill(); child.Wait() })
	scanner := bufio.NewScanner(stdout)
	if !scanner.Scan() || !strings.Contains(scanner.Text(), `"owner":"mutation_test"`) {
		t.Fatal("native process did not start")
	}
	next := make(chan string, 1)
	go func() {
		if scanner.Scan() {
			next <- scanner.Text()
		} else {
			next <- ""
		}
	}()
	select {
	case line := <-next:
		t.Fatal("exclusive mutation crossed active reader", line)
	case <-time.After(50 * time.Millisecond):
	}
	if _, err := os.Stat(filepath.Join(name, "sentinel")); err != nil {
		t.Fatal("blocked mutation changed target", err)
	}
	reader.Close()
	select {
	case line := <-next:
		if !strings.Contains(line, `"dispatched":true`) {
			t.Fatal("mutation not admitted after reader exit", line)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("mutation remained blocked after lock release")
	}
	if !scanner.Scan() || !strings.Contains(scanner.Text(), `"completed":true`) {
		t.Fatal("mutation completion missing")
	}
	if err := child.Wait(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(name, "sentinel")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("mutation did not remove owned fixture", err)
	}
	revoker, err := lockGate(gate, gateID, testGateToken, gateRevoke)
	if err != nil {
		t.Fatal(err)
	}
	revoker.Close()
	output, err := mutationCommand(binary, name, mkdirRequest("delayed", false), gate, gateID).Output()
	if err == nil || strings.Contains(string(output), `"dispatched"`) || !strings.Contains(string(output), `"GATE_REVOKED"`) {
		t.Fatal("revoked gate admitted mutation dispatch", string(output), err)
	}
}
