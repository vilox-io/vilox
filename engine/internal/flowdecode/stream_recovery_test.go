package flowdecode

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/processgroup"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

// This process is a disposable Engine owner. The fixture decoder intentionally
// survives stdin EOF so recovery must observe its original birth, not the port.
func TestFlowStreamServiceCrashHelper(t *testing.T) {
	root := os.Getenv("VILOX_TEST_STREAM_CRASH_ROOT")
	if root == "" {
		t.Skip("subprocess fixture only")
	}
	db, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	service := NewFlowStreamService(db, ev, netplane.New(db, ev))
	p := authz.Principal{ID: "reader", Kind: "cli", Scopes: []string{"view"}, Workspaces: []string{"w"}}
	value, err := service.Open(context.Background(), "w", p, StreamOpenRequest{FlowID: "crash-flow", PluginID: "fixture-stream", PluginVersion: "1.0.0", DecoderID: "details"})
	if err != nil {
		t.Fatal(err)
	}
	var record streamStored
	if _, err = db.Get(context.Background(), "network_decode_stream", value.SessionID, &record); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(os.Stdout, string(body))
	select {}
}
func TestFlowStreamServiceRealOwnerCrashRecoveryNeverReplaysOrKillsUnknownProcess(t *testing.T) {
	root := t.TempDir()
	db, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if err = db.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{}, Evidence: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	flow := contracts.Flow{FlowID: "crash-flow", SessionID: "capture", BindingID: "binding", Method: "GET", URL: "https://fixture.invalid/stream", Status: 200, Lifecycle: "open", SourceLevel: "L2", At: store.Now()}
	if err = db.Put(ctx, "flow", flow.FlowID, "w", flow); err != nil {
		t.Fatal(err)
	}
	source := t.TempDir()
	manifest := extensions.Manifest{SchemaVersion: 1, ID: "fixture-stream", Name: "Fixture stream", Version: "1.0.0", Kind: "cli", Command: "fixture-stream", Entrypoint: "stream.py", Runtime: "python3", Commands: []extensions.Command{{Name: "flow decode"}, {Name: "flow stream"}}, Decoders: []extensions.Decoder{{ID: "details", Command: "flow decode", StreamCommand: "flow stream", SchemaPath: "schema.json"}}}
	raw, _ := json.Marshal(manifest)
	script := `import sys,json,os,time
r=json.loads(sys.stdin.readline())
with open(os.path.join(os.environ['VILOX_PLUGIN_ROOT'],'received'),'a') as f:f.write('init\n')
print(json.dumps({'type':'init','flowId':r['flowId'],'sequence':'0','pending':False,'terminal':False,'complete':False,'sourceEvidenceIds':[],'output':{'schemaVersion':1,'flowId':r['flowId'],'status':'decoded','sections':[]}}),flush=True)
while True:time.sleep(1)
`
	for name, body := range map[string][]byte{"vilox-plugin.json": raw, "stream.py": []byte(script), "schema.json": []byte(`{"type":"object"}`)} {
		if err = os.WriteFile(filepath.Join(source, name), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	plugin, err := (extensions.Manager{Root: root}).Install(ctx, source, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	child := exec.Command(os.Args[0], "-test.run=^TestFlowStreamServiceCrashHelper$")
	child.Env = append(os.Environ(), "VILOX_TEST_STREAM_CRASH_ROOT="+root)
	child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	stdout, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if child.ProcessState == nil {
			child.Process.Kill()
			child.Wait()
		}
	})
	var original streamStored
	if err = json.NewDecoder(stdout).Decode(&original); err != nil {
		t.Fatal(err)
	}
	if original.ProcessOwner == nil || original.ManifestHash == "" || original.OutputCount != 1 {
		t.Fatal(original)
	}
	owner := *original.ProcessOwner
	t.Cleanup(func() {
		actual, exists, _ := providers.ReadRuntimeProcess(owner.PID)
		if exists && actual.Seconds == owner.StartSeconds && actual.Microseconds == owner.StartMicros {
			processgroup.Signal(owner.PID, syscall.SIGKILL)
			processgroup.Wait(owner.PID, time.Now().Add(3*time.Second))
		}
	})
	if err = child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err = child.Wait(); err == nil {
		t.Fatal("owner was not killed")
	}
	db, err = store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	defer ev.Close(context.Background())
	network := netplane.New(db, ev)
	defer network.Close()
	service := NewFlowStreamService(db, ev, network)
	defer service.Close(context.Background())
	if err = service.RecoverReadOnly(ctx); err != nil {
		t.Fatal(err)
	}
	var recovered streamStored
	if _, err = db.Get(ctx, "network_decode_stream", original.SessionID, &recovered); err != nil {
		t.Fatal(err)
	}
	var closure contracts.ResourceClosure
	closure = contracts.ResourceClosure{}
	if _, err = db.Get(ctx, "closure", original.ResourceID, &closure); err != nil {
		t.Fatal(err)
	}
	if recovered.State != "unresolved" || recovered.Complete || recovered.OutputCount != 1 || closure.Status != "unresolved" || closure.ProofRef != "" || syscall.Kill(owner.PID, 0) != nil {
		t.Fatal("live old process falsely retired", recovered, closure)
	}
	before, err := os.ReadFile(filepath.Join(plugin.Directory, "received"))
	if err != nil || string(before) != "init\n" {
		t.Fatal(string(before), err)
	}
	// An exec path change with the same birth still owns its old resources.
	recovered.ProcessOwner.Executable = "/fixture/replaced-executable"
	if err = db.Put(ctx, "network_decode_stream", recovered.SessionID, "w", recovered); err != nil {
		t.Fatal(err)
	}
	if err = service.RecoverReadOnly(ctx); err != nil {
		t.Fatal(err)
	}
	closure = contracts.ResourceClosure{}
	if _, err = db.Get(ctx, "closure", original.ResourceID, &closure); err != nil || closure.Status != "unresolved" {
		t.Fatal(closure, err)
	}
	// Retirement is performed only by this test's creator, never recovery.
	if err = processgroup.Signal(owner.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	if err = processgroup.Wait(owner.PID, time.Now().Add(5*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err = service.RecoverReadOnly(ctx); err != nil {
		t.Fatal(err)
	}
	closure = contracts.ResourceClosure{}
	if _, err = db.Get(ctx, "closure", original.ResourceID, &closure); err != nil || closure.Status != "closed" || closure.ProofRef == "" {
		t.Fatal(closure, err)
	}
	after, err := os.ReadFile(filepath.Join(plugin.Directory, "received"))
	if err != nil || string(after) != string(before) {
		t.Fatal("old stdin replayed", string(after), err)
	}
	// A crash between spawn intent and birth publication is not evidence of exit.
	recovered.ProcessOwner = nil
	recovered.ProcessAttempted = true
	recovered.State = "open"
	if err = db.Put(ctx, "network_decode_stream", recovered.SessionID, "w", recovered); err != nil {
		t.Fatal(err)
	}
	if err = service.RecoverReadOnly(ctx); err != nil {
		t.Fatal(err)
	}
	closure = contracts.ResourceClosure{}
	if _, err = db.Get(ctx, "closure", original.ResourceID, &closure); err != nil || closure.Status != "unresolved" || closure.ProofRef != "" {
		t.Fatal(closure, err)
	}
	t.Logf("owner process killed/reopened DB; original child pid=%d stayed unresolved until exact group exit; stdin receipt=%s", owner.PID, strings.TrimSpace(string(after)))
}

func TestFlowStreamServiceIdleDecoderExitWakesWithoutSourceOrTimer(t *testing.T) {
	f := serviceSetup(t)
	source := t.TempDir()
	manifest := extensions.Manifest{SchemaVersion: 1, ID: "idle-exit", Name: "Idle exit", Version: "1.0.0", Kind: "cli", Command: "idle-exit", Entrypoint: "stream.py", Runtime: "python3", Commands: []extensions.Command{{Name: "flow decode"}, {Name: "flow stream"}}, Decoders: []extensions.Decoder{{ID: "details", Command: "flow decode", StreamCommand: "flow stream", SchemaPath: "schema.json"}}}
	raw, _ := json.Marshal(manifest)
	script := `import sys,json
r=json.loads(sys.stdin.readline())
print(json.dumps({'type':'init','flowId':r['flowId'],'sequence':'0','pending':False,'terminal':False,'complete':False,'sourceEvidenceIds':[],'output':{'schemaVersion':1,'flowId':r['flowId'],'status':'decoded','sections':[]}}),flush=True)
`
	for name, body := range map[string][]byte{"vilox-plugin.json": raw, "stream.py": []byte(script), "schema.json": []byte(`{"type":"object"}`)} {
		if err := os.WriteFile(filepath.Join(source, name), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	plugin, err := (extensions.Manager{Root: f.db.Root}).Install(f.ctx, source, nil)
	if err != nil {
		t.Fatal(err)
	}
	flow := contracts.Flow{FlowID: "idle-exit", SessionID: "source", BindingID: "binding", Lifecycle: "open", Method: "GET", URL: "https://fixture.invalid/idle", Status: 200, SourceLevel: "L2", At: store.Now()}
	if err = f.db.Put(f.ctx, "flow", flow.FlowID, "w", flow); err != nil {
		t.Fatal(err)
	}
	session, err := f.s.Open(f.ctx, "w", f.p, StreamOpenRequest{FlowID: flow.FlowID, PluginID: plugin.ID, PluginVersion: plugin.Version, DecoderID: "details"})
	if err != nil {
		t.Fatal(err)
	}
	page, _ := serviceRecords(t, f, session.SessionID, func(p StreamPage, _ []StreamRecord) bool { return p.Session.State == "closed" })
	if page.Session.Complete || page.Session.Status != "partial" || page.Session.Error == nil {
		t.Fatal(page)
	}
	serviceClosed(t, f, session.SessionID)
}
