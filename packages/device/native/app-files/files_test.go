package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func testRoot(t *testing.T) (string, *os.Root) {
	t.Helper()
	name := t.TempDir()
	root, err := os.OpenRoot(name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return name, root
}
func readRequest(name string, limit int) request {
	return request{Operation: "read", Path: name, MaxBytes: limit, TimeoutMs: 5000}
}
func listRequest(name string, limit int) request {
	return request{Operation: "list", Path: name, MaxEntries: limit, MaxBytes: 65536, TimeoutMs: 5000}
}
func write(t *testing.T, name string, data []byte) {
	t.Helper()
	if err := os.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestRequestRejectsTraversalAndIgnoredBounds(t *testing.T) {
	for _, name := range []string{"", "/tmp/file", "../file", "a/../file", "a//file", "a/./file", "a\\file", "a\x00file", "a\nfile", string([]byte{0xff})} {
		if readRequest(name, 10).validate() == nil {
			t.Fatalf("invalid path accepted %q", name)
		}
	}
	for _, r := range []request{{Operation: "read", Path: "file", MaxBytes: 0, TimeoutMs: 5000}, {Operation: "read", Path: "file", MaxBytes: 1048577, TimeoutMs: 5000}, {Operation: "read", Path: "file", MaxBytes: 10, MaxEntries: 1, TimeoutMs: 5000}, {Operation: "list", Path: ".", MaxEntries: 1, MaxBytes: 10, TimeoutMs: 5000}, {Operation: "list", Path: ".", MaxEntries: 1001, TimeoutMs: 5000}, {Operation: "delete", Path: "file", TimeoutMs: 5000}, readRequest(".", 10)} {
		if r.validate() == nil {
			t.Fatal("invalid request accepted", r)
		}
	}
}

func TestReadBinaryBoundsAndEmptyFile(t *testing.T) {
	name, root := testRoot(t)
	data := []byte{0, 255, 1, 2, 0, 128, 42}
	write(t, filepath.Join(name, "二进制 ; $(ignored).bin"), data)
	write(t, filepath.Join(name, "empty"), nil)
	for _, limit := range []int{1, 7, 100} {
		r, err := query(root, readRequest("二进制 ; $(ignored).bin", limit))
		if err != nil {
			t.Fatal(err)
		}
		want := data
		if limit < len(data) {
			want = data[:limit]
		}
		decoded, err := base64.StdEncoding.DecodeString(*r.Data)
		if err != nil || string(decoded) != string(want) {
			t.Fatal("binary content changed")
		}
		sum := sha256.Sum256(want)
		if *r.Bytes != len(want) || r.SHA256 != hex.EncodeToString(sum[:]) || r.Truncated != (limit < len(data)) || r.Atomic || *r.ChangedDuringRead {
			t.Fatal("incorrect bounded read metadata", r)
		}
	}
	r, err := query(root, readRequest("empty", 1))
	if err != nil || *r.Data != "" || *r.Bytes != 0 || r.Truncated {
		t.Fatal("empty file contract", r, err)
	}
	if _, err := query(root, listRequest("empty", 1)); err == nil {
		t.Fatal("file listing must not silently fall back to file read")
	}
	if _, err := query(root, readRequest("missing", 10)); err == nil {
		t.Fatal("missing file cannot become empty successful read")
	}
}

func TestListIsBoundedAndKeepsSymlinkMetadata(t *testing.T) {
	name, root := testRoot(t)
	write(t, filepath.Join(name, ".hidden"), []byte("fixture"))
	if err := os.Mkdir(filepath.Join(name, "目录"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(name, "outside")); err != nil {
		t.Fatal(err)
	}
	r, err := query(root, listRequest(".", 2))
	if err != nil || len(*r.Entries) != 2 || !r.Truncated || *r.ListingComplete || r.Atomic {
		t.Fatal("list cap contract", r, err)
	}
	r, err = query(root, listRequest(".", 10))
	if err != nil || len(*r.Entries) != 3 || r.Truncated || !*r.ListingComplete {
		t.Fatal("list completeness contract", r, err)
	}
	found := false
	for _, entry := range *r.Entries {
		if entry.Name == "outside" {
			found = true
			if entry.Kind != "symlink" {
				t.Fatal("symlink metadata changed")
			}
		}
	}
	if !found {
		t.Fatal("symlink silently omitted")
	}
}

func TestDirectoryByteBudgetIsIndependentOfEntryCount(t *testing.T) {
	name, root := testRoot(t)
	for i := 0; i < 10; i++ {
		write(t, filepath.Join(name, fmt.Sprint(i)+strings.Repeat("<&", 100)), []byte("fixture"))
	}
	request := listRequest(".", 1000)
	request.MaxBytes = 1024
	result, err := query(root, request)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if len(encoded) > 1024 || !result.Truncated || *result.ListingComplete {
		t.Fatal("directory byte cap", len(encoded), result)
	}
}

func TestSymlinkEscapeRefusedAndInternalLinkAllowed(t *testing.T) {
	name, root := testRoot(t)
	outside := t.TempDir()
	write(t, filepath.Join(outside, "file"), []byte("outside fixture"))
	write(t, filepath.Join(name, "file"), []byte("inside fixture"))
	for link, target := range map[string]string{"absolute": outside, "relative": filepath.Join("..", filepath.Base(outside)), "internal": "file"} {
		if err := os.Symlink(target, filepath.Join(name, link)); err != nil {
			t.Fatal(err)
		}
	}
	for _, link := range []string{"absolute/file", "relative/file"} {
		if _, err := query(root, readRequest(link, 100)); err == nil {
			t.Fatal("symlink escape accepted", link)
		}
	}
	if _, err := query(root, listRequest("absolute", 10)); err == nil {
		t.Fatal("directory symlink escape accepted")
	}
	r, err := query(root, readRequest("internal", 100))
	if err != nil || *r.Data != base64.StdEncoding.EncodeToString([]byte("inside fixture")) {
		t.Fatal("contained relative alias", r, err)
	}
}

func TestSpecialFilesRefusedWithoutBlocking(t *testing.T) {
	name, root := testRoot(t)
	if err := syscall.Mkfifo(filepath.Join(name, "fifo"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(name, "directory"), 0700); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	for _, target := range []string{"fifo", "directory"} {
		if _, err := query(root, readRequest(target, 100)); err == nil {
			t.Fatal("non-regular file accepted", target)
		}
	}
	if time.Since(start) > time.Second {
		t.Fatal("type check blocked on FIFO")
	}
}

func TestRootTracksAdmittedDirectoryAcrossReplacement(t *testing.T) {
	parent := t.TempDir()
	name := filepath.Join(parent, "container")
	if err := os.Mkdir(name, 0700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(name, "file"), []byte("admitted fixture"))
	root, err := os.OpenRoot(name)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.Rename(name, filepath.Join(parent, "original")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(name, 0700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(name, "file"), []byte("replacement fixture"))
	r, err := query(root, readRequest("file", 100))
	if err != nil || *r.Data != base64.StdEncoding.EncodeToString([]byte("admitted fixture")) {
		t.Fatal("Root followed replaced pathname", r, err)
	}
}

func TestConcurrentSymlinkReplacementNeverReadsOutside(t *testing.T) {
	name, root := testRoot(t)
	outside := t.TempDir()
	write(t, filepath.Join(outside, "file"), []byte("outside marker"))
	slot := filepath.Join(name, "slot")
	park := filepath.Join(name, "park")
	if err := os.Mkdir(slot, 0700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(slot, "file"), []byte("inside marker"))
	var wg sync.WaitGroup
	failures := make(chan error, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 300; i++ {
			for _, op := range []func() error{func() error { return os.Rename(slot, park) }, func() error { return os.Symlink(outside, slot) }, func() error { return os.Remove(slot) }, func() error { return os.Rename(park, slot) }} {
				if err := op(); err != nil {
					failures <- err
					return
				}
			}
		}
	}()
	accepted, rejected := 0, 0
	for i := 0; i < 1000; i++ {
		r, err := query(root, readRequest("slot/file", 100))
		if err != nil {
			rejected++
			continue
		}
		accepted++
		if *r.Data != base64.StdEncoding.EncodeToString([]byte("inside marker")) {
			t.Fatal("concurrent replacement escaped root")
		}
	}
	wg.Wait()
	select {
	case err := <-failures:
		t.Fatal(err)
	default:
	}
	if accepted == 0 {
		t.Fatal("no contained read completed")
	}
	t.Logf("contained=%d rejected=%d", accepted, rejected)
}

func TestNativeProtocolRejectsMalformedInputWithoutPrivateDiagnostics(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "app-files")
	build := exec.Command("go", "build", "-o", binary, ".")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("helper build: %s %v", output, err)
	}
	name := t.TempDir()
	write(t, filepath.Join(name, "file"), []byte("fixture bytes"))
	info, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	stat := info.Sys().(*syscall.Stat_t)
	expectedRoot := fmt.Sprintf("%d:%d:%d", stat.Uid, stat.Dev, stat.Ino)
	badRoot := exec.Command(binary, "--root", name, "--owner", "unit_owned", "--request-b64", base64.StdEncoding.EncodeToString([]byte(`{"operation":"read","path":"file","maxBytes":20,"timeoutMs":5000}`)), "--root-id", "0:0:0")
	if output, err := badRoot.Output(); err == nil || !strings.Contains(string(output), "CONTAINER_CHANGED") || strings.Contains(string(output), "fixture bytes") {
		t.Fatal("foreign root admission", string(output), err)
	}
	for _, input := range []string{`{"operation":"read","path":"file","maxBytes":20,"timeoutMs":5000}`, `{"operation":"read","path":"file","maxBytes":20,"timeoutMs":5000,"global":true}`, `{"operation":"read","path":"../outside","maxBytes":20,"timeoutMs":5000}`, `{} {}`} {
		command := exec.Command(binary, "--root", name, "--owner", "unit_owned", "--request-b64", base64.StdEncoding.EncodeToString([]byte(input)), "--root-id", expectedRoot)
		output, err := command.Output()
		lines := strings.Split(strings.TrimSpace(string(output)), "\n")
		if len(lines) != 2 {
			t.Fatal("two-frame protocol", lines, err)
		}
		var owner map[string]any
		if json.Unmarshal([]byte(lines[0]), &owner) != nil || owner["owner"] != "unit_owned" {
			t.Fatal("missing process owner")
		}
		if strings.Contains(string(output), name) || strings.Contains(string(output), "fixture bytes") {
			t.Fatal("raw content or container path in diagnostics")
		}
		if strings.Contains(input, "global") || strings.Contains(input, "../") || input == `{} {}` {
			if err == nil {
				t.Fatal("malformed input succeeded")
			}
		} else if err != nil {
			t.Fatal(err)
		}
	}
}
