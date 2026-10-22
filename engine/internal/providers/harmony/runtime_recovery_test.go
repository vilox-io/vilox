package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// Isolated host-probe fixtures test the recovery contract, not VM acceptance.
type recoveryHostFixture struct {
	p                            *Provider
	d                            contracts.Device
	instance                     emulatorRuntime
	process                      providers.RuntimeProcessIdentity
	host, hardware, state, guest string
	commands                     []providers.Command
	startArgs                    []string
	starts                       int
	processes                    map[int]providers.RuntimeProcessIdentity
	mutate                       func(providers.Command)
	readProcess                  func(int) (providers.RuntimeProcessIdentity, bool, error)
	filesOverride, psOverride    string
	listOverride                 []emulatorRuntime
	failTool                     string
}

func newRecoveryHost(t *testing.T) *recoveryHostFixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tool := filepath.Join(root, "emulator")
	if err := os.WriteFile(tool, []byte("fixture official binary"), 0700); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(root, "Emulator")
	if _, err := os.Stat(executable); errors.Is(err, os.ErrNotExist) {
		if err := os.Link(tool, executable); err != nil {
			t.Fatal(err)
		}
	} else if err != nil {
		t.Fatal(err)
	}
	instance := filepath.Join(root, "Mate X7")
	if err := os.Mkdir(instance, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(instance, "userdata.img.qcow2"), []byte("fixture disk"), 0600); err != nil {
		t.Fatal(err)
	}
	p := New("fixture-hdc", providers.NewRegistry())
	p.emulatorTool = tool
	p.processTool = "fixture-ps"
	p.socketTool = "fixture-lsof"
	hardware := strings.Repeat("A", 64)
	f := &recoveryHostFixture{p: p, d: contracts.Device{DeviceID: "fixture-device", Platform: "harmony", Kind: "simulator", DebugTarget: "127.0.0.1:13580", PlatformIdentityRef: "harmony:" + hardware}, instance: emulatorRuntime{Name: "Mate X7", UUID: emulatorOne, InstancePath: instance, Running: "false", Port: "notset", Architecture: "arm64"}, host: "2E6619CF-8D42-47DC-9EC5-C1B6C478195D", hardware: hardware, state: "Booted", guest: "PID NAME\n1 init\n"}
	f.process = providers.RuntimeProcessIdentity{PID: 987654, UID: os.Getuid(), Seconds: 1792292843, Microseconds: 581978, Executable: executable}
	f.processes = map[int]providers.RuntimeProcessIdentity{f.process.PID: f.process}
	return f
}
func (f *recoveryHostFixture) runtime() providers.SimulatorRuntime {
	p := f.process
	return providers.SimulatorRuntime{PlatformIdentity: f.d.PlatformIdentityRef, HostBootUUID: f.host, PID: p.PID, HostUID: p.UID, StartSeconds: p.Seconds, StartMicroseconds: p.Microseconds, Executable: p.Executable, VMUUID: f.instance.UUID, VMName: f.instance.Name, InstancePath: f.instance.InstancePath, DebugTarget: f.d.DebugTarget}
}
func (f *recoveryHostFixture) reader() runtimeRecoveryReader {
	r := runtimeRecoveryReader{hostBoot: func() (string, error) { return f.host, nil }, hardware: func(context.Context, contracts.Device) (string, error) { return f.hardware, nil }, guest: func(context.Context, contracts.Device) ([]byte, error) { return []byte(f.guest), nil },
		process: func(pid int) (providers.RuntimeProcessIdentity, bool, error) {
			if f.readProcess != nil {
				return f.readProcess(pid)
			}
			p, ok := f.processes[pid]
			return p, ok, nil
		},
		start: func(_ string, tool string, args []string) error {
			if tool != f.p.emulatorTool {
				return errors.New("wrong launch tool")
			}
			f.starts++
			f.startArgs = append([]string{}, args...)
			f.process.PID++
			f.process.Seconds++
			f.processes[f.process.PID] = f.process
			f.state = "Booted"
			return nil
		}}
	r.run = func(_ context.Context, c providers.Command) ([]byte, error) {
		f.commands = append(f.commands, c)
		if f.mutate != nil {
			f.mutate(c)
		}
		if c.Tool == f.failTool {
			return nil, errors.New("fixture inventory unavailable")
		}
		switch c.Tool {
		case f.p.emulatorTool:
			if reflect.DeepEqual(c.Args, []string{"-list", "-details"}) {
				list := []emulatorRuntime{f.instance}
				if f.listOverride != nil {
					list = f.listOverride
				}
				return json.Marshal(list)
			}
			if reflect.DeepEqual(c.Args, []string{"-stop", f.instance.Name, "-instancePath", filepath.Dir(f.instance.InstancePath)}) {
				delete(f.processes, f.process.PID)
				f.state = "Shutdown"
				return nil, nil
			}
		case f.p.processTool:
			if !reflect.DeepEqual(c.Args, []string{"-axww", "-o", "uid=,pid=,args="}) {
				return nil, errors.New("unexpected process command")
			}
			if f.psOverride != "" {
				return []byte(f.psOverride), nil
			}
			raw := fmt.Sprintf("%d %d fixture-engine\n", os.Getuid(), os.Getpid())
			if f.state == "Booted" {
				raw += fmt.Sprintf("%d %d %s -start %s -instancePath %s -bootmode coldboot -hdcPort 13580\n", os.Getuid(), f.process.PID, f.p.emulatorTool, f.instance.Name, filepath.Dir(f.instance.InstancePath))
			}
			return []byte(raw), nil
		case f.p.socketTool:
			if !reflect.DeepEqual(c.Args, []string{"-nP", "-a", "-u", strconv.Itoa(os.Getuid()), "-FpunT"}) {
				return nil, errors.New("unexpected file command")
			}
			if f.filesOverride != "" {
				return []byte(f.filesOverride), nil
			}
			raw := fmt.Sprintf("p%d\nu%d\nn%s\n", os.Getpid(), os.Getuid(), f.p.emulatorTool)
			if f.state == "Booted" {
				raw += fmt.Sprintf("p%d\nu%d\nn%s\nn127.0.0.1:13580\nTST=LISTEN\n", f.process.PID, os.Getuid(), filepath.Join(f.instance.InstancePath, "userdata.img.qcow2"))
			}
			return []byte(raw), nil
		}
		return nil, errors.New("unexpected recovery command")
	}
	return r
}
func TestHarmonyRuntimeRecoveryMeasuresVMDespiteStaleOfficialRunningFlag(t *testing.T) {
	f := newRecoveryHost(t)
	old := f.runtime()
	got, err := f.p.inspectRuntimeRecovery(context.Background(), f.d, &old, f.reader())
	if err != nil || got.State != "Booted" || got.Instance != old || got.OldInstanceAbsent || !got.RunnerAbsent {
		t.Fatal(got, err)
	}
	for _, c := range f.commands {
		if len(c.Args) > 0 && (c.Args[0] == "-stop" || c.Args[0] == "-start") {
			t.Fatal("read-only probe dispatched VM mutation", c)
		}
	}
	f.guest = "PID NAME\n1 init\n17 dev.vilox.mobile:test\n"
	got, err = f.p.inspectRuntimeRecovery(context.Background(), f.d, &old, f.reader())
	if err != nil || got.RunnerAbsent {
		t.Fatal("live runner lost", got, err)
	}
}
func TestHarmonyRuntimeRecoveryRejectsUnconfirmedOwnershipAndReadRaces(t *testing.T) {
	for _, which := range []string{"uid", "exe", "port", "disk", "args", "metadata", "hardware", "birth-race", "disk-race", "unavailable", "truncated", "missing-self"} {
		t.Run(which, func(t *testing.T) {
			f := newRecoveryHost(t)
			old := f.runtime()
			pid := f.process.PID
			switch which {
			case "uid":
				v := f.process
				v.UID++
				f.processes[pid] = v
			case "exe":
				other := filepath.Join(t.TempDir(), "emulator")
				if err := os.WriteFile(other, []byte("impostor"), 0700); err != nil {
					t.Fatal(err)
				}
				v := f.process
				v.Executable = other
				f.processes[pid] = v
			case "port":
				f.filesOverride = fmt.Sprintf("p%d\nu%d\nn%s\np%d\nu%d\nn%s\nn*:13580\nTST=LISTEN\n", os.Getpid(), os.Getuid(), f.p.emulatorTool, pid, os.Getuid(), filepath.Join(f.instance.InstancePath, "userdata.img.qcow2"))
			case "disk":
				f.filesOverride = fmt.Sprintf("p%d\nu%d\nn%s\np%d\nu%d\nn127.0.0.1:13580\nTST=LISTEN\n", os.Getpid(), os.Getuid(), f.p.emulatorTool, pid, os.Getuid())
			case "args":
				f.psOverride = fmt.Sprintf("%d %d %s -start wrong -hdcPort 13580\n", os.Getuid(), pid, f.p.emulatorTool)
			case "metadata":
				f.listOverride = []emulatorRuntime{f.instance, f.instance}
			case "hardware":
				f.hardware = strings.Repeat("B", 64)
			case "birth-race":
				calls := 0
				f.readProcess = func(id int) (providers.RuntimeProcessIdentity, bool, error) {
					v, ok := f.processes[id]
					if id == pid {
						calls++
						if calls > 1 {
							v.Microseconds++
						}
					}
					return v, ok, nil
				}
			case "disk-race":
				calls := 0
				f.mutate = func(c providers.Command) {
					if c.Tool == f.p.emulatorTool {
						calls++
						if calls == 2 {
							path := filepath.Join(f.instance.InstancePath, "userdata.img.qcow2")
							if e := os.Rename(path, path+".previous"); e != nil {
								t.Fatal(e)
							}
							if e := os.WriteFile(path, []byte("replacement disk"), 0600); e != nil {
								t.Fatal(e)
							}
						}
					}
				}
			case "unavailable":
				f.failTool = f.p.socketTool
			case "truncated":
				f.filesOverride = "p99"
			case "missing-self":
				f.filesOverride = fmt.Sprintf("p%d\nu%d\nn%s\nn127.0.0.1:13580\nTST=LISTEN\n", pid, os.Getuid(), filepath.Join(f.instance.InstancePath, "userdata.img.qcow2"))
			}
			if got, err := f.p.inspectRuntimeRecovery(context.Background(), f.d, &old, f.reader()); err == nil {
				t.Fatal("unconfirmed VM accepted", which, got)
			}
		})
	}
}
func TestHarmonyShutdownRequiresOldProcessAndDiskAndListenerAbsent(t *testing.T) {
	f := newRecoveryHost(t)
	old := f.runtime()
	f.state = "Shutdown"
	if _, err := f.p.inspectRuntimeRecovery(context.Background(), f.d, &old, f.reader()); err == nil {
		t.Fatal("isRunning=false and empty endpoint hid old process")
	}
	delete(f.processes, old.PID)
	got, err := f.p.inspectRuntimeRecovery(context.Background(), f.d, &old, f.reader())
	if err != nil || got.State != "Shutdown" || !got.OldInstanceAbsent || !got.RunnerAbsent {
		t.Fatal(got, err)
	}
	f.psOverride = fmt.Sprintf("%d %d %s -start %s -hdcPort 13580\n", os.Getuid(), old.PID, f.p.emulatorTool, f.instance.Name)
	if _, err := f.p.inspectRuntimeRecovery(context.Background(), f.d, &old, f.reader()); err == nil {
		t.Fatal("startup producer accepted as stopped")
	}
}
func TestHarmonyRuntimeRecoveryDispatchesExactStopAndOneColdBoot(t *testing.T) {
	f := newRecoveryHost(t)
	old := f.runtime()
	if err := f.p.shutdownRecoveryRuntime(context.Background(), f.d, old, f.reader()); err != nil {
		t.Fatal(err)
	}
	if err := f.p.bootRecoveryRuntime(context.Background(), f.d, old, f.reader()); err != nil {
		t.Fatal(err)
	}
	want := []string{"-start", old.VMName, "-instancePath", filepath.Dir(old.InstancePath), "-bootmode", "coldboot", "-hdcPort", "13580"}
	if f.starts != 1 || !reflect.DeepEqual(f.startArgs, want) {
		t.Fatal(f.starts, f.startArgs)
	}
	if err := f.p.bootRecoveryRuntime(context.Background(), f.d, old, f.reader()); err == nil || f.starts != 1 {
		t.Fatal("boot repeated while runtime is live", f.starts, err)
	}
	stops := 0
	for _, c := range f.commands {
		if len(c.Args) > 0 && c.Args[0] == "-stop" {
			stops++
			if !reflect.DeepEqual(c.Args, []string{"-stop", old.VMName, "-instancePath", filepath.Dir(old.InstancePath)}) {
				t.Fatal(c)
			}
		}
	}
	if stops != 1 {
		t.Fatal(stops)
	}
}
func TestHarmonyRuntimeRecoveryRejectsStopWithRunnerOrChangedOwner(t *testing.T) {
	for _, which := range []string{"runner", "birth"} {
		t.Run(which, func(t *testing.T) {
			f := newRecoveryHost(t)
			old := f.runtime()
			if which == "runner" {
				f.guest = "PID NAME\n1 init\n12 dev.vilox.mobile\n"
			} else {
				v := f.process
				v.Microseconds++
				f.processes[v.PID] = v
			}
			if err := f.p.shutdownRecoveryRuntime(context.Background(), f.d, old, f.reader()); err == nil {
				t.Fatal("unsafe stop accepted")
			}
			for _, c := range f.commands {
				if len(c.Args) > 0 && c.Args[0] == "-stop" {
					t.Fatal("stop dispatched", c)
				}
			}
		})
	}
}

func TestHarmonyRecoveryProcessInventoryAcceptsDarwinSystemUIDs(t *testing.T) {
	self := fmt.Sprintf("%d %d fixture-engine\n", os.Getuid(), os.Getpid())
	raw := self + "-2 987651 system-nobody\n4294967294 987652 system-nobody-unsigned\n-2147483648 987653 system-signed-limit\n4294967295 987654 system-unsigned-limit\n"
	got, err := recoveryProcesses([]byte(raw))
	if err != nil || got[os.Getpid()] != "fixture-engine" {
		t.Fatal("valid complete Darwin inventory rejected", err)
	}
	if len(got) != 1 {
		t.Fatal("other users entered current-user inventory")
	}
}

func TestHarmonyRecoveryProcessInventoryRejectsInvalidRecords(t *testing.T) {
	self := fmt.Sprintf("%d %d fixture-engine\n", os.Getuid(), os.Getpid())
	for _, record := range []string{
		"-2147483649 987651 command\n", "4294967296 987651 command\n",
		"18446744073709551616 987651 command\n", "not-uid 987651 command\n",
		"0 -1 command\n", "0 0 command\n", "0 2147483648 command\n",
		"0 not-pid command\n", "0 987651\n", "0 987651 command",
		fmt.Sprintf("%d %d duplicate\n", os.Getuid(), os.Getpid()),
	} {
		t.Run(strings.TrimSpace(record), func(t *testing.T) {
			if _, err := recoveryProcesses([]byte(self + record)); err == nil {
				t.Fatal("invalid inventory accepted")
			}
		})
	}
}

func TestHarmonyRecoveryFileInventoryKeepsUnnamedDescriptorsWithoutOwnership(t *testing.T) {
	f := newRecoveryHost(t)
	disk := filepath.Join(f.instance.InstancePath, "userdata.img.qcow2")
	self := fmt.Sprintf("p%d\nu%d\nf1\nnfixture-engine\n", os.Getpid(), os.Getuid())
	unnamed := fmt.Sprintf("p987650\nu%d\nf7\nn\nf8\nn\n", os.Getuid())
	runner := fmt.Sprintf("p%d\nu%d\nf1\nn%s\nf2\nn\nf3\nn127.0.0.1:13580\nTST=LISTEN\nTQR=0\nTQS=0\n", f.process.PID, os.Getuid(), disk)
	files, err := recoveryFiles([]byte(self + unnamed + runner))
	if err != nil {
		t.Fatal(err)
	}
	if len(files[987650].names) != 0 || len(files[987650].listeners) != 0 {
		t.Fatal("unnamed descriptors became ownership evidence")
	}
	_, info, err := recoveryDisk(f.instance)
	if err != nil {
		t.Fatal(err)
	}
	if got := runtimeDiskOwners(files, disk, info); !reflect.DeepEqual(got, []int{f.process.PID}) {
		t.Fatal("disk owner changed", got)
	}
	if got := runtimePortOwners(files, "13580"); !reflect.DeepEqual(got, []int{f.process.PID}) {
		t.Fatal("listener owner changed", got)
	}
	// Empty names never reuse a previous file's path for TCP state.
	if _, err := recoveryFiles([]byte(self + fmt.Sprintf("p%d\nu%d\nf1\nn%s\nf2\nn\nTST=LISTEN\n", f.process.PID, os.Getuid(), disk))); err == nil {
		t.Fatal("unnamed descriptor supplied a listener")
	}
	// Replacing both real names with empty fields cannot prove a live VM.
	f.filesOverride = self + fmt.Sprintf("p%d\nu%d\nf1\nn\nf2\nn\n", f.process.PID, os.Getuid())
	if _, err := f.p.inspectRuntimeRecovery(context.Background(), f.d, nil, f.reader()); err == nil {
		t.Fatal("unnamed files proved a VM baseline")
	}
}

func TestHarmonyRecoveryFileInventoryRejectsMissingOrTruncatedFields(t *testing.T) {
	self := fmt.Sprintf("p%d\nu%d\nf1\nnfixture-engine\n", os.Getpid(), os.Getuid())
	for _, record := range []string{
		"\n", "p\n", "p987650\nu\nn\n", "p987650\nf1\nn\n",
		fmt.Sprintf("p-1\nu%d\nf1\nn\n", os.Getuid()),
		fmt.Sprintf("p0\nu%d\nf1\nn\n", os.Getuid()),
		fmt.Sprintf("p2147483648\nu%d\nf1\nn\n", os.Getuid()),
		fmt.Sprintf("p987650\nu%d\nn\n", os.Getuid()),
		fmt.Sprintf("p987650\nu%d\nf1\n", os.Getuid()),
		fmt.Sprintf("p987650\nu%d\nf1\nn\nf2\n", os.Getuid()),
		fmt.Sprintf("p987650\nu%d\nf1\nf2\nn\n", os.Getuid()),
		fmt.Sprintf("p987650\nu%d\nf1\nn", os.Getuid()),
		fmt.Sprintf("p987650\nu%d\nf1\nn\nTST=LISTEN\n", os.Getuid()),
	} {
		t.Run(fmt.Sprintf("record-%d", len(record)), func(t *testing.T) {
			if _, err := recoveryFiles([]byte(self + record)); err == nil {
				t.Fatal("missing or truncated inventory accepted")
			}
		})
	}
	if _, err := recoveryFiles([]byte(fmt.Sprintf("p%d\nu%d\nf1\nn\n", os.Getpid(), os.Getuid()))); err == nil {
		t.Fatal("empty name established inventory self-presence")
	}
}

func TestHarmonyBMSPublicationUsesFreshRPCInsideExactNewVM(t *testing.T) {
	f := newRecoveryHost(t)
	after := f.runtime()
	before := after
	before.PID--
	before.StartSeconds--
	reader := f.reader()
	reads := 0
	reader.bms = func(context.Context, contracts.Device) ([]byte, error) {
		reads++
		return []byte("ID: 100:\n\tdev.vilox.demo\n"), nil
	}
	proof, err := f.p.verifyRuntimePublication(context.Background(), f.d, before, after, reader)
	if err != nil || !proof.ValidHarmony(f.d, after) || reads != 1 {
		t.Fatal(proof, err)
	}
	for _, c := range f.commands {
		if len(c.Args) > 0 && (c.Args[0] == "-stop" || c.Args[0] == "-start") {
			t.Fatal("publication dispatched reset", c)
		}
	}
}
func TestHarmonyBMSPublicationRejectsInvalidExitZeroOutputAndReadRaces(t *testing.T) {
	for _, which := range []string{"empty", "parameter-error", "help", "partial", "bad-group", "duplicate", "vm-race", "host-race", "hardware-race", "runner-race", "rpc-error"} {
		t.Run(which, func(t *testing.T) {
			f := newRecoveryHost(t)
			after := f.runtime()
			before := after
			before.PID--
			before.StartSeconds--
			reader := f.reader()
			reader.bms = func(context.Context, contracts.Device) ([]byte, error) {
				raw := "ID: 100:\n\tdev.vilox.demo\n"
				switch which {
				case "empty":
					raw = ""
				case "parameter-error":
					raw = "Get parameter...fail errNum1002\n"
				case "help":
					raw = "usage: bm dump -a\n"
				case "partial":
					raw = "ID: 100:\n\tdev.vilox.demo"
				case "bad-group":
					raw = "ID: 100:\n"
				case "duplicate":
					raw += "\tdev.vilox.demo\n"
				case "vm-race":
					v := f.process
					v.Microseconds++
					f.processes[v.PID] = v
				case "host-race":
					f.host = "3E6619CF-8D42-47DC-9EC5-C1B6C478195D"
				case "hardware-race":
					f.hardware = strings.Repeat("B", 64)
				case "runner-race":
					f.guest += "7 dev.vilox.mobile\n"
				case "rpc-error":
					return nil, errors.New("BMS unavailable")
				}
				return []byte(raw), nil
			}
			if proof, err := f.p.verifyRuntimePublication(context.Background(), f.d, before, after, reader); err == nil {
				t.Fatal("invalid publication accepted", which, proof)
			}
		})
	}
}

func TestHarmonyBMSPublicationCannotBeRetargeted(t *testing.T) {
	f := newRecoveryHost(t)
	after := f.runtime()
	before := after
	before.PID--
	before.StartSeconds--
	reader := f.reader()
	reader.bms = func(context.Context, contracts.Device) ([]byte, error) {
		return []byte("ID: 100:\n\tdev.vilox.demo\n"), nil
	}
	proof, err := f.p.verifyRuntimePublication(context.Background(), f.d, before, after, reader)
	if err != nil {
		t.Fatal(err)
	}
	for _, which := range []string{"missing-runtime", "old-runtime", "birth", "vm", "target", "hardware", "host", "physical", "hash", "legacy-kind"} {
		t.Run(which, func(t *testing.T) {
			copy := proof
			runtime := *proof.Runtime
			copy.Runtime = &runtime
			d := f.d
			switch which {
			case "missing-runtime":
				copy.Runtime = nil
			case "old-runtime":
				copy.Runtime = &before
			case "birth":
				runtime.StartMicroseconds++
			case "vm":
				runtime.VMUUID = "11111111-1111-4111-8111-111111111111"
			case "target":
				runtime.DebugTarget = "127.0.0.1:13581"
			case "hardware":
				runtime.PlatformIdentity = "harmony:" + strings.Repeat("B", 64)
			case "host":
				runtime.HostBootUUID = "3E6619CF-8D42-47DC-9EC5-C1B6C478195D"
			case "physical":
				d.Kind = "physical"
			case "hash":
				copy.ResultHash = strings.Repeat("0", 64)
			case "legacy-kind":
				copy.Kind = "harmony_bms_rpc"
			}
			if copy.ValidHarmony(d, after) {
				t.Fatal("publication retargeted", which)
			}
		})
	}
}
