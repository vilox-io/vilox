package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func pushRequest(source, target, mode string, data []byte) request {
	sum := sha256.Sum256(data)
	return request{Operation: "push", SourcePath: source, Path: target, Mode: mode, Publication: "atomic", Bytes: strconv.Itoa(len(data)), SHA256: hex.EncodeToString(sum[:]), TransferID: strings.Repeat("a", 32), TimeoutMs: 60000}
}
func journalFor(t *testing.T, name string, r request) pushJournal {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(name, filepath.Dir(r.Path), ".vela-push-"+r.TransferID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var j pushJournal
	if err = json.Unmarshal(data, &j); err != nil {
		t.Fatal(err)
	}
	if j.TransferID != r.TransferID || j.Path != r.Path || j.SourcePath != r.SourcePath || j.Mode != r.Mode || j.Bytes != r.Bytes || j.SHA256 != r.SHA256 || j.RootIdentity == "" || j.ParentIdentity == "" || j.SourceIdentity == "" || j.JournalIdentity == "" {
		t.Fatal("journal lost request/identity", j)
	}
	return j
}
func runPush(t *testing.T, root *os.Root, r request, w io.Writer) error {
	t.Helper()
	p, err := preparePush(root, r)
	if err != nil {
		return err
	}
	defer p.close()
	return push(p, r, w)
}

type pushOutput struct {
	t      *testing.T
	writes int
	failAt int
	short  bool
	hook   func(string)
	end    *pushResult
}

func (w *pushOutput) Write(data []byte) (int, error) {
	w.writes++
	if w.writes == w.failAt {
		if w.short {
			return len(data) - 1, nil
		}
		return 0, io.ErrClosedPipe
	}
	var value struct{ Phase string }
	if err := json.Unmarshal(data, &value); err != nil {
		w.t.Fatal(err)
	}
	if w.hook != nil {
		w.hook(value.Phase)
	}
	if value.Phase == "end" {
		w.end = new(pushResult)
		if err := json.Unmarshal(data, w.end); err != nil {
			w.t.Fatal(err)
		}
	}
	return len(data), nil
}

func TestPushExplicitFieldsAndNoPreAdmissionMutation(t *testing.T) {
	name, root := testRoot(t)
	data := []byte("source")
	write(t, filepath.Join(name, "source"), data)
	valid := pushRequest("source", "target", "create", data)
	for _, change := range []func(*request){func(r *request) { r.Mode = "" }, func(r *request) { r.Publication = "" }, func(r *request) { r.Publication = "automatic" }, func(r *request) { r.Mode = "merge" }, func(r *request) { r.SourcePath = "../outside" }, func(r *request) { r.SourcePath = r.Path }, func(r *request) { r.Bytes = "06" }, func(r *request) { r.Bytes = "-1" }, func(r *request) { r.SHA256 = strings.Repeat("A", 64) }, func(r *request) { r.TransferID = "../bad" }, func(r *request) { r.Path = "." }, func(r *request) { r.Parents = boolFlag(false) }, func(r *request) { r.Bytes = "9223372036854775808" }} {
		r := valid
		change(&r)
		if r.validate() == nil {
			t.Fatal("ambiguous push admitted", r)
		}
		if _, err := preparePush(root, r); err == nil {
			t.Fatal("invalid push plan")
		}
	}
	for _, raw := range []string{`{"operation":"push","path":"target","sourcePath":"\ud800","bytes":"0","sha256":"` + strings.Repeat("a", 64) + `","mode":"create","transferId":"` + strings.Repeat("a", 32) + `","timeoutMs":60000}`, `{"operation":"pull","path":"data","sourcePath":"","timeoutMs":5000}`, `{"operation":"push","path":"target","sourcePath":"source","mode":"create","mode":"replace","timeoutMs":60000}`} {
		if _, err := decodeRequest([]byte(raw)); err == nil {
			t.Fatal("noncanonical push decoded")
		}
	}
	r := valid
	r.Mode = "replace"
	if _, err := preparePush(root, r); err == nil {
		t.Fatal("replace invented missing destination")
	}
	write(t, filepath.Join(name, "target"), []byte("untouched"))
	if _, err := preparePush(root, valid); err == nil {
		t.Fatal("create admitted existing destination")
	}
	entries, _ := os.ReadDir(name)
	if len(entries) != 2 {
		t.Fatal("admission created artifacts", entries)
	}
	p, err := preparePush(root, func() request { r := valid; r.Path = "new"; return r }())
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	if err = push(p, valid, io.Discard); err == nil {
		t.Fatal("plan admitted different request")
	}
}

func TestPushCompleteBinaryEmptyCreateReplaceAndJournal(t *testing.T) {
	for _, data := range [][]byte{nil, {0, 255, 128, 1}, bytes.Repeat([]byte{0, 255, 128, 42}, 400000)} {
		name, root := testRoot(t)
		write(t, filepath.Join(name, "源 ; $(literal)"), data)
		r := pushRequest("源 ; $(literal)", "target", "create", data)
		out := &pushOutput{t: t}
		if err := runPush(t, root, r, out); err != nil || out.end == nil || !out.end.Completed || out.end.Atomic || !out.end.NamespaceAtomic || !out.end.SyncConfirmed {
			t.Fatal("create contract", err, out.end)
		}
		actual, err := os.ReadFile(filepath.Join(name, "target"))
		if err != nil || !bytes.Equal(actual, data) {
			t.Fatal("complete bytes", err)
		}
		info, _ := os.Stat(filepath.Join(name, "target"))
		if info.Mode().Perm() != 0600 {
			t.Fatal("target permissions", info.Mode())
		}
		j := journalFor(t, name, r)
		if j.State != "committed" || j.TargetIdentity != fileIdentity(info) || j.TemporaryIdentity != j.TargetIdentity {
			t.Fatal("commit journal", j)
		}
		if _, err = os.Lstat(filepath.Join(name, j.TemporaryName)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("temporary name remains", err)
		}
		replacement := []byte("replacement\x00\xff")
		write(t, filepath.Join(name, "source2"), replacement)
		second := pushRequest("source2", "target", "replace", replacement)
		second.TransferID = strings.Repeat("b", 32)
		if err = runPush(t, root, second, io.Discard); err != nil {
			t.Fatal(err)
		}
		actual, _ = os.ReadFile(filepath.Join(name, "target"))
		if !bytes.Equal(actual, replacement) {
			t.Fatal("replace bytes")
		}
		if journalFor(t, name, second).State != "committed" {
			t.Fatal("replace not journaled")
		}
	}
}

func TestPushLargeFileHasBoundedWorkingAllocation(t *testing.T) {
	name, root := testRoot(t)
	file, err := os.Create(filepath.Join(name, "source"))
	if err != nil {
		t.Fatal(err)
	}
	if err = file.Truncate(32*1024*1024 + 17); err != nil {
		t.Fatal(err)
	}
	file.Close()
	input, err := os.Open(filepath.Join(name, "source"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.New()
	if _, err = io.Copy(sum, input); err != nil {
		t.Fatal(err)
	}
	input.Close()
	r := pushRequest("source", "target", "create", nil)
	r.Bytes = strconv.Itoa(32*1024*1024 + 17)
	r.SHA256 = hex.EncodeToString(sum.Sum(nil))
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	if err = runPush(t, root, r, io.Discard); err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&after)
	if delta := after.TotalAlloc - before.TotalAlloc; delta > 2*1024*1024 {
		t.Fatal("push allocated proportional to complete file", delta)
	}
	target, err := os.Open(filepath.Join(name, "target"))
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	actual := sha256.New()
	count, err := io.Copy(actual, target)
	if err != nil || strconv.FormatInt(count, 10) != r.Bytes || hex.EncodeToString(actual.Sum(nil)) != r.SHA256 {
		t.Fatal("large push capped or changed", count, err)
	}
}

func TestPushWrongHashAndChangedSourceRetainArtifactsWithoutTargetChange(t *testing.T) {
	for _, changed := range []bool{false, true} {
		name, root := testRoot(t)
		data := bytes.Repeat([]byte{1}, transferChunkBytes*3)
		write(t, filepath.Join(name, "source"), data)
		write(t, filepath.Join(name, "target"), []byte("prior"))
		r := pushRequest("source", "target", "replace", data)
		out := &pushOutput{t: t}
		if changed {
			out.hook = func(phase string) {
				if phase == "writing" {
					if err := os.Truncate(filepath.Join(name, "source"), 1); err != nil {
						t.Fatal(err)
					}
				}
			}
		} else {
			r.SHA256 = strings.Repeat("0", 64)
		}
		if err := runPush(t, root, r, out); err == nil || out.end != nil {
			t.Fatal("failed source published", err)
		}
		actual, _ := os.ReadFile(filepath.Join(name, "target"))
		if string(actual) != "prior" {
			t.Fatal("failed push replaced target")
		}
		j := journalFor(t, name, r)
		if j.State != "writing" || j.TemporaryIdentity == "" {
			t.Fatal("uncertainty lost", j)
		}
		if _, err := os.Stat(filepath.Join(name, j.TemporaryName)); err != nil {
			t.Fatal("uncertain temporary artifact silently removed", err)
		}
	}
}

func TestPushLostFramesPreserveCommitBoundaryAndNeverReplay(t *testing.T) {
	for _, short := range []bool{false, true} {
		for _, failAt := range []int{1, 2, 3} {
			name, root := testRoot(t)
			data := []byte("source")
			write(t, filepath.Join(name, "source"), data)
			r := pushRequest("source", "target", "create", data)
			out := &pushOutput{t: t, failAt: failAt, short: short}
			if err := runPush(t, root, r, out); err == nil || out.end != nil {
				t.Fatal("lost frame false success", short, failAt, err)
			}
			j := journalFor(t, name, r)
			want := map[int]string{1: "writing", 2: "staged", 3: "committed"}[failAt]
			if j.State != want {
				t.Fatal("journal boundary", j.State, want)
			}
			target, err := os.ReadFile(filepath.Join(name, "target"))
			if failAt == 3 {
				if err != nil || !bytes.Equal(target, data) {
					t.Fatal("lost receipt lost actual commit", err)
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				t.Fatal("precommit output failure created target", err)
			}
			if _, err := preparePush(root, r); err == nil {
				t.Fatal("unacknowledged transfer replay admitted")
			}
		}
	}
}

func TestPushCreateCommitConflictNeverOverwritesAndReplaceDoesNotFollowSymlink(t *testing.T) {
	for _, mode := range []string{"create", "replace"} {
		name, root := testRoot(t)
		outside := t.TempDir()
		write(t, filepath.Join(outside, "sentinel"), []byte("outside"))
		data := []byte("owned")
		write(t, filepath.Join(name, "source"), data)
		if mode == "replace" {
			write(t, filepath.Join(name, "target"), []byte("prior"))
		}
		r := pushRequest("source", "target", mode, data)
		out := &pushOutput{t: t, hook: func(phase string) {
			if phase == "staged" {
				if mode == "create" {
					write(t, filepath.Join(name, "target"), []byte("competitor"))
				} else {
					if err := os.Remove(filepath.Join(name, "target")); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(filepath.Join(outside, "sentinel"), filepath.Join(name, "target")); err != nil {
						t.Fatal(err)
					}
				}
			}
		}}
		err := runPush(t, root, r, out)
		actual, _ := os.ReadFile(filepath.Join(name, "target"))
		if mode == "create" {
			if err == nil || string(actual) != "competitor" || journalFor(t, name, r).State != "committing" {
				t.Fatal("create overwrote concurrent target", err, string(actual))
			}
		} else if err != nil || !bytes.Equal(actual, data) {
			t.Fatal("replace followed external link", err)
		}
		sentinel, _ := os.ReadFile(filepath.Join(outside, "sentinel"))
		if string(sentinel) != "outside" {
			t.Fatal("external inode changed")
		}
	}
}

func TestPushDescriptorContainmentAndRootReplacement(t *testing.T) {
	name, root := testRoot(t)
	outside := t.TempDir()
	data := []byte("owned")
	write(t, filepath.Join(name, "source"), data)
	write(t, filepath.Join(outside, "source"), data)
	if err := os.Symlink(outside, filepath.Join(name, "escape")); err != nil {
		t.Fatal(err)
	}
	for _, r := range []request{pushRequest("escape/source", "target", "create", data), pushRequest("source", "escape/target", "create", data)} {
		if _, err := preparePush(root, r); err == nil {
			t.Fatal("push symlink escape admitted")
		}
	}
	r := pushRequest("source", "target", "create", data)
	moved := name + "-moved"
	out := &pushOutput{t: t, hook: func(phase string) {
		if phase == "writing" {
			if err := os.Rename(name, moved); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.RemoveAll(moved) })
			if err := os.Symlink(outside, name); err != nil {
				t.Fatal(err)
			}
		}
	}}
	if err := runPush(t, root, r, out); err != nil {
		t.Fatal(err)
	}
	actual, _ := os.ReadFile(filepath.Join(moved, "target"))
	if !bytes.Equal(actual, data) {
		t.Fatal("admitted descriptor lost original directory")
	}
	if _, err := os.Stat(filepath.Join(outside, "target")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("outside target created", err)
	}
}

func TestNativePushFramesAdmissionAndPostDispatchUnknown(t *testing.T) {
	binary := buildMutationBinary(t)
	name, _ := testRoot(t)
	data := []byte("owned")
	write(t, filepath.Join(name, "source"), data)
	for i, mode := range []string{"create", "replace", "create"} {
		r := pushRequest("source", "target", mode, data)
		r.TransferID = fmt.Sprintf("%032x", i+1)
		if i == 1 {
			r.SHA256 = strings.Repeat("0", 64)
		}
		output, err := mutationCommand(binary, name, r, "", "").Output()
		lines := strings.Split(strings.TrimSpace(string(output)), "\n")
		if i == 0 {
			if err != nil || len(lines) != 5 || !strings.Contains(lines[1], `"dispatched":true`) || !strings.Contains(lines[4], `"completed":true`) {
				t.Fatal("native success frames", string(output), err)
			}
		} else if i == 1 {
			if err == nil || len(lines) != 4 || !strings.Contains(lines[1], `"dispatched":true`) || !strings.Contains(lines[3], `"MUTATION_OUTCOME_UNKNOWN"`) {
				t.Fatal("post-dispatch failure", string(output), err)
			}
		} else if err == nil || len(lines) != 2 || !strings.Contains(lines[1], `"PUSH_ADMISSION_REJECTED"`) {
			t.Fatal("pre-dispatch create rejection", string(output), err)
		}
	}
}

func TestNativePushKilledAfterDurableWritingIntentRetainsOwnershipAndDrains(t *testing.T) {
	binary := buildMutationBinary(t)
	name, _ := testRoot(t)
	file, err := os.Create(filepath.Join(name, "source"))
	if err != nil {
		t.Fatal(err)
	}
	if err = file.Truncate(1024 * 1024 * 1024); err != nil {
		t.Fatal(err)
	}
	file.Close()
	r := pushRequest("source", "target", "create", nil)
	r.Bytes = strconv.Itoa(1024 * 1024 * 1024)
	r.SHA256 = strings.Repeat("0", 64)
	gate, gateID := testGate(t)
	child := mutationCommand(binary, name, r, gate, gateID)
	stdout, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { child.Process.Kill(); child.Wait() })
	scanner := bufio.NewScanner(stdout)
	for i := 0; i < 3; i++ {
		if !scanner.Scan() {
			t.Fatal("native push did not reach durable writing frame")
		}
	}
	if !strings.Contains(scanner.Text(), `"phase":"writing"`) {
		t.Fatal("writing admission missing", scanner.Text())
	}
	if err = child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err = child.Wait(); err == nil {
		t.Fatal("killed push completed")
	}
	j := journalFor(t, name, r)
	if j.State != "writing" || j.TemporaryIdentity == "" || j.TargetIdentity != "" {
		t.Fatal("killed push lost durable uncertainty", j)
	}
	info, err := os.Stat(filepath.Join(name, j.TemporaryName))
	if err != nil || fileIdentity(info) != j.TemporaryIdentity {
		t.Fatal("killed push temporary ownership lost", err)
	}
	if _, err = os.Stat(filepath.Join(name, "target")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("killed writing published target", err)
	}
	drain, err := lockGate(gate, gateID, testGateToken, gateDrain)
	if err != nil {
		t.Fatal(err)
	}
	drain.Close()
}

func TestPushExplicitDirectCreateReplaceAndPublicationJournal(t *testing.T) {
	name, root := testRoot(t)
	data := bytes.Repeat([]byte{0, 255, 128, 42}, 400000)
	write(t, filepath.Join(name, "source"), data)
	r := pushRequest("source", "target", "create", data)
	r.Publication = "direct"
	out := &pushOutput{t: t}
	if err := runPush(t, root, r, out); err != nil || out.end == nil || !out.end.Completed || out.end.NamespaceAtomic || out.end.Publication != "direct" || out.writes != 4 {
		t.Fatal("explicit direct contract", err, out.end, out.writes)
	}
	actual, _ := os.ReadFile(filepath.Join(name, "target"))
	if !bytes.Equal(actual, data) {
		t.Fatal("direct complete bytes")
	}
	j := journalFor(t, name, r)
	if j.State != "committed" || j.Publication != "direct" || j.TargetIdentity == j.TemporaryIdentity {
		t.Fatal("direct identity/journal", j)
	}
	replacement := []byte("new")
	write(t, filepath.Join(name, "source2"), replacement)
	second := pushRequest("source2", "target", "replace", replacement)
	second.Publication = "direct"
	second.TransferID = strings.Repeat("b", 32)
	if err := runPush(t, root, second, io.Discard); err != nil {
		t.Fatal(err)
	}
	newJournal := journalFor(t, name, second)
	if newJournal.TargetIdentity != j.TargetIdentity || newJournal.AdmittedTargetIdentity != j.TargetIdentity {
		t.Fatal("direct replacement must retain admitted inode", newJournal)
	}
	actual, _ = os.ReadFile(filepath.Join(name, "target"))
	if !bytes.Equal(actual, replacement) {
		t.Fatal("direct replacement bytes")
	}
}

func TestPushDirectPublishingLossRetainsTargetIdentityAndPriorBytes(t *testing.T) {
	for _, mode := range []string{"create", "replace"} {
		name, root := testRoot(t)
		data := []byte("payload")
		write(t, filepath.Join(name, "source"), data)
		if mode == "replace" {
			write(t, filepath.Join(name, "target"), []byte("prior"))
		}
		r := pushRequest("source", "target", mode, data)
		r.Publication = "direct"
		out := &pushOutput{t: t, failAt: 3}
		if err := runPush(t, root, r, out); err == nil || out.end != nil {
			t.Fatal("direct publishing output loss became success", err)
		}
		j := journalFor(t, name, r)
		if j.State != "publishing" || j.TargetIdentity == "" {
			t.Fatal("partial destination ownership lost", j)
		}
		info, err := os.Stat(filepath.Join(name, "target"))
		if err != nil || fileIdentity(info) != j.TargetIdentity {
			t.Fatal("direct target identity", err)
		}
		actual, _ := os.ReadFile(filepath.Join(name, "target"))
		if mode == "replace" && string(actual) != "prior" || mode == "create" && len(actual) != 0 {
			t.Fatal("copy proceeded after publishing frame loss")
		}
	}
}

func TestPushDirectRefusesChangedBindingBeforeTruncateAndRetainsPartialOnSourceChange(t *testing.T) {
	for _, binding := range []bool{false, true} {
		name, root := testRoot(t)
		data := bytes.Repeat([]byte{1}, transferChunkBytes*3)
		write(t, filepath.Join(name, "source"), data)
		write(t, filepath.Join(name, "target"), []byte("prior"))
		r := pushRequest("source", "target", "replace", data)
		r.Publication = "direct"
		out := &pushOutput{t: t, hook: func(phase string) {
			if binding && phase == "staged" {
				if err := os.Rename(filepath.Join(name, "target"), filepath.Join(name, "old-target")); err != nil {
					t.Fatal(err)
				}
				write(t, filepath.Join(name, "target"), []byte("competitor"))
			} else if !binding && phase == "publishing" {
				write(t, filepath.Join(name, ".vela-push-"+r.TransferID+".part"), []byte("changed"))
			}
		}}
		if err := runPush(t, root, r, out); err == nil || out.end != nil {
			t.Fatal("uncertain direct mutation completed", err)
		}
		j := journalFor(t, name, r)
		actual, _ := os.ReadFile(filepath.Join(name, "target"))
		if binding {
			if string(actual) != "competitor" || j.State != "committing" {
				t.Fatal("changed target binding was truncated", j.State, string(actual))
			}
		} else if j.State != "publishing" || j.TargetIdentity == "" || string(actual) != "changed" {
			t.Fatal("partial direct mutation was hidden/cleaned", j.State, string(actual))
		}
	}
}
