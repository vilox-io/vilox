package api

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/agentloop"
	"github.com/vilox-io/vilox/engine/internal/authz"
	"github.com/vilox-io/vilox/engine/internal/client"
	"github.com/vilox-io/vilox/engine/internal/netplane"
	"github.com/vilox-io/vilox/engine/internal/providers"
	"github.com/vilox-io/vilox/engine/internal/recording"
	"github.com/vilox-io/vilox/engine/internal/store"
)

const defaultWorkspaceName = "本机"

func (s *Server) workspaceOperation(ctx context.Context, p authz.Principal, r contracts.APIRequest) (any, error) {
	x := r.Params
	ws := r.WorkspaceID
	switch r.Method {
	case "workspace.list":
		return s.allowedWorkspaces(ctx, p)
	case "workspace.create":
		return createWorkspace(ctx, s.Store, x, "")
	case "workspace.remove":
		s.mutation.Lock()
		defer s.mutation.Unlock()
		s.CatalogSources.operations.Lock()
		defer s.CatalogSources.operations.Unlock()
		target := str(x, "workspaceId")
		if target == "" || target != strings.TrimSpace(target) {
			return nil, errors.New("WORKSPACE_ID_INVALID")
		}
		if _, err := s.workspace(ctx, target); err != nil {
			return nil, err
		}
		rows, err := s.Store.List(ctx, "workspace", "")
		if err != nil {
			return nil, err
		}
		if len(rows) <= 1 {
			return nil, errors.New("WORKSPACE_LAST")
		}
		agents, err := s.Store.List(ctx, "agent_session", target)
		if err != nil {
			return nil, err
		}
		for _, raw := range agents {
			var session agentloop.Session
			if err = contracts.DecodeJSON(raw, &session); err != nil {
				return nil, err
			}
			if session.Status != agentloop.StatusDone && session.Status != agentloop.StatusFailed && session.Status != agentloop.StatusCancelled {
				return nil, errors.New("WORKSPACE_BUSY")
			}
		}
		if s.Net != nil && s.Net.WorkspaceBusy(target) ||
			recording.Default.WorkspaceActive(target) {
			return nil, errors.New("WORKSPACE_BUSY")
		}
		remove := func() error {
			if s.Authority != nil {
				if err := s.Authority.DetachWorkspacePrepared(ctx, target); err != nil {
					return err
				}
			}
			previousCaseSource, err := s.CatalogSources.UnbindWorkspace(target)
			if err != nil {
				return err
			}
			if err := s.Store.DeleteWorkspace(ctx, target); err != nil {
				if previousCaseSource != "" {
					return errors.Join(err, s.CatalogSources.SetCaseSource(target, previousCaseSource))
				}
				return err
			}
			return nil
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
		w, e := s.workspace(ctx, target)
		if e != nil {
			return nil, e
		}
		if x["name"] != nil {
			w.Name = str(x, "name")
		}
		if x["apps"] != nil {
			w.Apps, e = decodeParams[map[string]string](x["apps"])
			if e != nil {
				return nil, e
			}
		}
		if x["plugins"] != nil {
			w.Plugins = stringsParam(x, "plugins")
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

func createWorkspace(ctx context.Context, db *store.Store, x map[string]any, exampleCase string) (contracts.Workspace, error) {
	root, e := filepath.EvalSymlinks(str(x, "root"))
	if e != nil {
		return contracts.Workspace{}, e
	}
	info, e := os.Stat(root)
	if e != nil || !info.IsDir() {
		return contracts.Workspace{}, errors.New("WORKSPACE_ROOT_REQUIRED")
	}
	apps, e := decodeParams[map[string]string](x["apps"])
	if e != nil {
		return contracts.Workspace{}, e
	}
	w := contracts.Workspace{
		WorkspaceID:    store.ID("workspace"),
		Name:           str(x, "name"),
		Root:           root,
		Apps:           apps,
		ExampleCase:    exampleCase,
		AllowedApps:    map[string][]string{},
		BackendOrigins: stringsParam(x, "backendOrigins"),
		Policy: map[string]any{
			"systemDialogs": "accept",
			"mcp":           map[string]any{"view": true, "device": false, "network": false, "run": false},
			"program":       map[string]any{"view": true, "device": false, "network": false, "run": false},
		},
		CreatedAt: store.Now(),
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

// EnsureDefaultWorkspace gives a new Engine store a usable local workspace
// without duplicating workspace.create's construction and validation rules.
func EnsureDefaultWorkspace(ctx context.Context, db *store.Store, payloadDir string) error {
	workspaces, err := db.List(ctx, "workspace", "")
	if err != nil {
		return err
	}
	if len(workspaces) != 0 {
		return nil
	}
	if payloadDir != "" {
		created, err := ensureExampleWorkspace(ctx, db, payloadDir)
		if err != nil || created {
			return err
		}
	}
	// A custom state store owns its default workspace. Otherwise its startup
	// retention pass could delete run archives in the normal Engine's workspace.
	root := filepath.Join(db.Root, "local")
	if db.Root == client.DefaultRoot() {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		root = filepath.Join(home, ".vilox", "local")
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	_, err = createWorkspace(ctx, db, map[string]any{
		"name": defaultWorkspaceName,
		"root": root,
		"apps": map[string]any{},
	}, "")
	return err
}

func (s *Server) workspace(ctx context.Context, id string) (contracts.Workspace, error) {
	var workspace contracts.Workspace
	_, err := s.Store.Get(ctx, "workspace", id, &workspace)
	return workspace, err
}

func validateWorkspace(w contracts.Workspace) error {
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
