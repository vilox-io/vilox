package harmony

import (
	"context"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func publicSessionTool(t *testing.T, token, inventory string) string {
	t.Helper()
	args := hex.EncodeToString([]byte("/system/bin/uitest\x00start-daemon\x00" + token + "\x00"))
	encoded := []string{}
	for i := 0; i < len(args); i += 2 {
		encoded = append(encoded, args[i:i+2])
	}
	return fakeTool(t, "case \"$4\" in\n"+
		" *\"'ps' '-A' '-o' 'PID,UID,NAME'\"*) printf 'PID UID NAME\\n111 1001 dev.vilox.mobile\\n';;\n"+
		" *\"'ps' '-A' '-o' 'PID,NAME'\"*) printf '"+inventory+"';;\n"+
		" *\"'od' '-An' '-tx1' '-v' '/proc/222/cmdline'\"*) printf '"+strings.Join(encoded, " ")+"\\n';;\n"+
		" *\"'cat' '/proc/111/status'\"*) printf 'Name:\\tdev.vilox.mobile\\nUid:\\t1001 1001 1001 1001\\n';;\n"+
		" *\"'cat' '/proc/111/stat'\"*) printf '111 (dev.vilox.mobile) S 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 8888 20\\n';;\n"+
		" *\"'cat' '/proc/222/stat'\"*) printf '222 (uitest) S 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 9999 20\\n';;\n"+
		" *\"'bm' 'get' '--udid'\"*) printf '"+testUDID+"\\n';;\n"+
		" *\"'aa' 'force-stop' 'dev.vilox.mobile'\"*) printf 'force stop process successfully.\\n';;\n"+
		" *) exit 9;; esac\n")
}

func TestPublicUiTestSourceRequiresActualClientPIDUIDAndOneWholeToken(t *testing.T) {
	for _, token := range []string{"dev.vilox.mobile@111@1001@1", "dev.vilox.mobile@112@1001@1", "dev.vilox.mobile@111@1002@1", "dev.vilox.mobile@111@1001@01", "dev.vilox.mobile@111@1001@1@extra"} {
		t.Run(token, func(t *testing.T) {
			p := New(publicSessionTool(t, token, "PID NAME\\n111 dev.vilox.mobile\\n222 uitest\\n"), &providers.AgentRegistry{})
			source, err := p.publicUiTestSource(context.Background(), ownedPreparation())
			if token != "dev.vilox.mobile@111@1001@1" {
				if err == nil {
					t.Fatalf("accepted changed token %#v", source)
				}
				return
			}
			if err != nil || source.PID != 222 || source.AppPID != 111 || source.AppStart != "8888" || source.Start != "9999" || source.Token != token {
				t.Fatalf("%#v %v", source, err)
			}
		})
	}
}

func TestPublicUiTestClosureRequiresDaemonAbsenceAfterMobileStop(t *testing.T) {
	for _, test := range []struct {
		name, token, inventory string
		pass                   bool
	}{
		{"absent", "", "PID NAME\\n123 hdcd\\n", true},
		{"owned SDK still present", "dev.vilox.mobile@111@1001@1", "PID NAME\\n222 uitest\\n", false},
		{"saved process changed token still present", "another.app@444@2002@1", "PID NAME\\n222 uitest\\n", false},
		{"unknown Mobile SDK also blocks", "dev.vilox.mobile@999@1001@2", "PID NAME\\n222 uitest\\n", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := New(publicSessionTool(t, test.token, test.inventory), &providers.AgentRegistry{})
			r := ownedPreparation()
			r.BindingProof["harmonyUiTestBackend"] = "public-api26"
			r.Steps = append(r.Steps, contracts.PreparationStep{Kind: "launch", State: "completed"})
			r.BindingProof["harmonyPublicSession"] = publicUiTestSession{PID: 222, Start: "9999"}
			proof, err := p.closeOwnedNativeProcess(context.Background(), r)
			if test.pass != (err == nil) {
				t.Fatalf("%s: %q %v", test.name, proof, err)
			}
		})
	}
}

func TestPublicUiTestClosureCannotLoseSavedProcessThroughRenameOrMalformedInventory(t *testing.T) {
	r := ownedPreparation()
	r.BindingProof["harmonyPublicSession"] = publicUiTestSession{PID: 222, Start: "9999"}
	for _, table := range []string{"PID NAME\\n222 renamed\\n", "PID NAME\\n222 renamed", "PID NAME\\n222 renamed\\n222 duplicate\\n"} {
		t.Run(fmt.Sprintf("%q", table), func(t *testing.T) {
			p := New(publicSessionTool(t, "", table), nil)
			if err := p.confirmPublicUiTestClosed(context.Background(), r, r.BaseDevice); err == nil {
				t.Fatal("lost saved SDK process")
			}
		})
	}
}

func TestPublicUiTestUnqualifiedStartedSourceCannotCloseFromAnEmptyFilteredInventory(t *testing.T) {
	p := New(publicSessionTool(t, "ViloxMobile@111@1001@1", "PID NAME\\n123 hdcd\\n"), nil)
	for _, state := range []string{"dispatching", "completed", "unknown"} {
		r := ownedPreparation()
		r.Steps = append(r.Steps, contracts.PreparationStep{Kind: "launch", State: state})
		if err := p.confirmPublicUiTestClosed(context.Background(), r, r.BaseDevice); err == nil {
			t.Fatalf("closed unqualified launch %s", state)
		}
	}
	r := ownedPreparation()
	r.Steps = append(r.Steps, contracts.PreparationStep{Kind: "launch", State: "planned"})
	if err := p.confirmPublicUiTestClosed(context.Background(), r, r.BaseDevice); err != nil {
		t.Fatal(err)
	}
}
func TestPublicUiTestSavedSourceClosureDoesNotAdoptAnotherMobileSession(t *testing.T) {
	p := New(publicSessionTool(t, "dev.vilox.mobile@999@1001@1", "PID NAME\\n222 uitest\\n"), nil)
	r := ownedPreparation()
	r.BindingProof["harmonyPublicSession"] = publicUiTestSession{PID: 333, Start: "8888"}
	if err := p.confirmPublicUiTestClosed(context.Background(), r, r.BaseDevice); err != nil {
		t.Fatal(err)
	}
}
