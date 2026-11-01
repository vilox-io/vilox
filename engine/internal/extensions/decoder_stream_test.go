package extensions

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
)

const streamFixture = `import sys,json,os,signal
sequence='0'
for line in sys.stdin:
 r=json.loads(line)
 with open(os.path.join(os.environ['VILOX_PLUGIN_ROOT'],'received'),'a') as f:f.write(r['type']+'\n')
 if r['type']=='chunk': sequence=r['chunk']['sequence']
 out={'type':r['type'],'flowId':r['flowId'],'sequence':sequence,'pending':False,'terminal':r['type']=='end','complete':r.get('complete',False),'sourceEvidenceIds':[r['chunk']['evidenceId']] if r['type']=='chunk' else [],'output':{'flowId':r['flowId'],'status':'decoded','sections':[]}}
 print(json.dumps(out),flush=True)
 if r['type']=='end':break
`

func installStreamDecoder(t *testing.T, script string, mutate func(*Manifest)) (Manager, Installed) {
	t.Helper()
	source := t.TempDir()
	manifest := Manifest{SchemaVersion: 1, ID: "test-stream-decoder", Name: "Stream decoder", Version: "1.0.0", Kind: "cli", Command: "stream-test", Entrypoint: "stream.py", Runtime: "python3", Commands: []Command{{Name: "flow decode"}, {Name: "flow stream"}}, Decoders: []Decoder{{ID: "details", Command: "flow decode", StreamCommand: "flow stream", SchemaPath: "output.json", ContextSchemaPath: "context.json"}}}
	if mutate != nil {
		mutate(&manifest)
	}
	raw, _ := json.Marshal(manifest)
	for name, body := range map[string][]byte{"vilox-plugin.json": raw, "stream.py": []byte(script), "output.json": []byte(`{"type":"object","required":["flowId","status","sections"],"properties":{"flowId":{"type":"string"},"status":{"enum":["decoded","partial","error"]},"sections":{"type":"array"}},"additionalProperties":false}`), "context.json": []byte(`{"type":"object","required":["label"],"properties":{"label":{"type":"string"}},"additionalProperties":false}`)} {
		if err := os.WriteFile(filepath.Join(source, name), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	m := Manager{Root: t.TempDir()}
	p, err := m.Install(t.Context(), source, nil)
	if err != nil {
		t.Fatal(err)
	}
	return m, p
}
func testStreamChunk(flow, id string) DecoderStreamChunk {
	return DecoderStreamChunk{FlowID: flow, Sequence: "1", Kind: "body", Direction: "response", Offset: "0", EvidenceID: id, Hash: digest.Hash([]byte("frame")), Body: []byte("frame")}
}

func TestDecoderStreamLeaseIdentityContextAndIndependentFlow(t *testing.T) {
	m, p := installStreamDecoder(t, streamFixture, nil)
	first, init, err := m.OpenDecoderStream(t.Context(), p.ID, p.Version, "details", contracts.Flow{FlowID: "one"}, []byte(`{"label":"frozen"}`), nil)
	if err != nil || init.FlowID != "one" || init.Sequence != "0" {
		t.Fatal(init, err)
	}
	defer first.Close()
	second, _, err := m.OpenDecoderStream(t.Context(), p.ID, p.Version, "details", contracts.Flow{FlowID: "two"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if first.ProcessID() == second.ProcessID() {
		t.Fatal("two flows shared a process")
	}
	for _, s := range []*DecoderStream{first, second} {
		r, err := s.Chunk(t.Context(), testStreamChunk(s.flowID, "evidence-"+s.flowID))
		if err != nil || r.FlowID != s.flowID || len(r.SourceEvidenceIDs) != 1 {
			t.Fatal(r, err)
		}
	}
	if err := m.Remove(p.ID); err == nil || err.Error() != "PLUGIN_BUSY" {
		t.Fatal(err)
	}
	for _, s := range []*DecoderStream{first, second} {
		r, err := s.End(t.Context(), true)
		if err != nil || !r.Terminal || !r.Complete || syscall.Kill(s.ProcessID(), 0) != syscall.ESRCH {
			t.Fatal(r, err)
		}
	}
	if err := m.Remove(p.ID); err != nil {
		t.Fatal(err)
	}
	t.Logf("independent child PIDs %d/%d reaped; exact version leases released", first.ProcessID(), second.ProcessID())
}
func TestDecoderStreamDeclarationVersionAndContextBoundary(t *testing.T) {
	m, p := installStreamDecoder(t, streamFixture, nil)
	for _, tc := range []struct{ version, id, configuration, code string }{{"9.0.0", "details", "", "PLUGIN_VERSION_CHANGED"}, {p.Version, "other", "", "PLUGIN_DECODER_STREAM_NOT_DECLARED"}, {p.Version, "details", `{"label":2}`, "PLUGIN_DECODER_CONTEXT_SCHEMA_MISMATCH"}} {
		if _, _, err := m.OpenDecoderStream(t.Context(), p.ID, tc.version, tc.id, contracts.Flow{FlowID: "flow"}, []byte(tc.configuration), nil); err == nil || err.Error() != tc.code {
			t.Fatal(err)
		}
	}
	if _, err := m.Enable(p.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.OpenDecoderStream(t.Context(), p.ID, p.Version, "details", contracts.Flow{FlowID: "flow"}, nil, nil); err == nil || err.Error() != "PLUGIN_DISABLED" {
		t.Fatal(err)
	}
	for _, command := range []string{"not declared", "flow  stream", " flow stream"} {
		source := t.TempDir()
		manifest := p.Manifest
		manifest.Decoders[0].StreamCommand = command
		raw, _ := json.Marshal(manifest)
		for name, body := range map[string][]byte{"vilox-plugin.json": raw, "stream.py": []byte(streamFixture), "output.json": []byte(`{}`), "context.json": []byte(`{}`)} {
			if err := os.WriteFile(filepath.Join(source, name), body, 0600); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := ReadManifest(source); err == nil || err.Error() != "PLUGIN_DECODER_STREAM_COMMAND_INVALID" {
			t.Fatal(command, err)
		}
	}
}
func TestDecoderStreamRejectsGapForeignHashAndInvalidOutputAndReaps(t *testing.T) {
	for _, kind := range []string{"flow", "sequence", "offset", "hash", "foreign-output", "foreign-section", "pending-terminal", "missing-bool"} {
		t.Run(kind, func(t *testing.T) {
			script := streamFixture
			if kind == "foreign-output" {
				script = strings.ReplaceAll(script, "print(json.dumps(out),flush=True)", "if r['type']=='chunk':out['sourceEvidenceIds']=['foreign']\n print(json.dumps(out),flush=True)")
			}

			if kind == "foreign-section" {
				script = strings.ReplaceAll(script, "print(json.dumps(out),flush=True)", "if r['type']=='chunk':out['output']['sections']=[{'evidenceIds':['foreign']}]\n print(json.dumps(out),flush=True)")
			}
			if kind == "pending-terminal" {
				script = strings.ReplaceAll(script, "print(json.dumps(out),flush=True)", "if r['type']=='chunk':out.update(pending=True,terminal=True)\n print(json.dumps(out),flush=True)")
			}
			if kind == "missing-bool" {
				script = strings.ReplaceAll(script, "print(json.dumps(out),flush=True)", "if r['type']=='chunk':del out['pending']\n print(json.dumps(out),flush=True)")
			}
			m, p := installStreamDecoder(t, script, nil)
			s, _, err := m.OpenDecoderStream(t.Context(), p.ID, p.Version, "details", contracts.Flow{FlowID: "flow"}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			chunk := testStreamChunk("flow", "evidence")
			switch kind {
			case "flow":
				chunk.FlowID = "foreign"
			case "sequence":
				chunk.Sequence = "2"
			case "offset":
				chunk.Offset = "1"
			case "hash":
				chunk.Hash = "invalid"
			}
			_, err = s.Chunk(t.Context(), chunk)
			var failure *DecoderStreamError
			if !errors.As(err, &failure) || failure.Written != (kind == "foreign-output" || kind == "foreign-section" || kind == "pending-terminal" || kind == "missing-bool") || syscall.Kill(s.ProcessID(), 0) != syscall.ESRCH {
				t.Fatal(err)
			}
			if err := m.Remove(p.ID); err != nil {
				t.Fatal(err)
			}
		})
	}
}
func TestDecoderStreamCancelAndDisableReapActualChild(t *testing.T) {
	for _, mode := range []string{"cancel", "disable", "version"} {
		t.Run(mode, func(t *testing.T) {
			script := strings.ReplaceAll(streamFixture, "if r['type']=='chunk': sequence=r['chunk']['sequence']", "if r['type']=='chunk':\n  signal.signal(signal.SIGTERM,signal.SIG_IGN)\n  while True:signal.pause()")
			m, p := installStreamDecoder(t, script, nil)
			s, _, err := m.OpenDecoderStream(t.Context(), p.ID, p.Version, "details", contracts.Flow{FlowID: "flow"}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if mode != "cancel" {
				if mode == "disable" {
					if _, err := m.Enable(p.ID, false); err != nil {
						t.Fatal(err)
					}
				} else {
					source := t.TempDir()
					for _, name := range []string{"stream.py", "output.json", "context.json"} {
						body, err := os.ReadFile(filepath.Join(p.Directory, name))
						if err != nil {
							t.Fatal(err)
						}
						if err := os.WriteFile(filepath.Join(source, name), body, 0600); err != nil {
							t.Fatal(err)
						}
					}
					manifest := p.Manifest
					manifest.Version = "2.0.0"
					raw, _ := json.Marshal(manifest)
					if err := os.WriteFile(filepath.Join(source, "vilox-plugin.json"), raw, 0600); err != nil {
						t.Fatal(err)
					}
					if _, err := m.Install(t.Context(), source, nil); err != nil {
						t.Fatal(err)
					}
				}
			}
			done := make(chan error, 1)
			go func() { _, err := s.Chunk(ctx, testStreamChunk("flow", "evidence")); done <- err }()
			if mode == "cancel" {
				deadline := time.Now().Add(5 * time.Second)
				for {
					data, _ := os.ReadFile(filepath.Join(p.Directory, "received"))
					if strings.Contains(string(data), "chunk") {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("child never read chunk")
					}
					time.Sleep(time.Millisecond)
				}
				cancel()
			}
			select {
			case err = <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("decoder child was not reaped")
			}
			var failure *DecoderStreamError
			if !errors.As(err, &failure) || failure.Written != (mode == "cancel") || syscall.Kill(s.ProcessID(), 0) != syscall.ESRCH {
				t.Fatal(err)
			}
			t.Logf("%s: pid=%d written=%v reaped=true cause=%s", mode, s.ProcessID(), failure.Written, err)
			if mode == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if mode != "cancel" {
				data, _ := os.ReadFile(filepath.Join(p.Directory, "received"))
				if string(data) != "init\n" {
					t.Fatal("disabled/version-changed request reached stdin", string(data))
				}
			}
		})
	}
}

func TestDecoderStreamRejectsIncompleteSourceClaimAndReaps(t *testing.T) {
	m, p := installStreamDecoder(t, streamFixture, nil)
	s, _, err := m.OpenDecoderStream(t.Context(), p.ID, p.Version, "details", contracts.Flow{FlowID: "flow"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.End(t.Context(), false)
	var failure *DecoderStreamError
	if !errors.As(err, &failure) || !failure.Written || !strings.Contains(err.Error(), "SETTLEMENT_INVALID") || syscall.Kill(s.ProcessID(), 0) != syscall.ESRCH {
		t.Fatal(err)
	}
}
func TestDecoderStreamExitAndStderrOverflowHaveWrittenUnknownAndReap(t *testing.T) {
	for _, mode := range []string{"exit", "stderr"} {
		t.Run(mode, func(t *testing.T) {
			action := "os._exit(9)"
			if mode == "stderr" {
				action = "sys.stderr.write('x'*65537);sys.stderr.flush();signal.pause()"
			}
			script := strings.ReplaceAll(streamFixture, "if r['type']=='chunk': sequence=r['chunk']['sequence']", "if r['type']=='chunk':"+action)
			m, p := installStreamDecoder(t, script, nil)
			s, _, err := m.OpenDecoderStream(t.Context(), p.ID, p.Version, "details", contracts.Flow{FlowID: "flow"}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			_, err = s.Chunk(ctx, testStreamChunk("flow", "evidence"))
			var failure *DecoderStreamError
			if !errors.As(err, &failure) || !failure.Written || syscall.Kill(s.ProcessID(), 0) != syscall.ESRCH {
				t.Fatal(err)
			}
			if mode == "stderr" && (!s.StderrTruncated() || !strings.Contains(err.Error(), "STDERR_TRUNCATED")) {
				t.Fatal(err)
			}
			data, readErr := os.ReadFile(filepath.Join(p.Directory, "received"))
			if readErr != nil || string(data) != "init\nchunk\n" {
				t.Fatal("request replayed or never admitted", string(data), readErr)
			}
			if err := m.Remove(p.ID); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDecoderStreamStartedCallbackPrecedesStdinAndFailureReaps(t *testing.T) {
	m, p := installStreamDecoder(t, streamFixture, nil)
	pid := 0
	_, _, err := m.OpenDecoderStream(t.Context(), p.ID, p.Version, "details", contracts.Flow{FlowID: "flow"}, nil, func(d *DecoderStream) error {
		pid = d.ProcessID()
		if syscall.Kill(pid, 0) != nil {
			t.Fatal("process not started before callback")
		}
		if _, err := os.Stat(filepath.Join(p.Directory, "received")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("stdin reached decoder before durable owner callback", err)
		}
		return errors.New("fixture-owner-save-failed")
	})
	if err == nil || err.Error() != "fixture-owner-save-failed" || pid == 0 || syscall.Kill(pid, 0) != syscall.ESRCH {
		t.Fatal(pid, err)
	}
	if _, err := os.Stat(filepath.Join(p.Directory, "received")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed callback dispatched stdin", err)
	}
	if err := m.Remove(p.ID); err != nil {
		t.Fatal(err)
	}
}
