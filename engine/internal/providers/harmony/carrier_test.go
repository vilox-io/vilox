package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const carrierBoot = "694229a4-f7cb-4da6-a088-ec698982d232"
const laterBoot = "654b2e40-d280-4cca-834e-bb9e10fef003"

func carrierPreparation() (contracts.PreparationRecord, contracts.ResourceClosure, contracts.Device) {
	r := ownedPreparation()
	r.BaseDevice.DeviceID = r.DeviceID
	r.CandidateDevice = r.BaseDevice
	r.CandidateDevice.ProviderInstance = "provider_owned"
	r.CandidateDevice.JournalInstanceID = "journal_owned"
	r.CandidateDevice.ControllerBinding = "controller_owned"
	r.CandidateDevice.BootIdentity = carrierBoot
	r.CandidateDevice.PreparationID = r.PreparationID
	carrier := r.CandidateDevice
	carrier.DebugTarget = "192.0.2.22:5555"
	carrier.PreparationID = "prepare_wireless"
	carrier.ConnectionGeneration = "2"
	resource := contracts.ResourceClosure{ResourceID: r.PreparationID + ":harmony_native_process", OwnerID: r.PreparationID, DeviceID: r.DeviceID, Kind: "harmony_native_process", Critical: true, Status: "pending"}
	return r, resource, carrier
}

func carrierTool(t *testing.T, udid, boot, processes string, changeAfterStop bool) (string, string) {
	t.Helper()
	root := t.TempDir()
	log, stopped := filepath.Join(root, "commands"), filepath.Join(root, "stopped")
	change := ""
	if changeAfterStop {
		change = "if [ -f " + word(stopped) + " ]; then printf '" + laterBoot + "\\n'; exit; fi\n"
	}
	body := "set -eu\nprintf '%s\\n' \"$*\" >> " + word(log) + "\n" +
		"[ \"$2\" = '192.0.2.22:5555' ] || exit 12\n" +
		"case \"$4\" in\n" +
		" *\"'bm' 'get' '--udid'\"*) printf '" + udid + "\\n';;\n" +
		" *\"'cat' '/proc/sys/kernel/random/boot_id'\"*) " + change + "printf '" + boot + "\\n';;\n" +
		" *\"'aa' 'force-stop' 'dev.vilox.mobile'\"*) touch " + word(stopped) + "; printf 'force stop process successfully.\\n';;\n" +
		" *\"'ps' '-A' '-o' 'PID,NAME'\"*) printf 'PID NAME\\n" + processes + "';;\n" +
		" *) exit 13;;\nesac\n"
	return fakeTool(t, body), log
}

func TestHarmonyProcessClosureUsesExplicitPinnedCarrier(t *testing.T) {
	r, resource, carrier := carrierPreparation()
	tool, log := carrierTool(t, testUDID, carrierBoot, "100 hdcd\\n", false)
	before, _ := json.Marshal(r)
	proof, err := New(tool, nil).ClosePreparationResourceVia(context.Background(), r, resource, carrier)
	if err != nil || proof != "owned-harmony-test-process-closed:prepare_test" {
		t.Fatal(proof, err)
	}
	after, _ := json.Marshal(r)
	if string(before) != string(after) || r.BaseDevice.DebugTarget != "usb-key" || resource.Status != "pending" {
		t.Fatal("carrier rewrote original resource/forward ownership")
	}
	raw, _ := os.ReadFile(log)
	if strings.Contains(string(raw), "usb-key") || strings.Count(string(raw), "'force-stop'") != 1 {
		t.Fatal("wrong or repeated carrier stop", string(raw))
	}
}

func TestHarmonyCarrierRefusesUnprovenHardwareOrBootBeforeStop(t *testing.T) {
	for _, which := range []string{"wrong hardware", "wrong boot", "unreadable boot", "missing boot", "other provider", "unknown install", "missing mobile binding"} {
		t.Run(which, func(t *testing.T) {
			r, resource, carrier := carrierPreparation()
			udid, boot := testUDID, carrierBoot
			switch which {
			case "wrong hardware":
				udid = strings.Repeat("A", 64)
			case "wrong boot":
				boot = laterBoot
			case "unreadable boot":
				boot = "cat: /proc/sys/kernel/random/boot_id: Permission denied"
			case "missing boot":
				r.CandidateDevice.BootIdentity, carrier.BootIdentity = "", ""
			case "other provider":
				carrier.ProviderInstance = "new-owner"
			case "unknown install":
				r.Steps[0].State = "unknown"
			case "missing mobile binding":
				delete(r.BindingProof, "harmonyRunnerBundle")
			}
			tool, log := carrierTool(t, udid, boot, "100 hdcd\\n", false)
			if proof, err := New(tool, nil).ClosePreparationResourceVia(context.Background(), r, resource, carrier); err == nil || proof != "" {
				t.Fatal("unproven carrier closed native process", proof, err)
			}
			raw, _ := os.ReadFile(log)
			if strings.Contains(string(raw), "'force-stop'") {
				t.Fatal("unproven carrier emitted remote stop")
			}
		})
	}
}

func TestHarmonyRequiresExplicitCarrierRatherThanInferringFromHardware(t *testing.T) {
	r := ownedPreparation()
	r.BaseDevice.DebugTarget = ""
	if _, err := New("not-invoked", nil).closeOwnedNativeProcess(context.Background(), r); err == nil {
		t.Fatal("missing carrier was inferred from canonical hardware")
	}
}

func TestHarmonyCarrierClosureRetainsLateBootChangeOrProcessPresence(t *testing.T) {
	for _, which := range []string{"boot changed", "still present"} {
		t.Run(which, func(t *testing.T) {
			r, resource, carrier := carrierPreparation()
			processes := "100 hdcd\\n"
			if which == "still present" {
				processes += "200 dev.vilox.mobile\\n"
			}
			tool, log := carrierTool(t, testUDID, carrierBoot, processes, which == "boot changed")
			if proof, err := New(tool, nil).ClosePreparationResourceVia(context.Background(), r, resource, carrier); err == nil || proof != "" {
				t.Fatal("ACK became unproved closure", proof, err)
			}
			raw, _ := os.ReadFile(log)
			if strings.Count(string(raw), "'force-stop'") != 1 {
				t.Fatal("native stop was replayed")
			}
		})
	}
}

func TestHarmonyCarrierCannotRetireLocalLauncher(t *testing.T) {
	r, resource, carrier := carrierPreparation()
	resource.Kind = "native_launcher"
	if _, err := New("not-invoked", nil).ClosePreparationResourceVia(context.Background(), r, resource, carrier); err == nil || err.Error() != "PREPARATION_RESOURCE_CARRIER_UNSUPPORTED" {
		t.Fatal("remote proof retired local producer", err)
	}
}
