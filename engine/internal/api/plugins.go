package api

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"unicode/utf8"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/extensions"
)

// Package management covers every installed extension. Asset and template
// operations acquire only testing contributions; CLI execution remains separate.
func (s *Server) pluginOperation(ctx context.Context, r contracts.APIRequest) (any, error) {
	m := extensions.Manager{Root: s.Store.Root}
	x := r.Params
	switch r.Method {
	case "plugin.deviceBridges":
		return s.deviceBridgeCatalog()
	case "plugin.list":
		return m.List()
	case "plugin.install":
		return m.Install(ctx, str(x, "source"), append(contracts.CommandNamespaces(), "test", "doctor", "record", "inspect"))
	case "plugin.enable":
		return m.Enable(str(x, "id"), boolean(x, "enabled"))
	case "plugin.remove":
		err := m.Remove(str(x, "id"))
		return map[string]any{"removed": err == nil, "id": str(x, "id")}, err
	case "plugin.readAsset", "plugin.copyAsset":
		p, release, err := (extensions.Manager{Root: s.Store.Root, Kind: "testing"}).Acquire(str(x, "id"), str(x, "version"))
		if err != nil {
			return nil, err
		}
		defer release()
		for _, a := range p.Assets {
			if a.ID != str(x, "asset") {
				continue
			}
			file, err := os.Open(filepath.Join(p.Directory, a.Path))
			if err != nil {
				return nil, err
			}
			defer file.Close()
			if r.Method == "plugin.readAsset" {
				body, err := io.ReadAll(io.LimitReader(file, 4<<20+1))
				if err != nil {
					return nil, err
				}
				if len(body) > 4<<20 {
					return nil, errors.New("PLUGIN_ASSET_PREVIEW_TOO_LARGE")
				}
				if !utf8.Valid(body) {
					return nil, errors.New("PLUGIN_ASSET_BINARY")
				}
				return map[string]any{"asset": a, "content": string(body)}, nil
			}
			target := str(x, "target")
			if !extensions.RelativePath(target) {
				return nil, errors.New("PLUGIN_ASSET_TARGET_INVALID")
			}
			workspace, err := s.workspace(ctx, r.WorkspaceID)
			if err != nil {
				return nil, err
			}
			root, err := os.OpenRoot(workspace.Root)
			if err != nil {
				return nil, err
			}
			defer root.Close()
			if err = root.MkdirAll(filepath.Dir(target), 0700); err != nil {
				return nil, err
			}
			out, err := root.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return nil, err
			}
			var count int64
			if content, exists := x["content"]; exists {
				var written int
				written, err = io.WriteString(out, content.(string))
				count = int64(written)
			} else {
				count, err = io.Copy(out, file)
			}
			err = errors.Join(err, out.Close())
			if err != nil {
				_ = root.Remove(target)
				return nil, err
			}
			return map[string]any{"path": target, "bytes": count}, nil
		}
		return nil, errors.New("PLUGIN_ASSET_NOT_FOUND")
	case "plugin.createCase":
		p, release, err := (extensions.Manager{Root: s.Store.Root, Kind: "testing"}).Acquire(str(x, "id"), str(x, "version"))
		if err != nil {
			return nil, err
		}
		defer release()
		for _, template := range p.Templates {
			if template.ID != str(x, "template") {
				continue
			}
			data, err := os.ReadFile(filepath.Join(p.Directory, template.Source))
			if err != nil {
				return nil, err
			}
			title := str(x, "title")
			if title == "" {
				title = template.Title
			}
			return s.Orchestrator.SaveDraft(ctx, r.WorkspaceID, "", title, string(data), template.SourceKind, template.MockScopes, nil)
		}
		return nil, errors.New("PLUGIN_TEMPLATE_NOT_FOUND")
	}
	return nil, errors.New("UNKNOWN_METHOD")
}

func (s *Server) deviceBridgeCatalog() ([]contracts.AppSDKBridge, error) {
	values, err := (extensions.Manager{Root: s.Store.Root, Kind: "cli"}).List()
	if err != nil {
		return nil, err
	}
	out := []contracts.AppSDKBridge{}
	for _, plugin := range values {
		for _, bridge := range plugin.DeviceBridges {
			out = append(out, contracts.AppSDKBridge{PluginID: plugin.ID, PluginVersion: plugin.Version, BridgeID: bridge.ID, Title: plugin.Name + " / " + bridge.ID, DevicePort: int64(bridge.DevicePort), Enabled: plugin.Enabled, Problem: plugin.Problem})
		}
	}
	return out, nil
}
