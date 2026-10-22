package workersup

import (
	"context"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestActualCollectionPreservesOptionalConfigPresence(t *testing.T) {
	workerRoot, node, bootstrap := actualFlowSelectorWorker(t)
	for _, tc := range []struct {
		name   string
		config map[string]any
	}{
		{name: "absent"},
		{name: "explicit empty", config: map[string]any{}},
		{name: "named scopes", config: map[string]any{"mockScopes": map[string]any{"named": []any{map[string]any{"id": "named-pass", "action": "pass"}}}, "vars": map[string]any{"author": "retained"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			root := t.TempDir()
			if err = os.MkdirAll(filepath.Join(root, "node_modules", "@vilox"), 0700); err != nil {
				t.Fatal(err)
			}
			if err = os.Symlink(workerRoot, filepath.Join(root, "node_modules", "@vilox", "wright")); err != nil {
				t.Fatal(err)
			}
			runtimeTestFile(t, root, "case.vilox.ts", "import {test} from '@vilox/wright';test('optional config',{requires:{}},async()=>{});")
			s := &Supervisor{Store: db, Node: node, Bootstrap: bootstrap}
			definition, err := s.Collect(context.Background(), "workspace", root, []string{"case.vilox.ts"}, tc.config, "", nil)
			if err != nil || len(definition.Manifest) != 1 {
				t.Fatal("actual Worker failed to collect optional configuration", definition, err)
			}
			jobs, err := os.ReadDir(filepath.Join(db.Root, "jobs"))
			if err != nil || len(jobs) != 1 {
				t.Fatal("collection did not produce exactly one job", jobs, err)
			}
			raw, err := os.ReadFile(filepath.Join(db.Root, "jobs", jobs[0].Name(), "input.json"))
			if err != nil {
				t.Fatal(err)
			}
			var input map[string]json.RawMessage
			if err = json.Unmarshal(raw, &input); err != nil {
				t.Fatal(err)
			}
			encoded, present := input["config"]
			if present != (tc.config != nil) {
				t.Fatalf("optional config presence changed: present=%v config=%#v", present, tc.config)
			}
			if tc.config != nil {
				expected, err := json.Marshal(tc.config)
				if err != nil || string(encoded) != string(expected) {
					t.Fatal("explicit configuration changed at Worker boundary", string(encoded), err)
				}
				for key, expected := range tc.config {
					if !reflect.DeepEqual(definition.Config[key], expected) {
						t.Fatal("frozen author configuration changed", key, definition.Config[key], expected)
					}
				}
			}
		})
	}
}

func TestActualCollectionStillRejectsExplicitNullConfig(t *testing.T) {
	workerRoot, node, bootstrap := actualFlowSelectorWorker(t)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "node_modules", "@vilox"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(workerRoot, filepath.Join(root, "node_modules", "@vilox", "wright")); err != nil {
		t.Fatal(err)
	}
	runtimeTestFile(t, root, "case.vilox.ts", "import {test} from '@vilox/wright';test('null config',{requires:{}},async()=>{});")
	input, output := filepath.Join(root, "input.json"), filepath.Join(root, "snapshot.json")
	runtimeTestFile(t, root, "input.json", map[string]any{"root": root, "entryPoints": []string{"case.vilox.ts"}, "config": nil})
	_, err := (&Supervisor{Node: node, Bootstrap: bootstrap}).execute(context.Background(), []string{"collect", input, output}, nil, time.Minute)
	var failure *CollectionError
	if !errors.As(err, &failure) || failure.Error() != "INVALID_MOCK_CONFIG" {
		t.Fatal("explicit null became an absent or empty config", err)
	}
	if _, err = os.Stat(output); !os.IsNotExist(err) {
		t.Fatal("invalid configuration published a snapshot", err)
	}
}
