package harmony

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func forwardPreparation(t *testing.T) (contracts.Device, contracts.PreparationRecord) {
	t.Helper()
	port, err := providers.FreePort()
	if err != nil {
		t.Fatal(err)
	}
	r := ownedPreparation()
	d := r.BaseDevice
	d.DeviceID, d.PreparationID = r.DeviceID, r.PreparationID
	d.ProviderInstance, d.JournalInstanceID, d.ControllerBinding = "provider", "journal", "controller"
	r.State, r.CandidateDevice = "completed", d
	r.BindingProof["platformIdentityRef"], r.BindingProof["debugTarget"] = d.PlatformIdentityRef, d.DebugTarget
	r.BindingProof["controllerBinding"], r.BindingProof["sourceHash"] = d.ControllerBinding, contracts.NativeSourceHashes["harmony"]
	r.BindingProof["forwardPort"], r.BindingProof["forwardTarget"], r.BindingProof["endpoint"] = port, "tcp:37191", "http://127.0.0.1:"+strconv.Itoa(port)
	id := r.PreparationID + ":native_forward"
	r.Resources = []contracts.ResourceClosure{{ResourceID: id, Kind: "native_forward", OwnerID: r.PreparationID, DeviceID: d.DeviceID, Status: "pending"}}
	r.Steps = append(r.Steps, contracts.PreparationStep{Kind: "forward", State: "completed", ResourceIDs: []string{id}})
	return d, r
}

func TestNativeForwardRestoreNeverRebindsConflictingOrUnconfirmedMappings(t *testing.T) {
	for _, mode := range []string{"missing", "existing", "neighbor", "duplicate", "changed remote", "reverse", "foreign target", "empty unconfirmed", "truncated", "port occupied", "ack only", "closed owner", "step unknown", "hardware changed"} {
		t.Run(mode, func(t *testing.T) {
			d, r := forwardPreparation(t)
			port := providers.BindingInt(r, "forwardPort")
			local := "tcp:" + strconv.Itoa(port)
			tuple := d.DebugTarget + " " + local + " tcp:37191 [Forward]\n"
			initial := "[Empty]\n"
			wantsSuccess := mode == "missing" || mode == "existing" || mode == "neighbor"
			switch mode {
			case "existing":
				initial = tuple
			case "neighbor":
				initial = "another-phone tcp:12345 tcp:9222 [Forward]\n"
			case "duplicate":
				initial = tuple + tuple
			case "changed remote":
				initial = strings.ReplaceAll(tuple, "37191", "37192")
			case "reverse":
				initial = strings.ReplaceAll(tuple, "[Forward]", "[Reverse]")
			case "foreign target":
				initial = strings.ReplaceAll(tuple, d.DebugTarget, "another-phone")
			case "empty unconfirmed":
				initial = ""
			case "truncated":
				initial = strings.TrimSuffix(tuple, "\n")
			case "closed owner":
				r.Resources[0].Status = "closed"
			case "step unknown":
				r.Steps[len(r.Steps)-1].State = "unknown"
			}
			dir := t.TempDir()
			state := filepath.Join(dir, "inventory")
			log := filepath.Join(dir, "commands")
			if err := os.WriteFile(state, []byte(initial), 0600); err != nil {
				t.Fatal(err)
			}
			if mode == "port occupied" {
				listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
				if err != nil {
					t.Fatal(err)
				}
				defer listener.Close()
			}
			udid := testUDID
			if mode == "hardware changed" {
				udid = strings.Repeat("A", 64)
			}
			update := "printf '" + tuple + "' > " + word(state)
			if mode == "neighbor" {
				update = "printf '" + tuple + "' >> " + word(state)
			}
			if mode == "ack only" {
				update = ":"
			}
			tool := fakeTool(t, "set -eu\nprintf '%s\\n' \"$*\" >> "+word(log)+"\n"+
				"case \"$3\" in fport) case \"$4\" in ls) cat "+word(state)+";; "+local+") "+update+";; *) exit 9;; esac;;\n"+
				"shell) case \"$4\" in \"'bm' 'get' '--udid'\") printf '"+udid+"\\n';; *) exit 9;; esac;; *) exit 9;; esac\n")
			p := New(tool, nil)
			err := p.restoreNativeForward(context.Background(), d, r)
			if (err == nil) != wantsSuccess {
				t.Fatalf("%v", err)
			}
			commands, _ := os.ReadFile(log)
			writes := strings.Count(string(commands), "fport "+local+" tcp:37191")
			wantWrites := 0
			if mode == "missing" || mode == "neighbor" || mode == "ack only" {
				wantWrites = 1
			}
			if writes != wantWrites || strings.Contains(string(commands), "fport rm") || strings.Contains(string(commands), "aa ") {
				t.Fatalf("unexpected effects: %s", commands)
			}
		})
	}
}
