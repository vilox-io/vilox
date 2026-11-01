package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	productcli "dev.vilox/engine/internal/cli"
	"dev.vilox/engine/internal/contracts"
)

func TestProductWatchRerunsChangedTypeScriptThroughActualWorker(t *testing.T) {
	h := newBlackBoxHost(t, 0)
	workspace := h.workspace(t, "watch source changes")
	source := filepath.Join(h.root, "watched.vilox.ts")
	write := func(value string) {
		t.Helper()
		body := "import {test,expect} from '@vilox/test';test('watch',{requires:{greeting:'ui',value:'value'}},async context=>{await context.app.launch();await expect(context.app.getByTestId('greeting'),'greeting').toHaveText('你好，林同学');await expect(" + value + ",'value').toEqual(1);});"
		if err := os.WriteFile(source, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("1")
	stdout, writer := io.Pipe()
	defer stdout.Close()
	stderr, errWriter := io.Pipe()
	defer stderr.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() {
		done <- executeTestSession(ctx, h.cli, workspace, productcli.TestOptions{Files: []string{"watched.vilox.ts"}, Devices: []string{"fake-device-1"}, Watch: true, Reporters: []string{"junit"}}, filepath.Join(h.root, "watch-results"), writer, errWriter, nil)
		writer.Close()
		errWriter.Close()
	}()
	go io.Copy(io.Discard, stderr)
	results := make(chan contracts.Run, 3)
	decodeErrors := make(chan error, 1)
	go func() {
		decoder := json.NewDecoder(stdout)
		for {
			var run contracts.Run
			if err := decoder.Decode(&run); err != nil {
				decodeErrors <- err
				return
			}
			results <- run
		}
	}()
	next := func() contracts.Run {
		t.Helper()
		select {
		case run := <-results:
			return run
		case err := <-decodeErrors:
			t.Fatal(err)
		case <-time.After(15 * time.Second):
			t.Fatal("watch did not publish a run")
		}
		return contracts.Run{}
	}
	first := next()
	if first.Verdict.ExitCode != 0 || first.SealedAt == "" {
		t.Fatal(first)
	}
	write("2")
	second := next()
	if second.RunID == first.RunID || second.DefinitionHash == first.DefinitionHash || second.Verdict.Headline != "fail" {
		t.Fatal(first, second)
	}
	for _, run := range []contracts.Run{first, second} {
		if _, err := os.Stat(filepath.Join(h.root, "watch-results", run.RunID, "junit.xml")); err != nil {
			t.Fatal(err)
		}
	}
	cancel()
	select {
	case code := <-done:
		if code != 130 {
			t.Fatal(code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("watch did not stop on caller cancellation")
	}
	current := rpcValue[contracts.Run](t, h.cli, "run.status", workspace, map[string]any{"runId": second.RunID})
	if current.CancelRequested {
		t.Fatal("watch interruption mutated Engine-owned run", current)
	}
}
