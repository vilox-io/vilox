package harmony

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicehostroute"
	"dev.vilox/engine/internal/store"
)

// The production carrier invokes only this isolated command fixture. The host
// endpoint and SQLite are real; no platform tool server or phone is contacted.
func TestHostServiceRouteUsesOriginalCarrierAndDoesNotReplayUnknownRemove(t *testing.T) {
	for _, unknown := range []bool{false, true} {
		t.Run(map[bool]string{false: "normal", true: "unknown-close"}[unknown], func(t *testing.T) {
			deletion := ""
			if unknown {
				deletion = "exit 0"
			}
			p, mapping, log, boot := proxyHDC(t, deletion)
			server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
			defer server.Close()
			_, port, err := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
			if err != nil {
				t.Fatal(err)
			}
			script, err := os.ReadFile(p.Tool)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p.Tool, []byte(strings.ReplaceAll(string(script), "tcp:28999", "tcp:"+port)), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(filepath.Dir(boot), "tcp"), []byte("sl local_address rem_address st\nsl local_address remote_address st\n"), 0600); err != nil {
				t.Fatal(err)
			}
			db, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			ctx := context.Background()
			d := contracts.Device{DeviceID: "selected", Platform: "harmony", Kind: "physical", PlatformIdentityRef: "harmony:" + testUDID, DebugTarget: "selected", BootIdentity: proxyTestBoot}
			if err := db.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", BackendOrigins: []string{server.URL}}); err != nil {
				t.Fatal(err)
			}
			if err := db.Put(ctx, "device", d.DeviceID, "", d); err != nil {
				t.Fatal(err)
			}
			manager, err := devicehostroute.New(db, map[string]devicehostroute.Adapter{"harmony": p}, "engine")
			if err != nil {
				t.Fatal(err)
			}
			request := devicehostroute.Request{RouteID: "actual-service-owner", DeviceID: d.DeviceID, HostOrigin: server.URL, Kind: "reverse", DevicePort: 18899}
			route, err := manager.Create(ctx, "w", request)
			if err != nil || route.State != "ready" || route.Metadata["hostNode"] != "tcp:"+port {
				t.Fatal(route, err)
			}
			if _, err := manager.Create(ctx, "w", request); err != nil {
				t.Fatal(err)
			}
			closed, err := manager.Close(ctx, "w", route.RouteID)
			if unknown {
				if err == nil || closed.Operation != "close" || closed.State != "unresolved" {
					t.Fatal(closed, err)
				}
				if _, err := manager.Close(ctx, "w", route.RouteID); err == nil {
					t.Fatal("unknown remove was guessed complete")
				}
				if err := os.WriteFile(mapping, []byte("neighbor tcp:18899 tcp:"+port+" [Reverse]\n"), 0600); err != nil {
					t.Fatal(err)
				}
				closed, err = manager.Close(ctx, "w", route.RouteID)
			}
			if err != nil || closed.State != "closed" {
				t.Fatal(closed, err)
			}
			commands, _ := os.ReadFile(log)
			if strings.Count(string(commands), "rport ") != 1 || strings.Count(string(commands), "fport rm") != 1 || strings.Contains(string(commands), "remove-all") {
				t.Fatal(string(commands))
			}
			var resource contracts.ResourceClosure
			if _, err := db.Get(ctx, "closure", closed.ResourceID, &resource); err != nil || resource.Status != "closed" || resource.ProofRef != closed.ProofRef {
				t.Fatal(resource, err)
			}
		})
	}
}
