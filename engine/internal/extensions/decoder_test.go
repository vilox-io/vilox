package extensions

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func installDecoder(t *testing.T, script string, mutate func(*Manifest)) (Manager, Installed) {
	t.Helper()
	source := t.TempDir()
	m := Manifest{SchemaVersion: 1, ID: "test-decoder", Name: "Test decoder", Version: "1.0.0", Kind: "cli", Command: "decode-test", Entrypoint: "decode.py", Runtime: "python3",
		Commands: []Command{{Name: "flow decode", Description: "Flow details"}}, Decoders: []Decoder{{ID: "details", Command: "flow decode", SchemaPath: "output.json"}}}
	if mutate != nil {
		mutate(&m)
	}
	manifest, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{"vilox-plugin.json": manifest, "decode.py": []byte(script), "output.json": []byte(`{"type":"object","required":["flowId"],"properties":{"flowId":{"type":"string"}},"additionalProperties":false}`)}
	for _, decoder := range m.Decoders {
		if decoder.ContextSchemaPath != "" {
			files[decoder.ContextSchemaPath] = []byte(`{"type":"object","required":["label"],"properties":{"label":{"type":"string"}},"additionalProperties":false}`)
		}
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(source, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	manager := Manager{Root: t.TempDir()}
	installed, err := manager.Install(context.Background(), source, nil)
	if err != nil {
		t.Fatal(err)
	}
	return manager, installed
}

func TestDecoderOnlyExecutesDeclaredEnabledMatchingContribution(t *testing.T) {
	script := "import sys,json\nx=json.load(sys.stdin)\nprint(json.dumps({'flowId':x['flow']['flowId']}))\n"
	m, p := installDecoder(t, script, nil)
	input := []byte(`{"flow":{"flowId":"original"},"payloads":{}}`)
	_, output, err := m.Decode(context.Background(), p.ID, p.Version, "details", input, nil)
	if err != nil || output["flowId"] != "original" {
		t.Fatal(output, err)
	}
	if _, _, err := m.Decode(context.Background(), p.ID, p.Version, "not-declared", input, nil); err == nil || err.Error() != "PLUGIN_DECODER_NOT_DECLARED" {
		t.Fatal(err)
	}
	if _, _, err := m.Decode(context.Background(), p.ID, "2.0.0", "details", input, nil); err == nil || err.Error() != "PLUGIN_VERSION_CHANGED" {
		t.Fatal(err)
	}
	if _, err := m.Enable(p.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.Decode(context.Background(), p.ID, p.Version, "details", input, nil); err == nil || err.Error() != "PLUGIN_DISABLED" {
		t.Fatal(err)
	}
}

func TestDecoderRejectsInvalidStructuredOutputAndBudgetExcess(t *testing.T) {
	for _, tc := range []struct{ name, script, code string }{
		{"schema", "print('{\"wrong\":true}')", "PLUGIN_DECODER_OUTPUT_SCHEMA_MISMATCH"},
		{"multiple", "print('{}{}')", "PLUGIN_DECODER_OUTPUT_INVALID"},
		{"stderr", "import sys\nsys.stderr.write('x'*70000)\nsys.stderr.flush()", "PLUGIN_DECODER_STDERR_TRUNCATED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, p := installDecoder(t, tc.script, nil)
			if _, _, err := m.Decode(context.Background(), p.ID, p.Version, "details", []byte(`{}`), nil); err == nil || err.Error() != tc.code {
				t.Fatal(err)
			}
		})
	}
}

func TestDecoderCancellationReapsTheActualOwnedProcess(t *testing.T) {
	script := "import os,signal\nsignal.signal(signal.SIGTERM,signal.SIG_IGN)\nwith open(os.path.join(os.environ['VILOX_PLUGIN_ROOT'],'pid'),'w') as f:f.write(str(os.getpid()))\nwhile True:signal.pause()\n"
	m, p := installDecoder(t, script, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, _, err := m.Decode(ctx, p.ID, p.Version, "details", []byte(`{}`), nil); done <- err }()
	var pid int
	deadline := time.Now().Add(5 * time.Second)
	for pid == 0 && time.Now().Before(deadline) {
		if data, err := os.ReadFile(filepath.Join(p.Directory, "pid")); err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(data)))
		}
		if pid == 0 {
			time.Sleep(time.Millisecond)
		}
	}
	if pid == 0 {
		t.Fatal("decoder never started")
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "PLUGIN_DECODER_CANCELLED:") {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled decoder did not finish")
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("decoder still exists: %v", err)
	}
	if err := m.Remove(p.ID); err != nil {
		t.Fatal("decoder retained package lease", err)
	}
}

func TestDecoderPreservesTheCallersExplicitDeadline(t *testing.T) {
	m, p := installDecoder(t, "import signal\nwhile True:signal.pause()\n", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, _, err := m.Decode(ctx, p.ID, p.Version, "details", []byte(`{}`), nil); !errors.Is(err, context.DeadlineExceeded) || !strings.HasPrefix(err.Error(), "PLUGIN_DECODER_DEADLINE_EXCEEDED:") {
		t.Fatal(err)
	}
	if err := m.Remove(p.ID); err != nil {
		t.Fatal("timed-out decoder retained its lease", err)
	}
}

func TestDecoderManifestRequiresAnExactCommandAndRegularSchema(t *testing.T) {
	for _, decoder := range []Decoder{{ID: "details", Command: "not declared", SchemaPath: "output.json"}, {ID: "details", Command: "flow decode", SchemaPath: "../outside.json"}} {
		source := t.TempDir()
		m := Manifest{SchemaVersion: 1, ID: "invalid-decoder", Name: "Invalid", Version: "1.0.0", Kind: "cli", Command: "invalid", Entrypoint: "run", Commands: []Command{{Name: "flow decode"}}, Decoders: []Decoder{decoder}}
		data, _ := json.Marshal(m)
		if err := os.WriteFile(filepath.Join(source, "vilox-plugin.json"), data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(source, "run"), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadManifest(source); err == nil {
			t.Fatal("invalid decoder declaration accepted")
		}
	}
}

func TestDecoderImmutableContextUsesDeclaredVersionSchemaAndRejectsOverride(t *testing.T) {
	script := "import json,sys\nx=json.load(sys.stdin)\nprint(json.dumps({'flowId':x['context']['label']}))\n"
	m, p := installDecoder(t, script, func(m *Manifest) { m.Decoders[0].ContextSchemaPath = "context.json" })
	contextBytes := []byte(`{"label":"frozen-context"}`)
	if _, err := m.ValidateDecoderContext(p.ID, p.Version, "details", contextBytes); err != nil {
		t.Fatal(err)
	}
	_, result, err := m.Decode(context.Background(), p.ID, p.Version, "details", []byte(`{"flow":{"flowId":"owned"},"payloads":{}}`), contextBytes)
	if err != nil || result["flowId"] != "frozen-context" {
		t.Fatal(result, err)
	}
	for _, tc := range []struct{ input, configuration, code string }{{`{}`, `{"label":2}`, "PLUGIN_DECODER_CONTEXT_SCHEMA_MISMATCH"}, {`{}`, `null`, "PLUGIN_DECODER_CONTEXT_INVALID"}, {`{"context":{"label":"injected"}}`, `{"label":"frozen-context"}`, "PLUGIN_DECODER_CONTEXT_OVERRIDE_FORBIDDEN"}, {`{"context":null}`, ``, "PLUGIN_DECODER_CONTEXT_OVERRIDE_FORBIDDEN"}} {
		_, _, err := m.Decode(context.Background(), p.ID, p.Version, "details", []byte(tc.input), []byte(tc.configuration))
		if err == nil || err.Error() != tc.code {
			t.Fatal(err)
		}
	}
	undeclared, other := installDecoder(t, script, nil)
	if _, err := undeclared.ValidateDecoderContext(other.ID, other.Version, "details", contextBytes); err == nil || err.Error() != "PLUGIN_DECODER_CONTEXT_NOT_DECLARED" {
		t.Fatal(err)
	}
	if _, err := m.ValidateDecoderContext(p.ID, "9.0.0", "details", contextBytes); err == nil || err.Error() != "PLUGIN_VERSION_CHANGED" {
		t.Fatal(err)
	}
}

func TestDecoderContextFinalEncodedInputSharesRPCBudget(t *testing.T) {
	m, p := installDecoder(t, "raise RuntimeError('oversize input must never execute')", func(m *Manifest) { m.Decoders[0].ContextSchemaPath = "context.json" })
	input := []byte(`{"padding":"` + strings.Repeat("x", contracts.RPCRequestBytes-20) + `"}`)
	if len(input) > contracts.RPCRequestBytes {
		t.Fatal("fixture itself exceeds original input budget")
	}
	_, _, err := m.Decode(context.Background(), p.ID, p.Version, "details", input, []byte(`{"label":"frozen"}`))
	if err == nil || err.Error() != "PLUGIN_DECODER_INPUT_TOO_LARGE" {
		t.Fatal(err)
	}
	if err := m.Remove(p.ID); err != nil {
		t.Fatal("rejected context retained package lease", err)
	}
}
