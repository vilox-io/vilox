package resources

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

type gitCache struct {
	root  string
	mutex sync.Mutex
}

func (cache *gitCache) resolveTrack(ctx context.Context, key, remote, directory string) (string, error) {
	cache.mutex.Lock()
	defer cache.mutex.Unlock()
	branch, err := cache.defaultBranch(ctx, remote)
	if err != nil {
		return "", err
	}
	return cache.resolveBranchLocked(ctx, key, remote, branch, directory)
}

func (cache *gitCache) resolveBranch(ctx context.Context, key, remote, branch, directory string) (string, error) {
	cache.mutex.Lock()
	defer cache.mutex.Unlock()
	return cache.resolveBranchLocked(ctx, key, remote, branch, directory)
}

func (cache *gitCache) resolveBranchLocked(ctx context.Context, key, remote, branch, directory string) (string, error) {
	if branch == "" || strings.HasPrefix(branch, "-") || strings.ContainsAny(branch, " \t\x00\r\n") {
		return "", errors.New("RESOURCE_BRANCH_INVALID")
	}
	output, err := cache.git(ctx, "", "ls-remote", "--", remote, "refs/heads/"+branch)
	if err != nil {
		return "", fmt.Errorf("RESOURCE_BRANCH_UNAVAILABLE: %w", err)
	}
	fields := strings.Fields(string(output))
	if len(fields) != 2 || fields[1] != "refs/heads/"+branch || !resourceCommitPattern.MatchString(fields[0]) {
		return "", errors.New("RESOURCE_BRANCH_UNAVAILABLE")
	}
	revision := fields[0]
	if _, err := cache.ensureRevision(ctx, key, remote, revision); err != nil {
		return "", err
	}
	if directory == "" {
		return revision, nil
	}
	repo, err := cache.repository(key)
	if err != nil {
		return "", err
	}
	latest, err := cache.git(ctx, repo, "rev-list", "-1", revision, "--", directory)
	if err != nil {
		return "", fmt.Errorf("RESOURCE_DIRECTORY_REVISION_UNAVAILABLE: %w", err)
	}
	value := strings.TrimSpace(string(latest))
	if !resourceCommitPattern.MatchString(value) {
		return "", errors.New("RESOURCE_DIRECTORY_REVISION_UNAVAILABLE")
	}
	return value, nil
}

func (cache *gitCache) resolveFixed(ctx context.Context, key, remote, revision string) (string, error) {
	if !resourceCommitPattern.MatchString(revision) {
		return "", errors.New("RESOURCE_FIXED_REVISION_INVALID")
	}
	cache.mutex.Lock()
	defer cache.mutex.Unlock()
	return cache.ensureRevision(ctx, key, remote, revision)
}

func (cache *gitCache) read(ctx context.Context, key, remote, revision, path string) (string, error) {
	if !validRelativePath(path) {
		return "", errors.New("RESOURCE_PATH_INVALID")
	}
	cache.mutex.Lock()
	defer cache.mutex.Unlock()
	resolved, err := cache.ensureRevision(ctx, key, remote, revision)
	if err != nil {
		return "", err
	}
	repo, err := cache.repository(key)
	if err != nil {
		return "", err
	}
	output, err := cache.git(ctx, repo, "show", resolved+":"+path)
	if err != nil {
		return "", fmt.Errorf("RESOURCE_CONTENT_UNAVAILABLE: %w", err)
	}
	return string(output), nil
}

func (cache *gitCache) checkout(ctx context.Context, key, remote, revision string) (string, error) {
	if !resourceCommitPattern.MatchString(revision) {
		return "", errors.New("RESOURCE_REVISION_INVALID")
	}
	cache.mutex.Lock()
	defer cache.mutex.Unlock()
	resolved, err := cache.ensureRevision(ctx, key, remote, revision)
	if err != nil {
		return "", err
	}
	repo, err := cache.repository(key)
	if err != nil {
		return "", err
	}
	target := filepath.Join(cache.root, "checkouts", key, resolved)
	if info, err := os.Stat(target); err == nil {
		if !info.IsDir() {
			return "", errors.New("RESOURCE_CHECKOUT_INVALID")
		}
		head, err := cache.git(ctx, target, "rev-parse", "HEAD")
		if err != nil || strings.TrimSpace(string(head)) != resolved {
			return "", errors.New("RESOURCE_CHECKOUT_INVALID")
		}
		return target, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return "", err
	}
	if _, err := cache.git(ctx, repo, "worktree", "add", "--detach", target, resolved); err != nil {
		return "", fmt.Errorf("RESOURCE_CHECKOUT_FAILED: %w", err)
	}
	return target, nil
}

func (cache *gitCache) files(ctx context.Context, key, remote, revision, directory string) ([]string, error) {
	cache.mutex.Lock()
	defer cache.mutex.Unlock()
	resolved, err := cache.ensureRevision(ctx, key, remote, revision)
	if err != nil {
		return nil, err
	}
	repo, err := cache.repository(key)
	if err != nil {
		return nil, err
	}
	args := []string{"ls-tree", "-r", "--name-only", resolved}
	if directory != "" {
		args = append(args, "--", directory)
	}
	output, err := cache.git(ctx, repo, args...)
	if err != nil {
		return nil, err
	}
	files := strings.Fields(string(output))
	sort.Strings(files)
	return files, nil
}

func (cache *gitCache) defaultBranch(ctx context.Context, remote string) (string, error) {
	output, err := cache.git(ctx, "", "ls-remote", "--symref", "--", remote, "HEAD")
	if err != nil {
		return "", fmt.Errorf("RESOURCE_DEFAULT_BRANCH_UNAVAILABLE: %w", err)
	}
	for _, line := range strings.Split(string(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 3 && fields[0] == "ref:" && fields[2] == "HEAD" && strings.HasPrefix(fields[1], "refs/heads/") {
			branch := strings.TrimPrefix(fields[1], "refs/heads/")
			if branch == "" || strings.HasPrefix(branch, "-") || strings.ContainsAny(branch, " \t\x00\r\n") {
				return "", errors.New("RESOURCE_DEFAULT_BRANCH_UNAVAILABLE")
			}
			return branch, nil
		}
	}
	return "", errors.New("RESOURCE_DEFAULT_BRANCH_UNAVAILABLE")
}

func (cache *gitCache) ensureRevision(ctx context.Context, key, remote, revision string) (string, error) {
	if !resourceCommitPattern.MatchString(revision) {
		return "", errors.New("RESOURCE_REVISION_INVALID")
	}
	repo, err := cache.prepare(ctx, key, remote)
	if err != nil {
		return "", err
	}
	if output, err := cache.git(ctx, repo, "cat-file", "-e", revision+"^{commit}"); err == nil {
		value := strings.TrimSpace(string(output))
		if value == "" {
			resolved, revErr := cache.git(ctx, repo, "rev-parse", "--verify", revision+"^{commit}")
			if revErr != nil {
				return "", revErr
			}
			value = strings.TrimSpace(string(resolved))
		}
		return value, nil
	}
	if _, err := cache.git(ctx, repo, "fetch", "--filter=blob:none", "--no-tags", "origin", revision); err != nil {
		return "", fmt.Errorf("RESOURCE_REVISION_UNAVAILABLE: %w", err)
	}
	output, err := cache.git(ctx, repo, "rev-parse", "--verify", revision+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("RESOURCE_REVISION_UNAVAILABLE: %w", err)
	}
	resolved := strings.TrimSpace(string(output))
	if !resourceCommitPattern.MatchString(resolved) {
		return "", errors.New("RESOURCE_REVISION_UNAVAILABLE")
	}
	return resolved, nil
}

func (cache *gitCache) repository(key string) (string, error) {
	if !resourceIDPattern.MatchString(key) {
		return "", errors.New("RESOURCE_CACHE_KEY_INVALID")
	}
	return filepath.Join(cache.root, "repositories", key+".git"), nil
}

func (cache *gitCache) git(ctx context.Context, directory string, args ...string) ([]byte, error) {
	prefix := []string{}
	if directory != "" {
		prefix = append(prefix, "-C", directory)
	}
	command := exec.CommandContext(ctx, "git", append(prefix, args...)...)
	command.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %s", err, detail)
	}
	return stdout.Bytes(), nil
}

func (cache *gitCache) prepare(ctx context.Context, key, remote string) (string, error) {
	repo, err := cache.repository(key)
	if err != nil {
		return "", err
	}
	if info, err := os.Stat(repo); err == nil {
		if !info.IsDir() {
			return "", errors.New("RESOURCE_CACHE_INVALID")
		}
		if _, err := cache.git(ctx, repo, "remote", "set-url", "origin", remote); err != nil {
			return "", fmt.Errorf("RESOURCE_CACHE_REMOTE_FAILED: %w", err)
		}
		return repo, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(repo), 0o700); err != nil {
		return "", err
	}
	if _, err := cache.git(ctx, "", "init", "--bare", repo); err != nil {
		return "", fmt.Errorf("RESOURCE_CACHE_INIT_FAILED: %w", err)
	}
	if _, err := cache.git(ctx, repo, "remote", "add", "origin", remote); err != nil {
		return "", fmt.Errorf("RESOURCE_CACHE_REMOTE_FAILED: %w", err)
	}
	for _, setting := range [][2]string{
		{"remote.origin.promisor", "true"},
		{"remote.origin.partialclonefilter", "blob:none"},
		{"extensions.partialclone", "origin"},
		{"core.repositoryformatversion", "1"},
	} {
		if _, err := cache.git(ctx, repo, "config", setting[0], setting[1]); err != nil {
			return "", err
		}
	}
	return repo, nil
}
