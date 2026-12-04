package bilibili

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	kntrRemote  = "git@git.bilibili.co:app/kntr.git"
	bapisRemote = "git@git.bilibili.co:bapis/bapis.git"
	kntrObjects = "/Users/aeatho/Android/AndroidStudioProjects/kntr/.git/objects"
)

var commitPattern = regexp.MustCompile(`^[0-9a-f]{4,64}$`)

type gitRepo struct {
	dir       string
	remote    string
	alternate string
	full      bool
}

func repoHome() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".vilox", "bilibili"), nil
}

func openRepo(name string) (*gitRepo, error) {
	home, err := repoHome()
	if err != nil {
		return nil, err
	}
	repo := &gitRepo{dir: filepath.Join(home, name+".git")}
	switch name {
	case "kntr":
		repo.remote = kntrRemote
		repo.alternate = kntrObjects
	case "bapis":
		repo.remote = bapisRemote
		repo.full = true
	default:
		return nil, errors.New("BILIBILI_SOURCE_UNSUPPORTED")
	}
	if err := repo.ensure(); err != nil {
		return nil, err
	}
	return repo, nil
}

func (r *gitRepo) ensure() error {
	if info, err := os.Stat(r.dir); err == nil {
		if !info.IsDir() {
			return errors.New("BILIBILI_GIT_REPOSITORY_INVALID")
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(r.dir), 0o700); err != nil {
		return err
	}
	if r.full {
		if _, err := runGit(context.Background(), "", "clone", "--bare", r.remote, r.dir); err != nil {
			return err
		}
		return nil
	}
	if _, err := runGit(context.Background(), "", "init", "--bare", r.dir); err != nil {
		return err
	}
	if _, err := runGit(context.Background(), r.dir, "remote", "add", "origin", r.remote); err != nil {
		return err
	}
	if r.alternate != "" {
		if _, err := os.Stat(r.alternate); err == nil {
			if err := os.MkdirAll(filepath.Join(r.dir, "objects", "info"), 0o700); err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(r.dir, "objects", "info", "alternates"), []byte(r.alternate+"\n"), 0o600); err != nil {
				return err
			}
		}
		for _, setting := range [][2]string{
			{"remote.origin.promisor", "true"},
			{"remote.origin.partialclonefilter", "blob:none"},
			{"extensions.partialclone", "origin"},
			{"core.repositoryformatversion", "1"},
		} {
			if _, err := runGit(context.Background(), r.dir, "config", setting[0], setting[1]); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *gitRepo) resolve(ctx context.Context, ref string) (string, error) {
	if commitPattern.MatchString(ref) {
		if _, err := runGit(ctx, r.dir, "cat-file", "-e", ref+"^{commit}"); err == nil {
			return r.commit(ctx, ref)
		}
		if _, err := runGit(ctx, r.dir, r.fetchArgs(ref)...); err != nil {
			return "", fmt.Errorf("BILIBILI_COMMIT_UNAVAILABLE: %w", err)
		}
		return r.commit(ctx, ref)
	}
	if ref != "master" {
		return "", errors.New("BILIBILI_COMMIT_INVALID")
	}
	if _, err := runGit(ctx, r.dir, "rev-parse", "--verify", "refs/heads/master"); err != nil {
		if _, err := runGit(ctx, r.dir, r.fetchArgs("master:refs/heads/master")...); err != nil {
			return "", fmt.Errorf("BILIBILI_COMMIT_UNAVAILABLE: %w", err)
		}
	}
	output, err := runGit(ctx, r.dir, "rev-parse", "--verify", "refs/heads/master^{commit}")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(output)), nil
}

func (r *gitRepo) fetchArgs(ref string) []string {
	if r.alternate == "" {
		return []string{"fetch", "origin", ref}
	}
	return []string{"fetch", "--filter=blob:none", "origin", ref}
}

func (r *gitRepo) commit(ctx context.Context, ref string) (string, error) {
	output, err := runGit(ctx, r.dir, "rev-parse", "--verify", ref+"^{commit}")
	if err != nil {
		return "", err
	}
	commit := strings.TrimSpace(string(output))
	if !commitPattern.MatchString(commit) {
		return "", errors.New("BILIBILI_COMMIT_INVALID")
	}
	return commit, nil
}

func (r *gitRepo) show(ctx context.Context, commit, name string) ([]byte, error) {
	if !validRepoPath(name) {
		return nil, errors.New("BILIBILI_PATH_INVALID")
	}
	return r.output(ctx, 16<<20, "show", commit+":"+name)
}

func (r *gitRepo) has(ctx context.Context, object string) (bool, error) {
	_, err := runGit(ctx, r.dir, "cat-file", "-e", object)
	if err == nil {
		return true, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && (exit.ExitCode() == 1 || exit.ExitCode() == 128) {
		return false, nil
	}
	return false, err
}

func (r *gitRepo) files(ctx context.Context, commit, directory string) ([]string, error) {
	if directory != "" && !validRepoPath(directory) {
		return nil, errors.New("BILIBILI_PATH_INVALID")
	}
	args := []string{"ls-tree", "-r", "--name-only", commit}
	if directory != "" {
		args = append(args, "--", directory)
	}
	output, err := r.output(ctx, 8<<20, args...)
	if err != nil {
		return nil, err
	}
	return strings.Fields(string(output)), nil
}

func (r *gitRepo) grep(ctx context.Context, commit, query string, pathspec []string, limit int) ([]string, []string, error) {
	args := []string{"grep", "-n", "-I", "-F", "--no-color", "-e", query, commit}
	if len(pathspec) != 0 {
		args = append(args, "--")
		args = append(args, pathspec...)
	}
	command := exec.CommandContext(ctx, "git", append([]string{"-C", r.dir, "--no-pager"}, args...)...)
	command.Env = gitEnv()
	var stdout, stderr bytes.Buffer
	command.Stdout = &limitedBuffer{buffer: &stdout, limit: 8 << 20}
	command.Stderr = &limitedBuffer{buffer: &stderr, limit: 8 << 20}
	err := command.Run()
	missing := missingObjects(stderr.String())
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return nil, missing, nil
		}
		return nil, missing, err
	}
	if stdout.Len() == 0 {
		return nil, missing, nil
	}
	lines := strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n")
	if len(lines) > limit {
		lines = lines[:limit]
	}
	return lines, missing, nil
}

func (r *gitRepo) output(ctx context.Context, limit int, args ...string) ([]byte, error) {
	command := exec.CommandContext(ctx, "git", append([]string{"-C", r.dir, "--no-pager"}, args...)...)
	command.Env = gitEnv()
	var stdout, stderr bytes.Buffer
	command.Stdout = &limitedBuffer{buffer: &stdout, limit: limit}
	command.Stderr = &limitedBuffer{buffer: &stderr, limit: 64 << 10}
	err := command.Run()
	if err != nil {
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %s", err, message)
	}
	return stdout.Bytes(), nil
}

func runGit(ctx context.Context, dir string, args ...string) ([]byte, error) {
	if dir != "" {
		args = append([]string{"-C", dir}, args...)
	}
	command := exec.CommandContext(ctx, "git", args...)
	command.Env = gitEnv()
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err != nil {
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %s", err, message)
	}
	return stdout.Bytes(), nil
}

var missingObject = regexp.MustCompile(`'([^']+)': unable to read`)

func gitEnv() []string {
	environment := []string{}
	for _, value := range os.Environ() {
		if !strings.HasPrefix(value, "GIT_NO_LAZY_FETCH=") {
			environment = append(environment, value)
		}
	}
	return append(environment, "GIT_NO_LAZY_FETCH=1")
}

func missingObjects(stderr string) []string {
	names := []string{}
	seen := map[string]bool{}
	for _, match := range missingObject.FindAllStringSubmatch(stderr, -1) {
		_, name, ok := strings.Cut(match[1], ":")
		if !ok || seen[name] {
			continue
		}
		seen[name] = true
		names = append(names, name)
	}
	return names
}

type limitedBuffer struct {
	buffer *bytes.Buffer
	limit  int
}

func (w *limitedBuffer) Write(data []byte) (int, error) {
	remaining := w.limit - w.buffer.Len()
	if remaining > 0 {
		if len(data) < remaining {
			remaining = len(data)
		}
		_, _ = w.buffer.Write(data[:remaining])
	}
	return len(data), nil
}

func validRepoPath(name string) bool {
	return name != "" && name != "." && !strings.HasPrefix(name, "/") && !strings.HasPrefix(name, "../") && !strings.Contains(name, "\\") && !strings.Contains(name, "\x00") && filepath.ToSlash(filepath.Clean(name)) == name
}
