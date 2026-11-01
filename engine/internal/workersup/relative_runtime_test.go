package workersup

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestWorkerRelativeConfiguredPathsSurviveChildWorkingDirectory(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	bootstrap := filepath.Join(t.TempDir(), "worker.mjs")
	if err = os.WriteFile(bootstrap, []byte(framedWorkerFixture(`writeWorkerResult(JSON.stringify({cwd:process.cwd(),executed:true}));`)), 0600); err != nil {
		t.Fatal(err)
	}
	expectedDirectory, err := filepath.EvalSymlinks(filepath.Dir(bootstrap))
	if err != nil {
		t.Fatal(err)
	}
	relativeNode, err := filepath.Rel(cwd, node)
	if err != nil {
		t.Fatal(err)
	}
	relativeBootstrap, err := filepath.Rel(cwd, bootstrap)
	if err != nil {
		t.Fatal(err)
	}
	for _, paths := range []struct{ node, bootstrap string }{
		{node, relativeBootstrap}, {relativeNode, bootstrap}, {relativeNode, relativeBootstrap},
	} {
		s := &Supervisor{Node: paths.node, Bootstrap: paths.bootstrap}
		result, err := s.execute(context.Background(), nil, nil, time.Second)
		if err != nil || result["executed"] != true || result["cwd"] != expectedDirectory {
			t.Fatalf("relative runtime paths failed: %v %v", result, err)
		}
	}
}
