package workersup

import (
	"context"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestFlowExportPassesExactSourceAndValuesInPrivateTemporaryInput(t *testing.T) {
	worker := collectionWorker(t, `import fs from 'node:fs';const path=process.argv[3];if(process.argv[2]!=='export-flow'||(fs.statSync(path).mode&0o777)!==0o600)process.exit(1);const definition=JSON.parse(fs.readFileSync(path,'utf8'));console.log(JSON.stringify({source:JSON.stringify(definition)}));`)
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	worker.Store = db
	source := "case: quoted \"source\"\nrequires: {greeting: ui}\ninputs: {name: string}\nsteps: []\n"
	values := map[string]string{"name": "多行\nsecond line \"quoted\""}
	exported, err := worker.ExportFlow(context.Background(), source, values)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Source string            `json:"source"`
		Inputs map[string]string `json:"inputs"`
	}
	if err = json.Unmarshal([]byte(exported), &decoded); err != nil || decoded.Source != source || decoded.Inputs["name"] != values["name"] {
		t.Fatal("saved Flow source/values did not reach the same worker export", decoded, err)
	}
	files, err := os.ReadDir(db.Root)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if strings.HasPrefix(file.Name(), "flow-export-") {
			t.Fatal("private temporary input survived export", file.Name())
		}
	}
}

func TestFlowExportFailureHasNoPartialArtifactOrAuthorErrorText(t *testing.T) {
	worker := collectionWorker(t, `console.log(JSON.stringify({source:'partial private author source'}));console.error('private Flow or input');process.exitCode=65;`)
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	worker.Store = db
	text, err := worker.ExportFlow(context.Background(), "private Flow", nil)
	if text != "" || err == nil || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "partial") {
		t.Fatal("failed export exposed a partial source or private exception", err)
	}
	files, readErr := os.ReadDir(db.Root)
	if readErr != nil {
		t.Fatal(readErr)
	}
	for _, file := range files {
		if strings.HasPrefix(file.Name(), "flow-export-") {
			t.Fatal("private failed export input survived", file.Name())
		}
	}
}
