package extensions

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"syscall"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/store"
)

type Manager struct {
	WorkspaceID           string
	ExpectedPackageDigest string
	Root                  string
	Kind                  string
	WorkspaceStore        *store.Store
	Env                   func(ctx context.Context) (map[string]string, error)
	CompileProgress       func(entryID, phase, detail string)
}
type registration struct {
	Version string `json:"version"`
	Enabled bool   `json:"enabled"`
	Kind    string `json:"kind"`
	Command string `json:"command,omitempty"`

	Versions map[string]versionRegistration `json:"versions,omitempty"`
}
type versionRegistration struct {
	SourceDigest  string `json:"sourceDigest,omitempty"`
	PackageDigest string `json:"packageDigest,omitempty"`
	Kind          string `json:"kind"`
	Command       string `json:"command,omitempty"`
}

func (m Manager) directory() string { return filepath.Join(m.Root, "plugins") }
func (m Manager) lock() (*os.File, error) {
	if err := os.MkdirAll(m.directory(), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(m.directory(), ".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
func unlock(f *os.File) { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); _ = f.Close() }

func (m Manager) registry() (map[string]registration, error) {
	values := map[string]registration{}
	b, err := os.ReadFile(filepath.Join(m.directory(), "installed.json"))
	if errors.Is(err, os.ErrNotExist) {
		return values, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(b, &values); err != nil {
		return nil, err
	}
	return values, nil
}

func (m Manager) save(values map[string]registration) error {
	b, err := json.MarshalIndent(values, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(m.directory(), ".registry-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(m.directory(), "installed.json"))
}

func (m Manager) installed(id string, r registration) (Installed, error) {
	return m.installedVersion(id, r, r.Version)
}

func (m Manager) installedVersion(id string, r registration, selected string) (Installed, error) {
	v, ok := r.Versions[selected]
	if !identifier.MatchString(id) || !version.MatchString(selected) || !ok || v.Kind != "cli" {
		return Installed{}, errors.New("PLUGIN_REGISTRY_INVALID")
	}
	dir := filepath.Join(m.directory(), "packages", id, selected)
	manifest, err := ReadManifest(dir)
	if err != nil {
		return Installed{}, err
	}
	if manifest.ID != id || manifest.Version != selected || manifest.Kind != v.Kind || manifest.Command != v.Command {
		return Installed{}, errors.New("PLUGIN_REGISTRY_INVALID")
	}
	if v.PackageDigest == "" {
		return Installed{}, errors.New("PLUGIN_PACKAGE_UNAVAILABLE")
	}
	installed := Installed{
		Manifest:      manifest,
		SourceDigest:  v.SourceDigest,
		PackageDigest: v.PackageDigest,
		Enabled:       r.Version == selected && r.Enabled,
		Directory:     dir,
	}
	return installed, nil
}

func (m Manager) List() ([]Installed, error) {
	if _, err := os.Stat(m.directory()); errors.Is(err, os.ErrNotExist) {
		return []Installed{}, nil
	} else if err != nil {
		return nil, err
	}
	lock, err := m.lock()
	if err != nil {
		return nil, err
	}
	defer unlock(lock)
	values, err := m.registry()
	if err != nil {
		return nil, err
	}
	result := []Installed{}
	for id, r := range values {
		if m.Kind != "" && r.Kind != m.Kind {
			continue
		}
		p, err := m.installed(id, r)
		if err != nil {
			if !identifier.MatchString(id) || !version.MatchString(r.Version) || r.Kind != "cli" {
				return nil, errors.New("PLUGIN_REGISTRY_INVALID")
			}
			v := r.Versions[r.Version]
			p = Installed{
				Manifest:      Manifest{ID: id, Name: id, Version: r.Version, Kind: r.Kind, Command: r.Command},
				SourceDigest:  v.SourceDigest,
				PackageDigest: v.PackageDigest,
				Enabled:       r.Enabled,
				Directory:     filepath.Join(m.directory(), "packages", id, r.Version),
				Problem:       err.Error(),
			}
		}
		if m.Kind == "" || p.Kind == m.Kind {
			result = append(result, p)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result, nil
}

// Install accepts an unpacked local package or a ZIP with its manifest at root.
// Versions are immutable; replacing the active version never rewrites old assets.
func (m Manager) Install(ctx context.Context, source string, reserved []string) (Installed, error) {
	return m.install(ctx, source, reserved, "", true)
}

func (m Manager) install(ctx context.Context, source string, reserved []string, sourceDigest string, activate bool) (Installed, error) {
	if err := os.MkdirAll(m.directory(), 0700); err != nil {
		return Installed{}, err
	}
	temp, err := os.MkdirTemp(m.directory(), ".install-")
	if err != nil {
		return Installed{}, err
	}
	defer os.RemoveAll(temp)
	info, err := os.Stat(source)
	if err != nil {
		return Installed{}, err
	}
	if info.IsDir() {
		err = copyDirectory(ctx, source, temp)
	} else {
		err = extract(ctx, source, temp)
	}
	if err != nil {
		return Installed{}, err
	}
	p, err := ReadManifest(temp)
	if err != nil {
		return Installed{}, err
	}
	if !ProtocolCompatible(contracts.ProtocolVersion, p.MinProtocol) {
		return Installed{}, errors.New("PLUGIN_PROTOCOL_INCOMPATIBLE")
	}
	if m.Kind != "" && p.Kind != m.Kind {
		return Installed{}, errors.New("PLUGIN_KIND_NOT_ALLOWED")
	}
	for _, name := range reserved {
		if p.Command == name && p.Kind == "cli" {
			return Installed{}, errors.New("PLUGIN_COMMAND_RESERVED")
		}
	}
	packageDigest, err := packageHash(temp)
	if err != nil {
		return Installed{}, err
	}
	lock, err := m.lock()
	if err != nil {
		return Installed{}, err
	}
	defer unlock(lock)
	values, err := m.registry()
	if err != nil {
		return Installed{}, err
	}
	if current, ok := values[p.ID]; ok {
		if existing, exists := current.Versions[p.Version]; exists {
			if existing.PackageDigest == "" {
				return Installed{}, fmt.Errorf("PLUGIN_PACKAGE_UNAVAILABLE: %s@%s: %w", p.ID, p.Version, errors.New("PLUGIN_PACKAGE_UNAVAILABLE"))
			}
			if existing.PackageDigest != packageDigest {
				return Installed{}, errors.New("PLUGIN_VERSION_CONTENT_CONFLICT")
			}
			installed, err := m.installedVersion(p.ID, current, p.Version)
			if err != nil {
				return Installed{}, fmt.Errorf("PLUGIN_PACKAGE_UNAVAILABLE: %s@%s: %w", p.ID, p.Version, err)
			}
			if err := verifyPackageIntegrity(installed.Directory, installed.PackageDigest); err != nil {
				return Installed{}, err
			}
			if activate && !installed.Enabled {
				current.Version, current.Enabled = p.Version, true
				current.Kind, current.Command = p.Kind, p.Command
				values[p.ID] = current
				if err := m.save(values); err != nil {
					return Installed{}, err
				}
				installed.Enabled = true
			}
			return installed, nil
		}
	}
	contributions := []Installed{{Manifest: p}}
	for id, r := range values {
		for installedVersion, metadata := range r.Versions {
			if id == p.ID || metadata.Command != p.Command {
				continue
			}
			installed, err := m.installedVersion(id, r, installedVersion)
			if err != nil {
				return Installed{}, fmt.Errorf("PLUGIN_PACKAGE_UNAVAILABLE: %s@%s: %w", id, installedVersion, err)
			}
			if id != p.ID && p.Kind == "cli" && installed.Command == p.Command {
				contributions = append(contributions, installed)
			}
		}
	}
	if p.Kind == "cli" {
		if _, err = CLICommandOwners(contributions, p.Command); err != nil {
			return Installed{}, err
		}
	}
	destination := filepath.Join(m.directory(), "packages", p.ID, p.Version)
	if _, err = os.Stat(destination); err == nil {
		return Installed{}, errors.New("PLUGIN_VERSION_ALREADY_INSTALLED")
	} else if !errors.Is(err, os.ErrNotExist) {
		return Installed{}, err
	}
	if err = os.MkdirAll(filepath.Dir(destination), 0700); err != nil {
		return Installed{}, err
	}
	if err = os.Rename(temp, destination); err != nil {
		return Installed{}, err
	}
	current := values[p.ID]
	if current.Versions == nil {
		current.Versions = map[string]versionRegistration{}
	}
	// Catalog installs stage immutable packages. Only an explicit global
	// install may switch the version used outside the target workspace.
	if activate || current.Version == "" {
		current.Version, current.Enabled = p.Version, activate
		current.Kind, current.Command = p.Kind, p.Command
	}
	current.Versions[p.Version] = versionRegistration{
		SourceDigest:  sourceDigest,
		PackageDigest: packageDigest,
		Kind:          p.Kind,
		Command:       p.Command,
	}
	values[p.ID] = current
	if err = m.save(values); err != nil {
		return Installed{}, errors.Join(err, os.RemoveAll(destination))
	}
	return Installed{
		Manifest:      p,
		SourceDigest:  sourceDigest,
		PackageDigest: packageDigest,
		Enabled:       activate,
		Directory:     destination,
	}, nil
}

func (m Manager) Enable(id string, enabled bool) (Installed, error) {
	lock, err := m.lock()
	if err != nil {
		return Installed{}, err
	}
	defer unlock(lock)
	values, err := m.registry()
	if err != nil {
		return Installed{}, err
	}
	r, ok := values[id]
	if !ok {
		return Installed{}, errors.New("PLUGIN_NOT_INSTALLED")
	}
	p, err := m.installed(id, r)
	if err != nil {
		return Installed{}, err
	}
	if m.Kind != "" && p.Kind != m.Kind {
		return Installed{}, errors.New("PLUGIN_KIND_NOT_ALLOWED")
	}
	r.Enabled = enabled
	values[id] = r
	if err = m.save(values); err != nil {
		return Installed{}, err
	}
	p.Enabled = enabled
	return p, nil
}

func (m Manager) Versions(id string) ([]Installed, error) {
	lock, err := m.lock()
	if err != nil {
		return nil, err
	}
	defer unlock(lock)
	values, err := m.registry()
	if err != nil {
		return nil, err
	}
	r, ok := values[id]
	if !ok {
		return nil, errors.New("PLUGIN_NOT_INSTALLED")
	}
	result := make([]Installed, 0, len(r.Versions))
	for selected := range r.Versions {
		installed, err := m.installedVersion(id, r, selected)
		if err != nil {
			return nil, fmt.Errorf("PLUGIN_PACKAGE_UNAVAILABLE: %s@%s: %w", id, selected, err)
		}
		result = append(result, installed)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Version < result[j].Version })
	return result, nil
}

// Acquire selects the active version and leases it under the registry lock.
// Removal cannot unlink the selected package between lookup and lease creation.
func (m Manager) Acquire(id string) (Installed, func(), error) {
	return m.acquireVersion(id, "", true)
}

func (m Manager) acquireVersion(id, selected string, activeOnly bool) (Installed, func(), error) {
	lock, err := m.lock()
	if err != nil {
		return Installed{}, nil, err
	}
	defer unlock(lock)
	values, err := m.registry()
	if err != nil {
		return Installed{}, nil, err
	}
	r, ok := values[id]
	if !ok {
		return Installed{}, nil, errors.New("PLUGIN_NOT_INSTALLED")
	}
	if m.Kind != "" && r.Kind != m.Kind {
		return Installed{}, nil, errors.New("PLUGIN_KIND_NOT_ALLOWED")
	}
	if selected == "" {
		selected = r.Version
	}
	if activeOnly && (!r.Enabled || selected != r.Version) {
		return Installed{}, nil, errors.New("PLUGIN_DISABLED")
	}
	p, err := m.installedVersion(id, r, selected)
	if err != nil {
		return Installed{}, nil, errors.New("PLUGIN_PACKAGE_UNAVAILABLE")
	}
	if m.ExpectedPackageDigest != "" && p.PackageDigest != m.ExpectedPackageDigest {
		return Installed{}, nil, errors.New("PLUGIN_PACKAGE_DIGEST_MISMATCH")
	}
	if !ProtocolCompatible(contracts.ProtocolVersion, p.MinProtocol) {
		return Installed{}, nil, errors.New("PLUGIN_PROTOCOL_INCOMPATIBLE")
	}
	f, err := os.OpenFile(filepath.Join(p.Directory, ".lease"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return Installed{}, nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_SH); err != nil {
		f.Close()
		return Installed{}, nil, err
	}
	if err = verifyPackageIntegrity(p.Directory, p.PackageDigest); err != nil {
		unlock(f)
		return Installed{}, nil, err
	}
	return p, func() { unlock(f) }, nil
}

// Remove deletes only package-owned versions after all readers have released
// them. User project cases, Mock edits and reports are stored elsewhere.
func (m Manager) Remove(id string) error {
	lock, err := m.lock()
	if err != nil {
		return err
	}
	defer unlock(lock)
	values, err := m.registry()
	if err != nil {
		return err
	}
	r, ok := values[id]
	if !ok {
		return errors.New("PLUGIN_NOT_INSTALLED")
	}
	if !identifier.MatchString(id) || !version.MatchString(r.Version) {
		return errors.New("PLUGIN_REGISTRY_INVALID")
	}
	if m.Kind != "" && r.Kind != m.Kind {
		return errors.New("PLUGIN_KIND_NOT_ALLOWED")
	}
	if err := m.checkPluginReferences(context.Background(), id); err != nil {
		return err
	}
	parent := filepath.Join(m.directory(), "packages", id)
	versions, err := os.ReadDir(parent)
	if err != nil {
		return err
	}
	leases := []*os.File{}
	defer func() {
		for _, f := range leases {
			unlock(f)
		}
	}()
	for _, entry := range versions {
		if !entry.IsDir() {
			continue
		}
		f, err := os.OpenFile(filepath.Join(parent, entry.Name(), ".lease"), os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			return err
		}
		if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			f.Close()
			return errors.New("PLUGIN_BUSY")
		}
		leases = append(leases, f)
	}
	delete(values, id)
	if err = m.save(values); err != nil {
		return err
	}
	return os.RemoveAll(parent)
}

const packageBytes = 512 << 20

func copyDirectory(ctx context.Context, source, target string) error {
	var size int64
	return filepath.WalkDir(source, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if !RelativePath(rel) {
			return errors.New("PLUGIN_PATH_INVALID")
		}
		if entry.IsDir() {
			return os.MkdirAll(filepath.Join(target, rel), 0700)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("PLUGIN_REGULAR_FILE_REQUIRED")
		}
		size += info.Size()
		if size > packageBytes {
			return errors.New("PLUGIN_PACKAGE_TOO_LARGE")
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		return copyFile(filepath.Join(target, rel), f, info.Mode())
	})
}
func copyFile(path string, in io.Reader, mode fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600|mode&0111)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, in)
	return errors.Join(err, f.Close())
}
func extract(ctx context.Context, source, target string) error {
	r, err := zip.OpenReader(source)
	if err != nil {
		return err
	}
	defer r.Close()
	var size uint64
	for _, f := range r.File {
		if err = ctx.Err(); err != nil {
			return err
		}
		path := filepath.FromSlash(f.Name)
		if f.FileInfo().IsDir() {
			continue
		}
		if !RelativePath(path) || !f.Mode().IsRegular() {
			return errors.New("PLUGIN_PATH_INVALID")
		}
		size += f.UncompressedSize64
		if size > packageBytes {
			return errors.New("PLUGIN_PACKAGE_TOO_LARGE")
		}
		in, err := f.Open()
		if err != nil {
			return err
		}
		err = errors.Join(copyFile(filepath.Join(target, path), io.LimitReader(in, packageBytes+1), f.Mode()), in.Close())
		if err != nil {
			return err
		}
	}
	return nil
}
