package workersup

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"dev.vilox/engine/internal/store"
)

func TestActualCollectFreezesAuthorSourceBytesAndVerifiesEveryGraphEntry(t *testing.T) {
	packageRoot, node, bootstrap := actualWorkerRuntime(t)
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root := t.TempDir()
	if err = os.MkdirAll(filepath.Join(root, "node_modules/@vilox"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(packageRoot, filepath.Join(root, "node_modules/@vilox/test")); err != nil {
		t.Fatal(err)
	}
	source := `import {test} from '@vilox/test';import {original} from './helper';test('frozen source',{requires:{}},async()=>{if(original!=='作者🙂')throw Error('source changed')});`
	helper := "export const original='作者🙂';\n"
	runtimeTestFile(t, root, "case.vilox.ts", source)
	runtimeTestFile(t, root, "helper.ts", helper)
	supervisor := &Supervisor{Store: db, Node: node, Bootstrap: bootstrap}
	defer supervisor.Close(context.Background())
	definition, err := supervisor.Collect(context.Background(), "w", root, []string{"case.vilox.ts"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(definition.SnapshotPath)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := VerifySnapshot(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.SourceFiles) != 2 || len(snapshot.SourceGraph) != 2 {
		t.Fatal(snapshot.SourceGraph, snapshot.SourceFiles)
	}
	for path, text := range map[string]string{"case.vilox.ts": source, "helper.ts": helper} {
		body, err := base64.StdEncoding.Strict().DecodeString(snapshot.SourceFiles[path])
		if err != nil || string(body) != text || Hash(body) != snapshot.SourceGraph[path] {
			t.Fatal("original author bytes lost", path, string(body), err)
		}
	}
	runtimeTestFile(t, root, "helper.ts", "export const original='changed on disk'")
	for _, mode := range []string{"tampered", "missing", "foreign", "invalid-base64"} {
		t.Run(mode, func(t *testing.T) {
			var value map[string]any
			if err := json.Unmarshal(raw, &value); err != nil {
				t.Fatal(err)
			}
			files := value["sourceFiles"].(map[string]any)
			switch mode {
			case "tampered":
				files["helper.ts"] = base64.StdEncoding.EncodeToString([]byte("changed"))
			case "missing":
				delete(files, "helper.ts")
			case "foreign":
				files["foreign.ts"] = files["helper.ts"]
				delete(files, "helper.ts")
			case "invalid-base64":
				files["helper.ts"] = "not base64"
			}
			body, _ := json.Marshal(value)
			value["hash"], err = SnapshotHash(body)
			if err != nil {
				t.Fatal(err)
			}
			body, _ = json.Marshal(value)
			if _, err = VerifySnapshot(body); err == nil || err.Error() != "DEFINITION_SOURCE_MISMATCH" {
				t.Fatal("a valid envelope hid unproven source bytes", mode, err)
			}
		})
	}
	frozen, err := os.ReadFile(definition.SnapshotPath)
	if err != nil || string(frozen) != string(raw) {
		t.Fatal("workspace edit rewrote frozen original", err)
	}
}
