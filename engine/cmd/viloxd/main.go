package main

import (
	"context"
	"dev.vilox/engine/internal/api"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/orchestrator"
	"dev.vilox/engine/internal/payload"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/providers/android"
	"dev.vilox/engine/internal/providers/fake"
	"dev.vilox/engine/internal/providers/harmony"
	"dev.vilox/engine/internal/providers/ios"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

func main() {
	if e := run(); e != nil {
		fmt.Fprintln(os.Stderr, "viloxd:", e)
		os.Exit(70)
	}
}
func run() error {
	syscall.Umask(0077)
	root := flag.String("state", client.DefaultRoot(), "Vilox Engine state directory")
	socket := flag.String("socket", "", "authenticated local control socket")
	fakeCount := flag.Int("test-devices", 1, "number of devices in the explicit isolated fake provider")
	fakeDelay := flag.Int("test-input-delay-ms", 0, "isolated fake injection delay for fault tests")
	testMode := flag.Bool("test-provider", false, "isolated fake-only engine, no real-device providers or production Keychain")
	scrcpy := flag.String("scrcpy", "", "pinned scrcpy preview artifact")
	worker := flag.String("worker", "", "matching worker bootstrap")
	payloadManifest := flag.String("payload-manifest", "", "exact packaged runtime manifest")
	node := flag.String("node", "node", "Node runtime path")
	flag.Parse()
	if *payloadManifest != "" {
		if e := payload.Verify(*payloadManifest); e != nil {
			return e
		}
	}
	var e error
	*root, e = filepath.Abs(*root)
	if e != nil {
		return e
	}
	if *socket == "" {
		*socket = client.Socket(*root)
	}
	lockRoot := client.DefaultRoot()
	if *testMode {
		lockRoot = *root
	}
	lock, e := store.Singleton(lockRoot)
	if e != nil {
		return e
	}
	defer lock.Close()
	db, e := store.Open(*root)
	if e != nil {
		return e
	}
	defer db.Close()
	var mode struct {
		TestMode bool `json:"testMode"`
	}
	_, e = db.Get(context.Background(), "studio", "mode", &mode)
	if e == nil && mode.TestMode != *testMode {
		return fmt.Errorf("state root belongs to a different execution mode")
	}
	if e != nil && e != store.ErrNotFound {
		return e
	}
	if e == store.ErrNotFound {
		if e = db.Put(context.Background(), "studio", "mode", "", map[string]any{"testMode": *testMode, "protocolVersion": contracts.ProtocolVersion}); e != nil {
			return e
		}
	}
	var keys privacy.KeyStore = privacy.Keychain{}
	if *testMode {
		keys, e = privacy.NewTestKeys(*root)
		if e != nil {
			return e
		}
	}
	priv := privacy.New(keys)
	ev, e := evidence.New(db, priv)
	if e != nil {
		return e
	}
	auth := authz.New(db, keys)
	scopes := []string{"view", "control.manual", "run", "network.manual", "evidence.raw", "policy.admin"}
	for _, kind := range []string{"cli", "desktop", "mcp"} {
		given := scopes
		principalKind := kind
		if kind == "mcp" {
			given = []string{"bootstrap.mcp", "view"}
			principalKind = "mcp-bootstrap"
		}
		if _, e = auth.Client(context.Background(), client.ClientID(*root, kind), principalKind, given); e != nil {
			return e
		}
	}
	ps := []providers.Provider{}
	if *testMode {
		p, e := fake.NewMulti(filepath.Join(*root, "fake-device-journal"), *fakeCount)
		if e != nil {
			return e
		}
		defer p.Close()
		for _, device := range p.Devices {
			device.Delay = time.Duration(*fakeDelay) * time.Millisecond
		}
		ps = append(ps, p)
	} else {
		registry := providers.NewRegistry(keys)
		registry.Root = filepath.Join(*root, "preparation")
		registry.Workspace = func(ctx context.Context, id string) (contracts.Workspace, error) {
			var w contracts.Workspace
			_, e := db.Get(ctx, "workspace", id, &w)
			return w, e
		}
		ps = []providers.Provider{android.New(providers.InstalledTool("adb"), registry), ios.New(providers.InstalledTool("xcrun"), registry), harmony.New(providers.InstalledTool("hdc"), registry)}
	}
	a := authority.New(db, ev, priv, ps)
	if e = a.Recover(context.Background()); e != nil {
		return e
	}
	if _, e = a.List(context.Background(), *testMode); e != nil {
		return e
	}
	n := netplane.New(db, ev, priv)
	defer n.Close()
	if e = n.Recover(context.Background()); e != nil {
		return e
	}
	supervisor := &workersup.Supervisor{Store: db, Node: *node, Bootstrap: *worker, Socket: *socket}
	orch := orchestrator.New(db, a, auth, ev, n, supervisor, priv)
	if e = orch.Recover(context.Background()); e != nil {
		return e
	}
	gateway := model.New(db, priv, ev)
	media, e := authority.NewMedia(a, *scrcpy, []string{"tauri://localhost", "http://tauri.localhost", "https://tauri.localhost", "http://127.0.0.1:5123"})
	if e != nil {
		return e
	}
	defer media.Close()
	server := &api.Server{Media: media, Store: db, Auth: auth, Authority: a, Orchestrator: orch, Net: n, Evidence: ev, Privacy: priv, Model: gateway, TestMode: *testMode, Socket: *socket}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	go a.Monitor(ctx)
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		ticks := 0
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				a.SweepManual(ctx, now)
				ticks++
				if ticks%6 == 0 {
					_ = db.CompactRequests(ctx, now)
					workspaces, err := db.List(ctx, "workspace", "")
					if err == nil {
						for _, raw := range workspaces {
							var workspace contracts.Workspace
							if json.Unmarshal(raw, &workspace) == nil {
								if err = ev.Collect(ctx, workspace.WorkspaceID, now); err != nil {
									_ = db.Append(ctx, workspace.WorkspaceID, "evidence.retention_requires_attention", workspace.WorkspaceID, map[string]any{"reason": "retention or quota maintenance unavailable"})
								}
							}
						}
					}
				}
			}
		}
	}()
	return server.Serve(ctx, func() error {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{"status": "ready", "socket": *socket, "testMode": *testMode, "protocolVersion": contracts.ProtocolVersion})
	})
}
