package ios

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"debug/macho"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const physicalUDID = "00008101-000949A43CC0001E"
const physicalCoreID = "396EC1A9-F6C4-56CA-91BC-72171EAD07EA"
const physicalBundle = "/private/var/containers/Bundle/Application/owned-installation/ViloxAutomation-Runner.app"
const physicalExecutable = physicalBundle + "/ViloxAutomation-Runner"

type physicalProcessFixture struct {
	p    *Provider
	r    contracts.PreparationRecord
	prep providers.Preparation
	root string
	docs map[string]map[string]any
}

func physicalProcessTestDevice() contracts.Device {
	return contracts.Device{DeviceID: "device", Platform: "ios", Kind: "physical", PlatformIdentityRef: "ios:" + physicalUDID, DebugTarget: physicalUDID, Architectures: []string{"arm64"}, Epoch: "1"}
}

func (f *physicalProcessFixture) write(t *testing.T, name string, document any) {
	t.Helper()
	raw, err := json.Marshal(document)
	if err == nil {
		err = os.WriteFile(filepath.Join(f.root, name+".json"), raw, 0600)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func physicalProcessTestFixture(t *testing.T) *physicalProcessFixture {
	t.Helper()
	p, r, prep, root := prepFixture(t)
	r.BaseDevice = physicalProcessTestDevice()
	p.Tool = filepath.Join(root, "physical-xcrun")
	f := &physicalProcessFixture{p: p, r: r, prep: prep, root: root, docs: map[string]map[string]any{}}
	f.docs["details"] = map[string]any{"info": map[string]any{"outcome": "success"}, "result": map[string]any{"identifier": physicalCoreID, "properties": map[string]any{"hardware": map[string]any{"udid": physicalUDID, "platform": "iOS", "reality": "physical"}, "connection": map[string]any{"state": "connected", "pairingState": "paired", "tunnelIPAddressString": "fd00::2"}}}}
	f.docs["apps"] = map[string]any{"info": map[string]any{"outcome": "success"}, "result": map[string]any{"deviceIdentifier": physicalCoreID, "apps": []physicalApp{{ID: runnerBundleID, URL: "file://" + physicalBundle}}}}
	f.docs["processes"] = map[string]any{"info": map[string]any{"outcome": "success"}, "result": map[string]any{"deviceIdentifier": physicalCoreID, "runningProcesses": []physicalProcess{{PID: 1, Executable: "file:///sbin/launchd"}, {PID: 77, Executable: "file://" + physicalExecutable}}}}
	for name, doc := range f.docs {
		f.write(t, name, doc)
	}
	script := `#!/bin/sh
cd -- "$(dirname -- "$0")" || exit 1
printf '%s\n' "$*" >> physical-commands
if [ "$1 $2 $3 $4" = 'devicectl device process terminate' ]; then
 [ "$#" = 11 ] && [ "$5 $6 $7" = '--device ` + physicalUDID + ` --pid' ] && [ "$9 ${10} ${11}" = '--json-output /dev/stdout --omit-deprecated-fields-in-json' ] || exit 4
 [ -f terminate-pid ] && [ "$8" = "$(cat terminate-pid)" ] || exit 5
 if [ -f processes-after-terminate.json ]; then cp processes-after-terminate.json processes.json; fi
 cat termination.json
 exit 0
fi
[ "$1 $2 $3" = 'devicectl device info' ] && [ "$5" = --device ] && [ "$6" = '` + physicalUDID + `' ] && [ "$7 $8 $9" = '--json-output /dev/stdout --omit-deprecated-fields-in-json' ] || exit 2
case "$4" in
 apps) [ "$#" = 10 ] && [ "${10}" = --include-all-apps ] || exit 3 ;;
 details|processes) [ "$#" = 9 ] || exit 3 ;;
 *) exit 3 ;;
esac
if [ -f "$4-seen" ] && [ -f "$4-next.json" ]; then cat "$4-next.json"; else cat "$4.json"; fi
touch "$4-seen"
`
	if err := os.WriteFile(p.Tool, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	products := filepath.Join(root, "products", "Debug-iphonesimulator")
	runner := filepath.Join(products, "ViloxAutomation-Runner.app")
	for bundle, id := range map[string]string{runner: runnerBundleID, filepath.Join(runner, "PlugIns", "ViloxAutomation.xctest"): "dev.vilox.automation"} {
		writeBundle(t, bundle, id, "iPhoneOS", 2, macho.CpuArm64)
		if strings.HasSuffix(bundle, ".app") {
			if err := os.WriteFile(filepath.Join(bundle, "embedded.mobileprovision"), []byte("metadata-only profile fixture"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Synthetic signing metadata exercises product admission, not Apple signing
	// or physical-device acceptance. No account or system certificate is used.
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	certificate := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{OrganizationalUnit: []string{"TESTTEAM"}}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning}}
	der, err := x509.CreateCertificate(rand.Reader, certificate, certificate, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "fixture.der"), der, 0600); err != nil {
		t.Fatal(err)
	}
	p.signTool = filepath.Join(root, "fixture-codesign")
	signScript := `#!/bin/sh
cd -- "$(dirname -- "$0")" || exit 1
case "$1" in
 --verify) [ "$#" = 4 ] && [ "$2 $3" = '--deep --strict' ] ;;
 -d) [ "$#" = 3 ] || exit 2; prefix=${2#--extract-certificates=}; [ "$prefix" != "$2" ] || exit 2; cp fixture.der "${prefix}0" ;;
 *) exit 3 ;;
esac
`
	if err = os.WriteFile(p.signTool, []byte(signScript), 0700); err != nil {
		t.Fatal(err)
	}
	// A plan must not claim an already-running XCTest source. The process
	// appears only after this fixture's own simulated launch.
	f.write(t, "processes", map[string]any{"info": map[string]any{"outcome": "success"}, "result": map[string]any{"deviceIdentifier": physicalCoreID, "runningProcesses": []physicalProcess{{PID: 1, Executable: "file:///sbin/launchd"}}}})
	f.r, err = p.PlanPreparation(context.Background(), r, prep)
	if err != nil {
		t.Fatal(err)
	}
	f.write(t, "processes", f.docs["processes"])

	return f
}

func (f *physicalProcessFixture) completed(t *testing.T) contracts.PreparationRecord {
	t.Helper()
	r := f.r
	var err error
	for index := range r.Steps {
		r, err = lifecycle.Begin(r, index, store.Now())
		if err != nil {
			t.Fatal(err)
		}
		binding := map[string]any{}
		candidate := contracts.Device{}
		if r.Steps[index].Kind == "native_connect" {
			binding["sessionId"] = "fixture-session"
			candidate = r.BaseDevice
			candidate.SessionID = "fixture-session"
		}
		r, err = lifecycle.Receipt(r, index, providers.FinishedResources(r, index, "fixture-step-receipt", true), candidate, binding, nil, store.Now())
		if err != nil {
			t.Fatal(err)
		}
	}
	r, err = lifecycle.Complete(r, store.Now())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (f *physicalProcessFixture) absent(t *testing.T) {
	t.Helper()
	// PID 77 can be reused outside the recorded bundle. Closure must never kill
	// it, or confuse an adjacent .app name with the owned container.
	f.docs["processes"]["result"].(map[string]any)["runningProcesses"] = []physicalProcess{{PID: 1, Executable: "file:///sbin/launchd"}, {PID: 77, Executable: "file:///another/app/Unrelated"}, {PID: 88, Executable: "file://" + physicalBundle + ".other/Unrelated"}}
	f.write(t, "processes", f.docs["processes"])
}

func physicalResource(t *testing.T, r contracts.PreparationRecord) contracts.ResourceClosure {
	t.Helper()
	for _, resource := range r.Resources {
		if resource.Kind == "ios_physical_process" {
			return resource
		}
	}
	t.Fatal("physical runner is not an owned resource")
	return contracts.ResourceClosure{}
}

func closeFixtureLauncher(r *contracts.PreparationRecord) {
	for index, resource := range r.Resources {
		if resource.Kind == "native_launcher" {
			r.Resources[index].Status = "closed"
			r.Resources[index].ProofRef = "owned-launcher-closed:" + r.PreparationID
		}
	}
}

func (f *physicalProcessFixture) allowTermination(t *testing.T, pid int64) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.root, "terminate-pid"), []byte(fmt.Sprint(pid)), 0600); err != nil {
		t.Fatal(err)
	}
	f.write(t, "termination", map[string]any{"info": map[string]any{"outcome": "success"}})
}

func assertPhysicalTermination(t *testing.T, f *physicalProcessFixture, pid int64, count int) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.root, "physical-commands"))
	if err != nil {
		t.Fatal(err)
	}
	expected := fmt.Sprintf("devicectl device process terminate --device %s --pid %d --json-output /dev/stdout --omit-deprecated-fields-in-json", physicalUDID, pid)
	got := 0
	for _, call := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if call == expected {
			got++
			continue
		}
		if !strings.HasPrefix(call, "devicectl device info ") || !strings.Contains(call, " --device "+physicalUDID+" ") {
			t.Fatal("foreign mutation", call)
		}
	}
	if got != count {
		t.Fatal("wrong current Runner termination count", got, count)
	}
}

func assertPhysicalInspectionOnly(t *testing.T, f *physicalProcessFixture) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.root, "physical-commands"))
	if err != nil {
		t.Fatal(err)
	}
	for _, call := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if !strings.HasPrefix(call, "devicectl device info ") || !strings.Contains(call, " --device "+physicalUDID+" ") || strings.Contains(call, "terminate") || strings.Contains(call, "launch ") {
			t.Fatal("physical inspection dispatched a mutation or foreign device", call)
		}
	}
}

func TestPhysicalRunnerClosureRequiresActualExitAndPreservesInterruptedTrace(t *testing.T) {
	f := physicalProcessTestFixture(t)
	kinds := []string{}
	for _, resource := range f.r.Resources {
		kinds = append(kinds, resource.Kind)
	}
	if strings.Join(kinds, ",") != "private_material,ios_physical_process,native_launcher,native_transport" {
		t.Fatal("reverse closure cannot independently check device after launcher", kinds)
	}
	if err := lifecycle.Validate(f.r); err != nil {
		t.Fatal(err)
	}
	if providers.Parameter(f.r, "runnerExecutableName") != "ViloxAutomation-Runner" || providers.Parameter(f.r, "destination") != "platform=iOS,id="+physicalUDID {
		t.Fatal(f.r.Parameters)
	}
	if providers.Parameter(f.r, "runnerBundleId") != runnerBundleID {
		t.Fatal("runner role was not planned before launch", f.r.Parameters)
	}
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	r := f.completed(t)
	ctx := context.Background()
	if err = db.Put(ctx, "preparation", r.PreparationID, r.WorkspaceID, r); err != nil {
		t.Fatal(err)
	}
	var loaded contracts.PreparationRecord
	if _, err = db.Get(ctx, "preparation", r.PreparationID, &loaded); err != nil || !reflect.DeepEqual(loaded.BindingProof, r.BindingProof) {
		t.Fatal("native receipt binding did not survive durable reload", loaded.BindingProof, err)
	}
	d := r.CandidateDevice
	d.PreparationID = r.PreparationID
	if err = db.Put(ctx, "device", d.DeviceID, "", d); err != nil {
		t.Fatal(err)
	}
	unknown := contracts.NativeInput{InputID: "historic-unknown", OwnerID: "old-owner", DeviceID: r.DeviceID, Epoch: "1", SessionID: "interrupted-session", PayloadHash: strings.Repeat("a", 64), Operation: "tap", Settlement: "interrupted", StudioState: "dispatching", CreatedAt: store.Now()}
	if err = db.Put(ctx, "input", "historic-unknown", r.WorkspaceID, unknown); err != nil {
		t.Fatal(err)
	}
	material := providers.PreparationDir(f.p.Registry, r)
	if err = os.MkdirAll(material, 0700); err != nil {
		t.Fatal(err)
	}
	if err := db.Put(context.Background(), "workspace", r.WorkspaceID, r.WorkspaceID, contracts.Workspace{WorkspaceID: r.WorkspaceID, Evidence: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	a := authority.New(db, ev, []providers.Provider{f.p})
	f.allowTermination(t, 77)
	closed, err := a.ClosePreparationResources(ctx, r.WorkspaceID, r.PreparationID)
	if err == nil || err.Error() != "IOS_PHYSICAL_RUNNER_PROCESS_STILL_PRESENT" || closed.State != "needs_attention" {
		t.Fatal("host closure falsely retired the phone Runner", closed, err)
	}
	owned := physicalResource(t, closed)
	if owned.Status != "unresolved" || owned.ProofRef != "" {
		t.Fatal(owned)
	}
	if _, err = os.Stat(material); err != nil {
		t.Fatal("private material removed before device resource closure", err)
	}
	launcher := false
	for _, resource := range closed.Resources {
		if resource.Kind == "native_launcher" && resource.Status == "closed" {
			launcher = true
		}
	}
	if !launcher {
		t.Fatal("device inventory ran before host launcher closure", closed.Resources)
	}
	f.absent(t)
	closed, err = a.ClosePreparationResources(ctx, r.WorkspaceID, r.PreparationID)
	if err != nil || closed.State != "resources_closed" {
		t.Fatal("independent full inventory could not prove closure", closed, err)
	}
	if !strings.HasPrefix(physicalResource(t, closed).ProofRef, "physical-runner-bundle-process-absent:") {
		t.Fatal(closed.Resources)
	}
	var preserved contracts.NativeInput
	if _, err = db.Get(ctx, "input", "historic-unknown", &preserved); err != nil || !reflect.DeepEqual(preserved, unknown) {
		t.Fatal("resource closure changed historical input outcome", preserved, err)
	}
	assertPhysicalTermination(t, f, 77, 1)
}

func TestPhysicalRunnerClosureRejectsMissingIdentityAndForeignOwner(t *testing.T) {
	f := physicalProcessTestFixture(t)
	f.absent(t)
	for _, which := range []string{"resource-owner", "resource-device", "resource-scope", "resource-id", "base-device", "launcher", "launch", "bundle-id", "executable", "target"} {
		t.Run(which, func(t *testing.T) {
			r := f.completed(t)
			closeFixtureLauncher(&r)
			resource := physicalResource(t, r)
			switch which {
			case "resource-owner":
				resource.OwnerID = "other"
			case "resource-device":
				resource.DeviceID = "other"
			case "resource-scope":
				resource.OwnerScope = "run"
			case "resource-id":
				resource.ResourceID = "other:ios_physical_process"
			case "base-device":
				r.BaseDevice.DeviceID = "other"
			case "launcher":
				for index := range r.Resources {
					r.Resources[index].ProofRef = ""
				}
			case "launch":
				for index := range r.Steps {
					if r.Steps[index].Kind == "launch" {
						r.Steps[index].State = "planned"
					}
				}
			case "bundle-id":
				r.Parameters["runnerBundleId"] = "dev.vilox.demo"
			case "executable":
				r.Parameters["runnerExecutableName"] = "../other"

			case "target":
				r.BaseDevice.DebugTarget = "another-device"
			}
			proof, err := f.p.ClosePreparationResource(context.Background(), r, resource)
			if err == nil || proof != "" {
				t.Fatal("incomplete or foreign identity produced closure", proof, err)
			}
		})
	}
	assertPhysicalInspectionOnly(t, f)
}

func TestPhysicalRunnerClosureRequiresCompleteSameDeviceInventory(t *testing.T) {
	for _, which := range []string{"wrong-details-udid", "disconnected", "details-failed", "apps-device", "process-device", "missing-process-array", "empty-process-array", "malformed-process", "duplicate-pid", "process-url", "ambiguous-bundle", "bundle-reinstalled", "other-process-in-bundle", "apps-changed-during-read", "device-changed-during-read", "truncated-json"} {
		t.Run(which, func(t *testing.T) {
			f := physicalProcessTestFixture(t)
			f.absent(t)
			r := f.completed(t)
			closeFixtureLauncher(&r)
			properties := f.docs["details"]["result"].(map[string]any)["properties"].(map[string]any)
			processResult := f.docs["processes"]["result"].(map[string]any)
			appResult := f.docs["apps"]["result"].(map[string]any)
			switch which {
			case "wrong-details-udid":
				properties["hardware"].(map[string]any)["udid"] = "different-device"
			case "disconnected":
				properties["connection"].(map[string]any)["state"] = "disconnected"
			case "details-failed":
				f.docs["details"]["info"].(map[string]any)["outcome"] = "failed"
			case "apps-device":
				appResult["deviceIdentifier"] = physicalUDID
			case "process-device":
				processResult["deviceIdentifier"] = "another-core-device"
			case "missing-process-array":
				delete(processResult, "runningProcesses")
			case "empty-process-array":
				processResult["runningProcesses"] = []physicalProcess{}
			case "malformed-process":
				processResult["runningProcesses"] = []any{map[string]any{"processIdentifier": 1}}
			case "duplicate-pid":
				processResult["runningProcesses"] = []physicalProcess{{PID: 1, Executable: "file:///sbin/launchd"}, {PID: 1, Executable: "file:///unrelated"}}
			case "process-url":
				processResult["runningProcesses"] = []physicalProcess{{PID: 1, Executable: "https://another-host/Runner"}}
			case "ambiguous-bundle":
				appResult["apps"] = []physicalApp{{ID: runnerBundleID, URL: "file://" + physicalBundle}, {ID: runnerBundleID, URL: "file:///other/Runner.app"}}
			case "bundle-reinstalled":
				appResult["apps"] = []physicalApp{{ID: runnerBundleID, URL: "file:///other/Runner.app"}}
			case "other-process-in-bundle":
				processResult["runningProcesses"] = []physicalProcess{{PID: 1, Executable: "file:///sbin/launchd"}, {PID: 99, Executable: "file://" + physicalBundle + "/PlugIns/helper"}}
			case "apps-changed-during-read":
				changed := map[string]any{"info": map[string]any{"outcome": "success"}, "result": map[string]any{"deviceIdentifier": physicalCoreID, "apps": []physicalApp{{ID: runnerBundleID, URL: "file:///changed/Runner.app"}}}}
				f.write(t, "apps-next", changed)
			case "device-changed-during-read":
				var changed map[string]any
				raw, _ := json.Marshal(f.docs["details"])
				json.Unmarshal(raw, &changed)
				changed["result"].(map[string]any)["identifier"] = "496EC1A9-F6C4-56CA-91BC-72171EAD07EA"
				f.write(t, "details-next", changed)
			}
			for name, doc := range f.docs {
				f.write(t, name, doc)
				if err := os.Remove(filepath.Join(f.root, name+"-seen")); err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
			}
			if which == "truncated-json" {
				if err := os.WriteFile(filepath.Join(f.root, "processes.json"), []byte(`{"info":{"outcome":"success"},"result":{"runningProcesses":[`), 0600); err != nil {
					t.Fatal(err)
				}
			}
			proof, err := f.p.ClosePreparationResource(context.Background(), r, physicalResource(t, r))
			if err == nil || proof != "" {
				t.Fatal("unconfirmed physical inventory retired Runner", proof, err)
			}
			assertPhysicalInspectionOnly(t, f)
		})
	}
}

func TestPhysicalRunnerPlanningRefusesExistingOrAmbiguousSource(t *testing.T) {
	for _, which := range []string{"existing-main", "wrong-executable", "ambiguous-main"} {
		t.Run(which, func(t *testing.T) {
			f := physicalProcessTestFixture(t)
			switch which {
			case "wrong-executable":
				f.docs["processes"]["result"].(map[string]any)["runningProcesses"] = []physicalProcess{{PID: 1, Executable: "file:///sbin/launchd"}, {PID: 77, Executable: "file://" + physicalBundle + "/Another"}}
				f.write(t, "processes", f.docs["processes"])
			case "ambiguous-main":
				f.docs["processes"]["result"].(map[string]any)["runningProcesses"] = []physicalProcess{{PID: 77, Executable: "file://" + physicalExecutable}, {PID: 88, Executable: "file://" + physicalExecutable}}
				f.write(t, "processes", f.docs["processes"])
			}
			err := f.p.requirePhysicalRunnerAbsent(context.Background(), f.r)
			if err == nil {
				t.Fatal("existing source was claimed by a new launch", err)
			}
			assertPhysicalInspectionOnly(t, f)
		})
	}
}

func TestPhysicalRunnerUninstalledAppStillRequiresSavedProcessAbsence(t *testing.T) {
	f := physicalProcessTestFixture(t)
	r := f.completed(t)
	closeFixtureLauncher(&r)
	f.docs["apps"]["result"].(map[string]any)["apps"] = []physicalApp{}
	f.write(t, "apps", f.docs["apps"])
	resource := physicalResource(t, r)
	if proof, err := f.p.ClosePreparationResource(context.Background(), r, resource); err == nil || proof != "" {
		t.Fatal("uninstall inventory concealed still-running old executable", proof, err)
	}
	f.absent(t)
	proof, err := f.p.ClosePreparationResource(context.Background(), r, resource)
	if err != nil || proof != fmt.Sprintf("physical-runner-bundle-process-absent:%s:%s:%s", r.PreparationID, physicalUDID, physicalCoreID) {
		t.Fatal(proof, err)
	}
	assertPhysicalInspectionOnly(t, f)
}

func TestPhysicalRunnerClosureUsesCurrentSameBundlePIDAndConfirmsExit(t *testing.T) {
	for _, scenario := range []string{"same-pid", "changed-pid", "bad-receipt", "no-exit", "absent", "foreign-main"} {
		t.Run(scenario, func(t *testing.T) {
			f := physicalProcessTestFixture(t)
			r := f.completed(t)
			closeFixtureLauncher(&r)
			pid := int64(77)
			if scenario == "changed-pid" {
				pid = 99
			}
			f.docs["processes"]["result"].(map[string]any)["runningProcesses"] = []physicalProcess{
				{PID: 1, Executable: "file:///sbin/launchd"},
				{PID: 55, Executable: "file:///unrelated/app/Unrelated"},
				{PID: pid, Executable: "file://" + physicalExecutable},
			}
			if scenario == "foreign-main" {
				f.docs["processes"]["result"].(map[string]any)["runningProcesses"] = []physicalProcess{{PID: 1, Executable: "file:///sbin/launchd"}, {PID: 99, Executable: "file://" + physicalBundle + "/Foreign"}}
			}
			f.write(t, "processes", f.docs["processes"])
			if scenario == "absent" {
				f.absent(t)
			}
			f.allowTermination(t, pid)
			if scenario == "bad-receipt" {
				f.write(t, "termination", map[string]any{"info": map[string]any{"outcome": "failed"}})
			}
			if scenario != "no-exit" {
				f.write(t, "processes-after-terminate", map[string]any{"info": map[string]any{"outcome": "success"}, "result": map[string]any{"deviceIdentifier": physicalCoreID, "runningProcesses": []physicalProcess{{PID: 1, Executable: "file:///sbin/launchd"}, {PID: 55, Executable: "file:///unrelated/app/Unrelated"}}}})
			}
			proof, err := f.p.ClosePreparationResource(context.Background(), r, physicalResource(t, r))
			if scenario == "bad-receipt" || scenario == "no-exit" || scenario == "foreign-main" {
				if err == nil || proof != "" {
					t.Fatal("unconfirmed closure accepted", proof, err)
				}
			} else if err != nil || proof == "" {
				t.Fatal("verified Runner closure rejected", proof, err)
			}
			if scenario == "absent" || scenario == "foreign-main" {
				assertPhysicalInspectionOnly(t, f)
			} else {
				assertPhysicalTermination(t, f, pid, 1)
			}
		})
	}
}
