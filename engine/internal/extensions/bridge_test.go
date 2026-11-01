package extensions

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func installBridge(t *testing.T, script string) (Manager, Installed) {
	t.Helper()
	source := t.TempDir()
	manifest := Manifest{SchemaVersion: 1, ID: "test-bridge", Name: "Bridge", Version: "1.0.0", Kind: "cli", Command: "bridge-test", Entrypoint: "bridge.py", Runtime: "python3", Commands: []Command{{Name: "sdk serve"}}, DeviceBridges: []DeviceBridge{{ID: "sdk", Command: "sdk serve", SchemaPath: "output.json"}}}
	data, _ := json.Marshal(manifest)
	for name, body := range map[string][]byte{"vilox-plugin.json": data, "bridge.py": []byte(script), "output.json": []byte(`{"type":"object","required":["requestId","dispatched"],"properties":{"requestId":{"type":"string"},"dispatched":{"type":"boolean"}}}`)} {
		if err := os.WriteFile(filepath.Join(source, name), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	m := Manager{Root: t.TempDir()}
	p, err := m.Install(context.Background(), source, nil)
	if err != nil {
		t.Fatal(err)
	}
	return m, p
}
func TestBridgeLeaseDeclarationIdentityAndEffect(t *testing.T) {
	script := `import sys,json
for line in sys.stdin:
 r=json.loads(line)
 if r['operation']=='connect':
  print(json.dumps({'requestId':r['requestId'],'dispatched':False,'state':'listening','address':'127.0.0.1:1234'}),flush=True)
  print(json.dumps({'requestId':r['requestId'],'dispatched':False,'state':'connected','sessionId':'one','tools':[{'id':'read','effect':'read','parameters':{}},{'id':'new','effect':'invented','parameters':{}}]}),flush=True)
 else: print(json.dumps({'requestId':r['requestId'],'dispatched':True,'settlement':'completed','result':r.get('params')}),flush=True)
`
	m, p := installBridge(t, script)
	for _, tc := range []struct{ version, id, want string }{{"2.0.0", "sdk", "PLUGIN_VERSION_CHANGED"}, {p.Version, "other", "PLUGIN_BRIDGE_NOT_DECLARED"}} {
		if _, err := m.OpenBridge(context.Background(), p.ID, tc.version, tc.id); err == nil || err.Error() != tc.want {
			t.Fatal(err)
		}
	}
	b, err := m.OpenBridge(context.Background(), p.ID, p.Version, "sdk")
	if err != nil {
		t.Fatal(err)
	}
	progress := false
	r, err := b.Call(context.Background(), BridgeRequest{RequestID: "connect", Operation: "connect"}, func(r BridgeResponse) { progress = r.State == "listening" })
	if err != nil || !progress || r.SessionID != "one" || b.EffectForTool("read") != "read" || b.EffectForTool("new") != "unknown" {
		t.Fatal(r, err)
	}
	if err := m.Remove(p.ID); err == nil || err.Error() != "PLUGIN_BUSY" {
		t.Fatal(err)
	}
	r, err = b.Call(context.Background(), BridgeRequest{RequestID: "call", Operation: "call", Params: json.RawMessage(`{"id":"9223372036854775807"}`)}, nil)
	if err != nil || r.Settlement != "completed" || !strings.Contains(string(r.Result), "9223372036854775807") {
		t.Fatal(r, err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(p.ID); err != nil {
		t.Fatal(err)
	}
}
func TestBridgeCancellationReapsAndRetainsUnknown(t *testing.T) {
	script := `import sys,json,os,signal
signal.signal(signal.SIGTERM,signal.SIG_IGN)
r=json.loads(sys.stdin.readline())
with open(os.path.join(os.environ['VILOX_PLUGIN_ROOT'],'pid'),'w') as f:f.write(str(os.getpid()))
while True:signal.pause()
`
	m, p := installBridge(t, script)
	b, err := m.OpenBridge(context.Background(), p.ID, p.Version, "sdk")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan BridgeResponse, 1)
	done := make(chan error, 1)
	go func() {
		r, err := b.Call(ctx, BridgeRequest{RequestID: "call", Operation: "call"}, nil)
		result <- r
		done <- err
	}()
	var pid int
	deadline := time.Now().Add(5 * time.Second)
	for pid == 0 && time.Now().Before(deadline) {
		data, _ := os.ReadFile(filepath.Join(p.Directory, "pid"))
		pid, _ = strconv.Atoi(string(data))
		time.Sleep(time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("child did not receive stdin")
	}
	if b.ProcessID() != pid {
		t.Fatal("process proof differs from actual child", b.ProcessID(), pid)
	}
	cancel()
	select {
	case err = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("cancel did not reap TERM-ignoring child")
	}
	r := <-result
	if err == nil || r.Settlement != "unknown" || !r.Dispatched || syscall.Kill(pid, 0) != syscall.ESRCH {
		t.Fatal(r, err, pid)
	}
	if err := m.Remove(p.ID); err != nil {
		t.Fatal(err)
	}
}
func TestBridgeMalformedReplyAndDisabled(t *testing.T) {
	for _, script := range []string{`import sys,json
r=json.loads(sys.stdin.readline());print(json.dumps({'requestId':'wrong','dispatched':False}),flush=True)`, `import sys
sys.stdin.readline();print('{}',flush=True)`} {
		m, p := installBridge(t, script)
		b, err := m.OpenBridge(context.Background(), p.ID, p.Version, "sdk")
		if err != nil {
			t.Fatal(err)
		}
		r, err := b.Call(context.Background(), BridgeRequest{RequestID: "call", Operation: "call"}, nil)
		if err == nil || r.Settlement != "unknown" {
			t.Fatal(r, err)
		}
		b.Close()
		if _, err := m.Enable(p.ID, false); err != nil {
			t.Fatal(err)
		}
		if _, err := m.OpenBridge(context.Background(), p.ID, p.Version, "sdk"); err == nil || err.Error() != "PLUGIN_DISABLED" {
			t.Fatal(err)
		}
	}
}

func TestBridgeManifestPortAndDeclaredCommandBoundary(t *testing.T) {
	for _, tc := range []struct {
		name    string
		port    int
		command string
		valid   bool
	}{{"declared", 19820, "sdk serve", true}, {"absent-route", 0, "sdk serve", true}, {"negative", -1, "sdk serve", false}, {"outside-tcp", 65536, "sdk serve", false}, {"undeclared", 19820, "other command", false}} {
		t.Run(tc.name, func(t *testing.T) {
			source := t.TempDir()
			manifest := Manifest{SchemaVersion: 1, ID: "test-bridge", Name: "Bridge", Version: "1.0.0", Kind: "cli", Command: "bridge-test", Entrypoint: "bridge", Commands: []Command{{Name: "sdk serve"}}, DeviceBridges: []DeviceBridge{{ID: "sdk", Command: tc.command, SchemaPath: "output.json", DevicePort: tc.port}}}
			raw, _ := json.Marshal(manifest)
			for name, body := range map[string][]byte{"vilox-plugin.json": raw, "bridge": []byte("fixture"), "output.json": []byte(`{"type":"object"}`)} {
				if err := os.WriteFile(filepath.Join(source, name), body, 0600); err != nil {
					t.Fatal(err)
				}
			}
			_, err := ReadManifest(source)
			if (err == nil) != tc.valid {
				t.Fatal(err)
			}
		})
	}
}

func TestBridgeDisableIsAtomicWithWriteAdmissionAndDoesNotWaitForReply(t *testing.T) {
	script := `import sys,json,os,signal
for line in sys.stdin:
 r=json.loads(line)
 with open(os.path.join(os.environ['VILOX_PLUGIN_ROOT'],'received'),'a') as f:f.write(r['requestId']+'\n')
 if r['requestId']=='slow':
  signal.pause()
 else:print(json.dumps({'requestId':r['requestId'],'dispatched':True,'settlement':'completed','result':True}),flush=True)
`
	m, p := installBridge(t, script)
	b, err := m.OpenBridge(context.Background(), p.ID, p.Version, "sdk")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if _, err := m.Enable(p.ID, false); err != nil {
		t.Fatal(err)
	}
	r, err := b.Call(context.Background(), BridgeRequest{RequestID: "blocked", Operation: "call"}, nil)
	if err == nil || err.Error() != "PLUGIN_DISABLED" || r.Settlement != "not_dispatched" || r.Dispatched {
		t.Fatal(r, err)
	}
	if _, err := os.Stat(filepath.Join(p.Directory, "received")); !os.IsNotExist(err) {
		t.Fatal("disabled request reached child stdin", err)
	}
	if _, err := m.Enable(p.ID, true); err != nil {
		t.Fatal(err)
	}
	r, err = b.Call(context.Background(), BridgeRequest{RequestID: "enabled", Operation: "call"}, nil)
	if err != nil || r.Settlement != "completed" {
		t.Fatal(r, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := b.Call(ctx, BridgeRequest{RequestID: "slow", Operation: "call"}, nil); done <- err }()
	deadline := time.Now().Add(5 * time.Second)
	received := false
	for !received && time.Now().Before(deadline) {
		raw, _ := os.ReadFile(filepath.Join(p.Directory, "received"))
		received = strings.Contains(string(raw), "slow")
		time.Sleep(time.Millisecond)
	}
	if !received {
		t.Fatal("slow request not admitted")
	}
	disabled := make(chan error, 1)
	go func() { _, err := m.Enable(p.ID, false); disabled <- err }()
	select {
	case err := <-disabled:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("disable held until long SDK response")
	}
	cancel()
	if err := <-done; err == nil {
		t.Fatal("cancel completed as success")
	}
}
