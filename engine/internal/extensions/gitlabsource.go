package extensions

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"dev.vilox/engine/internal/casepkg"
)

const (
	CatalogHostAgents     = "agents"
	CatalogHostClaudeCode = "claude-code"
)

type GitLabSource struct {
	ID        string
	Name      string
	Kind      string
	URL       string
	Ref       string
	CacheRoot string
	mutex     sync.Mutex
}

type GitLabSnapshot struct {
	SourceID string
	Root     string
	Revision string
}

type gitLabMarketplaceManifest struct {
	Name        string                    `json:"name"`
	Version     string                    `json:"version"`
	Description string                    `json:"description"`
	Plugins     []gitLabMarketplacePlugin `json:"plugins"`
}

type gitLabMarketplacePlugin struct {
	Name        string          `json:"name"`
	Source      json.RawMessage `json:"source"`
	Description string          `json:"description"`
	Category    string          `json:"category"`
	Version     string          `json:"version"`
}

type gitLabMarketplaceSource struct {
	Source string `json:"source"`
	Path   string `json:"path"`
}

type gitLabManifestLocation struct {
	Host string
	Path string
}

var gitLabManifestLocations = []gitLabManifestLocation{
	{Host: CatalogHostClaudeCode, Path: ".claude-plugin/marketplace.json"},
	{Host: CatalogHostAgents, Path: ".agents/plugins/marketplace.json"},
}

var errCatalogPackageOutsideRoot = errors.New("CATALOG_PACKAGE_OUTSIDE_SOURCE")

func NewGitLabSource(id, name, kind, repository, ref, cacheRoot string) (*GitLabSource, error) {
	source := &GitLabSource{
		ID:        strings.TrimSpace(id),
		Name:      strings.TrimSpace(name),
		Kind:      strings.TrimSpace(kind),
		URL:       strings.TrimSpace(repository),
		Ref:       strings.TrimSpace(ref),
		CacheRoot: strings.TrimSpace(cacheRoot),
	}
	if source.Name == "" {
		source.Name = source.ID
	}
	if err := source.validate(); err != nil {
		return nil, err
	}
	return source, nil
}

func (source *GitLabSource) CachePath() string {
	if source == nil {
		return ""
	}
	return filepath.Join(source.CacheRoot, source.ID)
}

func (source *GitLabSource) Read(ctx context.Context) (GitLabSnapshot, []CatalogEntry, error) {
	if source == nil {
		return GitLabSnapshot{}, nil, errors.New("GITLAB_SOURCE_NOT_CONFIGURED")
	}
	source.mutex.Lock()
	defer source.mutex.Unlock()
	if err := source.validate(); err != nil {
		return GitLabSnapshot{}, nil, err
	}
	root, revision, err := source.syncCheckout(ctx)
	if err != nil {
		return GitLabSnapshot{SourceID: source.ID, Root: source.CachePath()}, nil, err
	}
	entries, err := readGitLabCatalog(root, source.ID, source.Kind)
	if err != nil {
		return GitLabSnapshot{SourceID: source.ID, Root: root, Revision: revision}, nil, err
	}
	return GitLabSnapshot{SourceID: source.ID, Root: root, Revision: revision}, entries, nil
}

func (source *GitLabSource) validate() error {
	if source.ID == "" || !identifier.MatchString(source.ID) {
		return errors.New("GITLAB_SOURCE_ID_INVALID")
	}
	if source.Name == "" {
		source.Name = source.ID
	}
	if source.Kind == "" {
		return errors.New("GITLAB_SOURCE_KIND_REQUIRED")
	}
	if source.URL == "" || strings.HasPrefix(source.URL, "-") || strings.ContainsAny(source.URL, "\x00\r\n") {
		return errors.New("GITLAB_SOURCE_REPOSITORY_INVALID")
	}
	if source.Ref == "" || strings.HasPrefix(source.Ref, "-") || strings.ContainsAny(source.Ref, " \t\r\n\x00") {
		return errors.New("GITLAB_SOURCE_REF_INVALID")
	}
	if source.CacheRoot == "" {
		return errors.New("GITLAB_SOURCE_CACHE_ROOT_REQUIRED")
	}
	return nil
}

func (source *GitLabSource) syncCheckout(ctx context.Context) (string, string, error) {
	root := source.CachePath()
	if err := os.MkdirAll(source.CacheRoot, 0700); err != nil {
		return "", "", fmt.Errorf("GITLAB_SOURCE_CACHE_UNAVAILABLE: %w", err)
	}
	info, err := os.Stat(root)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if err := source.clone(ctx, root); err != nil {
			return "", "", err
		}
	case err != nil:
		return "", "", fmt.Errorf("GITLAB_SOURCE_CACHE_UNAVAILABLE: %w", err)
	case !info.IsDir():
		return "", "", errors.New("GITLAB_SOURCE_CACHE_INVALID")
	default:
		gitInfo, err := os.Stat(filepath.Join(root, ".git"))
		if err != nil || gitInfo.IsDir() == false {
			return "", "", errors.New("GITLAB_SOURCE_CACHE_INVALID")
		}
		if err := source.fetch(ctx, root); err != nil {
			return "", "", err
		}
	}
	revision, err := runGit(ctx, "-C", root, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return "", "", fmt.Errorf("GITLAB_SOURCE_REVISION_UNAVAILABLE: %w", err)
	}
	return root, strings.TrimSpace(string(revision)), nil
}

func (source *GitLabSource) clone(ctx context.Context, root string) error {
	parent := filepath.Dir(root)
	temp, err := os.MkdirTemp(parent, "."+source.ID+".clone-*")
	if err != nil {
		return fmt.Errorf("GITLAB_SOURCE_CACHE_UNAVAILABLE: %w", err)
	}
	defer os.RemoveAll(temp)
	target := filepath.Join(temp, "repository")
	if _, err := runGit(ctx, "clone", "--depth=1", "--single-branch", "--branch", source.Ref, "--", source.URL, target); err != nil {
		return fmt.Errorf("GITLAB_SOURCE_CLONE_FAILED: %w", err)
	}
	if err := os.Rename(target, root); err != nil {
		return fmt.Errorf("GITLAB_SOURCE_CACHE_COMMIT_FAILED: %w", err)
	}
	return nil
}

func (source *GitLabSource) fetch(ctx context.Context, root string) error {
	if _, err := runGit(ctx, "-C", root, "remote", "set-url", "origin", source.URL); err != nil {
		return fmt.Errorf("GITLAB_SOURCE_REMOTE_FAILED: %w", err)
	}
	if _, err := runGit(ctx, "-C", root, "fetch", "--depth=1", "--no-tags", "origin", source.Ref); err != nil {
		return fmt.Errorf("GITLAB_SOURCE_FETCH_FAILED: %w", err)
	}
	if _, err := runGit(ctx, "-C", root, "checkout", "--detach", "FETCH_HEAD"); err != nil {
		return fmt.Errorf("GITLAB_SOURCE_CHECKOUT_FAILED: %w", err)
	}
	return nil
}

func runGit(ctx context.Context, args ...string) ([]byte, error) {
	command := exec.CommandContext(ctx, "git", args...)
	command.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %s", err, detail)
	}
	return stdout.Bytes(), nil
}

func readGitLabCatalog(root, sourceID, kind string) ([]CatalogEntry, error) {
	if entries, handled, err := ReadViloxSourceCatalog(root, sourceID, kind); handled {
		return entries, err
	}
	switch kind {
	case "plugin":
		return readGitLabPluginCatalog(root, sourceID)
	case "case":
		return readGitLabCaseCatalog(root, sourceID)
	case "resource":
		return readGitLabResourceCatalog(root, sourceID)
	default:
		return nil, fmt.Errorf("GITLAB_SOURCE_KIND_INVALID: %s", kind)
	}
}

func readGitLabPluginCatalog(root, sourceID string) ([]CatalogEntry, error) {
	entriesByName := map[string]*CatalogEntry{}
	manifestCount := 0
	for _, location := range gitLabManifestLocations {
		manifestPath := filepath.Join(root, filepath.FromSlash(location.Path))
		body, err := os.ReadFile(manifestPath)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("GITLAB_SOURCE_MANIFEST_UNREADABLE: %w", err)
		}
		var manifest gitLabMarketplaceManifest
		if err := json.Unmarshal(body, &manifest); err != nil {
			return nil, fmt.Errorf("GITLAB_SOURCE_MANIFEST_INVALID: %s: %w", location.Path, err)
		}
		manifestCount++
		for _, plugin := range manifest.Plugins {
			entryID := strings.TrimSpace(plugin.Name)
			if !validCatalogEntryID(entryID) {
				return nil, fmt.Errorf("GITLAB_SOURCE_ENTRY_INVALID: %s: %q", location.Path, plugin.Name)
			}
			relativePath, err := marketplacePackagePath(plugin.Source)
			if err != nil {
				return nil, fmt.Errorf("GITLAB_SOURCE_ENTRY_PATH_INVALID: %s: %w", entryID, err)
			}
			entry, ok := entriesByName[entryID]
			if !ok {
				entry = &CatalogEntry{
					CatalogEntryRef: CatalogEntryRef{
						SourceID: sourceID,
						Kind:     "plugin",
						EntryID:  entryID,
					},
					Name: entryID,
				}
				entriesByName[entryID] = entry
			}
			for _, variant := range entry.Variants {
				if variant.Host == location.Host {
					return nil, fmt.Errorf("GITLAB_SOURCE_ENTRY_DUPLICATE: %s/%s", location.Path, entryID)
				}
			}
			if entry.Description == "" {
				entry.Description = plugin.Description
			}
			if entry.Category == "" {
				entry.Category = plugin.Category
			}
			if entry.Version == "" {
				entry.Version = plugin.Version
			}
			packageRoot, packageErr := resolveCatalogPackage(root, relativePath)
			variant := CatalogVariant{
				Host:      location.Host,
				Manifest:  location.Path,
				Directory: relativePath,
			}
			if packageErr != nil {
				if errors.Is(packageErr, errCatalogPackageOutsideRoot) {
					return nil, packageErr
				}
				variant.Unreadable = packageErr.Error()
				entry.Variants = append(entry.Variants, variant)
				continue
			}
			digest, components, scanErr := readCatalogPackage(packageRoot, relativePath)
			if scanErr != nil {
				variant.Unreadable = scanErr.Error()
				entry.Variants = append(entry.Variants, variant)
				continue
			}
			variant.Digest = digest
			entry.Variants = append(entry.Variants, variant)
			entry.Components = append(entry.Components, components...)
		}
	}
	if manifestCount == 0 {
		return nil, errors.New("GITLAB_SOURCE_MANIFEST_NOT_FOUND")
	}
	entries := make([]CatalogEntry, 0, len(entriesByName))
	for _, entry := range entriesByName {
		finalizeCatalogEntry(entry)
		entries = append(entries, *entry)
	}
	sortCatalogEntries(entries)
	return entries, nil
}

func readGitLabCaseCatalog(root, sourceID string) ([]CatalogEntry, error) {
	caseDirs, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("GITLAB_SOURCE_CASE_DIRECTORY_UNREADABLE: %w", err)
	}
	entries := []CatalogEntry{}
	for _, item := range caseDirs {
		if !item.IsDir() || strings.HasPrefix(item.Name(), ".") {
			continue
		}
		if _, statErr := os.Stat(filepath.Join(root, item.Name(), "case.json")); errors.Is(statErr, os.ErrNotExist) {
			continue
		}
		relativeDirectory := filepath.ToSlash(item.Name())
		packageRoot, err := resolveCatalogPackage(root, relativeDirectory)
		if err != nil {
			return nil, err
		}
		manifest, err := casepkg.LoadManifest(packageRoot)
		if err != nil {
			return nil, fmt.Errorf("GITLAB_SOURCE_CASE_INVALID: %s: %w", relativeDirectory, err)
		}
		if manifest.ID != item.Name() {
			return nil, fmt.Errorf("GITLAB_SOURCE_CASE_ID_MISMATCH: %s: %s", relativeDirectory, manifest.ID)
		}
		digest, err := casepkg.ContentDigest(packageRoot)
		if err != nil {
			return nil, fmt.Errorf("GITLAB_SOURCE_CASE_DIGEST_FAILED: %s: %w", relativeDirectory, err)
		}
		components := []CatalogComponent{{
			Kind: casepkg.KindCase,
			Name: casepkg.ManifestName,
			Path: relativeDirectory + "/" + casepkg.ManifestName,
		}}
		for _, file := range manifest.Files {
			components = append(components, CatalogComponent{
				Kind: file.Kind,
				Name: filepath.Base(file.Path),
				Path: relativeDirectory + "/" + file.Path,
			})
		}
		name := manifest.ID
		if manifest.App.Name != "" {
			name = manifest.App.Name + " · " + manifest.ID
		}
		entries = append(entries, CatalogEntry{
			CatalogEntryRef: CatalogEntryRef{
				SourceID: sourceID,
				Kind:     "case",
				EntryID:  manifest.ID,
			},
			Revision:    digest,
			Name:        name,
			Description: "Vilox case for " + manifest.App.ID,
			Category:    "case",
			Components:  components,
		})
	}
	sortCatalogEntries(entries)
	return entries, nil
}

type gitLabResourceReference struct {
	ID                   string `json:"id"`
	Kind                 string `json:"kind"`
	Name                 string `json:"name"`
	Repository           string `json:"repository"`
	Directory            string `json:"directory,omitempty"`
	DefaultVersionPolicy string `json:"defaultVersionPolicy"`
	Description          string `json:"description"`
}

func readGitLabResourceCatalog(root, sourceID string) ([]CatalogEntry, error) {
	resourceDirectory := filepath.Join(root, "resources")
	files, err := os.ReadDir(resourceDirectory)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("GITLAB_SOURCE_RESOURCE_DIRECTORY_NOT_FOUND")
		}
		return nil, fmt.Errorf("GITLAB_SOURCE_RESOURCE_DIRECTORY_UNREADABLE: %w", err)
	}
	entries := []CatalogEntry{}
	seen := map[string]bool{}
	for _, item := range files {
		if item.IsDir() || filepath.Ext(item.Name()) != ".json" {
			continue
		}
		relativePath := filepath.ToSlash(filepath.Join("resources", item.Name()))
		body, err := os.ReadFile(filepath.Join(resourceDirectory, item.Name()))
		if err != nil {
			return nil, fmt.Errorf("GITLAB_SOURCE_RESOURCE_UNREADABLE: %s: %w", relativePath, err)
		}
		var reference gitLabResourceReference
		decoder := json.NewDecoder(bytes.NewReader(body))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&reference); err != nil {
			return nil, fmt.Errorf("GITLAB_SOURCE_RESOURCE_INVALID: %s: %w", relativePath, err)
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			return nil, fmt.Errorf("GITLAB_SOURCE_RESOURCE_INVALID: %s: trailing data", relativePath)
		}
		if !validCatalogEntryID(reference.ID) || seen[reference.ID] {
			return nil, fmt.Errorf("GITLAB_SOURCE_RESOURCE_ID_INVALID: %s: %s", relativePath, reference.ID)
		}
		if reference.Name == "" || reference.Repository == "" {
			return nil, fmt.Errorf("GITLAB_SOURCE_RESOURCE_INCOMPLETE: %s", relativePath)
		}
		switch reference.DefaultVersionPolicy {
		case "fixed", "track-branch", "follow-build":
		default:
			return nil, fmt.Errorf("GITLAB_SOURCE_RESOURCE_POLICY_INVALID: %s", relativePath)
		}
		seen[reference.ID] = true
		hash := sha256.Sum256(body)
		entries = append(entries, CatalogEntry{
			CatalogEntryRef: CatalogEntryRef{
				SourceID: sourceID,
				Kind:     "resource",
				EntryID:  reference.ID,
			},
			Revision:    "sha256:" + hex.EncodeToString(hash[:]),
			Name:        reference.Name,
			Description: reference.Description,
			Category:    reference.Kind,
			Version:     reference.DefaultVersionPolicy,
			Components: []CatalogComponent{{
				Kind: reference.Kind,
				Name: reference.Name,
				Path: relativePath,
			}},
		})
	}
	sortCatalogEntries(entries)
	return entries, nil
}

func marketplacePackagePath(raw json.RawMessage) (string, error) {
	var direct string
	if err := json.Unmarshal(raw, &direct); err == nil {
		return normalizeMarketplacePath(direct)
	}
	var source gitLabMarketplaceSource
	if err := json.Unmarshal(raw, &source); err != nil {
		return "", errors.New("marketplace source must be a path string or local source object")
	}
	if source.Source != "local" {
		return "", fmt.Errorf("marketplace source kind %q is not supported", source.Source)
	}
	return normalizeMarketplacePath(source.Path)
}

func normalizeMarketplacePath(value string) (string, error) {
	value = strings.TrimSpace(value)
	value = strings.TrimPrefix(value, "./")
	if !RelativePath(value) || strings.Contains(value, string(filepath.Separator)+"."+string(filepath.Separator)) {
		return "", errors.New("marketplace package path is invalid")
	}
	return value, nil
}

func validCatalogEntryID(value string) bool {
	return value != "" &&
		value == strings.TrimSpace(value) &&
		value != "." &&
		value != ".." &&
		!strings.ContainsAny(value, "/\\\x00\r\n")
}

func resolveCatalogPackage(root, relativePath string) (string, error) {
	evaluatedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("GITLAB_SOURCE_ROOT_UNREADABLE: %w", err)
	}
	target := filepath.Join(evaluatedRoot, filepath.FromSlash(relativePath))
	evaluatedTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", fmt.Errorf("GITLAB_SOURCE_PACKAGE_UNREADABLE: %s: %w", relativePath, err)
	}
	relativeTarget, err := filepath.Rel(evaluatedRoot, evaluatedTarget)
	if err != nil || relativeTarget == ".." || strings.HasPrefix(relativeTarget, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %s", errCatalogPackageOutsideRoot, relativePath)
	}
	info, err := os.Stat(evaluatedTarget)
	if err != nil {
		return "", fmt.Errorf("GITLAB_SOURCE_PACKAGE_UNREADABLE: %s: %w", relativePath, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("GITLAB_SOURCE_PACKAGE_UNREADABLE: %s is not a directory", relativePath)
	}
	return evaluatedTarget, nil
}

func readCatalogPackage(root, relativeDirectory string) (string, []CatalogComponent, error) {
	digest, err := catalogDirectoryDigest(root)
	if err != nil {
		return "", nil, fmt.Errorf("GITLAB_SOURCE_PACKAGE_DIGEST_FAILED: %s: %w", relativeDirectory, err)
	}
	components, err := catalogComponents(root)
	if err != nil {
		return "", nil, fmt.Errorf("GITLAB_SOURCE_PACKAGE_COMPONENTS_FAILED: %s: %w", relativeDirectory, err)
	}
	return digest, components, nil
}

func catalogDirectoryDigest(root string) (string, error) {
	names := []string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		relativePath, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		names = append(names, filepath.ToSlash(relativePath))
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(names)
	hash := sha256.New()
	for _, relativePath := range names {
		file, err := os.Open(filepath.Join(root, filepath.FromSlash(relativePath)))
		if err != nil {
			return "", err
		}
		if _, err := io.WriteString(hash, relativePath+"\x00"); err != nil {
			file.Close()
			return "", err
		}
		if _, err := io.Copy(hash, file); err != nil {
			file.Close()
			return "", err
		}
		if _, err := io.WriteString(hash, "\x00"); err != nil {
			file.Close()
			return "", err
		}
		if err := file.Close(); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func catalogComponents(root string) ([]CatalogComponent, error) {
	components := []CatalogComponent{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			return nil
		}
		switch entry.Name() {
		case ".git", "node_modules":
			return filepath.SkipDir
		case "skills":
			children, err := os.ReadDir(path)
			if err != nil {
				return err
			}
			for _, child := range children {
				if child.IsDir() {
					skillPath := filepath.Join(path, child.Name(), "SKILL.md")
					info, statErr := os.Stat(skillPath)
					if errors.Is(statErr, os.ErrNotExist) {
						continue
					}
					if statErr != nil {
						return statErr
					}
					if !info.Mode().IsRegular() {
						continue
					}
					name := child.Name()
					if declared, err := skillDeclaredName(skillPath); err != nil {
						return err
					} else if declared != "" {
						name = declared
					}
					components = append(components, CatalogComponent{
						Kind: "skill",
						Name: name,
						Path: catalogRelativePath(root, skillPath),
					})
				}
			}
		case "commands":
			children, err := os.ReadDir(path)
			if err != nil {
				return err
			}
			for _, child := range children {
				if child.IsDir() || filepath.Ext(child.Name()) != ".md" {
					continue
				}
				components = append(components, CatalogComponent{
					Kind: "command",
					Name: strings.TrimSuffix(child.Name(), filepath.Ext(child.Name())),
					Path: catalogRelativePath(root, filepath.Join(path, child.Name())),
				})
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return components, nil
}

func skillDeclaredName(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	scanner := bufio.NewScanner(io.LimitReader(file, 64<<10))
	inFrontmatter := false
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !inFrontmatter {
			inFrontmatter = line == "---"
			continue
		}
		if line == "---" {
			break
		}
		if strings.HasPrefix(line, "name:") {
			return strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, "name:")), "\"'"), nil
		}
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	return "", nil
}

func catalogRelativePath(root, path string) string {
	relativePath, err := filepath.Rel(root, path)
	if err != nil {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(relativePath)
}

func deduplicateCatalogComponents(components []CatalogComponent) []CatalogComponent {
	byName := map[string]CatalogComponent{}
	for _, component := range components {
		key := component.Kind + "\x00" + component.Name
		existing, ok := byName[key]
		if !ok || component.Path < existing.Path {
			byName[key] = component
		}
	}
	out := make([]CatalogComponent, 0, len(byName))
	for _, component := range byName {
		out = append(out, component)
	}
	return out
}
