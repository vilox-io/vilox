package resources

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
)

const (
	VersionFixed       = "fixed"
	VersionTrackBranch = "track-branch"
	VersionFollowBuild = "follow-build"
)

var (
	resourceIDPattern     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	resourceKindPattern   = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	workspaceIDPattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	resourceCommitPattern = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
)

type Reference struct {
	ID                   string          `json:"id"`
	Kind                 string          `json:"kind"`
	Name                 string          `json:"name"`
	Repository           string          `json:"repository"`
	Branch               string          `json:"branch,omitempty"`
	Content              json.RawMessage `json:"content,omitempty"`
	Version              string          `json:"version,omitempty"`
	Directory            string          `json:"directory,omitempty"`
	DefaultVersionPolicy string          `json:"defaultVersionPolicy"`
	Description          string          `json:"description"`
	Revision             string          `json:"-"`
}

func (reference Reference) Validate() error {
	if !resourceIDPattern.MatchString(reference.ID) {
		return errors.New("RESOURCE_ID_INVALID")
	}
	if !resourceKindPattern.MatchString(reference.Kind) {
		return errors.New("RESOURCE_KIND_INVALID")
	}
	if strings.TrimSpace(reference.Name) == "" {
		return errors.New("RESOURCE_NAME_REQUIRED")
	}
	hasRepository := reference.Repository != ""
	hasContent := len(reference.Content) != 0
	if hasRepository == hasContent {
		return errors.New("RESOURCE_REFERENCE_INVALID")
	}
	if reference.Directory != "" && !validRelativePath(reference.Directory) {
		return errors.New("RESOURCE_DIRECTORY_INVALID")
	}
	if hasRepository {
		if !validGitArgument(reference.Repository) {
			return errors.New("RESOURCE_REPOSITORY_INVALID")
		}
		if reference.Branch != "" && !validBranchName(reference.Branch) {
			return errors.New("RESOURCE_BRANCH_INVALID")
		}
		switch reference.DefaultVersionPolicy {
		case VersionFixed, VersionTrackBranch, VersionFollowBuild:
		default:
			return errors.New("RESOURCE_VERSION_POLICY_INVALID")
		}
	} else {
		if reference.Branch != "" {
			return errors.New("RESOURCE_REFERENCE_INVALID")
		}
		if !json.Valid(reference.Content) {
			return errors.New("RESOURCE_CONTENT_INVALID")
		}
	}
	return nil
}

type Catalog struct {
	SourceID string      `json:"sourceId"`
	Revision string      `json:"revision"`
	Entries  []Reference `json:"entries"`
}

type CatalogReader interface {
	Read(ctx context.Context, workspace, sourceID string) (Catalog, error)
}

type BuildInput struct {
	Platform  string `json:"platform,omitempty"`
	Source    string `json:"source,omitempty"`
	Build     string `json:"build,omitempty"`
	Commit    string `json:"commit,omitempty"`
	Workspace string `json:"workspace,omitempty"`
}

type BuildResolution struct {
	Commits  map[string]string `json:"commits"`
	Fallback map[string]bool   `json:"fallback,omitempty"`
}

type BuildResolver interface {
	ResolveBuildSources(ctx context.Context, input BuildInput) (BuildResolution, error)
}

type Mount struct {
	Binding   contracts.ResourceBinding `json:"binding"`
	Reference Reference                 `json:"reference"`
}

type Source struct {
	ID            string
	Kind          string
	Name          string
	Repository    string
	Directory     string
	Revision      string
	VersionPolicy string
	Mounted       bool
}

type Content struct {
	Source   string `json:"source"`
	Revision string `json:"revision"`
	Path     string `json:"path"`
	Body     string `json:"body"`
}

type Checkout struct {
	Source   string `json:"source"`
	Revision string `json:"revision"`
	Path     string `json:"path"`
	Root     string `json:"root"`
}

func validRelativePath(value string) bool {
	return value != "" &&
		value == filepath.ToSlash(filepath.Clean(value)) &&
		value != "." &&
		!filepath.IsAbs(value) &&
		value != ".." &&
		!strings.HasPrefix(value, "../") &&
		!strings.ContainsAny(value, "\\\x00")
}

func validGitArgument(value string) bool {
	return value != "" &&
		value == strings.TrimSpace(value) &&
		!strings.HasPrefix(value, "-") &&
		!strings.ContainsAny(value, "\x00\r\n")
}

func validBranchName(value string) bool {
	if !validGitArgument(value) ||
		strings.ContainsAny(value, "~^:?*[\\") ||
		strings.Contains(value, "@{") ||
		value == "@" {
		return false
	}
	for _, char := range value {
		if char <= 0x20 || char == 0x7f {
			return false
		}
	}
	if strings.Contains(value, "..") ||
		strings.HasPrefix(value, "/") ||
		strings.HasSuffix(value, "/") ||
		strings.HasSuffix(value, ".") {
		return false
	}
	for _, component := range strings.Split(value, "/") {
		if component == "" ||
			strings.HasPrefix(component, ".") ||
			strings.HasSuffix(component, ".lock") {
			return false
		}
	}
	return true
}

func (reference Reference) revisionPath(path string) string {
	if !validRelativePath(path) {
		return ""
	}
	if reference.Directory == "" {
		return path
	}
	return filepath.ToSlash(filepath.Join(reference.Directory, path))
}

func (reference Reference) hasInlineContent() bool {
	return len(reference.Content) != 0
}

func (reference Reference) contentPath(path string) string {
	if reference.hasInlineContent() {
		if !validRelativePath(path) {
			return ""
		}
		return path
	}
	return reference.revisionPath(path)
}
