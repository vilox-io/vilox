package api

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/agentloop"
	"github.com/vilox-io/vilox/engine/internal/authz"
	"github.com/vilox-io/vilox/engine/internal/casepkg"
	"github.com/vilox-io/vilox/engine/internal/netplane"
	"github.com/vilox-io/vilox/engine/internal/providers"
	"github.com/vilox-io/vilox/engine/internal/recording"
	"github.com/vilox-io/vilox/engine/internal/store"
)

// managedWorkspaceRoot is the Engine-private parent of every managed
// workspace root. Only workspaces rooted here may ever have their files
// deleted through workspace.remove.
func managedWorkspaceRoot(stateRoot string) string {
	return filepath.Join(stateRoot, "managed")
}

func (s *Server) workspaceOperation(ctx context.Context, p authz.Principal, r contracts.APIRequest) (any, error) {
	x := r.Params
	ws := r.WorkspaceID
	switch r.Method {
	case "workspace.list":
		workspaces, err := s.allowedWorkspaces(ctx, p)
		if err != nil {
			return nil, err
		}
		for index := range workspaces {
			workspaces[index] = projectWorkspaceExampleVersion(workspaces[index])
		}
		return workspaces, nil
	case "workspace.create":
		if _, exists := x["example"]; exists {
			return nil, errors.New("WORKSPACE_EXAMPLE_UNSUPPORTED: workspace.create no longer accepts example; use lab.install to install the managed Lab")
		}
		s.mutation.Lock()
		defer s.mutation.Unlock()
		if str(x, "root") != "" {
			root, err := resolveWorkspaceRoot(str(x, "root"))
			if err != nil {
				return nil, err
			}
			if err := s.checkWorkspaceRootFree(ctx, root, ""); err != nil {
				return nil, err
			}
			return createWorkspace(ctx, s.Store, x)
		}
		if strings.TrimSpace(str(x, "name")) == "" {
			return nil, errors.New("WORKSPACE_NAME_REQUIRED")
		}
		managed := managedWorkspaceRoot(s.Store.Root)
		if err := os.MkdirAll(managed, 0700); err != nil {
			return nil, err
		}
		root, err := os.MkdirTemp(managed, "workspace-")
		if err != nil {
			return nil, err
		}
		created, err := createManagedWorkspace(ctx, s.Store, x, root)
		if err != nil {
			return nil, errors.Join(err, os.RemoveAll(root))
		}
		return created, nil
	case "workspace.reveal":
		w, err := s.workspace(ctx, str(x, "workspaceId"))
		if err != nil {
			return nil, err
		}
		if runtime.GOOS != "darwin" {
			return nil, errors.New("FINDER_UNAVAILABLE")
		}
		info, err := os.Stat(w.Root)
		if err != nil || !info.IsDir() {
			return nil, errors.New("WORKSPACE_ROOT_REQUIRED")
		}
		return nil, exec.CommandContext(ctx, "/usr/bin/open", w.Root).Run()
	case "workspace.preview":
		target := str(x, "workspaceId")
		if target == "" || target != strings.TrimSpace(target) {
			return nil, errors.New("WORKSPACE_ID_INVALID")
		}
		return s.previewWorkspace(ctx, target)
	case "workspace.remove":
		s.mutation.Lock()
		defer s.mutation.Unlock()
		target := str(x, "workspaceId")
		if target == "" || target != strings.TrimSpace(target) {
			return nil, errors.New("WORKSPACE_ID_INVALID")
		}
		workspace, err := s.workspace(ctx, target)
		if err != nil {
			return nil, err
		}
		sources, err := s.CatalogSources.forWorkspace(target)
		if err != nil {
			return nil, err
		}
		sources.operations.Lock()
		defer sources.operations.Unlock()
		deleteFiles := boolean(x, "deleteFiles")
		if deleteFiles && !workspace.Managed {
			return nil, errors.New("WORKSPACE_NOT_MANAGED")
		}
		rows, err := s.Store.List(ctx, "workspace", "")
		if err != nil {
			return nil, err
		}
		if len(rows) <= 1 && workspace.ExampleCase == "" {
			return nil, errors.New("WORKSPACE_LAST")
		}
		busy, err := s.workspaceBusy(ctx, target)
		if err != nil {
			return nil, err
		}
		if busy {
			return nil, errors.New("WORKSPACE_BUSY")
		}
		if deleteFiles {
			if err := checkManagedRoot(s.Store.Root, workspace.Root); err != nil {
				return nil, err
			}
			if err := s.checkWorkspaceRootFree(ctx, workspace.Root, target); err != nil {
				return nil, err
			}
		}
		remove := func() error {
			if s.Authority != nil {
				if err := s.Authority.DetachWorkspacePrepared(ctx, target); err != nil {
					return err
				}
			}
			// The managed root is renamed aside before registration changes.
			// Any failure before commit renames it back, so the workspace is
			// left fully intact; only a committed removal deletes the staging
			// directory. If the final delete fails, the files stay next to the
			// managed parent rather than ever surfacing as a live workspace
			// again, and the caller sees both outcomes.
			staged := ""
			if deleteFiles {
				staging, err := os.MkdirTemp(managedWorkspaceRoot(s.Store.Root), "removing-")
				if err != nil {
					return err
				}
				if err := os.Remove(staging); err != nil {
					return err
				}
				if err := os.Rename(workspace.Root, staging); err != nil {
					return errors.Join(errors.New("WORKSPACE_FILES_DELETE_FAILED"), err)
				}
				staged = staging
			}
			restore := func(err error) error {
				if staged == "" {
					return err
				}
				if renameErr := os.Rename(staged, workspace.Root); renameErr != nil {
					return errors.Join(err, errors.New("WORKSPACE_FILES_RESTORE_FAILED"), renameErr)
				}
				return err
			}
			if err := s.Store.DeleteWorkspace(ctx, target); err != nil {
				return restore(err)
			}
			s.CatalogSources.mu.Lock()
			delete(s.CatalogSources.byWorkspace, target)
			s.CatalogSources.mu.Unlock()
			catalogErr := os.RemoveAll(sources.stateRoot)
			if s.Net != nil {
				s.Net.ReleaseWorkspace(target)
			}
			if staged != "" {
				if err := os.RemoveAll(staged); err != nil {
					return errors.Join(errors.New("WORKSPACE_FILES_DELETE_FAILED"), err)
				}
			}
			return catalogErr
		}
		if s.Orchestrator != nil {
			err = s.Orchestrator.RemoveWorkspaceExclusive(target, remove)
		} else {
			err = remove()
		}
		if err != nil {
			return nil, err
		}
		return map[string]any{"workspaceId": target}, nil
	case "workspace.update":
		s.mutation.Lock()
		defer s.mutation.Unlock()
		target := str(x, "workspaceId")
		if target == "" {
			target = ws
		}
		w, e := s.storedWorkspace(ctx, target)
		if e != nil {
			return nil, e
		}
		labWorkspace := isLabWorkspace(w)
		var labEntries map[string]labInstalledPlatform
		labVersion := ""
		if labWorkspace {
			state, err := s.loadLabWorkspaceState(ctx, p, target)
			if err != nil {
				return nil, err
			}
			if err := validateLabWorkspaceUpdate(x, state.platforms); err != nil {
				return nil, err
			}
			labEntries = state.platforms
			if state.recordFound {
				labVersion = state.record.Version
			}
		}
		if x["name"] != nil {
			w.Name = str(x, "name")
		}
		if x["appId"] != nil {
			w.AppID = str(x, "appId")
		}
		if x["applications"] != nil {
			w.Applications, e = decodeParams[[]contracts.Application](x["applications"])
			if e != nil {
				return nil, e
			}
		}
		if x["apps"] != nil {
			w.Apps, e = decodeParams[map[string]string](x["apps"])
			if e != nil {
				return nil, e
			}
		}
		environmentChanged := false
		if raw, exists := x["environment"]; exists {
			value, err := decodeParams[contracts.NetworkEnvironment](raw)
			if err != nil {
				return nil, err
			}
			w.NetworkEnvironment = &value
			w.NetworkEnvironmentSelection = contracts.NetworkEnvironmentSelection{}
			environmentChanged = true
		}
		if labWorkspace {
			w, _ = projectLabWorkspace(w, labEntries, labVersion)
		} else {
			w.ExampleVersion = ""
		}
		if err := validateWorkspace(w); err != nil {
			return nil, err
		}
		if err := s.Store.Put(ctx, "workspace", target, target, w); err != nil {
			return nil, err
		}
		if environmentChanged {
			if _, err := s.Net.ApplyEnvironment(ctx, target); err != nil {
				return nil, err
			}
		}
		return w, nil
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}

func isLabWorkspace(workspace contracts.Workspace) bool {
	return workspace.Managed && workspace.ExampleCase != ""
}

func validateLabWorkspaceUpdate(x map[string]any, entries map[string]labInstalledPlatform) error {
	managed := errors.New("LAB_APPLICATION_MANAGED: managed Lab application ID and platform mappings are owned by lab.install")
	if raw, exists := x["appId"]; exists && raw != nil {
		appID, ok := raw.(string)
		if !ok || appID != labApplicationID {
			return managed
		}
	}
	if raw, exists := x["apps"]; exists && raw != nil {
		apps, err := decodeParams[map[string]string](raw)
		if err != nil {
			return err
		}
		for _, platform := range labPlatformOrder {
			entry, installed := entries[platform]
			value, present := apps[platform]
			if installed {
				if !present || value != entry.AppID {
					return managed
				}
				continue
			}
			if present && strings.TrimSpace(value) != "" {
				return managed
			}
		}
	}
	return nil
}

// resolveWorkspaceRoot canonicalizes a caller-supplied external workspace
// root. Every registered root is stored in this symlink-resolved form so
// overlap checks compare real locations.
func resolveWorkspaceRoot(given string) (string, error) {
	root, err := filepath.EvalSymlinks(given)
	if err != nil {
		return "", err
	}
	return filepath.Abs(root)
}

// checkManagedRoot proves a workspace root is a real directory directly under
// the Engine's managed parent. Both sides are compared symlink-resolved,
// since the state root itself may live behind a symlinked home path. Only
// such roots may ever be deleted through workspace.remove: anything else
// could escape the Engine-private tree or follow a planted symlink.
func checkManagedRoot(stateRoot, root string) error {
	root = filepath.Clean(root)
	if filepath.Base(root) == "." || filepath.Base(root) == ".." {
		return errors.New("WORKSPACE_ROOT_INVALID")
	}
	managed, err := filepath.EvalSymlinks(managedWorkspaceRoot(stateRoot))
	if err != nil {
		return err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(root))
	if err != nil {
		return err
	}
	if parent != managed {
		return errors.New("WORKSPACE_ROOT_INVALID")
	}
	info, err := os.Lstat(root)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("WORKSPACE_ROOT_INVALID")
	}
	return nil
}

// checkWorkspaceRootFree rejects a root that overlaps any other registered
// workspace in either direction. An external root containing a managed
// workspace would escape the guarantee that only Engine-owned files are ever
// deleted, and nested roots double-count every preview byte.
func (s *Server) checkWorkspaceRootFree(ctx context.Context, root, excludeWorkspace string) error {
	rows, err := s.Store.List(ctx, "workspace", "")
	if err != nil {
		return err
	}
	for _, raw := range rows {
		var other contracts.Workspace
		if err := contracts.DecodeJSON(raw, &other); err != nil {
			return err
		}
		if other.WorkspaceID == excludeWorkspace || other.Root == "" {
			continue
		}
		if workspaceRootsOverlap(root, other.Root) {
			return errors.New("WORKSPACE_ROOT_OVERLAP: " + other.WorkspaceID)
		}
	}
	return nil
}

func workspaceRootsOverlap(a, b string) bool {
	if a == b {
		return true
	}
	inside := func(child, parent string) bool {
		relative, err := filepath.Rel(parent, child)
		return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
	}
	return inside(a, b) || inside(b, a)
}

func createWorkspace(ctx context.Context, db *store.Store, x map[string]any) (contracts.Workspace, error) {
	root, e := resolveWorkspaceRoot(str(x, "root"))
	if e != nil {
		return contracts.Workspace{}, e
	}
	info, e := os.Stat(root)
	if e != nil || !info.IsDir() {
		return contracts.Workspace{}, errors.New("WORKSPACE_ROOT_REQUIRED")
	}
	return putWorkspace(ctx, db, x, root, false, "")
}

// createManagedWorkspace registers a workspace whose files live entirely
// inside the Engine's managed parent. root must be an already-created direct
// child of <store>/managed; workspace transfer unpacks archives there and
// calls this to publish them. The root is validated against symlink escape
// but never modified here: provisioning its content is the caller's job.
func createManagedWorkspace(ctx context.Context, db *store.Store, x map[string]any, root string) (contracts.Workspace, error) {
	if err := checkManagedRoot(db.Root, root); err != nil {
		return contracts.Workspace{}, err
	}
	// The stored root uses the same symlink-resolved form as external roots,
	// so overlap checks, preview walks and the remove-time rename all address
	// one canonical location.
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return contracts.Workspace{}, err
	}
	root = resolved
	return putWorkspace(ctx, db, x, root, true, "")
}

func putWorkspace(ctx context.Context, db *store.Store, x map[string]any, root string, managed bool, exampleCase string) (contracts.Workspace, error) {
	return putWorkspaceWithVersion(ctx, db, x, root, managed, exampleCase, "")
}

func putWorkspaceWithVersion(ctx context.Context, db *store.Store, x map[string]any, root string, managed bool, exampleCase, exampleVersion string) (contracts.Workspace, error) {
	apps, e := decodeParams[map[string]string](x["apps"])
	if e != nil {
		return contracts.Workspace{}, e
	}
	w := contracts.Workspace{
		WorkspaceID:    store.ID("workspace"),
		AppID:          str(x, "appId"),
		Name:           str(x, "name"),
		Root:           root,
		Managed:        managed,
		Apps:           apps,
		ExampleCase:    exampleCase,
		ExampleVersion: exampleVersion,
		AllowedApps:    map[string][]string{},
		BackendOrigins: stringsParam(x, "backendOrigins"),
		Policy: map[string]any{
			"systemDialogs": "accept",
			"mcp":           map[string]any{"view": true, "device": false, "network": false, "run": false},
			"program":       map[string]any{"view": true, "device": false, "network": false, "run": false},
		},
		CreatedAt: store.Now(),
	}
	if raw, exists := x["applications"]; exists {
		w.Applications, e = decodeParams[[]contracts.Application](raw)
		if e != nil {
			return contracts.Workspace{}, e
		}
	}
	if raw, exists := x["captureHosts"]; exists {
		hosts, err := decodeParams[[]string](raw)
		if err != nil {
			return contracts.Workspace{}, err
		}
		w.CaptureHosts = hosts
	}
	if raw, exists := x["policy"]; exists {
		policy, err := decodeParams[map[string]any](raw)
		if err != nil {
			return contracts.Workspace{}, err
		}
		if value, ok := policy["systemDialogs"]; ok {
			w.Policy["systemDialogs"] = value
		}
	}
	if raw, exists := x["devices"]; exists {
		devices, err := decodeParams[map[string]string](raw)
		if err != nil {
			return contracts.Workspace{}, err
		}
		w.Devices = devices
	}
	if raw, exists := x["allowedApps"]; exists {
		allowed, err := decodeParams[map[string][]string](raw)
		if err != nil {
			return contracts.Workspace{}, err
		}
		if allowed != nil {
			w.AllowedApps = allowed
		}
	}
	if raw, exists := x["networkEnvironment"]; exists {
		value, err := decodeParams[contracts.NetworkEnvironment](raw)
		if err != nil {
			return contracts.Workspace{}, err
		}
		w.NetworkEnvironment = &value
	}
	if err := validateWorkspace(w); err != nil {
		return contracts.Workspace{}, err
	}
	return w, db.Put(ctx, "workspace", w.WorkspaceID, w.WorkspaceID, w)
}

func (s *Server) workspace(ctx context.Context, id string) (contracts.Workspace, error) {
	workspace, err := s.storedWorkspace(ctx, id)
	if err != nil {
		return workspace, err
	}
	return projectWorkspaceExampleVersion(workspace), nil
}

func (s *Server) storedWorkspace(ctx context.Context, id string) (contracts.Workspace, error) {
	var workspace contracts.Workspace
	_, err := s.Store.Get(ctx, "workspace", id, &workspace)
	return workspace, err
}

// Managed deletion includes the entire directory. For external projects count
// only the Vilox files, excluding application sources and build dependencies.
func (s *Server) previewWorkspace(ctx context.Context, id string) (map[string]any, error) {
	workspace, err := s.workspace(ctx, id)
	if err != nil {
		return nil, err
	}
	var cases, mocks, runs, bytesCount int64
	root, err := os.OpenRoot(workspace.Root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		defer root.Close()
		err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if name == "." || entry.Type()&os.ModeSymlink != 0 {
				return nil
			}
			inRuns := strings.HasPrefix(name, "runs/")
			inMocks := strings.HasPrefix(name, "mocks/")
			if entry.IsDir() {
				if !workspace.Managed && !inRuns && !inMocks && (entry.Name() == "node_modules" || strings.HasPrefix(entry.Name(), ".")) {
					return fs.SkipDir
				}
				if filepath.Dir(name) == "runs" && !strings.HasPrefix(entry.Name(), ".") {
					runs++
				}
				return nil
			}
			isCase := !inRuns && strings.HasSuffix(name, ".vilox.ts") && !strings.Contains("/"+name, "/.") && !strings.Contains("/"+name, "/node_modules/")
			if isCase {
				cases++
			}
			if inMocks && strings.HasSuffix(name, ".mock.json") {
				mocks++
			}
			if workspace.Managed || inRuns || inMocks || isCase || name == "vilox.config.ts" {
				info, err := entry.Info()
				if err != nil {
					return err
				}
				if info.Mode().IsRegular() {
					bytesCount += info.Size()
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	busy, err := s.workspaceBusy(ctx, id)
	if err != nil {
		return nil, err
	}
	var flows int64
	if s.Net != nil {
		flows = s.Net.WorkspaceFlowCount(id)
	}
	return map[string]any{
		"workspaceId": id,
		"root":        workspace.Root,
		"managed":     workspace.Managed,
		"cases":       cases,
		"mocks":       mocks,
		"runs":        runs,
		"flows":       flows,
		"bytes":       bytesCount,
		"busy":        busy,
	}, nil
}

// workspaceBusy reports whether any live subsystem still uses the workspace.
// Removal refuses exactly these states, so the preview exposes them upfront.
func (s *Server) workspaceBusy(ctx context.Context, id string) (bool, error) {
	busy, err := s.workspaceBusyWithoutRuns(ctx, id)
	if err != nil || busy {
		return busy, err
	}
	if s.Orchestrator != nil && s.Orchestrator.WorkspaceBusy(id) {
		return true, nil
	}
	return false, nil
}

func (s *Server) workspaceBusyWithoutRuns(ctx context.Context, id string) (bool, error) {
	agents, err := s.Store.List(ctx, "agent_session", id)
	if err != nil {
		return false, err
	}
	toolSession := agentloop.ToolSessionID(ctx)
	for _, raw := range agents {
		var session agentloop.Session
		if err := contracts.DecodeJSON(raw, &session); err != nil {
			return false, err
		}
		if toolSession != "" && session.ID == toolSession {
			continue
		}
		if session.Status != agentloop.StatusDone && session.Status != agentloop.StatusFailed && session.Status != agentloop.StatusCancelled {
			return true, nil
		}
	}
	if s.Net != nil && s.Net.WorkspaceBusy(id) || recording.Default.WorkspaceActive(id) {
		return true, nil
	}
	return false, nil
}

func validateWorkspace(w contracts.Workspace) error {
	if w.AppID != "" && !casepkg.ValidApplicationID(w.AppID) {
		return errors.New("APPLICATION_ID_INVALID")
	}
	seen := map[string]bool{w.AppID: true}
	for _, app := range w.Applications {
		if !casepkg.ValidApplicationID(app.ID) || strings.TrimSpace(app.Name) == "" || len(app.Targets) == 0 {
			return errors.New("APPLICATION_DECLARATION_INVALID")
		}
		if seen[app.ID] {
			return fmt.Errorf("APPLICATION_DUPLICATE: %s", app.ID)
		}
		seen[app.ID] = true
		for key, target := range app.Targets {
			platform, kind, variant := strings.Cut(key, ":")
			if (platform != "android" && platform != "ios" && platform != "harmony") ||
				(variant && kind != "physical" && kind != "simulator") || !providers.ValidAppID(target) {
				return fmt.Errorf("APPLICATION_TARGET_INVALID: %s/%s", app.ID, key)
			}
		}
	}
	for platform, app := range w.Apps {
		if !providers.ValidAppID(app) {
			return fmt.Errorf("APP_ID_INVALID: %s", platform)
		}
	}
	if err := validateWorkspacePolicy(w.Policy); err != nil {
		return err
	}
	if w.NetworkEnvironment != nil {
		if err := netplane.ValidateNetworkEnvironment(*w.NetworkEnvironment); err != nil {
			return err
		}
	}
	if err := netplane.ValidateCaptureHosts(w.CaptureHosts); err != nil {
		return err
	}
	if w.WorkspaceID == "" {
		return errors.New("WORKSPACE_REQUIRED")
	}
	return nil
}

func validateWorkspacePolicy(policy map[string]any) error {
	if value, exists := policy["systemDialogs"]; exists {
		mode, ok := value.(string)
		if !ok || mode != "accept" && mode != "manual" {
			return errors.New("INVALID_SYSTEM_DIALOGS_POLICY")
		}
	}
	return nil
}
