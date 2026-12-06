package extensions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// Store is the company-internal GitLab source plugins are published from.
// VILOX_PLUGIN_STORE gives the publishing project as a project URL such as
// "https://gitlab.example.com/ai-coding/vilox-plugins" (the short host/path
// form is also accepted); GITLAB_TOKEN authenticates requests. The token
// stays in the environment and never appears in a result or error.
type Store struct {
	api     string // GitLab API base, such as https://gitlab.example.com/api/v4
	repo    string // url-encoded project path, such as ai-coding%2Fvilox-plugins
	project string // host/path identity, such as gitlab.example.com/ai-coding/vilox-plugins
	token   string
}

// StoreFromEnv resolves the configured store. A nil store means the operator
// has not configured one; store methods report PLUGIN_STORE_NOT_CONFIGURED
// instead of guessing a host.
func StoreFromEnv() *Store {
	raw := strings.TrimSpace(os.Getenv("VILOX_PLUGIN_STORE"))
	if raw == "" {
		return nil
	}
	store, err := ParseStore(raw, os.Getenv("GITLAB_TOKEN"))
	if err != nil {
		return nil
	}
	return store
}

// ParseStore parses a store location: a full project URL like
// "https://gitlab.example.com/ai-coding/vilox-plugins" or the short form
// "gitlab.example.com/ai-coding/vilox-plugins".
func ParseStore(raw, token string) (*Store, error) {
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, errors.New("PLUGIN_STORE_CONFIG_INVALID")
	}
	project := strings.Trim(strings.TrimSuffix(u.Path, ".git"), "/")
	if len(strings.Split(project, "/")) < 2 {
		return nil, errors.New("PLUGIN_STORE_CONFIG_INVALID")
	}
	return &Store{
		api:     u.Scheme + "://" + u.Host + "/api/v4",
		repo:    url.PathEscape(project),
		project: u.Host + "/" + project,
		token:   token,
	}, nil
}

// Project is the store repository's host/path identity. It is provenance,
// recorded as upstream.repo when a plugin is installed from this store; the
// update machine never reads it back for behavior.
func (s *Store) Project() string { return s.project }

func (s *Store) client() *http.Client {
	return &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (s *Store) get(ctx context.Context, endpoint string, query url.Values) ([]byte, int, error) {
	u := s.api + endpoint
	if len(query) != 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "vilox-engine")
	if s.token != "" {
		req.Header.Set("PRIVATE-TOKEN", s.token)
	}
	resp, err := s.client().Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20+1))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if int64(len(body)) > 64<<20 {
		return nil, resp.StatusCode, errors.New("PLUGIN_STORE_RESPONSE_TOO_LARGE")
	}
	return body, resp.StatusCode, nil
}

// StoreEntry is one plugin the store index publishes: the directory inside
// the repository its package lives at, and the scan verdict its publisher
// recorded.
type StoreEntry struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	Platform    string `json:"platform,omitempty"`
	Description string `json:"description"`
	Path        string `json:"path"`
	Ref         string `json:"ref,omitempty"`
	Commit      string `json:"commit,omitempty"`
	ScanStatus  string `json:"scanStatus,omitempty"`
}

// Index reads the plugin index the store repository publishes as
// vilox-plugin-index.json at its root.
func (s *Store) Index(ctx context.Context) ([]StoreEntry, error) {
	if s == nil {
		return nil, errors.New("PLUGIN_STORE_NOT_CONFIGURED")
	}
	body, code, err := s.get(ctx, "/projects/"+s.repo+"/repository/files/"+url.PathEscape("vilox-plugin-index.json")+"/raw", url.Values{"ref": {"HEAD"}})
	if err != nil {
		return nil, fmt.Errorf("PLUGIN_STORE_UNREACHABLE: %w", err)
	}
	if code == 401 || code == 403 {
		return nil, errors.New("PLUGIN_STORE_AUTH_FAILED")
	}
	if code == 404 {
		return nil, errors.New("PLUGIN_STORE_INDEX_NOT_FOUND")
	}
	if code != 200 {
		return nil, fmt.Errorf("PLUGIN_STORE_UNREACHABLE: gitlab answered %d", code)
	}
	var index struct {
		Plugins []StoreEntry `json:"plugins"`
	}
	if err := json.Unmarshal(body, &index); err != nil {
		return nil, fmt.Errorf("PLUGIN_STORE_INDEX_INVALID: %w", err)
	}
	for _, entry := range index.Plugins {
		if !identifier.MatchString(entry.ID) || !version.MatchString(entry.Version) || !RelativePath(entry.Path) {
			return nil, errors.New("PLUGIN_STORE_INDEX_INVALID")
		}
		switch entry.ScanStatus {
		case "", "passed", "warnings", "failed":
		default:
			return nil, errors.New("PLUGIN_STORE_INDEX_INVALID")
		}
	}
	if index.Plugins == nil {
		index.Plugins = []StoreEntry{}
	}
	return index.Plugins, nil
}

var errUpstreamGone = errors.New("upstream path is gone")

// IsGone reports whether err means the plugin path no longer exists upstream.
func IsGone(err error) bool { return errors.Is(err, errUpstreamGone) }

// LastCommit is the newest commit on ref touching the plugin directory.
// Update detection compares it against the pinned upstream commit. An empty
// commit list means the path no longer exists on that ref.
func (s *Store) LastCommit(ctx context.Context, pathInRepo, ref string) (sha, date, message string, err error) {
	if s == nil {
		return "", "", "", errors.New("PLUGIN_STORE_NOT_CONFIGURED")
	}
	query := url.Values{"per_page": {"1"}, "path": {pathInRepo}, "ref_name": {ref}}
	body, code, err := s.get(ctx, "/projects/"+s.repo+"/repository/commits", query)
	if err != nil {
		return "", "", "", err
	}
	if code == 401 || code == 403 {
		return "", "", "", errors.New("PLUGIN_STORE_AUTH_FAILED")
	}
	if code == 404 {
		return "", "", "", errUpstreamGone
	}
	if code != 200 {
		return "", "", "", fmt.Errorf("gitlab answered %d", code)
	}
	var commits []struct {
		ID            string `json:"id"`
		CommittedDate string `json:"committed_date"`
		Title         string `json:"title"`
	}
	if err := json.Unmarshal(body, &commits); err != nil {
		return "", "", "", fmt.Errorf("PLUGIN_STORE_RESPONSE_INVALID: %w", err)
	}
	if len(commits) == 0 {
		return "", "", "", errUpstreamGone
	}
	return commits[0].ID, commits[0].CommittedDate, commits[0].Title, nil
}

// DownloadArchive fetches the repository archive at ref as a zip file at
// target. The caller extracts the plugin directory out of it; archive member
// paths are validated at extraction, never trusted.
func (s *Store) DownloadArchive(ctx context.Context, ref, target string) error {
	if s == nil {
		return errors.New("PLUGIN_STORE_NOT_CONFIGURED")
	}
	u := s.api + "/projects/" + s.repo + "/repository/archive.zip?" + url.Values{"sha": {ref}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "vilox-engine")
	if s.token != "" {
		req.Header.Set("PRIVATE-TOKEN", s.token)
	}
	resp, err := s.client().Do(req)
	if err != nil {
		return fmt.Errorf("PLUGIN_STORE_UNREACHABLE: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return errors.New("PLUGIN_STORE_AUTH_FAILED")
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("PLUGIN_STORE_UNREACHABLE: gitlab answered %d", resp.StatusCode)
	}
	f, err := os.Create(target)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(f, io.LimitReader(resp.Body, 128<<20))
	closeErr := f.Close()
	if copyErr != nil {
		os.Remove(target)
		return copyErr
	}
	return closeErr
}
