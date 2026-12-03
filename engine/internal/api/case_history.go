package api

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

type caseHistoryVersion struct {
	Commit  string `json:"commit"`
	Date    string `json:"date"`
	Author  string `json:"author"`
	Message string `json:"message"`
}

type caseHistoryVersions struct {
	Versions []caseHistoryVersion `json:"versions"`
}

type caseHistorySource struct {
	Commit string `json:"commit"`
	Source string `json:"source"`
}

var caseHistoryCommitPattern = regexp.MustCompile(`^[0-9a-fA-F]{7,40}$`)

func (s *Server) caseHistory(ctx context.Context, workspace, original, commit string) (any, error) {
	w, err := s.workspace(ctx, workspace)
	if err != nil {
		return nil, err
	}
	return readCaseHistory(ctx, w.Root, original, commit)
}

func readCaseHistory(ctx context.Context, root, original, commit string) (any, error) {
	name, err := caseHistoryPath(original)
	if err != nil {
		return nil, err
	}
	if commit != "" {
		if !caseHistoryCommitPattern.MatchString(commit) {
			return nil, errors.New("CASE_COMMIT_INVALID")
		}
		output, err := exec.CommandContext(ctx, "git", "-C", root, "show", commit+":"+name).Output()
		if err != nil {
			return nil, err
		}
		return caseHistorySource{Commit: commit, Source: string(output)}, nil
	}
	if !isGitWorktree(ctx, root) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return caseHistoryVersions{Versions: []caseHistoryVersion{}}, nil
	}
	output, err := exec.CommandContext(ctx, "git", "-C", root, "log", "--follow", "--format=%H%x1f%aI%x1f%an%x1f%s", "-n", "30", "--", name).Output()
	if err != nil {
		return nil, err
	}
	return parseCaseHistory(output)
}

func isGitWorktree(ctx context.Context, root string) bool {
	return exec.CommandContext(ctx, "git", "-C", root, "rev-parse", "--is-inside-work-tree").Run() == nil
}

func caseHistoryPath(value string) (string, error) {
	if strings.TrimSpace(value) == "" {
		return "", errors.New("CASE_PATH_REQUIRED")
	}
	name := filepath.ToSlash(filepath.Clean(value))
	if name == "cases" || !strings.HasPrefix(name, "cases/") {
		return "", errors.New("CASE_PATH_INVALID")
	}
	return name, nil
}

func parseCaseHistory(output []byte) (caseHistoryVersions, error) {
	versions := []caseHistoryVersion{}
	for _, line := range strings.Split(string(output), "\n") {
		if line == "" {
			continue
		}
		fields := strings.SplitN(line, "\x1f", 4)
		if len(fields) != 4 {
			return caseHistoryVersions{}, errors.New("CASE_HISTORY_INVALID")
		}
		versions = append(versions, caseHistoryVersion{Commit: fields[0], Date: fields[1], Author: fields[2], Message: fields[3]})
	}
	return caseHistoryVersions{Versions: versions}, nil
}
