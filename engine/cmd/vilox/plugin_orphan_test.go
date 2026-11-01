package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/flowdecode"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/processgroup"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

// A disposable Engine owner runs the production stream service. Its parent
// owns both this process and the test decoder, and kills only those identities.
func TestPluginOrphanEngineHelper(t *testing.T) {
	root := os.Getenv("VILOX_PLUGIN_ORPHAN_ENGINE_ROOT")
	if root == "" {
		return
	}
	db, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	service := flowdecode.NewFlowStreamService(db, ev, netplane.New(db, ev))
	principal := authz.Principal{ID: "orphan-reader", Kind: "cli", Scopes: []string{"view"}, Workspaces: []string{"w"}}
	session, err := service.Open(t.Context(), "w", principal, flowdecode.StreamOpenRequest{FlowID: "orphan-flow", PluginID: "orphan-decoder", PluginVersion: "1.0.0", DecoderID: "details"})
	if err != nil {
		t.Fatal(err)
	}
	var record json.RawMessage
	if _, err := db.Get(t.Context(), "network_decode_stream", session.SessionID, &record); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(os.Stdout, string(record))
	io.Copy(io.Discard, os.Stdin)
}

func orphanPackageBytes(t *testing.T, directory string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(directory, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(directory, path)
		files[relative] = string(body)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestCLIPluginRemoveRetainsOrphanPackageUntilFormalRetirement(t *testing.T) {
	t.Log("schema", contracts.SchemaHash)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	root, source := t.TempDir(), t.TempDir()
	db, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{}, Evidence: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	flow := contracts.Flow{FlowID: "orphan-flow", SessionID: "capture", BindingID: "binding", Method: "GET", URL: "https://fixture.invalid/stream", Status: 200, Lifecycle: "open", SourceLevel: "L2", At: store.Now()}
	if err := db.Put(ctx, "flow", flow.FlowID, "w", flow); err != nil {
		t.Fatal(err)
	}
	manifest := extensions.Manifest{SchemaVersion: 1, ID: "orphan-decoder", Name: "Orphan decoder fixture", Version: "1.0.0", Kind: "cli", Command: "orphan-decoder", Entrypoint: "stream.py", Runtime: "python3", Commands: []extensions.Command{{Name: "flow decode"}, {Name: "flow stream"}}, Decoders: []extensions.Decoder{{ID: "details", Command: "flow decode", StreamCommand: "flow stream", SchemaPath: "output.json"}}}
	raw, _ := json.Marshal(manifest)
	// EOF on a dead Engine's pipe does not prove an opaque decoder has exited.
	// This real child waits for a signal after EOF, without replay or a fake PID.
	program := `import json,os,signal,sys
r=json.loads(sys.stdin.readline())
with open(os.path.join(os.environ['VILOX_PLUGIN_ROOT'],'received'),'a') as f:f.write('init\n')
print(json.dumps({'type':'init','flowId':r['flowId'],'sequence':'0','pending':False,'terminal':False,'complete':False,'sourceEvidenceIds':[],'output':{'schemaVersion':1,'flowId':r['flowId'],'status':'decoded','sections':[]}}),flush=True)
sys.stdin.read()
signal.pause()
`
	for name, body := range map[string][]byte{"vilox-plugin.json": raw, "stream.py": []byte(program), "output.json": []byte(`{"type":"object"}`)} {
		if err := os.WriteFile(filepath.Join(source, name), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	plugin, err := (extensions.Manager{Root: root}).Install(ctx, source, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	engine := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestPluginOrphanEngineHelper$")
	engine.Env = append(os.Environ(), "VILOX_PLUGIN_ORPHAN_ENGINE_ROOT="+root)
	engine.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	stdin, err := engine.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	stdout, err := engine.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var diagnostics bytes.Buffer
	engine.Stderr = &diagnostics
	if err := engine.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if engine.ProcessState == nil {
			engine.Process.Kill()
			engine.Wait()
		}
	})
	var original decoderMCPStored
	if err := json.NewDecoder(stdout).Decode(&original); err != nil || original.ProcessOwner == nil || original.OutputCount != 1 {
		t.Fatal("real Engine did not publish decoder ownership", original, err, diagnostics.String())
	}
	owner := *original.ProcessOwner
	t.Cleanup(func() {
		actual, exists, _ := providers.ReadRuntimeProcess(owner.PID)
		if exists && actual.Seconds == owner.StartSeconds && actual.Microseconds == owner.StartMicros {
			processgroup.Signal(owner.PID, syscall.SIGKILL)
			processgroup.Wait(owner.PID, time.Now().Add(5*time.Second))
		}
	})
	leaseAvailable := func(wanted bool) {
		t.Helper()
		lease, err := os.OpenFile(filepath.Join(plugin.Directory, ".lease"), os.O_RDWR, 0600)
		if err != nil {
			t.Fatal(err)
		}
		defer lease.Close()
		err = syscall.Flock(int(lease.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			defer syscall.Flock(int(lease.Fd()), syscall.LOCK_UN)
		}
		if wanted && err != nil || !wanted && !errors.Is(err, syscall.EWOULDBLOCK) {
			t.Fatal("unexpected package lease lifetime", wanted, err)
		}
	}
	leaseAvailable(false)
	if err := engine.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := engine.Wait(); err == nil {
		t.Fatal("fixture Engine was not killed")
	}
	leaseAvailable(true)
	before := orphanPackageBytes(t, plugin.Directory)
	registryPath := filepath.Join(root, "plugins", "installed.json")
	registry, _ := os.ReadFile(registryPath)
	remove := func(wanted int) {
		t.Helper()
		args := append([]string{"--state", root}, strings.Fields(contracts.Methods["plugin.remove"].CLI)...)
		args = append(args, "--id", plugin.ID)
		arguments, _ := json.Marshal(args)
		command := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCLIProductProcessHelper$")
		command.Env = append(os.Environ(), "VILOX_PRODUCT_CLI_ARGS="+string(arguments))
		output, err := command.CombinedOutput()
		code := 0
		if err != nil {
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				t.Fatal(err)
			}
			code = exit.ExitCode()
		}
		if code != wanted || wanted == 69 && !strings.Contains(string(output), "PLUGIN_BUSY") || wanted == 0 && !strings.Contains(string(output), `"removed":true`) {
			t.Fatal("actual CLI removal violated package ownership", code, string(output))
		}
		if wanted != 0 {
			current, err := os.ReadFile(registryPath)
			if err != nil || !bytes.Equal(current, registry) || !reflect.DeepEqual(before, orphanPackageBytes(t, plugin.Directory)) {
				t.Fatal("busy CLI removal changed package/registry bytes", err)
			}
		}
	}
	// Even before startup recovery runs, the read-only query sees the original
	// pending closure left by the crashed owner. It does not recover or signal it.
	remove(69)
	uses, err := store.ExtensionPackageUses(ctx, root, plugin.ID, plugin.Version)
	if err != nil || len(uses) != 1 || uses[0].Status != "pending" || syscall.Kill(owner.PID, 0) != nil {
		t.Fatal("removal query recovered or retired the orphan", uses, err)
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
	service := flowdecode.NewFlowStreamService(db, ev, network)
	defer service.Close(context.Background())
	if err := service.RecoverReadOnly(ctx); err != nil {
		t.Fatal(err)
	}
	var closure contracts.ResourceClosure
	if _, err := db.Get(ctx, "closure", original.ResourceID, &closure); err != nil || closure.Status != "unresolved" || closure.ProofRef != "" || syscall.Kill(owner.PID, 0) != nil {
		t.Fatal("startup guessed retirement of the still-live orphan", closure, err)
	}
	remove(69)
	// Only the test creator retires its exact group. Process absence alone must
	// not bypass the durable owner acknowledgement required by package removal.
	if err := processgroup.Signal(owner.PID, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := processgroup.Wait(owner.PID, time.Now().Add(5*time.Second)); err != nil {
		t.Fatal(err)
	}
	remove(69)
	if err := service.RecoverReadOnly(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Get(ctx, "closure", original.ResourceID, &closure); err != nil || closure.Status != "closed" || closure.ProofRef == "" {
		t.Fatal("formal owner did not record actual group retirement", closure, err)
	}
	if after, err := os.ReadFile(filepath.Join(plugin.Directory, "received")); err != nil || string(after) != "init\n" {
		t.Fatal("recovery or removal replayed decoder stdin", string(after), err)
	}
	remove(0)
	if _, err := os.Stat(plugin.Directory); !os.IsNotExist(err) {
		t.Fatal("closed package was not removed", err)
	}
	t.Logf("Engine pid=%d killed; orphan decoder pid/group=%d outlived flock, stayed protected through unresolved and absent states, formal proof=%s", engine.Process.Pid, owner.PID, closure.ProofRef)
}
