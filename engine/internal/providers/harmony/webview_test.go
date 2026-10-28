package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func TestArkWebOwnershipReadsPinnedAppContextWithoutBuildingAnObservation(t *testing.T) {
	const app = "com.example.catalog"
	d := contracts.Device{DeviceID: "device", Platform: "harmony", PlatformIdentityRef: "harmony:" + testUDID, DebugTarget: "selected", PreparationID: "prepare_webview", SessionID: "session", Epoch: "1"}
	var contextReads, observations atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/app-context" {
			observations.Add(1)
			http.Error(w, "unexpected capture", 500)
			return
		}
		var params contracts.NativeSessionRequest
		if err := json.NewDecoder(r.Body).Decode(&params); err != nil || params.SessionID != d.SessionID {
			http.Error(w, "identity changed", 400)
			return
		}
		contextReads.Add(1)
		_ = json.NewEncoder(w).Encode(contracts.NativeAppContext{DeviceID: d.DeviceID, SessionID: d.SessionID, AppContext: app})
	}))
	defer server.Close()
	registry := providers.NewRegistry()
	agent, err := providers.NewAgent(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.Bind(d, agent); err != nil {
		t.Fatal(err)
	}
	defer registry.CloseBinding(context.Background(), d)
	root := t.TempDir()
	output, failure, calls := filepath.Join(root, "snapshot"), filepath.Join(root, "fail"), filepath.Join(root, "calls")
	facts := []string{
		"Uid:\t20010001 20010001 20010001 20010001\n",
		`{"applicationInfo":{"name":"` + app + `","uid":20010001}}` + "\n",
		"321 (catalog) S 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 9999 20\n",
		"  sl  local_address rem_address st tx_queue rx_queue tr tm->when retrnsmt uid timeout inode\n 0: 0100007F:2406 00000000:0000 0A 00000000:00000000 00:00000000 00000000 20010001 0 12345\n",
		testUDID + "\n",
	}
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	for index, fact := range facts {
		if err := os.WriteFile(filepath.Join(root, "fact-"+strconv.Itoa(index)), []byte(fact), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{
		"cat": "case \"$*\" in\n" +
			" '/proc/321/status') exec /bin/cat " + word(filepath.Join(root, "fact-0")) + ";;\n" +
			" '/proc/321/stat') exec /bin/cat " + word(filepath.Join(root, "fact-2")) + ";;\n" +
			" '/proc/net/tcp /proc/net/tcp6') exec /bin/cat " + word(filepath.Join(root, "fact-3")) + ";;\n" +
			" *) exit 9;; esac\n",
		"bm": "case \"$*\" in\n" +
			" 'dump -n " + app + "') exec /bin/cat " + word(filepath.Join(root, "fact-1")) + ";;\n" +
			" 'get --udid') exec /bin/cat " + word(filepath.Join(root, "fact-4")) + ";;\n" +
			" *) exit 9;; esac\n",
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	tool := fakeTool(t, "printf 'call\\n' >> "+word(calls)+"\ncase \"$4\" in\n"+
		" \"'bm' 'get' '--udid'\") printf '"+testUDID+"\\n';;\n"+
		" \"'ps' '-A' '-o' 'PID,UID,NAME'\") printf 'PID UID NAME\\n321 20010001 "+app+"\\n';;\n"+
		" *\"'sh' '-c' 'set -e\"*) if [ -f "+word(output)+" ]; then /usr/bin/tr -d '\\000' < "+word(output)+"; else\n"+
		" PATH="+word(bin)+":\"$PATH\"; export PATH\n"+
		" eval \"$4\" > "+word(filepath.Join(root, "wire"))+"; status=$?\n"+
		" /usr/bin/tr -d '\\000' < "+word(filepath.Join(root, "wire"))+"\n"+
		" [ \"$status\" -eq 0 ] || exit \"$status\"\nfi\n"+
		" if [ -f "+word(failure)+" ]; then exit 9; fi;;\n"+
		" *) exit 9;; esac\n")
	adapter := &harmonyWebViewAdapter{provider: New(tool, registry)}
	// Exercise the emitted shell program through HDC's observed text boundary:
	// NUL bytes are omitted, while the ASCII record separator is preserved.
	owner, err := adapter.owner(context.Background(), d, app, 9222)
	if err != nil || owner.ProcessID != "321" || owner.ProcessStart != "9999" || contextReads.Load() != 1 || observations.Load() != 0 {
		t.Fatalf("%#v %v reads=%d captures=%d", owner, err, contextReads.Load(), observations.Load())
	}
	if raw, err := os.ReadFile(calls); err != nil || strings.Count(string(raw), "call\n") != 3 {
		t.Fatal("expected initial hardware, process inventory and facts ending with hardware in one stream", string(raw), err)
	}
	for _, tc := range []struct {
		name, snapshot string
		commandFailed  bool
	}{
		{"missing-frame", strings.Join(facts[:3], "\x1e"), false},
		{"extra-frame", strings.Join(facts, "\x1e") + "\x1e", false},
		{"nul-stripped-by-hdc", strings.Join(facts, "\x00"), false},
		{"missing-kernel-uid", strings.Join(append([]string{""}, facts[1:]...), "\x1e"), false},
		{"different-bundle", strings.Replace(strings.Join(facts, "\x1e"), app, "com.example.other", 1), false},
		{"different-process", strings.Replace(strings.Join(facts, "\x1e"), "321 (catalog)", "322 (catalog)", 1), false},
		{"different-listener-uid", strings.Replace(strings.Join(facts, "\x1e"), "00000000 20010001 0 12345", "00000000 20010002 0 12345", 1), false},
		{"missing-final-hardware", strings.Join(facts[:4], "\x1e"), false},
		{"invalid-final-hardware", strings.Join(facts[:4], "\x1e") + "\x1enot-a-udid", false},
		{"changed-final-hardware", strings.Join(facts[:4], "\x1e") + "\x1e" + strings.Repeat("F", 64), false},
		{"failed-command-with-complete-output", strings.Join(facts, "\x1e"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(output, []byte(tc.snapshot), 0600); err != nil {
				t.Fatal(err)
			}
			if tc.commandFailed {
				if err := os.WriteFile(failure, nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := adapter.owner(context.Background(), d, app, 9222)
			if err == nil || got.ProcessID != "" || got.Proof != "" {
				t.Fatal("incomplete, failed or unrelated read published a WebView owner", got, err)
			}
		})
	}
}

func TestArkWebForwardInventoryDoesNotRemoveReverseOrChangedOwner(t *testing.T) {
	if found, err := harmonyForwardPresent([]byte("phone tcp:12345 tcp:9222 [Forward]\n"), "phone", "tcp:12345", "tcp:9222"); err != nil || !found {
		t.Fatal(found, err)
	}
	if found, err := harmonyForwardPresent([]byte("phone tcp:12345 tcp:9222 [Reverse]\n"), "phone", "tcp:12345", "tcp:9222"); err != nil || found {
		t.Fatal(found, err)
	}
	for _, raw := range []string{"another-phone tcp:12345 tcp:9222 [Forward]\n", "phone tcp:12345 tcp:9333 [Forward]\n", "", "phone tcp:12345 tcp:9222 [Unconfirmed]\n"} {
		if _, err := harmonyForwardPresent([]byte(raw), "phone", "tcp:12345", "tcp:9222"); err == nil {
			t.Fatalf("unowned/incomplete mapping accepted: %q", raw)
		}
	}
	if found, err := harmonyForwardPresent([]byte("[Empty]"), "phone", "tcp:12345", "tcp:9222"); err != nil || found {
		t.Fatal(found, err)
	}
}

func TestArkWebKernelUIDMustMatchExactBundleManagerIdentity(t *testing.T) {
	valid := []byte("dev.vilox.demo:\n{\"applicationInfo\":{\"name\":\"dev.vilox.demo\",\"bundleName\":\"dev.vilox.demo\",\"uid\":20010001}}")
	if uid, err := harmonyBundleUID(valid, "dev.vilox.demo"); err != nil || uid != "20010001" {
		t.Fatal(uid, err)
	}
	for _, raw := range []string{`{"applicationInfo":{"name":"other.app","uid":20010001}}`, `{"applicationInfo":{"name":"dev.vilox.demo","uid":0}}`, `{"applicationInfo":{"name":"dev.vilox.demo"}}`, `{"applicationInfo":{"name":"dev.vilox.demo","uid":20010001,"uid":20010002}}`} {
		if _, err := harmonyBundleUID([]byte(raw), "dev.vilox.demo"); err == nil {
			t.Fatalf("unconfirmed bundle UID accepted: %s", raw)
		}
	}
}
