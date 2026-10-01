package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

func pullRequest(name string) request {
	return request{Operation: "pull", Path: name, TimeoutMs: 5000}
}

// Validate one encoder write at a time; no retained chunk inventory or file data.
type pullVerifier struct {
	t        *testing.T
	begin    *pullBegin
	end      *pullEnd
	sum      hash.Hash
	total    int64
	chunks   int
	onBegin  func()
	onChunk  func()
	failAt   int
	short    bool
	writes   int
	maxWrite int
}

func (v *pullVerifier) Write(data []byte) (int, error) {
	v.writes++
	if len(data) > v.maxWrite {
		v.maxWrite = len(data)
	}
	if v.failAt == v.writes {
		if v.short {
			return len(data) - 1, nil
		}
		return 0, io.ErrClosedPipe
	}
	var frame struct{ Phase string }
	if err := json.Unmarshal(data, &frame); err != nil {
		v.t.Fatal(err)
	}
	switch frame.Phase {
	case "begin":
		if v.begin != nil || v.end != nil {
			v.t.Fatal("duplicate or reordered begin")
		}
		v.begin = new(pullBegin)
		json.Unmarshal(data, v.begin)
		if v.begin.Protocol != 1 || v.begin.Operation != "pull" || v.begin.Atomic || v.begin.ChunkBytes != transferChunkBytes || v.begin.FileIdentity == "" {
			v.t.Fatal("invalid stream admission", v.begin)
		}
		v.sum = sha256.New()
		if v.onBegin != nil {
			v.onBegin()
		}
	case "chunk":
		var chunk pullChunk
		json.Unmarshal(data, &chunk)
		decoded, err := base64.StdEncoding.Strict().DecodeString(chunk.Data)
		if v.begin == nil || v.end != nil || chunk.Protocol != 1 || chunk.Operation != "pull" || chunk.Offset != strconv.FormatInt(v.total, 10) || err != nil || len(decoded) == 0 || len(decoded) > transferChunkBytes || base64.StdEncoding.EncodeToString(decoded) != chunk.Data {
			v.t.Fatal("invalid stream chunk", chunk.Offset, err)
		}
		v.sum.Write(decoded)
		v.total += int64(len(decoded))
		v.chunks++
		if v.onChunk != nil {
			v.onChunk()
		}
	case "end":
		if v.begin == nil || v.end != nil {
			v.t.Fatal("invalid terminal order")
		}
		v.end = new(pullEnd)
		json.Unmarshal(data, v.end)
		if v.end.Protocol != 1 || v.end.Operation != "pull" || !v.end.Completed || v.end.Truncated || v.end.Atomic || v.end.Path != v.begin.Path || v.end.FileIdentity != v.begin.FileIdentity || v.end.ObservedSize != v.begin.ObservedSize || v.end.Bytes != strconv.FormatInt(v.total, 10) || v.end.SHA256 != hex.EncodeToString(v.sum.Sum(nil)) {
			v.t.Fatal("invalid terminal receipt", v.end)
		}
	default:
		v.t.Fatal("unknown stream phase", frame.Phase)
	}
	return len(data), nil
}

func TestPullCompleteEmptyBinaryAndLargeBoundedFrames(t *testing.T) {
	name, root := testRoot(t)
	for _, data := range [][]byte{nil, {0, 255, 128, 1}, bytes.Repeat([]byte{0, 255, 42, 128, 1, 2, 3}, 400000)} {
		write(t, filepath.Join(name, "二进制 ; $(literal)"), data)
		v := &pullVerifier{t: t}
		if err := pull(root, pullRequest("二进制 ; $(literal)"), v); err != nil || v.end == nil || v.total != int64(len(data)) || v.end.ChangedDuringRead {
			t.Fatal("full stream failed", err, v.total, v.end)
		}
		sum := sha256.Sum256(data)
		if v.end.SHA256 != hex.EncodeToString(sum[:]) || v.maxWrite > 88000 {
			t.Fatal("stream hash or frame memory bound", v.maxWrite)
		}
	}
	// 32MiB sparse file, streamed through a bounded sink beyond preview's 1MiB.
	f, err := os.Create(filepath.Join(name, "large"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(32*1024*1024 + 17); err != nil {
		t.Fatal(err)
	}
	f.Close()
	v := &pullVerifier{t: t}
	if err := pull(root, pullRequest("large"), v); err != nil || v.end == nil || v.total != 32*1024*1024+17 || v.chunks != 513 || v.maxWrite > 88000 {
		t.Fatal("large stream was capped/buffered", err, v.total, v.chunks, v.maxWrite)
	}
}

func TestPullWriterLossNeverCompletes(t *testing.T) {
	name, root := testRoot(t)
	write(t, filepath.Join(name, "data"), bytes.Repeat([]byte{128}, transferChunkBytes*3))
	for _, short := range []bool{false, true} {
		for _, frame := range []int{1, 2, 3, 5} {
			v := &pullVerifier{t: t, failAt: frame, short: short}
			if err := pull(root, pullRequest("data"), v); err == nil || v.end != nil || v.writes != frame {
				t.Fatal("failed/short output became complete", short, frame, err, v.end)
			}
		}
	}
}

func TestPullDescriptorContainmentAndReplacement(t *testing.T) {
	name, root := testRoot(t)
	outside := t.TempDir()
	write(t, filepath.Join(name, "original"), []byte("owned"))
	write(t, filepath.Join(outside, "original"), []byte("outside"))
	os.Symlink(outside, filepath.Join(name, "escape"))
	if err := pull(root, pullRequest("escape/original"), io.Discard); err == nil {
		t.Fatal("stream escaped descriptor root")
	}
	moved := name + "-moved"
	v := &pullVerifier{t: t, onBegin: func() {
		if err := os.Rename(name, moved); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(moved) })
		if err := os.Symlink(outside, name); err != nil {
			t.Fatal(err)
		}
	}}
	if err := pull(root, pullRequest("original"), v); err != nil || v.total != 5 || v.end == nil {
		t.Fatal("stream followed replaced root", err, v.total)
	}
	sum := sha256.Sum256([]byte("owned"))
	if v.end.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatal("stream read replacement bytes")
	}
}

func TestPullConcurrentSizeChangeIsExplicit(t *testing.T) {
	name, root := testRoot(t)
	file := filepath.Join(name, "data")
	write(t, file, bytes.Repeat([]byte{1}, transferChunkBytes*3))
	changed := false
	v := &pullVerifier{t: t, onChunk: func() {
		if !changed {
			changed = true
			if err := os.Truncate(file, transferChunkBytes); err != nil {
				t.Fatal(err)
			}
		}
	}}
	if err := pull(root, pullRequest("data"), v); err != nil || v.end == nil || !v.end.ChangedDuringRead || v.total != transferChunkBytes {
		t.Fatal("concurrent source change hidden", err, v.end)
	}
}

func TestPullRejectsAmbiguousRequestAndSpecialFiles(t *testing.T) {
	name, root := testRoot(t)
	for _, timeout := range []int{10001, 600000} {
		r := pullRequest("data")
		r.TimeoutMs = timeout
		if err := r.validate(); err != nil {
			t.Fatal("complete transfer inherited preview deadline", err)
		}
		r.Operation, r.MaxBytes = "read", 1
		if r.validate() == nil {
			t.Fatal("preview timeout contract widened")
		}
	}
	r := pullRequest("data")
	r.TimeoutMs = 600001
	if r.validate() == nil {
		t.Fatal("unbounded transfer deadline")
	}
	for _, raw := range []string{`{"operation":"pull","path":"data","timeoutMs":5000,"maxBytes":0}`, `{"operation":"pull","path":"data","timeoutMs":5000,"parents":null}`} {
		if _, err := decodeRequest([]byte(raw)); err == nil {
			t.Fatal("pull accepted unused field")
		}
	}
	for _, r := range []request{pullRequest("."), pullRequest("../outside"), readRequest("data", 1), mkdirRequest("data", false)} {
		if err := pull(root, r, io.Discard); err == nil {
			t.Fatal("invalid streaming request", r)
		}
	}
	if err := syscall.Mkfifo(filepath.Join(name, "fifo"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := pull(root, pullRequest("fifo"), io.Discard); err == nil {
		t.Fatal("FIFO admitted")
	}
	if err := pull(root, pullRequest("missing"), io.Discard); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("missing source admitted", err)
	}
}

func TestNativePullDeadlineDuringBackpressureAndDrain(t *testing.T) {
	binary := buildMutationBinary(t)
	name, _ := testRoot(t)
	write(t, filepath.Join(name, "large"), bytes.Repeat([]byte{1}, 1024*1024))
	gate, gateID := testGate(t)
	r := pullRequest("large")
	r.TimeoutMs = 100
	child := mutationCommand(binary, name, r, gate, gateID)
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	child.Stdout = writer // Deliberately never consume the pipe until exit.
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	err = child.Wait()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 124 {
		t.Fatal("backpressure failed to respect whole-transfer deadline", err)
	}
	output, err := io.ReadAll(reader)
	if err != nil || bytes.Contains(output, []byte(`"completed":true`)) {
		t.Fatal("deadline yielded false completion", err)
	}
	drain, err := lockGate(gate, gateID, testGateToken, gateDrain)
	if err != nil {
		t.Fatal("deadline left native gate locked", err)
	}
	drain.Close()
}

func TestNativePullCancelledBehindExclusiveGateNeverBegins(t *testing.T) {
	binary := buildMutationBinary(t)
	name, _ := testRoot(t)
	write(t, filepath.Join(name, "data"), []byte("owned"))
	gate, gateID := testGate(t)
	mutation, err := lockGate(gate, gateID, testGateToken, gateMutation)
	if err != nil {
		t.Fatal(err)
	}
	defer mutation.Close()
	child := mutationCommand(binary, name, pullRequest("data"), gate, gateID)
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
		t.Fatal("native pull did not start")
	}
	child.Process.Kill()
	if err := child.Wait(); err == nil {
		t.Fatal("cancelled pull completed")
	}
	if scanner.Scan() {
		t.Fatal("blocked cancelled pull emitted file frames")
	}
	mutation.Close()
	drain, err := lockGate(gate, gateID, testGateToken, gateDrain)
	if err != nil {
		t.Fatal(err)
	}
	drain.Close()
}
