package publish

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/vilox-io/vilox/engine/internal/redact"
)

type gitLabClient struct {
	api         string
	projectPath string
	token       string
	httpClient  HTTPClient
}

func newClient(config Config) (*gitLabClient, error) {
	repository := strings.TrimSpace(config.Repository)
	if repository == "" {
		return nil, errors.New("PUBLISH_TARGET_REQUIRED")
	}
	target, err := url.Parse(repository)
	if err != nil || httpsPort(target) == 0 {
		return nil, errors.New("PUBLISH_TARGET_INVALID")
	}
	if config.Credential.Origin == "" {
		return nil, errors.New("PUBLISH_CREDENTIAL_ORIGIN_REQUIRED")
	}
	origin, ok := parseOrigin(config.Credential.Origin)
	if !ok {
		return nil, errors.New("PUBLISH_CREDENTIAL_ORIGIN_INVALID")
	}
	if !strings.EqualFold(target.Hostname(), origin.Hostname()) || httpsPort(target) != httpsPort(origin) {
		return nil, errors.New("PUBLISH_CREDENTIAL_ORIGIN_MISMATCH")
	}
	project := strings.TrimSuffix(strings.Trim(target.Path, "/"), ".git")
	if len(strings.Split(project, "/")) < 2 {
		return nil, errors.New("PUBLISH_TARGET_INVALID")
	}
	httpClient := config.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{
			Timeout: 30 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	return &gitLabClient{
		api:         "https://" + target.Host + "/api/v4",
		projectPath: url.PathEscape(project),
		token:       strings.TrimSpace(config.Credential.Token),
		httpClient:  httpClient,
	}, nil
}

func prepareConfig(ctx context.Context, config Config) (Config, error) {
	if strings.TrimSpace(config.Repository) == "" || strings.TrimSpace(config.Branch) == "" {
		workspaceConfig, err := ResolveWorkspaceConfig(ctx, config.Workspace, config.WorkspaceID)
		if err != nil {
			return Config{}, err
		}
		if config.Repository == "" {
			config.Repository = workspaceConfig.Repository
		}
		if config.Branch == "" {
			config.Branch = workspaceConfig.Branch
		}
	}
	if config.Credential.Token == "" {
		credential, err := ResolveCredential(ctx, config.WorkspaceID, config.Environment)
		if err != nil {
			return Config{}, err
		}
		config.Credential = credential
	}
	return config, nil
}

// Once a write has reached the transport a lost response cannot establish
// whether the server applied it. Preserve that distinction through Publish.
type uncertainWrite struct{ code string }

func (e uncertainWrite) Error() string { return e.code }

func (c *gitLabClient) do(ctx context.Context, method, endpoint string, query url.Values, body any, out any) error {
	if c.token == "" {
		return ErrCredentialMissing
	}
	requestURL := c.api + endpoint
	if len(query) != 0 {
		requestURL += "?" + query.Encode()
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, requestURL, reader)
	if err != nil {
		return err
	}
	req.Header.Set("PRIVATE-TOKEN", c.token)
	req.Header.Set("User-Agent", "vilox-engine")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	unreadable := func(code string) error {
		if method == http.MethodPost {
			return uncertainWrite{code}
		}
		return errors.New(code)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		if method == http.MethodGet && ctx.Err() != nil {
			return ctx.Err()
		}
		return unreadable("PUBLISH_GITLAB_UNREACHABLE")
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20+1))
	if err != nil {
		return unreadable("PUBLISH_GITLAB_RESPONSE_INCOMPLETE")
	}
	if len(raw) > 32<<20 {
		return unreadable("PUBLISH_GITLAB_RESPONSE_TOO_LARGE")
	}
	if method == http.MethodPost && (resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusGatewayTimeout || resp.StatusCode == http.StatusServiceUnavailable) {
		return uncertainWrite{"PUBLISH_GITLAB_RECEIPT_UNAVAILABLE"}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return c.gitLabErrorResponse(resp.StatusCode, raw)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return unreadable("PUBLISH_GITLAB_RESPONSE_INVALID")
		}
	}
	return nil
}

func (c *gitLabClient) gitLabErrorResponse(status int, raw []byte) error {
	var response errorResponse
	_ = json.Unmarshal(raw, &response)
	detail := strings.TrimSpace(response.Error)
	if detail == "" && len(response.Message) != 0 {
		var text string
		if json.Unmarshal(response.Message, &text) == nil {
			detail = text
		} else {
			detail = string(response.Message)
		}
	}
	detail = redact.BoundString(redact.RedactText(strings.ReplaceAll(detail, c.token, redact.Redacted)), 512)
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return &gitLabError{Status: status, Code: "PUBLISH_GITLAB_AUTH_FAILED"}
	case http.StatusNotFound:
		if detail != "" {
			return fmt.Errorf("%w: %s", ErrProjectNotFound, detail)
		}
		return ErrProjectNotFound
	case http.StatusConflict:
		return &gitLabError{Status: status, Code: "PUBLISH_BRANCH_CONFLICT", Detail: detail}
	case http.StatusTooManyRequests:
		return &gitLabError{Status: status, Code: "PUBLISH_GITLAB_RATE_LIMITED"}
	}
	if detail == "" {
		return &gitLabError{Status: status, Code: "PUBLISH_GITLAB_FAILED"}
	}
	return &gitLabError{Status: status, Code: "PUBLISH_GITLAB_FAILED", Detail: detail}
}

func (c *gitLabClient) currentUser(ctx context.Context) (user, error) {
	var value user
	err := c.do(ctx, http.MethodGet, "/user", nil, nil, &value)
	return value, err
}

func (c *gitLabClient) project(ctx context.Context) (Project, error) {
	var raw struct {
		ID            int64  `json:"id"`
		Path          string `json:"path_with_namespace"`
		DefaultBranch string `json:"default_branch"`
		HTTPURLToRepo string `json:"http_url_to_repo"`
		WebURL        string `json:"web_url"`
	}
	if err := c.do(ctx, http.MethodGet, "/projects/"+c.projectPath, nil, nil, &raw); err != nil {
		return Project{}, err
	}
	return Project{
		ID:            raw.ID,
		Path:          raw.Path,
		DefaultBranch: raw.DefaultBranch,
		HTTPURLToRepo: raw.HTTPURLToRepo,
		WebURL:        raw.WebURL,
	}, nil
}

func (c *gitLabClient) branch(ctx context.Context, name string) (branch, error) {
	var value branch
	err := c.do(ctx, http.MethodGet, "/projects/"+c.projectPath+"/repository/branches/"+url.PathEscape(name), nil, nil, &value)
	return value, err
}

func (c *gitLabClient) protectedBranches(ctx context.Context) ([]protectedBranch, error) {
	branches := []protectedBranch{}
	for page := 1; ; page++ {
		var values []protectedBranch
		query := url.Values{"per_page": {"100"}, "page": {fmt.Sprint(page)}}
		if err := c.do(ctx, http.MethodGet, "/projects/"+c.projectPath+"/protected_branches", query, nil, &values); err != nil {
			return nil, err
		}
		branches = append(branches, values...)
		if len(values) < 100 {
			return branches, nil
		}
	}
}

func (c *gitLabClient) file(ctx context.Context, filePath, ref string) (fileState, error) {
	var value fileState
	endpoint := "/projects/" + c.projectPath + "/repository/files/" + url.PathEscape(filePath)
	err := c.do(ctx, http.MethodGet, endpoint, url.Values{"ref": {ref}}, nil, &value)
	if errors.Is(err, ErrProjectNotFound) {
		return fileState{}, ErrFileMissing
	}
	return value, err
}

func (c *gitLabClient) commit(ctx context.Context, request commitRequest) (commitResponse, error) {
	var value commitResponse
	err := c.do(ctx, http.MethodPost, "/projects/"+c.projectPath+"/repository/commits", nil, request, &value)
	var remote *gitLabError
	if errors.As(err, &remote) && remote.Status == http.StatusBadRequest && commitConflict(remote.Detail) {
		return commitResponse{}, &gitLabError{Status: remote.Status, Code: "PUBLISH_COMMIT_CONFLICT", Detail: remote.Detail}
	}
	return value, err
}

func (c *gitLabClient) createBranch(ctx context.Context, name, ref string) error {
	body := map[string]string{"branch": name, "ref": ref}
	var receipt branch
	err := c.do(ctx, http.MethodPost, "/projects/"+c.projectPath+"/repository/branches", nil, body, &receipt)
	if err == nil && (receipt.Name != name || receipt.Commit.ID != ref) {
		return uncertainWrite{"PUBLISH_BRANCH_RECEIPT_MISSING"}
	}
	var remote *gitLabError
	if errors.As(err, &remote) && remote.Status == http.StatusBadRequest && strings.Contains(strings.ToLower(remote.Detail), "exist") {
		return &gitLabError{Status: remote.Status, Code: "PUBLISH_BRANCH_CONFLICT", Detail: remote.Detail}
	}
	return err
}

func (c *gitLabClient) createMergeRequest(ctx context.Context, request mergeRequestRequest) (mergeRequestResponse, error) {
	var value mergeRequestResponse
	err := c.do(ctx, http.MethodPost, "/projects/"+c.projectPath+"/merge_requests", nil, request, &value)
	return value, err
}

func (c *gitLabClient) mergeRequest(ctx context.Context, iid int64) (mergeRequestResponse, error) {
	var value mergeRequestResponse
	err := c.do(ctx, http.MethodGet, fmt.Sprintf("/projects/%s/merge_requests/%d", c.projectPath, iid), nil, nil, &value)
	return value, err
}

func (c *gitLabClient) commitBranches(ctx context.Context, sha string) ([]string, error) {
	branches := []string{}
	for page := 1; ; page++ {
		query := url.Values{"type": {"branch"}, "per_page": {"100"}, "page": {fmt.Sprint(page)}}
		var refs []commitRef
		err := c.do(ctx, http.MethodGet, "/projects/"+c.projectPath+"/repository/commits/"+url.PathEscape(sha)+"/refs", query, nil, &refs)
		if err != nil {
			return nil, err
		}
		for _, ref := range refs {
			if ref.Type == "branch" {
				branches = append(branches, ref.Name)
			}
		}
		if len(refs) < 100 {
			return branches, nil
		}
	}
}

func commitConflict(detail string) bool {
	lower := strings.ToLower(detail)
	return strings.Contains(lower, "last_commit_id") ||
		strings.Contains(lower, "changed since") ||
		strings.Contains(lower, "start_sha") ||
		strings.Contains(lower, "does not match") ||
		strings.Contains(lower, "already exists")
}
