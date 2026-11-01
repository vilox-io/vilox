package authority

import (
	"context"
	"dev.vilox/engine/internal/appsource"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

// Only the management port is implemented. Any attempt to use a native UI
// executor, observation, journal, workspace, or worker fails this fixture.
type appManagerTest struct {
	providers.Provider
	identity   func(context.Context, string) (string, error)
	sourceRoot string
}

func (*appManagerTest) Platform() string { return "android" }
func (*appManagerTest) Apps(context.Context, contracts.Device) (contracts.AppInventory, error) {
	return contracts.AppInventory{Apps: []contracts.InstalledApp{{AppID: "example.app"}}, Complete: true}, nil
}
func (p *appManagerTest) AppArtifactIdentity(ctx context.Context, _ contracts.Device, file string) (string, error) {
	return p.identity(ctx, file)
}
func (*appManagerTest) ExecuteApp(context.Context, contracts.Device, providers.AppRequest, providers.AppCommands) (string, error) {
	panic("Authority must dispatch the separate source, not mutate in process")
}
func (p *appManagerTest) InspectAppTransaction(context.Context, contracts.Device, providers.AppRequest, map[string]string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(p.sourceRoot, "remote-final"))
	if err != nil || string(raw) != "package-installer-final:73:-115" {
		return "", errors.New("EXACT_TRANSACTION_NOT_FINAL")
	}
	return string(raw), nil
}
func (*appManagerTest) RetireAppTransaction(context.Context, contracts.Device, providers.AppRequest, map[string]string, providers.AppCommands) (string, error) {
	panic("Authority must dispatch retirement through its separate source")
}
func (p *appManagerTest) calls() int {
	raw, _ := os.ReadFile(filepath.Join(p.sourceRoot, "entries"))
	return strings.Count(string(raw), "entry\n")
}

func TestAuthorityAppSourceProcess(t *testing.T) {
	index := -1
	for n, arg := range os.Args {
		if arg == "--internal-app-source" {
			index = n
			break
		}
	}
	if index < 0 {
		return
	}
	dir := os.Args[index+1]
	err := appsource.Run(dir, 3, func(ctx context.Context, s appsource.Spec, c providers.AppCommands) (string, error) {
		root := filepath.Dir(dir)
		f, e := os.OpenFile(filepath.Join(root, "entries"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		if e != nil {
			return "", e
		}
		_, e = f.WriteString("entry\n")
		f.Close()
		if e != nil {
			return "", e
		}
		if s.Request.Module == "harmony-source-unknown" {
			recorder := c.(providers.AppInstallationRecorder)
			owner := recorder.InstallationOwner()
			cp := providers.AppInstallationCheckpoint{Kind: "harmony-install-source", SourceID: owner.SourceID, OperationID: owner.OperationID, RequestHash: owner.RequestHash, Deadline: owner.Deadline, Binding: []byte(`{"task":"original"}`)}
			if s.Retire != nil {
				if s.Retire.Installation == nil {
					return "", errors.New("INSTALLATION_RETIREMENT_MISSING")
				}
				cp = *s.Retire.Installation
			}
			if e = recorder.CheckpointInstallation(cp); e != nil {
				return "", e
			}
			if s.Retire != nil {
				mode, _ := os.ReadFile(filepath.Join(root, "retirement-mode"))
				if string(mode) == "no-command" {
					return "", errors.New("RETIREMENT_STOPPED_BEFORE_MUTATING_COMMAND")
				}
			}
			if _, e = c.Run(ctx, providers.Command{Tool: "/bin/sh", Args: []string{"-c", "printf 'source-command\\n'"}}); e != nil {
				return "", e
			}
			if s.Retire == nil {
				return "", errors.New("ORIGINAL_INSTALLATION_UNKNOWN")
			}
			retirementMode, _ := os.ReadFile(filepath.Join(root, "retirement-mode"))
			if string(retirementMode) == "without-terminal" {
				return "", errors.New("ORIGINAL_TERMINAL_STILL_UNKNOWN")
			}
			cp.Outcome, cp.Proof, cp.ErrorCode = "settled_error", "original-source-bms-refusal", "HARMONY_INSTALL_FAILED"
			cp.ProducerClosed, cp.MaterialClosed = true, true
			cp.Evidence = map[string][]byte{"job": []byte("job"), "ready": []byte("ready"), "phase0.stdout": []byte("exact original BMS refusal\n"), "done": []byte("original done\n")}
			cp.TerminalReceipt = cp.Evidence["done"]
			if string(retirementMode) == "material-fail" {
				cp.MaterialClosed = false
			}
			if e = recorder.CheckpointInstallation(cp); e != nil {
				return "", e
			}
			if !cp.MaterialClosed {
				_, e = c.Run(ctx, providers.Command{Tool: "/bin/sh", Args: []string{"-c", "exit 9"}})
				return "", e
			}
			return cp.Proof, nil
		}
		if s.Retire != nil {
			mode, _ := os.ReadFile(filepath.Join(root, "retirement-mode"))
			if string(mode) == "reject" {
				return "", providers.RejectApp(errors.New("RETIREMENT_REJECTED_BEFORE_EFFECT"))
			}
			if e = c.Transaction(s.Retire.Kind, s.Retire.Transaction); e != nil {
				return "", e
			}
			if string(mode) == "terminal-error" {
				raw, runErr := c.Run(ctx, providers.Command{Tool: "/bin/sh", Args: []string{"-c", "printf 'explicit terminal refusal'"}})
				if runErr != nil || string(raw) != "explicit terminal refusal" {
					return "", errors.New("RETIREMENT_TOOL_UNCONFIRMED")
				}
				return "", &providers.AppTerminalError{Code: "RETIREMENT_TERMINAL_REFUSAL", Proof: "explicit-terminal-refusal-receipt", Stdout: raw}
			}
			script := `printf 'retirement\n' >> "$1/effects"; printf 'package-installer-final:73:-115' > "$1/remote-final"; cat "$1/remote-final"`
			raw, runErr := c.Run(ctx, providers.Command{Tool: "/bin/sh", Args: []string{"-c", script, "app-retirement-test", root}})
			if runErr != nil || string(raw) != "package-installer-final:73:-115" {
				return "", errors.New("RETIREMENT_TOOL_UNCONFIRMED")
			}
			return string(raw), nil
		}
		if s.Request.Module == "reject" {
			return "", providers.RejectApp(errors.New("TOOL_REJECTED_BEFORE_EFFECT"))
		}
		if s.Request.Action == "install" {
			raw, e := os.ReadFile(s.Request.Artifact)
			if e != nil || string(raw) != "original package" {
				return "", providers.RejectApp(errors.New("FROZEN_PACKAGE_CHANGED"))
			}
		}
		if s.Request.Module == "installer-unknown" {
			if e = c.Transaction("android-package-installer", map[string]string{"sessionId": "73", "hardware": s.Device.PlatformIdentityRef, "boot": "original-boot", "userId": "0", "transportId": "42"}); e != nil {
				return "", e
			}
		}
		script := `printf 'effect\n' >> "$1/effects"; if [ "$2" = unknown ] || [ "$2" = installer-unknown ]; then exit 9; fi; if [ "$2" = block ]; then printf 'started' > "$1/started"; read value < "$1/release"; fi; printf complete`
		raw, e := c.Run(ctx, providers.Command{Tool: "/bin/sh", Args: []string{"-c", script, "app-test", root, s.Request.Module}})
		if e != nil {
			return "", e
		}
		if string(raw) != "complete" || s.Request.Module == "late-failure" {
			return "", errors.New("TOOL_RECEIPT_UNCONFIRMED")
		}
		return "original-tool-receipt", nil
	})
	if err != nil {
		os.Exit(20)
	}
	os.Exit(0)
}

func appManagement(t *testing.T) (*Authority, *appManagerTest) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("source identity requires macOS libproc")
	}
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	p := &appManagerTest{}
	a := New(s, nil, []providers.Provider{p})
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p.sourceRoot = filepath.Join(s.Root, "app-sources")
	a.AppSources = appsource.New(p.sourceRoot, exe, "-test.run=TestAuthorityAppSourceProcess", "--")
	d := contracts.Device{DeviceID: "device", Platform: "android", PlatformIdentityRef: "android:serial", Epoch: "epoch", Kind: "physical", Readiness: map[string]contracts.Readiness{}, Capabilities: map[string]contracts.Capability{}}
	if err := s.Put(context.Background(), "device", d.DeviceID, "", d); err != nil {
		t.Fatal(err)
	}
	return a, p
}

func TestAppManagementNeedsNeitherWorkspaceNorUIAndNeverRedispatches(t *testing.T) {
	a, p := appManagement(t)
	ctx := context.Background()
	r := providers.AppRequest{Action: "launch", AppID: "example.app"}
	op, err := a.ManageApp(ctx, "", "principal", "operation", "device", r)
	if err != nil || op.State != "settled_ok" || p.calls() != 1 {
		t.Fatal(op, err)
	}
	if again, err := a.ManageApp(ctx, "", "principal", "operation", "device", r); err != nil || again.Proof != op.Proof || p.calls() != 1 {
		t.Fatal("operation replayed", again, err)
	}
	r.AppID = "other.app"
	if _, err := a.ManageApp(ctx, "", "principal", "operation", "device", r); err == nil || err.Error() != "APP_OPERATION_ID_CONFLICT" {
		t.Fatal("changed request reused operation", err)
	}
	if _, err := a.AppOperation(ctx, "another-project", op.OperationID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("store operation escaped scope", err)
	}
	resources, err := a.Store.LiveRuntimeResources(ctx)
	if err != nil || len(resources) != 0 {
		t.Fatal("settled operation retained resources", resources, err)
	}
}

func TestAdmittedAppRetainsLocatorWhenFinalStoreReadFails(t *testing.T) {
	a, p := appManagement(t)
	file := filepath.Join(t.TempDir(), "example.apk")
	if err := os.WriteFile(file, []byte("original package"), 0600); err != nil {
		t.Fatal(err)
	}
	p.identity = func(context.Context, string) (string, error) {
		// Admission already committed. Losing storage now must not return the
		// empty result used for pre-admission rejection, even before tool launch.
		if err := a.Store.Close(); err != nil {
			return "", err
		}
		return "", errors.New("ARTIFACT_PREFLIGHT_INTERRUPTED")
	}
	op, err := a.ManageApp(context.Background(), "", "principal", "original", "device", providers.AppRequest{Action: "install", Artifact: file})
	if err == nil || op.OperationID != "original" || op.SourceID == "" || op.HoldID == "" || p.calls() != 0 {
		t.Fatal("admitted operation lost its locator", op, err, p.calls())
	}
}

func TestAppPreflightUsesFrozenBytesAndDoesNotLockDeviceLane(t *testing.T) {
	a, p := appManagement(t)
	ctx := context.Background()
	source := filepath.Join(t.TempDir(), "example.apk")
	if err := os.WriteFile(source, []byte("original package"), 0600); err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan string, 1), make(chan struct{})
	p.identity = func(ctx context.Context, frozen string) (string, error) {
		entered <- frozen
		select {
		case <-release:
			return "example.app", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	done := make(chan contracts.AppOperation, 1)
	go func() {
		op, _ := a.ManageApp(ctx, "", "principal", "operation", "device", providers.AppRequest{Action: "install", Artifact: source})
		done <- op
	}()
	var frozen string
	select {
	case frozen = <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("preflight did not start")
	}
	var frozenSource appSourceRecord
	rows, err := a.Store.List(ctx, "app_source", "")
	if err != nil || len(rows) != 1 || json.Unmarshal(rows[0], &frozenSource) != nil || frozenSource.ArtifactState != "ready" || frozenSource.ArtifactHash == "" {
		t.Fatal("frozen artifact ownership was not durably published before identity", err, len(rows), frozenSource)
	}
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	if err := os.WriteFile(source, []byte("replaced package"), 0600); err != nil {
		t.Fatal(err)
	}
	busy := make(chan error, 1)
	go func() { _, err := a.Acquire(ctx, "w", "device", "run", "run"); busy <- err }()
	select {
	case err := <-busy:
		if err == nil || err.Error() != "DEVICE_BUSY" {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("package validation held the device mutex")
	}
	if native, err := a.Store.HasLiveDeviceHolds(ctx); err != nil || native {
		t.Fatal("management started native monitoring", native, err)
	}
	if resources, err := a.Store.LiveRuntimeResources(ctx); err != nil || len(resources) != 2 {
		t.Fatal("preflight did not retain runtime ownership", resources, err)
	}
	close(release)
	select {
	case op := <-done:
		if op.State != "settled_ok" || op.ArtifactHash == "" {
			t.Fatal(op)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("management did not settle")
	}
	if _, err := os.Stat(frozen); !os.IsNotExist(err) {
		t.Fatal("temporary package not removed", err)
	}
}

func TestAppRejectionReleasesOwnerButUnconfirmedToolRetainsIt(t *testing.T) {
	for _, beforeTool := range []bool{true, false} {
		t.Run(map[bool]string{true: "rejected", false: "unknown"}[beforeTool], func(t *testing.T) {
			a, p := appManagement(t)
			r := providers.AppRequest{Action: "launch", AppID: "example.app", Module: map[bool]string{true: "reject", false: "unknown"}[beforeTool]}
			op, err := a.ManageApp(context.Background(), "", "principal", "operation", "device", r)
			if err != nil {
				t.Fatal(err)
			}
			want := "unknown"
			if beforeTool {
				want = "rejected_before_effect"
			}
			if op.State != want {
				t.Fatal(op)
			}
			if _, err := a.ManageApp(context.Background(), "", "principal", "operation", "device", r); err != nil || p.calls() != 1 {
				t.Fatal("failed result replayed", err)
			}
			h, err := a.Acquire(context.Background(), "w", "device", "run", "run")
			if beforeTool && err != nil || !beforeTool && (err == nil || h.HoldID != "") {
				t.Fatal(h, err)
			}
		})
	}
}

func TestAppStartupWithoutOriginalSourceNeverGuessesNoEffect(t *testing.T) {
	for _, state := range []string{"preparing", "dispatching"} {
		t.Run(state, func(t *testing.T) {
			a, p := appManagement(t)
			ctx := context.Background()
			h, err := a.Acquire(ctx, "", "device", "operation", "management")
			if err != nil {
				t.Fatal(err)
			}
			op := contracts.AppOperation{OperationID: "operation", DeviceID: "device", HoldID: h.HoldID, State: state, Action: "launch", PrincipalID: "principal", RequestHash: "hash", EngineInstance: "previous", CreatedAt: store.Now(), UpdatedAt: store.Now()}
			closure := contracts.ResourceClosure{ResourceID: op.OperationID, Kind: "app_operation", OwnerScope: "management", OwnerID: op.OperationID, DeviceID: op.DeviceID, Critical: true, Status: "pending"}
			if err := a.Store.Batch(ctx, []store.Doc{{Kind: "app_operation", ID: op.OperationID, Value: op}, {Kind: "closure", ID: op.OperationID, Value: closure}}, "test.seed", "", nil); err != nil {
				t.Fatal(err)
			}
			if err := a.recoverAppOperations(ctx); err != nil {
				t.Fatal(err)
			}
			got, err := a.AppOperation(ctx, "", op.OperationID)
			if err != nil || p.calls() != 0 {
				t.Fatal(got, err)
			}
			live, err := a.Store.LiveRuntimeResources(ctx)
			if got.State != "unknown" || got.Resolution != "unresolved" || err != nil || len(live) != 2 {
				t.Fatal(got, live, err)
			}
			if err := a.recoverAppOperations(ctx); err != nil {
				t.Fatal("second startup was not idempotent", err)
			}
		})
	}
	a, p := appManagement(t)
	op, err := a.ManageApp(context.Background(), "", "principal", "missing", "device", providers.AppRequest{Action: "install", Artifact: "/missing.apk"})
	if err != nil || op.State != "rejected_before_effect" || p.calls() != 0 {
		t.Fatal(op, err)
	}
}

func TestAppArtifactRejectsPipeAndWorkspaceEscape(t *testing.T) {
	a, _ := appManagement(t)
	ctx := context.Background()
	pipe := filepath.Join(t.TempDir(), "stream.apk")
	if err := syscall.Mkfifo(pipe, 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, cleanup, err := a.freezeAppArtifact(ctx, "", "android", pipe, filepath.Join(t.TempDir(), "frozen.apk")); err == nil {
		cleanup()
		t.Fatal("FIFO accepted")
	}
	root, external := t.TempDir(), filepath.Join(t.TempDir(), "example.apk")
	if err := os.WriteFile(external, []byte("package"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Root: root}); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, filepath.Join(root, "escape.apk")); err != nil {
		t.Fatal(err)
	}
	if _, _, _, cleanup, err := a.freezeAppArtifact(ctx, "w", "android", "escape.apk", filepath.Join(t.TempDir(), "frozen.apk")); err == nil || err.Error() != "APP_ARTIFACT_OUTSIDE_WORKSPACE" {
		cleanup()
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "local.apk"), []byte("local package"), 0600); err != nil {
		t.Fatal(err)
	}
	frozen, hash, _, cleanup, err := a.freezeAppArtifact(ctx, "w", "android", "local.apk", filepath.Join(t.TempDir(), "frozen.apk"))
	defer cleanup()
	if err != nil || hash == "" {
		t.Fatal("scoped package rejected", err)
	}
	raw, err := os.ReadFile(frozen)
	if err != nil || string(raw) != "local package" {
		t.Fatal("scoped package changed", err)
	}
}

func TestFrozenArtifactConflictDoesNotGrantDeletion(t *testing.T) {
	for _, symlink := range []bool{false, true} {
		name := "regular"
		if symlink {
			name = "symlink"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			original := filepath.Join(root, "original.apk")
			destination := filepath.Join(root, "frozen.apk")
			if err := os.WriteFile(original, []byte("original bytes"), 0600); err != nil {
				t.Fatal(err)
			}
			if symlink {
				if err := os.Symlink(original, destination); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.WriteFile(destination, []byte("prior owner"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			input, err := os.Open(original)
			if err != nil {
				t.Fatal(err)
			}
			defer input.Close()
			_, _, created, err := copyFrozenAppArtifact(context.Background(), input, destination)
			if err == nil || created {
				t.Fatal("conflict granted creation/deletion authority", created, err)
			}
			raw, err := os.ReadFile(destination)
			if err != nil {
				t.Fatal(err)
			}
			expected := "prior owner"
			if symlink {
				expected = "original bytes"
			}
			if string(raw) != expected {
				t.Fatal("conflicting bytes changed")
			}
		})
	}
}

func TestAppArtifactRecoveryRequiresPersistedOwnedBytes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "original.hap")
	raw := []byte("owned package")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	source := appSourceRecord{Artifact: path, ArtifactState: "creating"}
	if err := removeAppArtifact(source); err == nil {
		t.Fatal("creating intent inferred exclusive creation")
	}
	if after, err := os.ReadFile(path); err != nil || string(after) != string(raw) {
		t.Fatal("uncertain material removed", err)
	}
	hash, err := providers.ArtifactHash(path)
	if err != nil {
		t.Fatal(err)
	}
	source.ArtifactState, source.ArtifactHash, source.ArtifactSize = "ready", hash, int64(len(raw))
	if err := os.WriteFile(path, []byte("other package"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := removeAppArtifact(source); err == nil {
		t.Fatal("changed package removed under old ownership")
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := removeAppArtifact(source); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("proven owned material retained", err)
	}
}
