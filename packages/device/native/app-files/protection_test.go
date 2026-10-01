package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func protectedFixture(t *testing.T) (string, *os.Root, *toolProtection) {
	t.Helper()
	name, root := testRoot(t)
	if err := root.MkdirAll("code_cache/tool/nested", 0700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(name, "code_cache/tool/nested/sentinel"), []byte("owned tool"))
	info, err := root.Stat("code_cache/tool")
	if err != nil {
		t.Fatal(err)
	}
	p, err := admitProtection(root, "code_cache/tool", fileIdentity(info))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.directory.Close() })
	return name, root, p
}

func TestProtectedMutationRejectsDirectoriesDescendantsAndAliases(t *testing.T) {
	name, root, p := protectedFixture(t)
	for link, target := range map[string]string{"cache-alias": "code_cache", "tool-alias": "code_cache/tool", "nested-alias": "code_cache/tool/nested", "file-alias": "code_cache/tool/nested/sentinel"} {
		if err := root.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	if err := root.Link("code_cache/tool/nested/sentinel", "hardlink"); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"code_cache", "code_cache/tool", "code_cache/tool/nested", "code_cache/tool/new", "cache-alias", "tool-alias", "tool-alias/new", "nested-alias", "nested-alias/new", "file-alias", "hardlink"} {
		for _, r := range []request{mkdirRequest(target, true), removeRequest(target, true), removeRequest(target, false)} {
			if err := p.admit(root, r); !errors.Is(err, errProtectedTool) {
				t.Fatalf("protected alias admitted: %s %s: %v", r.Operation, target, err)
			}
		}
	}
	if data, err := os.ReadFile(filepath.Join(name, "code_cache/tool/nested/sentinel")); err != nil || string(data) != "owned tool" {
		t.Fatal("tool touched", err)
	}
}

func TestProtectedRecursiveAdmissionPrecedesAllDeletion(t *testing.T) {
	name, root, p := protectedFixture(t)
	root.Mkdir("victim", 0700)
	write(t, filepath.Join(name, "victim/ordinary"), []byte("keep"))
	root.Symlink("../code_cache/tool/nested", "victim/alias")
	if err := p.admit(root, removeRequest("victim", true)); !errors.Is(err, errProtectedTool) {
		t.Fatal("recursive alias not refused", err)
	}
	if data, err := root.ReadFile("victim/ordinary"); err != nil || string(data) != "keep" {
		t.Fatal("preflight changed tree", err)
	}
}

func TestProtectedMutationsPermitSiblingsAndUnlinkExternalSymlinks(t *testing.T) {
	name, root, p := protectedFixture(t)
	for _, r := range []request{mkdirRequest("code_cache/owned/a/b", true), mkdirRequest("normal", false)} {
		result, err := mutateProtected(root, r, p)
		if err != nil || !result.Completed {
			t.Fatal(r, result, err)
		}
	}
	write(t, filepath.Join(name, "code_cache/owned/a/b/data"), []byte("fixture"))
	if err := root.Symlink("../normal", "code_cache/sibling-alias"); err != nil {
		t.Fatal(err)
	}
	if _, err := mutateProtected(root, mkdirRequest("code_cache/sibling-alias/new", false), p); err != nil {
		t.Fatal("internal sibling alias semantics", err)
	}
	if _, err := mutateProtected(root, removeRequest("code_cache/sibling-alias/new", false), p); err != nil {
		t.Fatal("internal alias removal", err)
	}
	outside := t.TempDir()
	write(t, filepath.Join(outside, "sentinel"), []byte("external"))
	root.Symlink(outside, "code_cache/owned/outside")
	root.Symlink("missing", "code_cache/owned/dangling")
	for _, r := range []request{removeRequest("code_cache/owned", true), removeRequest("normal", false), removeRequest("absent", true)} {
		result, err := mutateProtected(root, r, p)
		if err != nil || !result.Completed {
			t.Fatal(r, result, err)
		}
	}
	if _, err := root.Stat("code_cache/owned"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("owned tree still present", err)
	}
	if data, err := os.ReadFile(filepath.Join(outside, "sentinel")); err != nil || string(data) != "external" {
		t.Fatal("external target changed", err)
	}
	if err := p.confirm(root); err != nil {
		t.Fatal(err)
	}
	if _, err := mutateProtected(root, mkdirRequest("missing/child", false), p); err == nil {
		t.Fatal("implicit parents")
	}
	if _, err := mutateProtected(root, removeRequest("absent", false), p); err == nil {
		t.Fatal("missing nonrecursive removal")
	}
}

func TestProtectedMutationRechecksAdmissionAfterNamespaceChanges(t *testing.T) {
	_, root, p := protectedFixture(t)
	root.Mkdir("ordinary", 0700)
	r := mkdirRequest("ordinary/new", false)
	if err := p.admit(root, r); err != nil {
		t.Fatal(err)
	}
	root.Remove("ordinary")
	root.Symlink("code_cache/tool/nested", "ordinary")
	if _, err := mutateProtected(root, r, p); err == nil {
		t.Fatal("late alias entered protected directory")
	}
	if _, err := root.Stat("code_cache/tool/nested/new"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("late alias mutated tool", err)
	}
	root.Rename("code_cache", "old_cache")
	root.Symlink("old_cache", "code_cache")
	if p.confirm(root) == nil {
		t.Fatal("replaced ancestor accepted")
	}
}

func TestProtectedAdmissionRejectsInvalidIdentityAndSymlinkAncestry(t *testing.T) {
	_, root, p := protectedFixture(t)
	root.Symlink("code_cache", "alias")
	for _, item := range []struct{ name, id string }{{".", p.identity}, {"../escape", p.identity}, {"code_cache/tool", "0:0:0"}, {"alias/tool", p.identity}, {"missing", p.identity}, {"code_cache/tool/nested/sentinel", p.identity}} {
		if admitted, err := admitProtection(root, item.name, item.id); err == nil {
			admitted.directory.Close()
			t.Fatal("unsafe protection admitted", item)
		}
	}
}

func TestProtectedProtocolRejectsBeforeDispatchAndCompletesOrdinaryMutation(t *testing.T) {
	binary := buildMutationBinary(t)
	name, root, p := protectedFixture(t)
	gate, gateID := testGate(t)
	for _, item := range []struct {
		r        request
		id, code string
	}{{removeRequest("code_cache", true), p.identity, "PROTECTED_TOOL_PATH"}, {mkdirRequest("code_cache/tool/new", true), p.identity, "PROTECTED_TOOL_PATH"}, {mkdirRequest("ordinary", false), "0:0:0", "PROTECTION_UNAVAILABLE"}, {mkdirRequest("ordinary", false), p.identity, ""}} {
		cmd := mutationCommand(binary, name, item.r, gate, gateID)
		cmd.Args = append(cmd.Args, "--protected-path", "code_cache/tool", "--protected-id", item.id)
		output, err := cmd.Output()
		if item.code != "" {
			if err == nil || bytes.Count(output, []byte("\n")) != 2 || !strings.Contains(string(output), item.code) || strings.Contains(string(output), "dispatched") {
				t.Fatal("not a two-frame refusal", string(output), err)
			}
		} else if err != nil || bytes.Count(output, []byte("\n")) != 3 || !strings.Contains(string(output), `"completed":true`) {
			t.Fatal("ordinary mutation failed", string(output), err)
		}
	}
	if _, err := root.Stat("ordinary"); err != nil {
		t.Fatal(err)
	}
	if err := p.confirm(root); err != nil {
		t.Fatal(err)
	}
}
