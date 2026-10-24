package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestArkWebOwnershipReadsPinnedAppContextWithoutBuildingAnObservation(t *testing.T) {
	d := contracts.Device{DeviceID: "device", Platform: "harmony", PlatformIdentityRef: "harmony:" + testUDID, DebugTarget: "selected", ProviderInstance: "provider", JournalInstanceID: "journal", ControllerBinding: "controller", Epoch: "1"}
	var contextReads, observations atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/app-context" {
			observations.Add(1)
			http.Error(w, "unexpected capture", 500)
			return
		}
		var params contracts.NativeAppContextParams
		if err := json.NewDecoder(r.Body).Decode(&params); err != nil || params.ControllerBinding != d.ControllerBinding || params.Epoch != d.Epoch {
			http.Error(w, "identity changed", 400)
			return
		}
		contextReads.Add(1)
		_ = json.NewEncoder(w).Encode(contracts.NativeAppContext{DeviceID: d.DeviceID, ControllerBinding: d.ControllerBinding, ProviderInstance: d.ProviderInstance, JournalInstanceID: d.JournalInstanceID, Epoch: d.Epoch, AppContext: "dev.vilox.demo"})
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
	tool := fakeTool(t, "case \"$4\" in\n"+
		" \"'bm' 'get' '--udid'\") printf '"+testUDID+"\\n';;\n"+
		" \"'ps' '-A' '-o' 'PID,UID,NAME'\") printf 'PID UID NAME\\n321 20010001 dev.vilox.demo\\n';;\n"+
		" \"'cat' '/proc/321/status'\") printf 'Uid:\\t20010001 20010001 20010001 20010001\\n';;\n"+
		" \"'bm' 'dump' '-n' 'dev.vilox.demo'\") printf '{\"applicationInfo\":{\"name\":\"dev.vilox.demo\",\"uid\":20010001}}\\n';;\n"+
		" \"'cat' '/proc/321/stat'\") printf '321 (demo) S 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 9999 20\\n';;\n"+
		" \"'cat' '/proc/net/tcp' '/proc/net/tcp6'\") printf '  sl  local_address rem_address st tx_queue rx_queue tr tm->when retrnsmt uid timeout inode\\n 0: 0100007F:2406 00000000:0000 0A 00000000:00000000 00:00000000 00000000 20010001 0 12345\\n';;\n"+
		" *) exit 9;; esac\n")
	adapter := &harmonyWebViewAdapter{provider: New(tool, registry)}
	owner, err := adapter.owner(context.Background(), d, "dev.vilox.demo", 9222)
	if err != nil || owner.ProcessID != "321" || owner.ProcessStart != "9999" || contextReads.Load() != 1 || observations.Load() != 0 {
		t.Fatalf("%#v %v reads=%d captures=%d", owner, err, contextReads.Load(), observations.Load())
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
