package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type cleanupTransportFixture struct {
	provider *Provider
	record   contracts.PreparationRecord
	resource contracts.ResourceClosure
	carrier  contracts.Device
	root     string
}

func newCleanupTransportFixture(t *testing.T) cleanupTransportFixture {
	t.Helper()
	r, resource, carrier := processPreparation()
	r.Kind = "native"
	r.Parameters["allowedApps"] = []string{"dev.vilox.demo"}
	r.Steps = append(r.Steps, contracts.PreparationStep{Kind: "bootstrap", State: "completed"})
	f := cleanupTransportFixture{record: r, resource: resource, carrier: carrier, root: t.TempDir()}
	for name, value := range map[string]string{
		"inventory": "List of devices attached\n192.0.2.22:5555 device transport_id:43\n",
		"serial":    testSerial,
		"boot":      testBoot,
		"user":      "0",
		"hash":      strings.Repeat("b", 64),
		"bootstrap": "Row: 0 deviceId=device_owned, preparationId=prepare_owned, allowedApps=[\"dev.vilox.demo\"], listenHost=127.0.0.1, port=37191, commandScript=/data/local/tmp/vilox-app-command-prepare_owned.sh\n",
	} {
		f.write(t, name, value)
	}
	body := `root=ROOT
printf '%s\n' "$*" >> "$root/commands"
if [ "$1" = forward ] && [ "$2" = --list ]; then
 if [ -f "$root/forward" ]; then cat "$root/forward"; fi; exit
fi
if [ "$1" = devices ]; then
 [ ! -f "$root/inventory-failed" ] || exit 9
 cat "$root/inventory"; exit
fi
[ "$1" = -t ] || exit 10
if [ "$2" = 42 ]; then
 [ -f "$root/original-available" ] || exit 11
elif [ "$2" != 43 ]; then exit 12
fi
if [ "$3" = forward ]; then
 case "$4" in
  --list) if [ -f "$root/forward" ]; then cat "$root/forward"; fi;;
  --remove) printf 'forward-remove:%s:%s\n' "$2" "$5" >> "$root/effects"; rm "$root/forward";;
  *) exit 13;;
 esac
 exit
fi
[ "$3" = shell ] || exit 14
case "$4" in
 *"'getprop' 'ro.kernel.qemu'"*) printf '0\n';;
 *"'getprop' 'ro.serialno'"*)
  if [ "$2" = 42 ] && [ -f "$root/original-wrong-hardware" ]; then printf 'OTHER_DEVICE\n'; else cat "$root/serial"; fi;;
 *"'/proc/sys/kernel/random/boot_id'"*) cat "$root/boot";;
 *"'get-current-user'"*) cat "$root/user";;
 *"'pm' 'path'"*) printf 'package:/data/app/~~frozen/dev.vilox.mobile-123/base.apk\n';;
 *"'sha256sum'"*) printf '%s  /data/app/~~frozen/dev.vilox.mobile-123/base.apk\n' "$(cat "$root/hash")";;
 *"'content' 'query'"*)
  [ ! -f "$root/stopped" ] || { printf 'UNSAFE provider restart\n' >> "$root/effects"; exit 15; }
  [ ! -f "$root/bootstrap-unreadable" ] || exit 16
  cat "$root/bootstrap"
  if [ -f "$root/change-boot-after-bootstrap" ]; then printf '654b2e40-d280-4cca-834e-bb9e10fef003' > "$root/boot"; fi
  if [ -f "$root/change-user-after-bootstrap" ]; then printf '1' > "$root/user"; fi;;
 *"'am' 'force-stop' '--user' '0' 'dev.vilox.mobile'"*)
  printf 'force-stop:%s\n' "$2" >> "$root/effects"; touch "$root/stopped";;
 *"'ps' '-A' '-o' 'PID,NAME'"*) printf 'PID NAME\n100 adbd\n';;
 *) exit 17;;
esac
`
	f.provider = New(androidFakeTool(t, strings.ReplaceAll(body, "ROOT", shellWord(f.root))), nil)
	return f
}

func (f cleanupTransportFixture) write(t *testing.T, name, value string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.root, name), []byte(value), 0600); err != nil {
		t.Fatal(err)
	}
}

func (f cleanupTransportFixture) read(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.root, name))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(raw)
}

func TestCleanupRepinsOnlyRetiredTransportWithoutChangingExecutionOwnership(t *testing.T) {
	for _, installation := range []string{"committed", "verified-existing"} {
		t.Run(installation, func(t *testing.T) {
			f := newCleanupTransportFixture(t)
			if installation == "verified-existing" {
				f.record.Steps[0].Kind = "verify_installation"
				delete(f.record.BindingProof, "installSessionId")
				delete(f.record.BindingProof, "installCommitReceipt")
				f.record.BindingProof["installedArtifactHash"] = providers.Parameter(f.record, "artifactHash")
			}
			before, _ := json.Marshal(f.record)
			proof, err := f.provider.ClosePreparationResource(context.Background(), f.record, f.resource)
			if err != nil || proof != "owned-android-mobile-process-closed:prepare_owned" {
				t.Fatal(proof, err, f.read(t, "commands"))
			}
			after, _ := json.Marshal(f.record)
			if string(before) != string(after) || f.resource.Status != "pending" {
				t.Fatal("cleanup rewrote the preparation or resource")
			}
			if effects := f.read(t, "effects"); effects != "force-stop:43\n" {
				t.Fatal("cleanup dispatched another effect", effects)
			}
			commands := f.read(t, "commands")
			if strings.Contains(commands, "-s ") || strings.Count(commands, "content://dev.vilox.mobile.bootstrap/configuration") != 1 {
				t.Fatal("cleanup lost pinned ownership or restarted the provider after stop", commands)
			}
			if current, err := f.provider.verifiedPreparationTransport(context.Background(), f.record); err != nil || current.id != "43" {
				t.Fatal("same hardware could not use current carrier", current, err)
			}
			if f.read(t, "effects") != "force-stop:43\n" {
				t.Fatal("strict execution dispatched an effect after cleanup")
			}
		})
	}
}

func TestCleanupUsesVerifiedHardwareWhenAnOldHandleStillAppearsInInventory(t *testing.T) {
	for _, mode := range []string{"original-ready", "original-unavailable", "original-wrong-hardware"} {
		t.Run(mode, func(t *testing.T) {
			f := newCleanupTransportFixture(t)
			f.write(t, "inventory", "List of devices attached\n192.0.2.22:5555 device transport_id:43\nother-carrier offline transport_id:42\n")
			if mode != "original-unavailable" {
				f.write(t, "original-available", "")
			}
			if mode == "original-wrong-hardware" {
				f.write(t, "original-wrong-hardware", "")
			}
			proof, err := f.provider.ClosePreparationResourceVia(context.Background(), f.record, f.resource, f.carrier)
			if mode == "original-ready" {
				if err != nil || proof == "" || f.read(t, "effects") != "force-stop:42\n" || strings.Contains(f.read(t, "commands"), "devices -l") {
					t.Fatal("valid original carrier was replaced", proof, err, f.read(t, "commands"))
				}
			} else if err != nil || proof == "" || f.read(t, "effects") != "force-stop:43\n" || strings.Contains(f.read(t, "commands"), "-t 42 shell 'am' 'force-stop'") {
				t.Fatal("verified hardware was blocked by a stale/offline handle", proof, err, f.read(t, "commands"))
			}
		})
	}
}

func TestCleanupResolvesANewAliasByHardwareInsteadOfItsHistoricalAddress(t *testing.T) {
	f := newCleanupTransportFixture(t)
	f.carrier.DebugTarget = "192.0.2.33:5555"
	f.write(t, "inventory", "List of devices attached\n192.0.2.33:5555 device transport_id:43\n")
	proof, err := f.provider.ClosePreparationResourceVia(context.Background(), f.record, f.resource, f.carrier)
	if err != nil || proof == "" || f.read(t, "effects") != "force-stop:43\n" {
		t.Fatal(proof, err, f.read(t, "commands"))
	}
}

func TestCleanupReplacementRejectsUnconfirmedInventoryAndInstallation(t *testing.T) {
	for _, mode := range []string{"hardware", "user", "APK", "unknown-install", "unknown-verification", "missing-signer", "missing-transport-binding", "inventory-failed", "truncated", "missing-header", "malformed-row", "missing-transport-id", "duplicate-transport-id", "noncanonical-id", "ambiguous-target", "offline-replacement", "wrong-owner"} {
		t.Run(mode, func(t *testing.T) {
			f := newCleanupTransportFixture(t)
			switch mode {
			case "hardware":
				f.write(t, "serial", "OTHER_DEVICE")
			case "boot":
				f.write(t, "boot", nextBoot)
			case "user":
				f.write(t, "user", "1")
			case "APK":
				f.write(t, "hash", strings.Repeat("d", 64))
			case "unknown-install":
				f.record.Steps[0].State = "unknown"
			case "unknown-verification":
				f.record.Steps[0] = contracts.PreparationStep{Kind: "verify_installation", State: "unknown"}
				f.record.BindingProof["installedArtifactHash"] = providers.Parameter(f.record, "artifactHash")
			case "missing-signer":
				delete(f.record.Parameters, "artifactSignerSha256")
			case "missing-transport-binding":
				delete(f.record.BindingProof, "androidTransportId")
			case "inventory-failed":
				f.write(t, "inventory-failed", "")
			case "truncated":
				f.write(t, "inventory", "List of devices attached\n192.0.2.22:5555 device transport_id:43")
			case "missing-header":
				f.write(t, "inventory", "192.0.2.22:5555 device transport_id:43\n")
			case "malformed-row":
				f.write(t, "inventory", "List of devices attached\n192.0.2.22:5555 device transport_id:43\ntruncated\n")
			case "missing-transport-id":
				f.write(t, "inventory", "List of devices attached\n192.0.2.22:5555 device transport_id:43\nold offline\n")
			case "duplicate-transport-id":
				f.write(t, "inventory", "List of devices attached\n192.0.2.22:5555 device transport_id:43\nother device transport_id:43\n")
			case "noncanonical-id":
				f.write(t, "inventory", "List of devices attached\n192.0.2.22:5555 device transport_id:043\n")
			case "ambiguous-target":
				f.write(t, "inventory", "List of devices attached\n192.0.2.22:5555 device transport_id:43\n192.0.2.22:5555 device transport_id:44\n")
			case "offline-replacement":
				f.write(t, "inventory", "List of devices attached\n192.0.2.22:5555 offline transport_id:43\n")
			case "other-target":
				f.write(t, "inventory", "List of devices attached\nother-carrier device transport_id:43\n")
			case "wrong-owner":
				f.resource.OwnerID = "another-owner"
			}
			before, _ := json.Marshal(f.record)
			proof, err := f.provider.ClosePreparationResourceVia(context.Background(), f.record, f.resource, f.carrier)
			if err == nil || proof != "" || f.read(t, "effects") != "" {
				t.Fatal("unconfirmed replacement dispatched a stop", proof, err, f.read(t, "commands"))
			}
			after, _ := json.Marshal(f.record)
			if string(before) != string(after) {
				t.Fatal("refusal changed the durable preparation")
			}
		})
	}
}

func TestCleanupReplacementCannotStopAnotherBootstrapOwner(t *testing.T) {
	for _, mode := range []string{"changed-bootstrap", "unreadable-bootstrap", "partial-bootstrap", "user-changed-during-read"} {
		t.Run(mode, func(t *testing.T) {
			f := newCleanupTransportFixture(t)
			switch mode {
			case "changed-bootstrap":
				f.write(t, "bootstrap", "Row: 0 preparationId=other\n")
			case "unreadable-bootstrap":
				f.write(t, "bootstrap-unreadable", "")
			case "partial-bootstrap":
				f.write(t, "bootstrap", "Row: 0 preparationId=prepare_owned\nRow: 1 preparationId=other\n")
			case "boot-changed-during-read":
				f.write(t, "change-boot-after-bootstrap", "")
			case "user-changed-during-read":
				f.write(t, "change-user-after-bootstrap", "")
			}
			proof, err := f.provider.ClosePreparationResourceVia(context.Background(), f.record, f.resource, f.carrier)
			if err == nil || proof != "" || f.read(t, "effects") != "" {
				t.Fatal("unproven bootstrap owner was stopped", proof, err, f.read(t, "commands"))
			}
		})
	}
}
