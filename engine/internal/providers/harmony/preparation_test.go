package harmony

import (
	"archive/zip"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/providers"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testUDID = "F29CEBEA4554A90D36126426FBDB00569FE3C4C9A21C93A4337670571F97BF0D"

func fakeTool(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "hdc")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDiscoveryAnchorsBothCarriersToOneHardwareIdentity(t *testing.T) {
	tool := fakeTool(t, "if [ \"$1\" = list ]; then printf 'usb-key\\n192.0.2.1:5555\\n'; else printf 'udid of current device is :\\n"+testUDID+"\\n'; fi\n")
	p := New(tool, nil)
	devices, err := p.Discover(context.Background())
	if err != nil || len(devices) != 2 {
		t.Fatalf("discovery: %v %#v", err, devices)
	}
	for _, d := range devices {
		if d.PlatformIdentityRef != "harmony:"+testUDID {
			t.Fatalf("carrier became hardware: %#v", d)
		}
	}
	if devices[0].DebugTarget != "usb-key" || devices[1].DebugTarget != "192.0.2.1:5555" {
		t.Fatalf("explicit carriers lost: %#v", devices)
	}
}

func TestDiscoveryRefusesUnconfirmedHardware(t *testing.T) {
	tool := fakeTool(t, "if [ \"$1\" = list ]; then printf 'usb-key\\n'; else printf 'permission denied\\n'; fi\n")
	if devices, err := New(tool, nil).Discover(context.Background()); err == nil || len(devices) != 0 {
		t.Fatalf("invented hardware identity: %v %#v", err, devices)
	}
}

func TestPublicKeyProbeRequiresOneCorrelatedValidSPKI(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(der)
	line := `VILOX_PUBLIC prepare_test {"installationKey":"` + encoded + `"}`
	if got, err := publicProbeKey("TestFinished-ResultMsg: "+line+"\n", "prepare_test"); err != nil || got != encoded {
		t.Fatalf("valid native result: %v %q", err, got)
	}
	for name, output := range map[string]string{
		"wrong owner": strings.ReplaceAll(line, "prepare_test", "prepare_other"),
		"duplicate":   line + "\n" + line,
		"failure":     line + "\nVILOX_FAILED stage=key_generate code=401",
		"invalid key": `VILOX_PUBLIC prepare_test {"installationKey":"aGVsbG8="}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := publicProbeKey(output, "prepare_test"); err == nil {
				t.Fatal("accepted untrusted public key probe result")
			}
		})
	}
}

func ownedPreparation() contracts.PreparationRecord {
	return contracts.PreparationRecord{
		PreparationID: "prepare_test", DeviceID: "device_test",
		BaseDevice:   contracts.Device{Platform: "harmony", PlatformIdentityRef: "harmony:" + testUDID, DebugTarget: "usb-key"},
		BindingProof: map[string]any{"harmonyUDID": testUDID, "harmonyRunnerBundle": "dev.vilox.mobile"},
		Steps:        []contracts.PreparationStep{{Kind: "install", State: "completed"}, {Kind: "install_test", State: "completed"}},
	}
}

func TestProbeClosureRequiresDeviceInstallAndPlatformProof(t *testing.T) {
	tool := fakeTool(t, "case \"$4\" in *\"'bm' 'get' '--udid'\"*) printf '"+testUDID+"\\n';; *\"'aa' 'force-stop' 'dev.vilox.mobile'\"*) printf 'force stop process successfully.\\n';; *\"'ps'\"*) printf ' PID NAME\\n 123 hdcd\\n';; *) exit 9;; esac\n")
	p := New(tool, &providers.AgentRegistry{})
	r := ownedPreparation()
	if proof, err := p.closeOwnedNativeProcess(context.Background(), r); err != nil || proof != "owned-harmony-test-process-closed:prepare_test" {
		t.Fatalf("closure: %q %v", proof, err)
	}
	r.Steps[0].State = "unknown"
	if _, err := p.closeOwnedNativeProcess(context.Background(), r); err == nil {
		t.Fatal("unknown installation granted ownership")
	}
	r = ownedPreparation()
	r.BindingProof["harmonyUDID"] = strings.Repeat("A", 64)
	if _, err := p.closeOwnedNativeProcess(context.Background(), r); err == nil {
		t.Fatal("changed carrier granted force-stop ownership")
	}
}

func TestProbeClosureRetainsPresentDeviceProcess(t *testing.T) {
	tool := fakeTool(t, "case \"$4\" in *\"'bm'\"*) printf '"+testUDID+"\\n';; *\"'aa'\"*) printf 'force stop process successfully.\\n';; *\"'ps'\"*) printf ' PID NAME\\n 123 dev.vilox.mobile\\n';; *) exit 9;; esac\n")
	if _, err := New(tool, nil).closeOwnedNativeProcess(context.Background(), ownedPreparation()); err == nil {
		t.Fatal("platform ACK replaced actual process closure")
	}
}

func TestInstallReceiptRequiresExplicitToolMessage(t *testing.T) {
	for _, output := range []string{
		"[Info]App install path:/tmp/a.hap msg:install bundle successfully.\n",
		"[Info]App install path:/tmp/a.hap, queuesize:0, msg:install bundle successfully.]\n",
		// daemon_app.cpp AsyncInstallFinish maps the bm newline to an ASCII space.
		"[Info]App install path:/tmp/a.hap msg:" + strings.ReplaceAll("install bundle successfully.\n", "\n", " ") + "\r\nAppMod finish\r\n",
		"[Info]App install path:/tmp/a.hap msg:install bundle successfully. \t\n",
		"[Info]App install path:/tmp/a.hap msg:install bundle successfully. \t] \t\r\n",
	} {
		if !installComplete([]byte(output)) {
			t.Fatalf("rejected official HDC receipt %q", output)
		}
	}
	for _, output := range []string{
		"success",
		"AppMod finish\n",
		"error: unsuccessful",
		"App install path:/tmp/success.hap msg:failed",
		"msg:install bundle successfully.but then failed",
		"msg:install bundle successfully. \t[Fail]later failure\n",
		"msg:install bundle successfully. ]]\n",
		"msg:install bundle successfully.\v\n",
		"msg:install bundle successfully.\f\n",
		"msg:install bundle successfully.\u00a0\n",
	} {
		if installComplete([]byte(output)) {
			t.Fatalf("accepted unconfirmed receipt %q", output)
		}
	}
}

func TestResetValidatesReplacementBeforeUninstall(t *testing.T) {
	path := filepath.Join(t.TempDir(), "different.hap")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	entry, err := z.Create("module.json")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = entry.Write([]byte(`{"app":{"bundleName":"dev.vilox.other"},"module":{"name":"entry","type":"entry"}}`))
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	// No tool exists: if preflight dispatches any command this error differs.
	p := New(filepath.Join(t.TempDir(), "not-present"), nil)
	_, err = p.Reset(context.Background(), ownedPreparation().BaseDevice, providers.ResetRequest{Mode: "reinstall", App: "dev.vilox.fixture", Artifact: path})
	if err == nil || err.Error() != "FROZEN_HAP_BUNDLE_ID_MISMATCH" {
		t.Fatalf("replacement was not checked before destructive reset: %v", err)
	}
}

func TestProbeDiagnosticsExcludeUncorrelatedAndPrivateOutput(t *testing.T) {
	output := "VILOX_STAGE prepare_other installation\nVILOX_STAGE prepare_test key_generate\nsecret=x\nVILOX_STAGE prepare_test bootstrap password=value\nVILOX_FAILED stage=key_generate code=401\n"
	got := probeDiagnostics(output, "prepare_test")
	if strings.Join(got, ",") != "key_generate,failed:key_generate:401" {
		t.Fatalf("unsafe diagnostic retained: %#v", got)
	}
}

func TestPreparationDeclaresEveryRemoteProducerBeforeDispatch(t *testing.T) {
	artifact := func(module, kind string) string {
		path := filepath.Join(t.TempDir(), "artifact.hap")
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		z := zip.NewWriter(f)
		entry, err := z.Create("module.json")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = entry.Write([]byte(`{"app":{"bundleName":"dev.vilox.mobile"},"module":{"name":"` + module + `","type":"` + kind + `"}}`))
		if err = z.Close(); err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
		return path
	}
	tool := fakeTool(t, "case \"$4\" in \"'bm' 'get' '--udid'\") printf '"+testUDID+"\\n';; *) exit 9;; esac\n")
	registry := &providers.AgentRegistry{InstanceID: "host_test", Workspace: func(context.Context, string) (contracts.Workspace, error) {
		return contracts.Workspace{Apps: map[string]string{"harmony": "dev.vilox.fixture"}}, nil
	}}
	r := ownedPreparation()
	r.BaseDevice.DeviceID = r.DeviceID
	r.Kind = "native"
	r.State = "preparing"
	r.StudioInstance = "host_test"
	r.Parameters = map[string]any{}
	r.Steps = []contracts.PreparationStep{}
	plan, err := New(tool, registry).PlanPreparation(context.Background(), r, providers.Preparation{WorkspaceID: "workspace_test", Artifact: artifact("entry", "entry"), TestArtifact: artifact("entry_test", "feature")})
	if err != nil {
		t.Fatal(err)
	}
	if err = lifecycle.Validate(plan); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"harmony_main_installation", "harmony_test_installation", "harmony_key_probe", "harmony_native_process"} {
		count := 0
		for _, resource := range plan.Resources {
			if resource.Kind == kind {
				count++
				if !resource.Critical || resource.Status != "pending" || resource.OwnerID != plan.PreparationID {
					t.Fatalf("unowned producer %#v", resource)
				}
			}
		}
		if count != 1 {
			t.Fatalf("producer %s not declared exactly once: %d", kind, count)
		}
	}
}

func TestUnknownInstallationCannotCloseFromHostProcessAbsence(t *testing.T) {
	r := ownedPreparation()
	resource := contracts.ResourceClosure{OwnerID: r.PreparationID, DeviceID: r.DeviceID, Kind: "harmony_main_installation"}
	if _, err := New("not-present", nil).ClosePreparationResource(context.Background(), r, resource); err == nil || err.Error() != "HARMONY_INSTALL_EFFECT_COMPLETION_REQUIRED" {
		t.Fatalf("unknown package manager effect was erased: %v", err)
	}
}
