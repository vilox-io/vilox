package extensions

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

type GitSource struct {
	ID         string `json:"id"`
	Name       string `json:"name,omitempty"`
	Kind       string `json:"kind"`
	Repository string `json:"repository"`
	Ref        string `json:"ref"`
	Directory  string `json:"directory,omitempty"`
	Publish    string `json:"publish,omitempty"`
	cacheRoot  string
}

type gitSnapshot struct {
	Root     string
	Revision string
	Error    error
}

var errCatalogPackageOutsideRoot = errors.New("CATALOG_PACKAGE_OUTSIDE_SOURCE")

func (source *GitSource) Configure(cacheRoot string) error {
	if source.Name == "" {
		source.Name = source.ID
	}
	if source.ID == "" || !identifier.MatchString(source.ID) {
		return errors.New("CATALOG_SOURCE_ID_INVALID")
	}
	defaultDirectory := defaultCatalogDirectory(source.Kind)
	if defaultDirectory == "" {
		return errors.New("CATALOG_SOURCE_KIND_INVALID")
	}
	if source.Directory == "" {
		source.Directory = defaultDirectory
	}
	if source.Directory != "." && (!RelativePath(source.Directory) || strings.ContainsAny(source.Directory, "\r\n") ||
		strings.Split(source.Directory, "/")[0] == ".git") {
		return errors.New("CATALOG_SOURCE_DIRECTORY_INVALID")
	}
	if source.Repository == "" || strings.TrimSpace(source.Repository) != source.Repository ||
		strings.HasPrefix(source.Repository, "-") || strings.ContainsAny(source.Repository, "\x00\r\n") {
		return errors.New("CATALOG_SOURCE_REPOSITORY_INVALID")
	}
	if source.Publish != "" && source.Publish != "gitlab" && source.Publish != "gitlab-mr" {
		return errors.New("CATALOG_SOURCE_PUBLISH_INVALID")
	}
	if source.Publish != "" || strings.HasPrefix(source.Repository, "https://") || strings.HasPrefix(source.Repository, "http://") {
		repositoryURL, err := url.Parse(source.Repository)
		if err != nil || repositoryURL.Hostname() == "" || repositoryURL.User != nil ||
			repositoryURL.RawQuery != "" || repositoryURL.Fragment != "" {
			return errors.New("CATALOG_SOURCE_REPOSITORY_INVALID")
		}
		if source.Publish != "" && (repositoryURL.Scheme != "https" ||
			strings.Count(strings.Trim(repositoryURL.Path, "/"), "/") < 1) {
			return errors.New("CATALOG_SOURCE_PUBLISH_REPOSITORY_INVALID")
		}
	}
	if source.Ref == "" || strings.HasPrefix(source.Ref, "-") || strings.ContainsAny(source.Ref, " \t\r\n\x00") {
		return errors.New("CATALOG_SOURCE_REF_INVALID")
	}
	if cacheRoot == "" {
		return errors.New("CATALOG_SOURCE_CACHE_ROOT_REQUIRED")
	}
	source.cacheRoot = cacheRoot
	return nil
}

func defaultCatalogDirectory(kind string) string {
	switch kind {
	case "plugin":
		return "plugins"
	case "case":
		return "cases"
	case "resource":
		return "assets"
	default:
		return ""
	}
}

func (source GitSource) cachePath() string {
	hash := sha256.Sum256([]byte(source.Repository + "\x00" + source.Ref))
	return filepath.Join(source.cacheRoot, hex.EncodeToString(hash[:]))
}

func (source GitSource) syncCheckout(ctx context.Context, root string) (string, error) {
	if err := os.MkdirAll(source.cacheRoot, 0700); err != nil {
		return "", fmt.Errorf("CATALOG_SOURCE_CACHE_UNAVAILABLE: %w", err)
	}
	info, err := os.Stat(root)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if err := source.clone(ctx, root); err != nil {
			return "", err
		}
	case err != nil:
		return "", fmt.Errorf("CATALOG_SOURCE_CACHE_UNAVAILABLE: %w", err)
	case !info.IsDir():
		return "", errors.New("CATALOG_SOURCE_CACHE_INVALID")
	default:
		gitInfo, err := os.Stat(filepath.Join(root, ".git"))
		if err != nil || gitInfo.IsDir() == false {
			return "", errors.New("CATALOG_SOURCE_CACHE_INVALID")
		}
		if err := source.fetch(ctx, root); err != nil {
			return "", err
		}
	}
	revision, err := runGit(ctx, "-C", root, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return "", fmt.Errorf("CATALOG_SOURCE_REVISION_UNAVAILABLE: %w", err)
	}
	return strings.TrimSpace(string(revision)), nil
}

func (source GitSource) clone(ctx context.Context, root string) error {
	parent := filepath.Dir(root)
	temp, err := os.MkdirTemp(parent, "."+source.ID+".clone-*")
	if err != nil {
		return fmt.Errorf("CATALOG_SOURCE_CACHE_UNAVAILABLE: %w", err)
	}
	defer os.RemoveAll(temp)
	target := filepath.Join(temp, "repository")
	if _, err := runGit(ctx, "clone", "--depth=1", "--single-branch", "--branch", source.Ref, "--", source.Repository, target); err != nil {
		return fmt.Errorf("CATALOG_SOURCE_CLONE_FAILED: %w", err)
	}
	if err := os.Rename(target, root); err != nil {
		return fmt.Errorf("CATALOG_SOURCE_CACHE_COMMIT_FAILED: %w", err)
	}
	return nil
}

func (source GitSource) fetch(ctx context.Context, root string) error {
	if _, err := runGit(ctx, "-C", root, "remote", "set-url", "origin", source.Repository); err != nil {
		return fmt.Errorf("CATALOG_SOURCE_REMOTE_FAILED: %w", err)
	}
	if _, err := runGit(ctx, "-C", root, "fetch", "--depth=1", "--no-tags", "origin", source.Ref); err != nil {
		return fmt.Errorf("CATALOG_SOURCE_FETCH_FAILED: %w", err)
	}
	if _, err := runGit(ctx, "-C", root, "checkout", "--detach", "FETCH_HEAD"); err != nil {
		return fmt.Errorf("CATALOG_SOURCE_CHECKOUT_FAILED: %w", err)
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

func (source GitSource) readCatalog(ctx context.Context, snapshotRoot string) (catalogScan, error) {
	root, err := resolveCatalogPackage(snapshotRoot, source.Directory)
	if errors.Is(err, os.ErrNotExist) {
		return catalogScan{}, fmt.Errorf("CATALOG_SOURCE_DIRECTORY_NOT_FOUND: %s", source.Directory)
	}
	if err != nil {
		return catalogScan{}, err
	}
	var scan catalogScan
	switch source.Kind {
	case "plugin":
		scan, err = readViloxPluginCatalog(ctx, root, source.ID)
	case "case":
		var entries []CatalogEntry
		entries, err = readCaseCatalog(root, source.ID)
		scan = catalogScan{Entries: entries}
	case "resource":
		scan, err = readViloxAssetCatalog(root, source.ID)
	default:
		return catalogScan{}, fmt.Errorf("CATALOG_SOURCE_KIND_INVALID: %s", source.Kind)
	}
	if err != nil {
		return catalogScan{}, err
	}
	for index := range scan.Problems {
		problem := &scan.Problems[index]
		problem.Path = path.Join(source.Directory, problem.Path)
	}
	for index := range scan.Entries {
		entry := &scan.Entries[index]
		entry.PackageRoot = filepath.Join(root, entry.EntryID)
		for variantIndex := range entry.Variants {
			variant := &entry.Variants[variantIndex]
			variant.Directory = path.Join(source.Directory, variant.Directory)
			variant.Manifest = path.Join(source.Directory, variant.Manifest)
		}
		if entry.Kind != "plugin" {
			for componentIndex := range entry.Components {
				component := &entry.Components[componentIndex]
				component.Path = path.Join(source.Directory, component.Path)
			}
		}
	}
	return scan, nil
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
		return "", fmt.Errorf("CATALOG_SOURCE_ROOT_UNREADABLE: %w", err)
	}
	target := filepath.Join(evaluatedRoot, filepath.FromSlash(relativePath))
	evaluatedTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", fmt.Errorf("CATALOG_SOURCE_PACKAGE_UNREADABLE: %s: %w", relativePath, err)
	}
	relativeTarget, err := filepath.Rel(evaluatedRoot, evaluatedTarget)
	if err != nil || relativeTarget == ".." || strings.HasPrefix(relativeTarget, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %s", errCatalogPackageOutsideRoot, relativePath)
	}
	info, err := os.Stat(evaluatedTarget)
	if err != nil {
		return "", fmt.Errorf("CATALOG_SOURCE_PACKAGE_UNREADABLE: %s: %w", relativePath, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("CATALOG_SOURCE_PACKAGE_UNREADABLE: %s is not a directory", relativePath)
	}
	return evaluatedTarget, nil
}

// catalogTrackedDirectoryDigest hashes the contents of tracked files only.
// Catalog checkouts keep ignored local build outputs in the worktree, so
// walking the directory directly makes the same upstream source produce
// different revisions on different machines.
func catalogTrackedDirectoryDigest(ctx context.Context, root string) (string, error) {
	tracked, err := runGit(ctx, "-C", root, "ls-files", "--cached", "-z", "--", ".")
	if err != nil {
		return "", err
	}
	names := []string{}
	for _, name := range strings.Split(string(tracked), "\x00") {
		if name == "" {
			continue
		}
		relativePath := filepath.FromSlash(name)
		if !filepath.IsLocal(relativePath) {
			return "", fmt.Errorf("CATALOG_TRACKED_PATH_INVALID: %s", name)
		}
		info, err := os.Lstat(filepath.Join(root, relativePath))
		if err != nil {
			return "", err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		names = append(names, name)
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
