package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"

	"github.com/vilox-io/vilox-device/providers"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/agentloop"
	"github.com/vilox-io/vilox/engine/internal/authz"
	"github.com/vilox-io/vilox/engine/internal/casepkg"
	"github.com/vilox-io/vilox/engine/internal/netplane"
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
			workspaces[index] = withAutomationScopes(projectWorkspaceExampleVersion(workspaces[index]))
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
		if _, changingAgent := x["agentDisabled"]; changingAgent && !p.IsOperator() {
			return nil, errors.New("HUMAN_REQUIRED")
		}
		target := str(x, "workspaceId")
		if target == "" {
			target = ws
		}
		s.mutation.Lock()
		w, err := s.mutateWorkspaceLocked(ctx, target, func(w *contracts.Workspace) error {
			return s.applyWorkspaceUpdate(ctx, p, w, x)
		})
		// Stop the old turns before another update can re-enable the workspace.
		// A tool finishing its own workspace mutation needs this same lock.
		var finish func() error
		if err == nil && x["agentDisabled"] == true {
			finish = s.agentService(p, r.RequestID).StopWorkspace(ctx, target)
		}
		s.mutation.Unlock()
		if finish != nil {
			err = finish()
		}
		if err != nil {
			return nil, err
		}
		if x["environment"] != nil {
			if err := s.Net.ReloadScene(target); err != nil {
				return nil, err
			}
		}
		return withAutomationScopes(w), nil
	case "workspace.setDataScope":
		// The contract marks this method human-only and rpc enforces it before
		// dispatch; the operator check stays here as the handler-level boundary
		// for internal dispatch paths that bypass rpc.
		if !p.IsOperator() {
			return nil, errors.New("HUMAN_REQUIRED")
		}
		w, err := s.mutateWorkspace(ctx, ws, func(w *contracts.Workspace) error {
			return setWorkspaceDataScope(w, x)
		})
		if err != nil {
			return nil, err
		}
		return withAutomationScopes(projectWorkspaceExampleVersion(w)), nil
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}

// Mutations start from the current row, never from a plugin or UI snapshot.
// Extension selection also writes this row outside mutation, so condition the
// update on the store revision just read, as the selection writer does.
func (s *Server) mutateWorkspace(ctx context.Context, id string, change func(*contracts.Workspace) error) (contracts.Workspace, error) {
	s.mutation.Lock()
	defer s.mutation.Unlock()
	return s.mutateWorkspaceLocked(ctx, id, change)
}

func (s *Server) mutateWorkspaceLocked(ctx context.Context, id string, change func(*contracts.Workspace) error) (contracts.Workspace, error) {
	var w contracts.Workspace
	revision, err := s.Store.GetInWorkspace(ctx, "workspace", id, id, &w)
	if err != nil {
		return contracts.Workspace{}, err
	}
	if err := change(&w); err != nil {
		return contracts.Workspace{}, err
	}
	if err := validateWorkspace(w); err != nil {
		return contracts.Workspace{}, err
	}
	err = s.Store.Batch(ctx, []store.Doc{{
		Kind: "workspace", ID: id, Workspace: id, Value: w, Expected: &revision,
	}}, "workspace.updated", id, nil)
	if errors.Is(err, store.ErrConflict) {
		return contracts.Workspace{}, errors.New("WORKSPACE_CHANGED")
	}
	return w, err
}

func (s *Server) applyWorkspaceUpdate(ctx context.Context, p authz.Principal, w *contracts.Workspace, x map[string]any) error {
	if x["applications"] != nil {
		return errors.New("APPLICATION_CHANGE_REQUIRED: use applicationChange.before and after")
	}
	if raw := x["expectedPrimary"]; raw != nil {
		before, err := decodeParams[contracts.Application](raw)
		if err != nil {
			return err
		}
		if before.ID != w.AppID || before.Name != w.Name || !maps.Equal(before.Targets, w.Apps) {
			return errors.New("APPLICATION_CHANGED")
		}
	}
	if x["name"] != nil {
		w.Name = str(x, "name")
	}
	if x["appId"] != nil {
		w.AppID = str(x, "appId")
	}
	if raw := x["apps"]; raw != nil {
		apps, err := decodeParams[map[string]string](raw)
		if err != nil {
			return err
		}
		w.Apps = apps
	}
	if raw := x["applicationChange"]; raw != nil {
		if err := changeAdditionalApplication(w, raw); err != nil {
			return err
		}
	}
	if raw := x["environment"]; raw != nil {
		value, err := decodeParams[contracts.NetworkEnvironment](raw)
		if err != nil {
			return err
		}
		w.NetworkEnvironment = &value
		w.NetworkEnvironmentSelection = contracts.NetworkEnvironmentSelection{}
	}
	if raw := x["failureReplay"]; raw != nil {
		value, err := decodeParams[contracts.FailureReplayConfig](raw)
		if err != nil {
			return err
		}
		if value.WindowSeconds == 0 {
			if w.FailureReplay.WindowSeconds > 0 {
				value.WindowSeconds = w.FailureReplay.WindowSeconds
			} else {
				value.WindowSeconds = 12
			}
		}
		if value.WindowSeconds < 3 || value.WindowSeconds > 60 {
			return errors.New("FAILURE_REPLAY_WINDOW_INVALID")
		}
		w.FailureReplay = value
	}
	if raw, exists := x["agentDisabled"]; exists {
		value, ok := raw.(bool)
		if !ok {
			return errors.New("INVALID_METHOD_PARAMETERS")
		}
		w.AgentDisabled = value
	}
	if isLabWorkspace(*w) {
		state, err := s.loadLabWorkspaceState(ctx, p, w.WorkspaceID)
		if err != nil {
			return err
		}
		if err := validateLabWorkspaceUpdate(x, state.record.Platforms); err != nil {
			return err
		}
		*w, _ = projectLabWorkspace(*w, state.record.Platforms, state.record.Version)
	} else {
		w.ExampleVersion = ""
	}
	if w.Policy["dataScope"] != nil && (x["appId"] != nil || x["applicationChange"] != nil) {
		setScopeEntries(w, remainingScopes(*w, ""))
	}
	return nil
}

func changeAdditionalApplication(w *contracts.Workspace, raw any) error {
	change, err := decodeParams[struct {
		Before *contracts.Application
		After  *contracts.Application
	}](raw)
	if err != nil {
		return err
	}
	if change.Before == nil {
		if change.After == nil {
			return errors.New("APPLICATION_CHANGE_REQUIRED")
		}
		w.Applications = append(w.Applications, *change.After)
		return nil
	}
	index := slices.IndexFunc(w.Applications, func(app contracts.Application) bool {
		return app.ID == change.Before.ID
	})
	if index < 0 {
		return fmt.Errorf("APPLICATION_NOT_FOUND: %s", change.Before.ID)
	}
	if !reflect.DeepEqual(w.Applications[index], *change.Before) {
		return fmt.Errorf("APPLICATION_CHANGED: %s", change.Before.ID)
	}
	if change.After == nil {
		w.Applications = slices.Delete(w.Applications, index, index+1)
	} else {
		w.Applications[index] = *change.After
	}
	return nil
}

// workspaceDataScopeEntry is one operator-declared resettable test scope.
// Engine writes packages, backendOrigins and the environment binding itself
// from the current workspace record; callers never supply them.
type workspaceDataScopeEntry struct {
	AppID                       string                                `json:"appId"`
	Packages                    map[string]string                     `json:"packages"`
	BackendOrigins              []string                              `json:"backendOrigins"`
	NetworkEnvironmentSelection contracts.NetworkEnvironmentSelection `json:"networkEnvironmentSelection,omitempty,omitzero"`
	NetworkEnvironmentDigest    string                                `json:"networkEnvironmentDigest,omitempty"`
}

// Change one application without renewing another application's stale scope.
// CLI callers can also explicitly replace or clear the entire selection.
func setWorkspaceDataScope(w *contracts.Workspace, x map[string]any) error {
	invalid := errors.New("WORKSPACE_DATA_SCOPE_PARAMS_INVALID")
	if len(x) != 1 {
		return invalid
	}
	var entries []any
	var reviewed []map[string]any
	switch {
	case x["application"] != nil:
		change := object(x, "application")
		id := str(change, "appId")
		enabled, ok := change["enabled"].(bool)
		if id == "" || !ok || (!enabled && len(change) != 2) || (enabled && len(change) != 3) {
			return invalid
		}
		entries = remainingScopes(*w, id)
		if enabled {
			reviewed = append(reviewed, change)
		}
	case x["applications"] != nil:
		var err error
		reviewed, err = decodeParams[[]map[string]any](x["applications"])
		if err != nil || len(reviewed) == 0 {
			return invalid
		}
		for _, item := range reviewed {
			if len(item) != 2 {
				return invalid
			}
		}
	case x["clear"] == true:
	default:
		return invalid
	}
	for _, item := range reviewed {
		appID, fingerprint := str(item, "appId"), str(item, "fingerprint")
		if appID == "" || fingerprint == "" {
			return invalid
		}
		entry, found := workspaceDataScopeSnapshot(*w, appID)
		if !found {
			return fmt.Errorf("APPLICATION_NOT_FOUND: application %q is not configured in this workspace", appID)
		}
		if dataScopeFingerprint(entry) != fingerprint {
			return fmt.Errorf("WORKSPACE_DATA_SCOPE_CHANGED: %s", appID)
		}
		stored, err := decodeParams[map[string]any](entry)
		if err != nil {
			return err
		}
		entries = append(entries, stored)
	}
	setScopeEntries(w, entries)
	return nil
}

func setScopeEntries(w *contracts.Workspace, entries []any) {
	w.Policy = maps.Clone(w.Policy)
	if len(entries) == 0 {
		delete(w.Policy, "dataScope")
		return
	}
	if w.Policy == nil {
		w.Policy = map[string]any{}
	}
	w.Policy["dataScope"] = map[string]any{"resettableTest": entries}
}

// Removing an application also removes its local authorization.
func remainingScopes(w contracts.Workspace, exclude string) []any {
	scope, _ := w.Policy["dataScope"].(map[string]any)
	current, _ := scope["resettableTest"].([]any)
	var kept []any
	for _, raw := range current {
		item, _ := raw.(map[string]any)
		id := str(item, "appId")
		if _, found := workspaceApplicationTargets(w, id); found && id != exclude {
			kept = append(kept, raw)
		}
	}
	return kept
}

// Old rows can contain null maps or retired evidence settings. Project a
// copy so reading a workspace never rewrites its stored configuration.
func workspaceObjects(w contracts.Workspace) contracts.Workspace {
	if w.Apps == nil {
		w.Apps = map[string]string{}
	}
	w.Evidence = map[string]any{}
	return w
}

// Project the same declaration check used for action dispatch. The projection
// never enters the persisted workspace or a portable workspace manifest.
func withAutomationScopes(w contracts.Workspace) contracts.Workspace {
	w.AutomationScopes = nil
	scope, _ := w.Policy["dataScope"].(map[string]any)
	entries, _ := scope["resettableTest"].([]any)
	declared := make(map[string]workspaceDataScopeEntry, len(entries))
	for _, raw := range entries {
		if entry, err := decodeWorkspaceDataScopeEntry(raw); err == nil {
			declared[entry.AppID] = entry
		}
	}
	project := func(id string) {
		current, found := workspaceDataScopeSnapshot(w, id)
		if !found {
			return
		}
		scope := contracts.AutomationScope{AppID: id, Fingerprint: dataScopeFingerprint(current)}
		if entry, ok := declared[id]; ok {
			scope.Status = "stale"
			if dataScopeEntriesEqual(entry, current) {
				scope.Status = "active"
			}
		}
		w.AutomationScopes = append(w.AutomationScopes, scope)
	}
	project(w.AppID)
	for _, app := range w.Applications {
		project(app.ID)
	}
	return workspaceObjects(w)
}

// workspaceDataScopeSnapshot computes the binding for one logical app from
// the workspace record alone. Packages are the verbatim platform mappings,
// backendOrigins the verbatim declared origins. A network environment is
// represented by a digest of the effective environment, plus the selection
// when it came from a plugin, so later resolution sees any routing, override
// or trust change as a mismatch without copying possibly sensitive values
// into the policy.
func workspaceDataScopeSnapshot(w contracts.Workspace, appID string) (workspaceDataScopeEntry, bool) {
	targets, found := workspaceApplicationTargets(w, appID)
	if !found {
		return workspaceDataScopeEntry{}, false
	}
	packages := maps.Clone(targets)
	if packages == nil {
		packages = map[string]string{}
	}
	entry := workspaceDataScopeEntry{
		AppID:          appID,
		Packages:       packages,
		BackendOrigins: slices.Clone(w.BackendOrigins),
	}
	if entry.BackendOrigins == nil {
		entry.BackendOrigins = []string{}
	}
	if w.NetworkEnvironment != nil {
		raw, err := json.Marshal(*w.NetworkEnvironment)
		if err != nil {
			return workspaceDataScopeEntry{}, false
		}
		sum := sha256.Sum256(raw)
		entry.NetworkEnvironmentSelection = w.NetworkEnvironmentSelection
		entry.NetworkEnvironmentDigest = "sha256:" + hex.EncodeToString(sum[:])
	}
	return entry, true
}

// resolveWorkspaceDataScope reads the stored declaration for appID and
// reports whether the workspace still computes the exact same snapshot. A
// missing or malformed declaration, a removed app and any package, origin or
// environment drift all fail closed: nothing here can widen a stored scope.
func resolveWorkspaceDataScope(w contracts.Workspace, appID string) (entry workspaceDataScopeEntry, found, matched bool, err error) {
	raw, exists := w.Policy["dataScope"]
	if !exists {
		return entry, false, false, nil
	}
	scope, ok := raw.(map[string]any)
	if !ok {
		return entry, false, false, errors.New("INVALID_DATA_SCOPE_POLICY")
	}
	list, ok := scope["resettableTest"].([]any)
	if !ok {
		return entry, false, false, errors.New("INVALID_DATA_SCOPE_POLICY")
	}
	for _, item := range list {
		decoded, decodeErr := decodeWorkspaceDataScopeEntry(item)
		if decodeErr != nil {
			return entry, false, false, errors.New("INVALID_DATA_SCOPE_POLICY")
		}
		if decoded.AppID != appID {
			continue
		}
		current, computed := workspaceDataScopeSnapshot(w, appID)
		if !computed {
			return decoded, true, false, nil
		}
		return decoded, true, dataScopeEntriesEqual(decoded, current), nil
	}
	return entry, false, false, nil
}

// dataScopeEntriesEqual compares snapshots after normalizing both through
// JSON, so stored values (always decoded from JSON) and freshly computed ones
// agree on empty slices, empty maps and struct representation.
func dataScopeEntriesEqual(a, b workspaceDataScopeEntry) bool {
	return reflect.DeepEqual(normalizeDataScopeEntry(a), normalizeDataScopeEntry(b))
}

func normalizeDataScopeEntry(entry workspaceDataScopeEntry) workspaceDataScopeEntry {
	raw, err := json.Marshal(entry)
	if err != nil {
		return workspaceDataScopeEntry{}
	}
	var normalized workspaceDataScopeEntry
	if err := json.Unmarshal(raw, &normalized); err != nil {
		return workspaceDataScopeEntry{}
	}
	return normalized
}

func decodeWorkspaceDataScopeEntry(item any) (workspaceDataScopeEntry, error) {
	var entry workspaceDataScopeEntry
	raw, err := json.Marshal(item)
	if err != nil {
		return entry, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&entry); err != nil {
		return entry, err
	}
	return entry, nil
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
	w = workspaceObjects(w)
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
	if err := validateWorkspacePolicy(w); err != nil {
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

func validateWorkspacePolicy(w contracts.Workspace) error {
	policy := w.Policy
	if value, exists := policy["systemDialogs"]; exists {
		mode, ok := value.(string)
		if !ok || mode != "accept" && mode != "manual" {
			return errors.New("INVALID_SYSTEM_DIALOGS_POLICY")
		}
	}
	return validateWorkspaceDataScope(w)
}

// validateWorkspaceDataScope validates the operator-declared data scope. The
// shape is strict because Engine itself writes the snapshots: a foreign
// packages map, origin list or digest is corruption, not a variant. Snapshot
// values are not compared against the current workspace here — that drift is
// a runtime mismatch resolved per action, and the record must stay readable
// so the operator can clear or redeclare the scope after changing mappings.
func validateWorkspaceDataScope(w contracts.Workspace) error {
	raw, exists := w.Policy["dataScope"]
	if !exists {
		return nil
	}
	invalid := func(detail string) error {
		return fmt.Errorf("INVALID_DATA_SCOPE_POLICY: %s", detail)
	}
	scope, ok := raw.(map[string]any)
	if !ok {
		return invalid("dataScope must be an object")
	}
	for key := range scope {
		if key != "resettableTest" {
			return invalid("unknown key " + key)
		}
	}
	list, exists := scope["resettableTest"]
	if !exists {
		return invalid("resettableTest required")
	}
	entries, ok := list.([]any)
	if !ok || len(entries) == 0 {
		return invalid("resettableTest must be a non-empty array")
	}
	seen := map[string]bool{}
	for index, item := range entries {
		entry, err := decodeWorkspaceDataScopeEntry(item)
		if err != nil {
			return invalid(fmt.Sprintf("entry %d shape invalid", index))
		}
		if !casepkg.ValidApplicationID(entry.AppID) {
			return invalid(fmt.Sprintf("entry %d appId invalid", index))
		}
		if _, found := workspaceApplicationTargets(w, entry.AppID); !found {
			return invalid(fmt.Sprintf("entry %d application %q is not configured in this workspace", index, entry.AppID))
		}
		if seen[entry.AppID] {
			return fmt.Errorf("APPLICATION_DUPLICATE: %s", entry.AppID)
		}
		seen[entry.AppID] = true
		if entry.Packages == nil {
			return invalid(fmt.Sprintf("entry %d packages required", index))
		}
		if len(entry.Packages) == 0 {
			return invalid(fmt.Sprintf("entry %d packages empty", index))
		}
		for platform, target := range entry.Packages {
			name, kind, variant := strings.Cut(platform, ":")
			validKey := (name == "android" || name == "ios" || name == "harmony") &&
				(!variant || kind == "physical" || kind == "simulator")
			if !validKey || !providers.ValidAppID(target) {
				return invalid(fmt.Sprintf("entry %d packages invalid", index))
			}
		}
		if entry.BackendOrigins == nil {
			return invalid(fmt.Sprintf("entry %d backendOrigins required", index))
		}
		for _, origin := range entry.BackendOrigins {
			if strings.TrimSpace(origin) == "" {
				return invalid(fmt.Sprintf("entry %d backendOrigins invalid", index))
			}
		}
		hasSelection := !reflect.DeepEqual(entry.NetworkEnvironmentSelection, contracts.NetworkEnvironmentSelection{})
		hasDigest := entry.NetworkEnvironmentDigest != ""
		if hasSelection && !hasDigest {
			return invalid(fmt.Sprintf("entry %d networkEnvironmentSelection requires digest", index))
		}
		if hasDigest {
			hexDigest, prefixed := strings.CutPrefix(entry.NetworkEnvironmentDigest, "sha256:")
			decoded, err := hex.DecodeString(hexDigest)
			if !prefixed || err != nil || len(decoded) != sha256.Size {
				return invalid(fmt.Sprintf("entry %d networkEnvironmentDigest invalid", index))
			}
		}
	}
	return nil
}
