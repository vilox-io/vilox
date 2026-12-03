package api

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/store"
)

const defaultWorkspaceName = "本机"

func (s *Server) workspaceOperation(ctx context.Context, p authz.Principal, r contracts.APIRequest) (any, error) {
	x := r.Params
	ws := r.WorkspaceID
	switch r.Method {
	case "workspace.files", "workspace.fileRead":
		return s.workspaceFiles(ctx, r)
	case "workspace.list":
		return s.allowedWorkspaces(ctx, p, boolean(x, "includeRetired"))
	case "workspace.create":
		return createWorkspace(ctx, s.Store, x)
	case "workspace.retire":
		targetID := str(x, "targetWorkspaceId")
		if targetID == ws {
			return nil, errors.New("WORKSPACE_RETIRE_SELF")
		}
		if err := p.Require("policy.admin", targetID, true); err != nil {
			return nil, err
		}
		var source, target contracts.Workspace
		sourceRevision, err := s.Store.GetScoped(ctx, "workspace", ws, ws, &source)
		if err != nil {
			return nil, err
		}
		targetRevision, err := s.Store.GetScoped(ctx, "workspace", targetID, targetID, &target)
		if err != nil {
			return nil, err
		}
		if source.WorkspaceID != ws || target.WorkspaceID != targetID {
			return nil, errors.New("WORKSPACE_IDENTITY_MISMATCH")
		}
		return s.Store.RetireWorkspace(ctx, source, sourceRevision, target, targetRevision)
	case "workspace.update":
		s.mutation.Lock()
		defer s.mutation.Unlock()
		w, e := s.workspace(ctx, ws)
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
		if x["allowedApps"] != nil {
			w.AllowedApps, e = decodeParams[map[string][]string](x["allowedApps"])
			if e != nil {
				return nil, e
			}
		}
		if x["devices"] != nil {
			w.Devices, e = decodeParams[map[string]string](x["devices"])
			if e != nil {
				return nil, e
			}
		}
		if x["backendOrigins"] != nil {
			w.BackendOrigins = stringsParam(x, "backendOrigins")
		}
		captureHostsChanged := false
		if x["captureHosts"] != nil {
			w.CaptureHosts, e = decodeParams[[]string](x["captureHosts"])
			if e != nil {
				return nil, e
			}
			if e = netplane.ValidateCaptureHosts(w.CaptureHosts); e != nil {
				return nil, e
			}
			captureHostsChanged = true
		}
		environmentChanged := false
		if raw, exists := x["networkEnvironment"]; exists {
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
		if err := s.Store.Put(ctx, "workspace", ws, ws, w); err != nil {
			return nil, err
		}
		if captureHostsChanged {
			if err := s.Net.SetCaptureHosts(ctx, ws, w.CaptureHosts); err != nil {
				return nil, err
			}
		}
		if environmentChanged {
			if _, err := s.Net.ApplyEnvironment(ctx, ws); err != nil {
				return nil, err
			}
		}
		return w, nil
	case "policy.get":
		w, e := s.workspace(ctx, ws)
		return map[string]any{"policy": w.Policy, "evidence": w.Evidence}, e
	case "policy.update":
		s.mutation.Lock()
		defer s.mutation.Unlock()
		w, e := s.workspace(ctx, ws)
		if e != nil {
			return nil, e
		}
		if x["policy"] != nil {
			w.Policy = object(x, "policy")
		}
		if x["evidence"] != nil {
			w.Evidence = object(x, "evidence")
		}
		if w.Policy["manualMaintenance"] == true {
			return nil, errors.New("UNSUPPORTED_INPUT_OVERRIDE")
		}
		if err := validateWorkspace(w); err != nil {
			return nil, err
		}
		return w, s.Store.Put(ctx, "workspace", ws, ws, w)
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}

func createWorkspace(ctx context.Context, db *store.Store, x map[string]any) (contracts.Workspace, error) {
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
	w := contracts.Workspace{WorkspaceID: store.ID("workspace"), Name: str(x, "name"), Root: root, Apps: apps, AllowedApps: map[string][]string{}, BackendOrigins: stringsParam(x, "backendOrigins"), Policy: map[string]any{"flaky": "strict", "unattendedBorrowManualNet": false, "systemDialogs": "accept", "mcp": map[string]any{"view": true, "device": false, "network": false, "run": false, "freeze": false}, "program": map[string]any{"view": true, "device": false, "network": false, "run": false}}, Evidence: map[string]any{"retentionDays": 90, "maxBytes": "21474836480"}, CreatedAt: store.Now()}
	if raw, exists := x["networkEnvironment"]; exists {
		value, err := decodeParams[contracts.NetworkEnvironment](raw)
		if err != nil {
			return contracts.Workspace{}, err
		}
		w.NetworkEnvironment = &value
	}
	for key, value := range object(x, "evidence") {
		w.Evidence[key] = value
	}
	if err := validateWorkspace(w); err != nil {
		return contracts.Workspace{}, err
	}
	return w, db.Put(ctx, "workspace", w.WorkspaceID, w.WorkspaceID, w)
}

// EnsureDefaultWorkspace gives a new Engine store a usable local workspace
// without duplicating workspace.create's construction and validation rules.
func EnsureDefaultWorkspace(ctx context.Context, db *store.Store) error {
	workspaces, err := db.List(ctx, "workspace", "")
	if err != nil {
		return err
	}
	if len(workspaces) != 0 {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	root := filepath.Join(home, ".vilox", "local")
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	_, err = createWorkspace(ctx, db, map[string]any{
		"name": defaultWorkspaceName,
		"root": root,
		"apps": map[string]any{},
	})
	return err
}

func (s *Server) workspace(ctx context.Context, id string) (contracts.Workspace, error) {
	var workspace contracts.Workspace
	_, err := s.Store.Get(ctx, "workspace", id, &workspace)
	return workspace, err
}

func validateWorkspace(w contracts.Workspace) error {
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
	for key, value := range w.Evidence {
		switch key {
		case "retentionDays":
			n, ok := contracts.JSONInteger(value)
			if !ok || n < 1 || n > 3650 {
				return errors.New("INVALID_RETENTION_DAYS")
			}
		case "maxBytes":
			n, err := strconv.ParseInt(fmt.Sprint(value), 10, 64)
			if err != nil || n < 1 {
				return errors.New("INVALID_RETENTION_MAX_BYTES")
			}
		default:
			return errors.New("EVIDENCE_CONFIG_FIELD_UNKNOWN")
		}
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
	if value, exists := policy["autoDismiss"]; exists {
		rules, ok := value.([]any)
		if !ok || len(rules) > 64 {
			return errors.New("INVALID_AUTO_DISMISS_RULES")
		}
		for _, rule := range rules {
			if contracts.Validate("AutoDismissRule", rule) != nil {
				return errors.New("INVALID_AUTO_DISMISS_RULE")
			}
		}
	}
	return nil
}
