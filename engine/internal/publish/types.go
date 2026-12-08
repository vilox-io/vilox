package publish

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/vilox-io/vilox/engine/contracts"
)

type Kind string

const (
	KindCase     Kind = "case"
	KindResource Kind = "resource"
	KindPlugin   Kind = "plugin"
)

type Action string

const (
	ActionCreate Action = "create"
	ActionUpdate Action = "update"
	ActionDelete Action = "delete"
)

type CredentialSource string

const (
	CredentialWorkspace   CredentialSource = "workspace"
	CredentialEnvironment CredentialSource = "environment"
)

type Credential struct {
	Token  string
	Source CredentialSource
}

type Config struct {
	Repository  string
	Branch      string
	Token       string
	HTTPClient  HTTPClient
	Workspace   WorkspaceStore
	WorkspaceID string
	Environment WorkspaceEnvironment
}

var ErrFileMissing = errors.New("PUBLISH_FILE_NOT_FOUND")
var ErrProjectNotFound = errors.New("PUBLISH_PROJECT_NOT_FOUND")
var ErrWorkspaceConfigMissing = errors.New("PUBLISH_WORKSPACE_CONFIG_MISSING")

type HTTPClient interface {
	Do(*http.Request) (*http.Response, error)
}

type Input struct {
	Kind              Kind
	EntryID           string
	Files             []File
	CommitMessage     string
	TargetSource      contracts.CatalogSource
	ForceMergeRequest bool
}

type File struct {
	Path         string
	Content      []byte
	Encoding     string
	Action       Action
	lastCommitID string
}

type Preview struct {
	Contract contracts.PublishPreview
	Files    []File
	Direct   bool
	StartSHA string
}

type Result struct {
	Contract contracts.PublishResult
}

type StatusReference struct {
	Commit       string
	MergeRequest int64
}

type RemoteActionError struct {
	Action       string
	Commit       string
	MergeRequest string
	Branch       string
	Err          error
}

func (e *RemoteActionError) Error() string {
	if e.Err == nil {
		return e.Action
	}
	detail := e.Action
	if e.Branch != "" {
		detail += " on " + e.Branch
	}
	if e.Commit != "" {
		detail += " after commit " + e.Commit
	}
	if e.MergeRequest != "" {
		detail += " for merge request " + e.MergeRequest
	}
	return e.Err.Error() + " [" + detail + "]"
}

func (e *RemoteActionError) Unwrap() error {
	return e.Err
}

type Artifact struct {
	Name    string
	Version string
	Path    string
}

type PackageUpload struct {
	Artifact Artifact
	URL      string
}

type ArtifactPublisher interface {
	Upload(context.Context, Project, Credential, Artifact) (PackageUpload, error)
}

type Project struct {
	ID            int64
	Path          string
	DefaultBranch string
	HTTPURLToRepo string
	WebURL        string
}

type protectedBranch struct {
	Name              string        `json:"name"`
	PushAccessLevels  []accessLevel `json:"push_access_levels"`
	MergeAccessLevels []accessLevel `json:"merge_access_levels"`
}

type accessLevel struct {
	AccessLevel int   `json:"access_level"`
	UserID      int64 `json:"user_id"`
	GroupID     int64 `json:"group_id"`
}

type branch struct {
	Name      string `json:"name"`
	Protected bool   `json:"protected"`
	Default   bool   `json:"default"`
	CanPush   bool   `json:"can_push"`
	Commit    struct {
		ID string `json:"id"`
	} `json:"commit"`
}

type fileState struct {
	Path         string `json:"file_path"`
	LastCommitID string `json:"last_commit_id"`
}

type commitRef struct {
	Type string `json:"type"`
	Name string `json:"name"`
}

type gitLabError struct {
	Status int
	Code   string
	Detail string
}

func (e *gitLabError) Error() string {
	if e.Detail == "" {
		return e.Code
	}
	return e.Code + ": " + e.Detail
}

type commitAction struct {
	Action       string `json:"action"`
	FilePath     string `json:"file_path"`
	Content      string `json:"content,omitempty"`
	Encoding     string `json:"encoding,omitempty"`
	LastCommitID string `json:"last_commit_id,omitempty"`
}

type commitRequest struct {
	Branch        string         `json:"branch"`
	CommitMessage string         `json:"commit_message"`
	Actions       []commitAction `json:"actions"`
}

type commitResponse struct {
	ID      string `json:"id"`
	WebURL  string `json:"web_url"`
	Message string `json:"message"`
}

type mergeRequestRequest struct {
	SourceBranch string `json:"source_branch"`
	TargetBranch string `json:"target_branch"`
	Title        string `json:"title"`
	Description  string `json:"description,omitempty"`
}

type mergeRequestResponse struct {
	IID          int64  `json:"iid"`
	WebURL       string `json:"web_url"`
	State        string `json:"state"`
	SourceBranch string `json:"source_branch"`
	TargetBranch string `json:"target_branch"`
	MergeCommit  string `json:"merge_commit_sha"`
	SHA          string `json:"sha"`
}

type user struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Name     string `json:"name"`
	Email    string `json:"email"`
}

type errorResponse struct {
	Message json.RawMessage `json:"message"`
	Error   string          `json:"error"`
}
