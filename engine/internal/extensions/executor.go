package extensions

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/store"
)

// Executor is the restricted runtime for verified plugin execution. It carries
// only what version verification, credential and settings resolution, and
// process execution need. Installation, catalog, build and publish operations
// stay on Manager.
type Executor struct {
	Processes             *ProcessPool
	WorkspaceID           string
	ExpectedPackageDigest string
	Root                  string
	Kind                  string
	WorkspaceStore        *store.Store
	Env                   func(ctx context.Context) (map[string]string, error)
}

// Executor returns the restricted execution runtime for this manager.
func (m Manager) Executor() Executor {
	return Executor{
		Processes:             m.Processes,
		WorkspaceID:           m.WorkspaceID,
		ExpectedPackageDigest: m.ExpectedPackageDigest,
		Root:                  m.Root,
		Kind:                  m.Kind,
		WorkspaceStore:        m.WorkspaceStore,
		Env:                   m.Env,
	}
}

func pluginsDirectory(root string) string { return filepath.Join(root, "plugins") }

// VerifiedVersion checks the package selected by a workspace or archived run
// before its declarations are used and again at the process boundary.
// Only unversioned commands use the registry's active selection.
func (e Executor) VerifiedVersion(id, selected string) (Installed, error) {
	values, lock, err := (Manager{Root: e.Root}).lockedRegistry()
	if err != nil {
		return Installed{}, err
	}
	defer unlock(lock)
	return e.verifiedVersion(values, id, selected)
}

// Lists and direct execution use the same checks under the registry lock.
func (e Executor) verifiedVersion(values map[string]registration, id, selected string) (Installed, error) {
	r, ok := values[id]
	if !ok {
		return Installed{}, errors.New("PLUGIN_NOT_INSTALLED")
	}
	if e.Kind != "" && r.Kind != e.Kind {
		return Installed{}, errors.New("PLUGIN_KIND_NOT_ALLOWED")
	}
	if selected == "" {
		if !r.Enabled {
			return Installed{}, errors.New("PLUGIN_DISABLED")
		}
		selected = r.Version
	} else if _, exists := r.Versions[selected]; !exists {
		return Installed{}, errors.New("PLUGIN_NOT_INSTALLED")
	}
	p, err := (Manager{Root: e.Root}).installedVersion(id, r, selected)
	if err != nil {
		return Installed{}, fmt.Errorf("PLUGIN_PACKAGE_UNAVAILABLE: %s@%s: %w", id, selected, err)
	}
	if e.ExpectedPackageDigest != "" && p.PackageDigest != e.ExpectedPackageDigest {
		return Installed{}, errors.New("PLUGIN_PACKAGE_DIGEST_MISMATCH")
	}
	if !ProtocolCompatible(contracts.ProtocolVersion, p.MinProtocol) {
		return Installed{}, errors.New("PLUGIN_PROTOCOL_INCOMPATIBLE")
	}
	if err = verifyPackageIntegrity(p.Directory, p.PackageDigest); err != nil {
		return Installed{}, err
	}
	return p, nil
}

func (e Executor) settingsEnvironment(ctx context.Context, plugin Installed) (string, error) {
	return Manager{WorkspaceID: e.WorkspaceID, WorkspaceStore: e.WorkspaceStore}.settingsEnvironment(ctx, plugin)
}
