//go:build darwin

package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func preparedRuntimeSource(t *testing.T, f *recoveryHostFixture) (contracts.PreparationRecord, providers.SimulatorRuntimeSource) {
	t.Helper()
	r := contracts.PreparationRecord{PreparationID: "prepare_source", DeviceID: f.d.DeviceID, BaseDevice: f.d, BindingProof: map[string]any{}}
	source, err := f.p.capturePreparationRuntimeSource(context.Background(), r, f.reader())
	if err != nil {
		t.Fatal(err)
	}
	r.BindingProof[providers.SimulatorRuntimeSourceBinding] = source
	// Exercise the same JSON representation used by the durable preparation.
	raw, err := json.Marshal(r)
	if err != nil || json.Unmarshal(raw, &r) != nil {
		t.Fatal(err)
	}
	return r, source
}

func TestHarmonyPreparedRuntimeSourceConfirmsExactConnectionAndDisk(t *testing.T) {
	f := newRecoveryHost(t)
	r, source := preparedRuntimeSource(t, f)
	if source.Runtime != f.runtime() || !source.Disk.Valid() {
		t.Fatal(source)
	}
	path := filepath.Join(f.instance.InstancePath, "userdata.img.qcow2")
	if err := os.WriteFile(path, []byte("VM writes do not replace the disk"), 0600); err != nil {
		t.Fatal(err)
	}
	d := f.d
	d.ProviderInstance, d.JournalInstanceID, d.ControllerBinding, d.ConnectionGeneration = "provider", "journal", "controller", "2"
	result := providers.PreparationResult{Device: d, Binding: map[string]any{"nativeIdentityVerified": true}}
	if err := f.p.confirmPreparationRuntimeSource(context.Background(), r, &result, f.reader()); err != nil {
		t.Fatal(err)
	}
	r.CandidateDevice = result.Device
	for k, v := range result.Binding {
		r.BindingProof[k] = v
	}
	confirmed, err := providers.PreparationRuntimeSource(r, true)
	if err != nil || confirmed.Runtime != source.Runtime || confirmed.Disk != source.Disk || confirmed.ProviderInstance != d.ProviderInstance {
		t.Fatal(confirmed, err)
	}
	for _, c := range f.commands {
		if len(c.Args) > 0 && (c.Args[0] == "-start" || c.Args[0] == "-stop") {
			t.Fatal("preparation source mutated VM", c)
		}
	}
}

func TestHarmonyPreparedRuntimeSourceRejectsDriftBeforeNativePublication(t *testing.T) {
	for _, which := range []string{"birth", "file", "instance", "hardware", "provider", "uid"} {
		t.Run(which, func(t *testing.T) {
			f := newRecoveryHost(t)
			r, _ := preparedRuntimeSource(t, f)
			d := f.d
			d.ProviderInstance, d.JournalInstanceID, d.ControllerBinding = "provider", "journal", "controller"
			switch which {
			case "birth":
				f.process.Microseconds++
				f.processes[f.process.PID] = f.process
			case "file":
				path := filepath.Join(f.instance.InstancePath, "userdata.img.qcow2")
				if err := os.Rename(path, path+".old"); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("replacement"), 0600); err != nil {
					t.Fatal(err)
				}
			case "instance":
				f.instance.UUID = "bd106022-0181-47c1-a1ce-92b20e91df12"
			case "hardware":
				f.hardware = "B" + f.hardware[1:]
			case "provider":
				d.ProviderInstance = ""
			case "uid":
				v := f.process
				v.UID++
				f.processes[v.PID] = v
			}
			result := providers.PreparationResult{Device: d}
			if err := f.p.confirmPreparationRuntimeSource(context.Background(), r, &result, f.reader()); err == nil || result.Binding[providers.SimulatorRuntimeSourceBinding] != nil {
				t.Fatal("changed source published", result, err)
			}
		})
	}
}

func TestHarmonyPreparedSourceProvesStoppedVMWithoutGuestAccess(t *testing.T) {
	f := newRecoveryHost(t)
	_, source := preparedRuntimeSource(t, f)
	f.state = "Shutdown"
	delete(f.processes, source.Runtime.PID)
	reader := f.reader()
	reader.hardware = func(context.Context, contracts.Device) (string, error) {
		t.Fatal("offline hardware RPC")
		return "", errors.New("offline")
	}
	reader.guest = func(context.Context, contracts.Device) ([]byte, error) {
		t.Fatal("offline guest RPC")
		return nil, errors.New("offline")
	}
	snapshot, err := f.p.inspectRuntimeSource(context.Background(), f.d, source, reader)
	if err != nil || snapshot.State != "Shutdown" || !snapshot.OldInstanceAbsent || !snapshot.RunnerAbsent || snapshot.DiskIdentity != source.Disk {
		t.Fatal(snapshot, err)
	}
	// PID reuse proves only that the old incarnation is absent. It never grants
	// permission to stop the new process or treat it as the original VM.
	v := f.process
	v.Microseconds++
	f.processes[v.PID] = v
	if err := f.p.shutdownRuntime(context.Background(), f.d, source.Runtime, reader, &source); err == nil {
		t.Fatal("reused PID became a stop target")
	}
}

func TestHarmonyRuntimeMaterialDeletionRequiresExactNewSourceAndReadback(t *testing.T) {
	for _, which := range []string{"ok", "present", "process", "changed-vm", "changed-disk", "foreign-resource"} {
		t.Run(which, func(t *testing.T) {
			f := newRecoveryHost(t)
			r, source := preparedRuntimeSource(t, f)
			f.state = "Shutdown"
			delete(f.processes, source.Runtime.PID)
			reader := f.reader()
			if err := f.p.bootRuntime(context.Background(), f.d, source.Runtime, reader, &source); err != nil {
				t.Fatal(err)
			}
			after := f.runtime()
			resource := contracts.ResourceClosure{Kind: "harmony_uitest_material", OwnerID: r.PreparationID, DeviceID: r.DeviceID}
			if which == "foreign-resource" {
				resource.OwnerID = "someone-else"
			}
			calls := [][]string{}
			reader.materialProcess = func(context.Context, contracts.PreparationRecord, contracts.Device) (uiTestProcess, error) {
				if which == "process" {
					return uiTestProcess{PID: 44}, nil
				}
				return uiTestProcess{}, nil
			}
			reader.shell = func(_ context.Context, _ contracts.Device, args []string) ([]byte, error) {
				calls = append(calls, append([]string{}, args...))
				if args[0] == "rm" {
					if !reflect.DeepEqual(args, []string{"rm", "-f", "/data/local/tmp/vilox-uitest-prepare_source.so"}) {
						t.Fatal(args)
					}
					if which == "changed-vm" {
						f.process.Microseconds++
						f.processes[f.process.PID] = f.process
					}
					if which == "changed-disk" {
						path := filepath.Join(f.instance.InstancePath, "userdata.img.qcow2")
						if err := os.Rename(path, path+".old"); err != nil {
							t.Fatal(err)
						}
						if err := os.WriteFile(path, []byte("replacement"), 0600); err != nil {
							t.Fatal(err)
						}
					}
					return nil, nil
				}
				if which == "present" {
					return []byte("present"), nil
				}
				return []byte("absent"), nil
			}
			proof, err := f.p.closeRuntimeSourceMaterial(context.Background(), r, resource, source, after, reader)
			if which == "ok" {
				if err != nil || proof == "" || len(calls) != 2 {
					t.Fatal(proof, err, calls)
				}
			} else if err == nil || proof != "" {
				t.Fatal("false deletion proof", proof, err)
			}
			if (which == "process" || which == "foreign-resource") && len(calls) != 0 {
				t.Fatal("unowned deletion", calls)
			}
		})
	}
}
