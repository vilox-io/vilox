package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProtectedPushRefusesToolTargetsAndAliasesBeforeDispatch(t *testing.T) {
	binary := buildMutationBinary(t)
	name, root, protection := protectedFixture(t)
	data := []byte("upload source")
	write(t, filepath.Join(name, "source"), data)
	for alias, target := range map[string]string{"tool-alias": "code_cache/tool", "nested-alias": "code_cache/tool/nested", "file-alias": "code_cache/tool/nested/sentinel"} {
		if err := root.Symlink(target, alias); err != nil {
			t.Fatal(err)
		}
	}
	if err := root.Link("code_cache/tool/nested/sentinel", "hardlink"); err != nil {
		t.Fatal(err)
	}
	gate, gateID := testGate(t)
	for _, target := range []string{"code_cache", "code_cache/tool", "code_cache/tool/new", "code_cache/tool/nested/sentinel", "tool-alias/new", "nested-alias/new", "file-alias", "hardlink"} {
		for _, publication := range []string{"atomic", "direct"} {
			for _, mode := range []string{"create", "replace"} {
				r := pushRequest("source", target, mode, data)
				r.Publication = publication
				cmd := mutationCommand(binary, name, r, gate, gateID)
				cmd.Args = append(cmd.Args, "--protected-path", protection.name, "--protected-id", protection.identity)
				output, err := cmd.Output()
				if err == nil || bytes.Count(output, []byte("\n")) != 2 || !strings.Contains(string(output), "PROTECTED_TOOL_PATH") || strings.Contains(string(output), "dispatched") {
					t.Fatal("not a protected pre-dispatch refusal", target, mode, publication, string(output), err)
				}
			}
		}
	}
	if err := filepath.WalkDir(name, func(p string, _ os.DirEntry, err error) error {
		if err == nil && strings.HasPrefix(filepath.Base(p), ".vela-push-") {
			t.Fatal("refusal created transfer artifact", p)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if data, err := root.ReadFile("code_cache/tool/nested/sentinel"); err != nil || string(data) != "owned tool" {
		t.Fatal("protected tool bytes changed", err)
	}
}

func TestProtectedPushAllowsSiblingCreateAndReplace(t *testing.T) {
	name, root, protection := protectedFixture(t)
	data := []byte("full upload \x00\xff")
	write(t, filepath.Join(name, "source"), data)
	for i, publication := range []string{"atomic", "direct"} {
		target := "code_cache/sibling-" + publication
		for j, mode := range []string{"create", "replace"} {
			r := pushRequest("source", target, mode, data)
			r.Publication, r.TransferID = publication, fmt.Sprintf("%032x", i*2+j+1)
			if err := protection.admit(root, r); err != nil {
				t.Fatal(err)
			}
			plan, err := preparePush(root, r)
			if err != nil {
				t.Fatal(err)
			}
			plan.protection, plan.root = protection, root
			output := &pushOutput{t: t}
			err = push(plan, r, output)
			plan.close()
			if err != nil || output.end == nil || !output.end.Completed {
				t.Fatal("ordinary protected upload failed", publication, mode, err)
			}
			if actual, err := root.ReadFile(target); err != nil || !bytes.Equal(actual, data) {
				t.Fatal("ordinary uploaded bytes mismatch", err)
			}
		}
	}
}

func TestProtectedPushRechecksNamespaceBeforeCommitAndDirectTruncation(t *testing.T) {
	for _, scenario := range []struct{ publication, phase string }{{"atomic", "staged"}, {"direct", "staged"}, {"direct", "publishing"}} {
		t.Run(scenario.publication+"-"+scenario.phase, func(t *testing.T) {
			name, root, protection := protectedFixture(t)
			data := []byte("upload source")
			write(t, filepath.Join(name, "source"), data)
			if err := root.Mkdir("ordinary", 0700); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(name, "ordinary/sentinel"), []byte("prior bytes"))
			r := pushRequest("source", "ordinary/sentinel", "replace", data)
			r.Publication = scenario.publication
			plan, err := preparePush(root, r)
			if err != nil {
				t.Fatal(err)
			}
			defer plan.close()
			plan.protection, plan.root = protection, root
			output := &pushOutput{t: t, hook: func(phase string) {
				if phase == scenario.phase {
					if err := root.Rename("ordinary", "retained"); err != nil {
						t.Fatal(err)
					}
					if err := root.Symlink("code_cache/tool/nested", "ordinary"); err != nil {
						t.Fatal(err)
					}
				}
			}}
			if err := push(plan, r, output); err == nil || output.end != nil {
				t.Fatal("changed publication namespace completed", err)
			}
			for target, expected := range map[string]string{"code_cache/tool/nested/sentinel": "owned tool", "retained/sentinel": "prior bytes"} {
				if actual, err := root.ReadFile(target); err != nil || string(actual) != expected {
					t.Fatal("upload changed protected or prior bytes", target, err)
				}
			}
			if _, err := root.Stat("retained/.vela-push-" + r.TransferID + ".json"); err != nil {
				t.Fatal("dispatched error lost journal", err)
			}
		})
	}
}
