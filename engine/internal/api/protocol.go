package api

import (
	"context"
	"errors"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/protocolsource"
)

func (s *Server) contextOperation(ctx context.Context, r contracts.APIRequest) (any, error) {
	if s.Protocol == nil {
		return nil, errors.New("PROTOCOL_SOURCE_MANAGER_UNAVAILABLE")
	}
	x := r.Params
	switch r.Method {
	case "context.sources":
		values, err := s.Protocol.SourcesForWorkspace(ctx, r.WorkspaceID)
		if err != nil {
			return nil, err
		}
		result := make([]map[string]any, 0, len(values))
		for _, value := range values {
			item := map[string]any{"id": value.ID, "kind": value.Kind, "plugin": value.Plugin, "name": value.Name}
			if value.Repository != "" {
				item["repository"] = value.Repository
			}
			if value.Commit != "" {
				item["commit"] = value.Commit
				item["fallback"] = value.Fallback
			}
			result = append(result, item)
		}
		return result, nil
	case "context.search":
		commit, err := s.contextCommit(ctx, r.WorkspaceID, x)
		if err != nil {
			return nil, err
		}
		values, err := s.Protocol.Search(ctx, r.WorkspaceID, str(x, "query"), stringsParam(x, "kinds"), stringsParam(x, "sources"), commit)
		if err != nil {
			return nil, err
		}
		return values, nil
	case "context.read":
		commit, err := s.contextCommit(ctx, r.WorkspaceID, x)
		if err != nil {
			return nil, err
		}
		value, err := s.Protocol.Read(ctx, r.WorkspaceID, str(x, "ref"), commit, str(x, "pluginId"))
		if err != nil {
			return nil, err
		}
		return value, nil
	case "context.publish":
		url, err := s.Protocol.Publish(ctx, r.WorkspaceID, str(x, "pluginId"), protocolsource.PublishInput{Title: str(x, "title"), Body: str(x, "body"), Source: str(x, "source"), Ref: str(x, "ref"), Tags: stringsParam(x, "tags")}, boolean(x, "confirm"), str(x, "expectedVersion"))
		if err != nil {
			return nil, err
		}
		return map[string]any{"url": url}, nil
	}
	return nil, errors.New("UNKNOWN_METHOD")
}

func (s *Server) contextCommit(ctx context.Context, workspace string, params map[string]any) (string, error) {
	app := object(params, "app")
	if app == nil {
		return "", nil
	}
	resolved, err := s.Protocol.Resolve(ctx, protocolsource.App{
		Platform: str(app, "platform"),
		Source:   str(app, "source"),
		Build:    str(app, "build"),
		Commit:   str(app, "commit"), Workspace: workspace,
	})
	if err != nil {
		return "", err
	}
	source := str(app, "source")
	if refSource, _, ok := strings.Cut(str(params, "ref"), ":"); ok {
		if commit, mapped := resolved.Commits[refSource]; mapped {
			return commit, nil
		}
	}
	return resolved.Commits[source], nil
}
