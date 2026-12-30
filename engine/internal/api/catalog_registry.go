package api

import (
	"context"
	"errors"
	"path/filepath"
	"sync"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/authz"
	"github.com/vilox-io/vilox/engine/internal/resources"
)

// Each workspace owns its source configuration, checkout cache and plan lock.
type CatalogRegistry struct {
	root        string
	mu          sync.Mutex
	byWorkspace map[string]*CatalogSources
}

func NewCatalogRegistry(root string) *CatalogRegistry {
	return &CatalogRegistry{root: root, byWorkspace: make(map[string]*CatalogSources)}
}

func (registry *CatalogRegistry) forWorkspace(id string) (*CatalogSources, error) {
	if !filepath.IsLocal(id) || filepath.Base(id) != id || id == "." {
		return nil, errors.New("WORKSPACE_ID_INVALID")
	}
	registry.mu.Lock()
	defer registry.mu.Unlock()
	if sources := registry.byWorkspace[id]; sources != nil {
		return sources, nil
	}
	sources, err := NewCatalogSources(filepath.Join(registry.root, "workspaces", id, "catalog"))
	if err != nil {
		return nil, err
	}
	registry.byWorkspace[id] = sources
	return sources, nil
}

func (registry *CatalogRegistry) Read(ctx context.Context, workspace, sourceID string) (resources.Catalog, error) {
	sources, err := registry.forWorkspace(workspace)
	if err != nil {
		return resources.Catalog{}, err
	}
	return sources.Read(ctx, sourceID)
}

type workspaceCatalog struct {
	*Server
	caller  authz.Principal
	sources *CatalogSources
}

func (s *Server) catalogOperation(ctx context.Context, caller authz.Principal, request contracts.APIRequest) (any, error) {
	sources, err := s.CatalogSources.forWorkspace(request.WorkspaceID)
	if err != nil {
		return nil, err
	}
	sources.operations.Lock()
	defer sources.operations.Unlock()
	if _, err := s.workspace(ctx, request.WorkspaceID); err != nil {
		return nil, err
	}
	return (&workspaceCatalog{Server: s, sources: sources, caller: caller}).dispatchCatalog(ctx, request)
}
