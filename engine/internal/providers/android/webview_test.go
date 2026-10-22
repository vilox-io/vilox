package android

import (
	"context"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/webview"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAndroidWebViewOwnerProofRetainsListenerWhenAcceptedConnectionsAppear(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	unixFile, fdFile := filepath.Join(root, "unix"), filepath.Join(root, "fd")
	header := "Num RefCount Protocol Flags Type St Inode Path\n"
	listener := "0000000000000000: 00000002 00000000 00010000 0001 01 900 @webview_devtools_remote_10\n"
	accepted := "0000000000000000: 00000003 00000000 00000000 0001 03 901 @webview_devtools_remote_10\n"
	if err := os.WriteFile(unixFile, []byte(header+listener), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fdFile, []byte("lrwx------ 1 app app 64 x 5 -> socket:[900]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	tool := androidFakeTool(t, "[ \"$1\" = '-t' ] && [ \"$2\" = '42' ] && [ \"$3\" = 'shell' ] || exit 11\n"+
		"case \"$4\" in\n"+
		" *\"'getprop' 'ro.serialno'\"*) printf '"+testSerial+"\\n';;\n"+
		" *\"'cat' '/proc/sys/kernel/random/boot_id'\"*) printf '"+testBoot+"\\n';;\n"+
		" *\"'ps' '-A' '-o' 'PID,UID,NAME'\"*) printf 'PID UID NAME\\n10 1001 dev.vilox.demo\\n';;\n"+
		" *\"'cat' '/proc/10/stat'\"*) printf '10 (demo) S 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 9999 20\\n';;\n"+
		" *\"'cat' '/proc/10/status'\"*) printf 'Uid: 1001 1001 1001 1001\\n';;\n"+
		" *\"'cat' '/proc/net/unix'\"*) cat "+shellWord(unixFile)+";;\n"+
		" *\"'run-as' 'dev.vilox.demo' 'ls' '-l' '/proc/10/fd'\"*) cat "+shellWord(fdFile)+";;\n"+
		" *) exit 13;;\nesac\n")
	registry := providers.NewRegistry()
	p := New(tool, registry)
	d := lifecycleDevice()
	d.ControllerBinding, d.ProviderInstance, d.JournalInstanceID, d.Epoch = "controller", "native", "journal", "1"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/observe" {
			t.Error("unexpected native operation", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(providers.RawObservation{AppContext: "dev.vilox.demo", Epoch: d.Epoch, ProviderInstance: d.ProviderInstance, TreeStructure: "hierarchical"})
	}))
	defer server.Close()
	agent, err := providers.NewAgent(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close(ctx)
	if err := registry.Bind(d, agent); err != nil {
		t.Fatal(err)
	}
	adapter := &androidWebViewAdapter{provider: p}
	transport := &lifecycleTransport{provider: p, id: "42", serial: testSerial, boot: testBoot}
	socket := webview.UnixSocket{Name: "webview_devtools_remote_10", PID: "10", Inode: "900"}
	before, err := adapter.process(ctx, d, transport, "dev.vilox.demo", socket)
	if err != nil || before.ProcessID != "10" || before.ProcessStart != "9999" || before.Proof == "" {
		t.Fatal("owned listener not confirmed", before, err)
	}
	if err := os.WriteFile(unixFile, []byte(header+accepted+listener), 0600); err != nil {
		t.Fatal(err)
	}
	after, err := adapter.process(ctx, d, transport, "dev.vilox.demo", socket)
	if err != nil || after != before {
		t.Fatal("accepted connection changed the listening process proof", after, err)
	}
	// Owning an accepted connection is insufficient: the pinned listening inode
	// must still belong to the exact App process through run-as's FD inventory.
	if err := os.WriteFile(fdFile, []byte("lrwx------ 1 app app 64 x 6 -> socket:[901]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := adapter.process(ctx, d, transport, "dev.vilox.demo", socket); err == nil || err.Error() != "ANDROID_WEBVIEW_SOCKET_OWNER_UNCONFIRMED" {
		t.Fatal("accepted socket ownership substituted for the listener", err)
	}
}

// Real HTTP transport plus an isolated official-command boundary fixture. No
// connected device, native input, browser debugger or forwarding rule is used.
func TestAndroidWebViewObserveFailureRetainsCauseWithoutClaimingOwnerChanged(t *testing.T) {
	for _, mode := range []string{"observe-error", "invalid-observe-error", "wrong-app", "wrong-epoch", "wrong-provider"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			tool, commands, effects := lifecycleTool(t, "healthy")
			registry := providers.NewRegistry()
			p := New(tool, registry)
			d := lifecycleDevice()
			d.ControllerBinding, d.ProviderInstance, d.JournalInstanceID, d.Epoch = "controller", "native", "journal", "1"
			observation := providers.RawObservation{AppContext: "dev.vilox.demo", Epoch: d.Epoch, ProviderInstance: d.ProviderInstance}
			switch mode {
			case "wrong-app":
				observation.AppContext = "other.app"
			case "wrong-epoch":
				observation.Epoch = "2"
			case "wrong-provider":
				observation.ProviderInstance = "other-native"
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/observe" {
					t.Error("unexpected native operation", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				if mode == "observe-error" {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusInternalServerError)
					_ = json.NewEncoder(w).Encode(map[string]string{"method": "observe", "code": "NATIVE_OBSERVATION_TRANSPORT_FAILED"})
					return
				}
				if mode == "invalid-observe-error" {
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = w.Write([]byte("private observation detail must not enter public diagnosis"))
					return
				}
				_ = json.NewEncoder(w).Encode(observation)
			}))
			defer server.Close()
			agent, err := providers.NewAgent(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer agent.Close(ctx)
			if err := registry.Bind(d, agent); err != nil {
				t.Fatal(err)
			}
			transport := &lifecycleTransport{provider: p, id: "42", serial: testSerial, boot: testBoot}
			owner, err := (&androidWebViewAdapter{provider: p}).process(ctx, d, transport, "dev.vilox.demo", webview.UnixSocket{Name: "webview_devtools_remote_10", PID: "10", Inode: "100"})
			if owner != (webview.Owner{}) || err == nil {
				t.Fatal("failed native observation published WebView ownership", owner, err)
			}
			var observationError *androidWebViewObservationError
			if mode == "observe-error" || mode == "invalid-observe-error" {
				code := "NATIVE_OBSERVATION_TRANSPORT_FAILED"
				if mode == "invalid-observe-error" {
					code = "NATIVE_OBSERVATION_RESPONSE_INVALID"
				}
				if err.Error() != "ANDROID_WEBVIEW_OBSERVATION_UNCONFIRMED" || !errors.As(err, &observationError) || providers.NativeReadFailureCode(err) != code {
					t.Fatal("native read cause lost or exposed as owner change", err)
				}
			} else if err.Error() != "ANDROID_WEBVIEW_FOREGROUND_UNCONFIRMED" || errors.As(err, &observationError) {
				t.Fatal("identity mismatch was weakened or misclassified", err)
			}
			if raw, _ := os.ReadFile(effects); len(raw) != 0 {
				t.Fatal("failed read dispatched a native effect")
			}
			raw, err := os.ReadFile(commands)
			if err != nil || strings.Count(string(raw), "\n") != 2 || strings.Contains(string(raw), "'ps'") {
				t.Fatal("unconfirmed observation continued to socket discovery", err)
			}
		})
	}
}
