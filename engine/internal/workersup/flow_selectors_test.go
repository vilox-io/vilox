package workersup

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func flowSelectorSnapshot(t *testing.T, declaration any) Snapshot {
	t.Helper()
	source := "case: source\nrequires: {}\nsteps: []\n"
	var snapshot Snapshot
	asset := `{"path":"case.flow.yaml","hash":"` + Hash([]byte(source)) + `","base64":"` + base64.StdEncoding.EncodeToString([]byte(source)) + `"}`
	if err := json.Unmarshal([]byte(`{"assets":{"case.flow.yaml":`+asset+`}}`), &snapshot); err != nil {
		t.Fatal(err)
	}
	var err error
	snapshot.FlowSelectors, err = json.Marshal(declaration)
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}
func flowSelectorAssetDeclaration() map[string]any {
	source := "case: source\nrequires: {}\nsteps: []\n"
	return map[string]any{"kind": "asset", "path": "case.flow.yaml", "sourceHash": Hash([]byte(source)), "selectors": []any{map[string]any{"kind": "nth", "index": 0, "locator": map[string]any{"kind": "descendant", "ancestor": map[string]any{"id": "pane"}, "locator": map[string]any{"role": "button", "label": map[string]any{"mode": "regex", "pattern": "^Submit", "flags": "im"}}}}}}
}

func TestFlowSelectorDeclarationsBindFrozenBytesAndEngineCompiler(t *testing.T) {
	asset := flowSelectorAssetDeclaration()
	snapshot := flowSelectorSnapshot(t, []any{asset})
	source := "case: source\nrequires: {}\nsteps: []\n"
	if err := validateFlowSelectors(snapshot, source); err != nil {
		t.Fatal(err)
	}
	inline := map[string]any{"kind": "inline", "source": source, "sourceHash": Hash([]byte(source)), "selectors": asset["selectors"]}
	if err := validateFlowSelectors(flowSelectorSnapshot(t, []any{inline}), ""); err != nil {
		t.Fatal(err)
	}
	spelledPath := flowSelectorAssetDeclaration()
	spelledPath["path"] = "./saved.flow.yaml"
	spelled := flowSelectorSnapshot(t, []any{spelledPath})
	stored := spelled.Assets["case.flow.yaml"]
	stored.Path = "./saved.flow.yaml"
	spelled.Assets[stored.Path] = stored
	if err := validateFlowSelectors(spelled, ""); err != nil {
		t.Fatal("an exact valid Worker asset key was normalized into another identity", err)
	}
	for _, pattern := range []string{"(?<=a)b", `(a)\1`, "["} {
		invalid := flowSelectorAssetDeclaration()
		invalid["selectors"] = []any{map[string]any{"text": map[string]any{"mode": "regex", "pattern": pattern}}}
		if err := validateFlowSelectors(flowSelectorSnapshot(t, []any{invalid}), source); err == nil || err.Error() != "SELECTOR_REGEX_INVALID" {
			t.Fatalf("non-RE2 pattern accepted or disclosed: %v", err)
		}
	}
}

func TestFlowSelectorInventoryRejectsMalformedMissingOrChangedDeclarations(t *testing.T) {
	for _, name := range []string{"missing", "null", "object", "missing-selectors", "extra-field", "missing-hash", "wrong-hash", "extra-source", "unknown-kind", "escaped-path", "duplicate", "asset-changed", "asset-path-changed", "asset-encoding", "inline-changed", "inline-missing-source", "direct-omitted", "direct-changed", "invalid-selector"} {
		t.Run(name, func(t *testing.T) {
			declaration := flowSelectorAssetDeclaration()
			snapshot := flowSelectorSnapshot(t, []any{declaration})
			direct := "case: source\nrequires: {}\nsteps: []\n"
			switch name {
			case "missing":
				snapshot.FlowSelectors = nil
			case "null":
				snapshot.FlowSelectors = json.RawMessage("null")
			case "object":
				snapshot.FlowSelectors = json.RawMessage("{}")
			case "missing-selectors":
				delete(declaration, "selectors")
			case "extra-field":
				declaration["trustMe"] = true
			case "missing-hash":
				delete(declaration, "sourceHash")
			case "wrong-hash":
				declaration["sourceHash"] = strings.Repeat("0", 64)
			case "extra-source":
				declaration["source"] = direct
			case "unknown-kind":
				declaration["kind"] = "config"
			case "escaped-path":
				declaration["path"] = "../case.flow.yaml"
			case "duplicate":
				snapshot = flowSelectorSnapshot(t, []any{declaration, declaration})
			case "asset-changed":
				a := snapshot.Assets["case.flow.yaml"]
				a.Base64 = base64.StdEncoding.EncodeToString([]byte("changed"))
				snapshot.Assets["case.flow.yaml"] = a
			case "asset-path-changed":
				a := snapshot.Assets["case.flow.yaml"]
				a.Path = "other.yaml"
				snapshot.Assets["case.flow.yaml"] = a
			case "asset-encoding":
				a := snapshot.Assets["case.flow.yaml"]
				a.Base64 = "!invalid"
				snapshot.Assets["case.flow.yaml"] = a
			case "inline-changed":
				declaration = map[string]any{"kind": "inline", "source": "changed", "sourceHash": Hash([]byte(direct)), "selectors": []any{}}
				direct = ""
			case "inline-missing-source":
				declaration = map[string]any{"kind": "inline", "sourceHash": Hash(nil), "selectors": []any{}}
				direct = ""
			case "direct-omitted":
				snapshot = flowSelectorSnapshot(t, []any{})
			case "direct-changed":
				direct = "other source"
			case "invalid-selector":
				declaration["selectors"] = []any{map[string]any{"id": "field", "surprise": true}}
			}
			if name == "missing-selectors" || name == "extra-field" || name == "missing-hash" || name == "wrong-hash" || name == "extra-source" || name == "unknown-kind" || name == "escaped-path" || strings.HasPrefix(name, "inline-") || name == "invalid-selector" {
				snapshot.FlowSelectors, _ = json.Marshal([]any{declaration})
			}
			if err := validateFlowSelectors(snapshot, direct); err == nil {
				t.Fatal("malformed or unbound Flow selector inventory accepted")
			}
		})
	}
	if err := validateFlowSelectors(flowSelectorSnapshot(t, []any{}), ""); err != nil {
		t.Fatal("an explicit empty static inventory must allow dynamic-body-only author code", err)
	}
}

// The optional path permits checking a separately compiled candidate without
// overwriting the active product dist. Normal CI uses its actual built Worker.
func actualFlowSelectorWorker(t *testing.T) (string, string, string) {
	t.Helper()
	root, node, bootstrap := actualWorkerRuntime(t)
	if candidate := os.Getenv("VILOX_TEST_WORKER_ROOT"); candidate != "" {
		var err error
		root, err = filepath.Abs(candidate)
		if err != nil {
			t.Fatal(err)
		}
		bootstrap = filepath.Join(root, "dist", "runner.js")
	}
	return root, node, bootstrap
}

func TestActualCollectedFlowsCompileCanonicalSelectorsBeforePublication(t *testing.T) {
	workerRoot, node, bootstrap := actualFlowSelectorWorker(t)
	for _, mode := range []string{"direct", "asset", "exported", "dynamic"} {
		t.Run(mode, func(t *testing.T) {
			db, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			supervisor := &Supervisor{Store: db, Node: node, Bootstrap: bootstrap}
			root := t.TempDir()
			if err = os.MkdirAll(filepath.Join(root, "node_modules", "@vilox"), 0700); err != nil {
				t.Fatal(err)
			}
			if err = os.Symlink(workerRoot, filepath.Join(root, "node_modules", "@vilox", "test")); err != nil {
				t.Fatal(err)
			}
			badSource := `{"case":"bad RE2","requires":{},"steps":[{"tap":{"text":{"mode":"regex","pattern":"(?<=a)b"}}}]}`
			entries := []string{}
			flowSource := badSource
			if mode != "direct" {
				flowSource = ""
				entries = []string{"case.vilox.ts"}
				body := ""
				switch mode {
				case "asset":
					runtimeTestFile(t, root, "case.flow.yaml", badSource)
					body = "import {test,flow} from '@vilox/test';test('asset',{requires:{}},async()=>{await flow('case.flow.yaml')});"
				case "exported":
					body, err = supervisor.ExportFlow(context.Background(), badSource, nil)
					if err != nil {
						t.Fatal(err)
					}
				case "dynamic":
					body = "import {test,inlineFlow} from '@vilox/test';test('dynamic',{requires:{}},async()=>{await inlineFlow(" + quotedRuntimeTestJSON(badSource) + ")});"
				}
				runtimeTestFile(t, root, "case.vilox.ts", body)
			}
			definition, err := supervisor.Collect(context.Background(), "workspace", root, entries, map[string]any{}, flowSource, nil)
			if mode == "dynamic" {
				if err != nil {
					t.Fatal("runtime-only Flow was falsely promised static inspection", err)
				}
				raw, readErr := os.ReadFile(definition.SnapshotPath)
				if readErr != nil {
					t.Fatal(readErr)
				}
				snapshot, verifyErr := VerifySnapshot(raw)
				if verifyErr != nil || string(snapshot.FlowSelectors) != "[]" {
					t.Fatalf("dynamic inventory: %s %v", snapshot.FlowSelectors, verifyErr)
				}
				return
			}
			if err == nil || err.Error() != "SELECTOR_REGEX_INVALID" {
				t.Fatalf("bad RE2 reached definition publication: %+v %v", definition, err)
			}
			if _, err := os.Stat(filepath.Join(db.Root, "definitions")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("failed collection published immutable definitions", err)
			}
			validSource := strings.Replace(badSource, "(?<=a)b", "^Submit", 1)
			if mode == "direct" {
				flowSource = validSource
			} else if mode == "asset" {
				runtimeTestFile(t, root, "case.flow.yaml", validSource)
			} else {
				body, exportErr := supervisor.ExportFlow(context.Background(), validSource, nil)
				if exportErr != nil {
					t.Fatal(exportErr)
				}
				runtimeTestFile(t, root, "case.vilox.ts", body)
			}
			definition, err = supervisor.Collect(context.Background(), "workspace", root, entries, map[string]any{}, flowSource, nil)
			if err != nil {
				t.Fatal("valid canonical Flow did not publish", err)
			}
			raw, err := os.ReadFile(definition.SnapshotPath)
			if err != nil {
				t.Fatal(err)
			}
			snapshot, err := VerifySnapshot(raw)
			if err != nil || validateFlowSelectors(snapshot, flowSource) != nil || !strings.Contains(string(snapshot.FlowSelectors), "^Submit") {
				t.Fatal("published definition lost its validated compiler output", err)
			}
		})
	}
}

func TestFlowSelectorSnapshotTamperingCannotKeepItsOldHash(t *testing.T) {
	snapshot := flowSelectorSnapshot(t, []any{flowSelectorAssetDeclaration()})
	value := map[string]any{"protocolVersion": contracts.ProtocolVersion, "manifest": []any{map[string]any{"testId": "test"}}, "assets": snapshot.Assets, "flowSelectors": snapshot.FlowSelectors}
	prefix, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	raw := append(append([]byte{}, prefix[:len(prefix)-1]...), []byte(`,"hash":"`+Hash(prefix)+`"}`)...)
	verified, err := VerifySnapshot(raw)
	if err != nil || validateFlowSelectors(verified, "") != nil {
		t.Fatal("valid inventory was not bound to snapshot hash", err)
	}
	tampered := []byte(strings.Replace(string(raw), "^Submit", "^Other!", 1))
	if _, err := VerifySnapshot(tampered); err == nil {
		t.Fatal("changed selector declaration retained snapshot identity")
	}
}
