package ios

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type runtimeReaderFixture struct {
	state, runner string
	pid           int
	births        map[int]runtimeProcess
	host          string
	commands      []string
	mutate        func(string)
	fail          string
}

func newRuntimeReaderFixture() *runtimeReaderFixture {
	return &runtimeReaderFixture{state: "Booted", pid: 60201, births: map[int]runtimeProcess{60201: {PID: 60201, Seconds: 1792292843, Microseconds: 581978, Executable: "/Simulator/iOS.simruntime/Contents/Resources/RuntimeRoot/sbin/launchd_sim"}}, host: "2E6619CF-8D42-47DC-9EC5-C1B6C478195D"}
}
func (f *runtimeReaderFixture) reader() recoveryReader {
	return recoveryReader{
		process: func(pid int) (runtimeProcess, bool, error) { v, ok := f.births[pid]; return v, ok, nil }, hostBoot: func() (string, error) { return f.host, nil },
		run: func(_ context.Context, c providers.Command) ([]byte, error) {
			call := strings.Join(c.Args, " ")
			f.commands = append(f.commands, call)
			if f.mutate != nil {
				f.mutate(call)
			}
			if call == f.fail {
				return nil, errors.New("fixture command uncertain")
			}
			switch call {
			case "simctl list devices --json":
				return json.Marshal(map[string]any{"devices": map[string]any{"com.apple.CoreSimulator.SimRuntime.iOS-27-0": []any{map[string]any{"udid": simulatorID, "state": f.state, "isAvailable": true, "dataPath": "/Simulators/" + simulatorID + "/data"}}}})
			case "simctl spawn " + simulatorID + " launchctl managerpid":
				return []byte("60201\n"), nil
			case "-p 60201 -o args=":
				return []byte("launchd_sim /Simulators/" + simulatorID + "/data/var/run/launchd_bootstrap.plist\n"), nil
			case "simctl spawn " + simulatorID + " launchctl list":
				return []byte("PID Status Label\n" + f.runner), nil
			case "simctl shutdown " + simulatorID, "simctl boot " + simulatorID, "simctl bootstatus " + simulatorID:
				return nil, nil
			default:
				return nil, errors.New("unexpected command: " + call)
			}
		},
	}
}
func fixtureOldRuntime(f *runtimeReaderFixture) providers.SimulatorRuntime {
	p := f.births[f.pid]
	return providers.SimulatorRuntime{PlatformIdentity: providers.IOSSimulatorPrefix + simulatorID, HostBootUUID: f.host, PID: f.pid, StartSeconds: p.Seconds, StartMicroseconds: p.Microseconds, Executable: p.Executable}
}
func TestRuntimeRecoveryInspectorPinsIndependentBootstrapAndRepeatRead(t *testing.T) {
	p := New("isolated-sdk", nil)
	f := newRuntimeReaderFixture()
	old := fixtureOldRuntime(f)
	got, e := p.inspectRuntime(context.Background(), simDevice(), &old, f.reader())
	if e != nil || got.Instance != old || got.OldInstanceAbsent || !got.RunnerAbsent {
		t.Fatal(got, e)
	}
	for _, c := range f.commands {
		if strings.Contains(c, "shutdown") || strings.Contains(c, "bootstatus") || strings.Contains(c, "terminate") {
			t.Fatal("inspection mutated simulator", c)
		}
	}
	// A reused PID is a different runtime only with different public process birth.
	f = newRuntimeReaderFixture()
	v := f.births[f.pid]
	v.Microseconds++
	f.births[f.pid] = v
	got, e = p.inspectRuntime(context.Background(), simDevice(), &old, f.reader())
	if e != nil || !got.OldInstanceAbsent || got.Instance.StartMicroseconds == old.StartMicroseconds {
		t.Fatal(got, e)
	}
}
func TestRuntimeRecoveryInspectorRejectsRebindingAndReadRaces(t *testing.T) {
	for _, which := range []string{"device", "executable", "birth", "manager", "scheduled", "shutdown-race"} {
		t.Run(which, func(t *testing.T) {
			p := New("isolated-sdk", nil)
			f := newRuntimeReaderFixture()
			old := fixtureOldRuntime(f)
			d := simDevice()
			calls := 0
			switch which {
			case "device":
				d.DebugTarget = "other"
			case "executable":
				v := f.births[f.pid]
				v.Executable = "/usr/libexec/launchd_sim"
				f.births[f.pid] = v
			case "birth":
				f.mutate = func(c string) {
					if strings.Contains(c, "launchctl list") {
						v := f.births[f.pid]
						v.Microseconds++
						f.births[f.pid] = v
					}
				}
			case "manager":
				f.mutate = func(c string) {
					if strings.Contains(c, "launchctl list") {
						delete(f.births, f.pid)
					}
				}
			case "scheduled":
				f.runner = "- 0 UIKitApplication:dev.vilox.automation.xctrunner[queued]\n"
			case "shutdown-race":
				f.state = "Shutdown"
				delete(f.births, f.pid)
				f.mutate = func(c string) {
					if c == "simctl list devices --json" {
						calls++
						if calls == 2 {
							f.state = "Booted"
						}
					}
				}
			}
			got, e := p.inspectRuntime(context.Background(), d, &old, f.reader())
			if which == "scheduled" {
				if e != nil || got.RunnerAbsent {
					t.Fatal("scheduled runner treated absent", got, e)
				}
			} else if e == nil {
				t.Fatal("incomplete identity accepted", got)
			}
		})
	}
}
func TestRuntimeRecoveryShutdownRequiresExactOwnerAndBootDoesNotRetry(t *testing.T) {
	p := New("isolated-sdk", nil)
	f := newRuntimeReaderFixture()
	old := fixtureOldRuntime(f)
	if e := p.shutdownRecoveryRuntime(context.Background(), simDevice(), old, f.reader()); e != nil {
		t.Fatal(e)
	}
	if f.commands[len(f.commands)-1] != "simctl shutdown "+simulatorID {
		t.Fatal(f.commands)
	}
	f = newRuntimeReaderFixture()
	f.state = "Shutdown"
	delete(f.births, f.pid)
	if e := p.bootRecoveryRuntime(context.Background(), simDevice(), old, f.reader()); e != nil {
		t.Fatal(e)
	}
	tail := strings.Join(f.commands[len(f.commands)-2:], ";")
	if tail != "simctl boot "+simulatorID+";simctl bootstatus "+simulatorID {
		t.Fatal("boot used an implicit retry", tail)
	}
	f = newRuntimeReaderFixture()
	f.state = "Shutdown"
	delete(f.births, f.pid)
	f.fail = "simctl boot " + simulatorID
	if e := p.bootRecoveryRuntime(context.Background(), simDevice(), old, f.reader()); e == nil {
		t.Fatal("unknown boot result hidden")
	}
	if f.commands[len(f.commands)-1] != f.fail {
		t.Fatal("unknown boot followed by another command", f.commands)
	}
	f = newRuntimeReaderFixture()
	f.runner = "77 0 UIKitApplication:dev.vilox.automation.xctrunner[owned]\n"
	if e := p.shutdownRecoveryRuntime(context.Background(), simDevice(), old, f.reader()); e == nil {
		t.Fatal("live producer shutdown admitted")
	}
	for _, c := range f.commands {
		if c == "simctl shutdown "+simulatorID {
			t.Fatal("shutdown dispatched with live producer")
		}
	}
}
func runtimeMaterialFixture(t *testing.T) (*Provider, providers.Preparation, string) {
	t.Helper()
	p, _, prep, root := prepFixture(t)
	binary := filepath.Join(root, "products", "Debug-iphonesimulator", "ViloxAutomation-Runner.app", "PlugIns", "ViloxAutomation.xctest", "ViloxAutomation")
	out, e := os.OpenFile(binary, os.O_APPEND|os.O_WRONLY, 0)
	if e != nil {
		t.Fatal(e)
	}
	_, e = out.WriteString("\x00" + contracts.SchemaHash + "\x00" + contracts.NativeSourceHashes["ios"] + "\x00")
	closeErr := out.Close()
	if e != nil || closeErr != nil {
		t.Fatal(e, closeErr)
	}
	return p, prep, root
}
func TestRuntimeRecoveryMaterialPlanIsReadOnlyAndFreezePinsEntireGraph(t *testing.T) {
	p, prep, root := runtimeMaterialFixture(t)
	ctx := context.Background()
	m, e := p.PlanRuntimeRecoveryMaterial(ctx, simDevice(), prep)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(filepath.Join(root, "preparations")); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("planning created private snapshot", e)
	}
	if _, e = os.Stat(filepath.Join(root, "commands")); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("planning touched simulator", e)
	}
	m, e = p.FreezeRuntimeRecoveryMaterial(ctx, simDevice(), "runtime_recovery_0123456789abcdef0123456789abcdef", m)
	if e != nil {
		t.Fatal(e)
	}
	if m.FrozenArtifact == m.Artifact || m.FrozenHash == "" {
		t.Fatal(m)
	}
	if e = p.VerifyRuntimeRecoveryMaterial(ctx, simDevice(), m); e != nil {
		t.Fatal(e)
	}
	// Original changes after snapshot cannot change the frozen selection.
	if e = os.WriteFile(m.Artifact, []byte("source changed"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = p.VerifyRuntimeRecoveryMaterial(ctx, simDevice(), m); e != nil {
		t.Fatal("frozen graph still depends on original source", e)
	}
	if e = os.WriteFile(m.FrozenArtifact, []byte("tampered"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = p.VerifyRuntimeRecoveryMaterial(ctx, simDevice(), m); e == nil {
		t.Fatal("tampered frozen graph accepted")
	}
}
func TestRuntimeRecoveryMaterialRejectsOldExecutorAndIncompleteSnapshot(t *testing.T) {
	p, _, prep, _ := prepFixture(t)
	if _, e := p.PlanRuntimeRecoveryMaterial(context.Background(), simDevice(), prep); e == nil {
		t.Fatal("executor without current build markers accepted")
	}
	p, prep, root := runtimeMaterialFixture(t)
	m, e := p.PlanRuntimeRecoveryMaterial(context.Background(), simDevice(), prep)
	if e != nil {
		t.Fatal(e)
	}
	id := "runtime_recovery_0123456789abcdef0123456789abcdef"
	snapshot := filepath.Join(root, "preparations", id, "products")
	if e = os.MkdirAll(snapshot, 0700); e != nil {
		t.Fatal(e)
	}
	if _, e = p.FreezeRuntimeRecoveryMaterial(context.Background(), simDevice(), id, m); e == nil {
		t.Fatal("interrupted snapshot silently replaced")
	}
	if entries, e := os.ReadDir(snapshot); e != nil || len(entries) != 0 {
		t.Fatal("incomplete snapshot mutated", entries, e)
	}
}
