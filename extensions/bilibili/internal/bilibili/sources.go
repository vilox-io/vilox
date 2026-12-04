package bilibili

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

type ResolveAppInput struct {
	Platform  string `json:"platform,omitempty"`
	Source    string `json:"source,omitempty"`
	Build     string `json:"build,omitempty"`
	Commit    string `json:"commit,omitempty"`
	Workspace string `json:"workspace,omitempty"`
}

type Resolution struct {
	Commits  map[string]string `json:"commits"`
	Fallback map[string]bool   `json:"fallback,omitempty"`
}

// ResolveApp reads the tested package's KNTR commit from Fawkes or the caller,
// then reads the bapis commit pinned by MODULE.bazel at that commit. A missing
// piece falls back to master and is reported in fallback.
func ResolveApp(ctx context.Context, input ResolveAppInput) (Resolution, error) {
	result := Resolution{Commits: map[string]string{}, Fallback: map[string]bool{}}
	kntr, err := openRepo("kntr")
	if err != nil {
		return result, err
	}
	commit := strings.TrimSpace(input.Commit)
	if commit == "" && input.Build != "" {
		commit, err = fawkesBuildCommit(ctx, input.Platform, input.Build)
		if err != nil {
			return result, err
		}
	}
	if commit == "" || commit == "master" {
		resolved, err := kntr.resolve(ctx, "master")
		if err != nil {
			result.Commits["kntr"] = "master"
		} else {
			result.Commits["kntr"] = resolved
		}
		result.Fallback["kntr"] = true
	} else {
		if !commitPattern.MatchString(commit) {
			return result, errors.New("BILIBILI_COMMIT_INVALID")
		}
		resolved, err := kntr.resolve(ctx, commit)
		if err != nil {
			fallback, fallbackErr := kntr.resolve(ctx, "master")
			if fallbackErr != nil {
				result.Commits["kntr"] = "master"
			} else {
				result.Commits["kntr"] = fallback
			}
			result.Fallback["kntr"] = true
		} else {
			result.Commits["kntr"] = resolved
		}
	}
	bapis, err := bapisPinnedCommit(ctx, kntr, result.Commits["kntr"])
	if err != nil {
		return result, err
	}
	if bapis == "" {
		result.Commits["bapis"] = "master"
		result.Fallback["bapis"] = true
	} else {
		result.Commits["bapis"] = bapis
	}
	return result, nil
}

var (
	gitOverride = regexp.MustCompile(`(?s)git_override\((.*?)\)`)
	moduleName  = regexp.MustCompile(`module_name\s*=\s*"([^"]+)"`)
	pinned      = regexp.MustCompile(`commit\s*=\s*"([0-9a-f]{40})"`)
)

func bapisPinnedCommit(ctx context.Context, kntr *gitRepo, commit string) (string, error) {
	commit, err := kntr.resolve(ctx, commit)
	if err != nil {
		return "", nil
	}
	present, err := kntr.has(ctx, commit+":MODULE.bazel")
	if err != nil {
		return "", err
	}
	if !present {
		return "", nil
	}
	raw, err := kntr.show(ctx, commit, "MODULE.bazel")
	if err != nil {
		return "", err
	}
	for _, block := range gitOverride.FindAllStringSubmatch(string(raw), -1) {
		name := moduleName.FindStringSubmatch(block[1])
		value := pinned.FindStringSubmatch(block[1])
		if len(name) == 2 && name[1] == "bapis" && len(value) == 2 {
			return value[1], nil
		}
	}
	return "", nil
}

type SearchInput struct {
	Query          string   `json:"query"`
	Kinds          []string `json:"kinds,omitempty"`
	Paths          []string `json:"paths,omitempty"`
	Commit         string   `json:"commit,omitempty"`
	AppCommit      string   `json:"appCommit,omitempty"`
	ProtocolCommit string   `json:"protocolCommit,omitempty"`
}

type SearchResult struct {
	Source  string `json:"source"`
	Ref     string `json:"ref"`
	Title   string `json:"title"`
	Snippet string `json:"snippet"`
}

type SearchOutput struct {
	Results []SearchResult `json:"results"`
	Skipped int            `json:"skipped"`
}

func SearchSources(ctx context.Context, input SearchInput) (SearchOutput, error) {
	if strings.TrimSpace(input.Query) == "" {
		return SearchOutput{}, errors.New("BILIBILI_SEARCH_QUERY_REQUIRED")
	}
	kinds := map[string]bool{"code": true, "knowledge": true, "protocol": true}
	if len(input.Kinds) != 0 {
		kinds = map[string]bool{}
		for _, kind := range input.Kinds {
			kinds[kind] = true
		}
	}
	commit := input.Commit
	if commit == "" {
		commit = input.AppCommit
	}
	if commit == "" {
		commit = "master"
	}
	output := SearchOutput{Results: []SearchResult{}}
	skipped := map[string]bool{}
	if kinds["code"] || kinds["knowledge"] {
		kntr, err := openRepo("kntr")
		if err != nil {
			return output, err
		}
		resolved, err := kntr.resolve(ctx, commit)
		if err != nil {
			return output, err
		}
		if kinds["code"] {
			paths := input.Paths
			if len(paths) == 0 {
				paths = []string{"srcs/"}
			}
			lines, missing, err := kntr.grep(ctx, resolved, input.Query, paths, 20)
			if err != nil {
				return output, err
			}
			for _, name := range missing {
				skipped[name] = true
			}
			for _, line := range lines {
				if result, ok := grepResult("kntr", "kntr", resolved, line); ok {
					output.Results = append(output.Results, result)
				}
			}
		}
		if kinds["knowledge"] {
			lines, missing, err := kntr.grep(ctx, resolved, input.Query, []string{":(glob)**/.knowledge/**"}, 20)
			if err != nil {
				return output, err
			}
			for _, name := range missing {
				skipped[name] = true
			}
			for _, line := range lines {
				if result, ok := grepResult("knowledge", "knowledge", resolved, line); ok {
					output.Results = append(output.Results, result)
				}
			}
		}
	}
	if kinds["protocol"] {
		bapis, err := openRepo("bapis")
		if err != nil {
			return output, err
		}
		reference := input.ProtocolCommit
		if reference == "" {
			kntr, repoErr := openRepo("kntr")
			if repoErr != nil {
				return output, repoErr
			}
			reference, repoErr = bapisPinnedCommit(ctx, kntr, commit)
			if repoErr != nil {
				return output, repoErr
			}
		}
		if reference == "" {
			reference = "master"
		}
		resolved, err := bapis.resolve(ctx, reference)
		if err != nil {
			return output, err
		}
		lines, missing, err := bapis.grep(ctx, resolved, input.Query, []string{"bilibili"}, 20)
		if err != nil {
			return output, err
		}
		for _, name := range missing {
			skipped[name] = true
		}
		for _, line := range lines {
			if result, ok := grepResult("bapis", "bapis", resolved, line); ok {
				output.Results = append(output.Results, result)
			}
		}
	}
	if kinds["knowledge"] {
		results, err := zhiliaoSearch(ctx, input.Query, 10)
		if err != nil {
			return output, err
		}
		output.Results = append(output.Results, results...)
	}
	output.Skipped = len(skipped)
	return output, nil
}

func grepResult(source, id, commit, line string) (SearchResult, bool) {
	parts := strings.SplitN(line, ":", 4)
	if len(parts) != 4 {
		return SearchResult{}, false
	}
	name := parts[1]
	snippet := strings.TrimSpace(parts[3])
	if len(snippet) > 240 {
		snippet = snippet[:240]
	}
	return SearchResult{
		Source:  source,
		Ref:     id + "@" + commit + ":" + name,
		Title:   path.Base(name),
		Snippet: snippet,
	}, true
}

type ReadOutput struct {
	Ref    string `json:"ref"`
	Body   string `json:"body"`
	Commit string `json:"commit,omitempty"`
}

func ReadSource(ctx context.Context, ref string) (ReadOutput, error) {
	if strings.HasPrefix(ref, "zhiliao:") {
		return zhiliaoRead(ctx, strings.TrimPrefix(ref, "zhiliao:"))
	}
	repository, commit, name, err := parseRef(ref)
	if err != nil {
		return ReadOutput{}, err
	}
	repo, err := openRepo(repository)
	if err != nil {
		return ReadOutput{}, err
	}
	resolved, err := repo.resolve(ctx, commit)
	if err != nil {
		return ReadOutput{}, err
	}
	data, err := repo.show(ctx, resolved, name)
	if err != nil {
		return ReadOutput{}, err
	}
	return ReadOutput{Ref: ref, Body: string(data), Commit: resolved}, nil
}

func parseRef(ref string) (repository, commit, name string, err error) {
	repository = "kntr"
	value := ref
	if index := strings.Index(value, "@"); index > 0 {
		repository, value = value[:index], value[index+1:]
	}
	parts := strings.SplitN(value, ":", 2)
	if len(parts) != 2 || !validRepoPath(parts[1]) || parts[0] == "" {
		return "", "", "", errors.New("BILIBILI_REF_INVALID")
	}
	if repository != "kntr" && repository != "knowledge" && repository != "bapis" {
		return "", "", "", errors.New("BILIBILI_REF_INVALID")
	}
	if repository == "knowledge" {
		repository = "kntr"
	}
	return repository, parts[0], parts[1], nil
}

func CompileDescriptor(ctx context.Context, reference string) (map[string]any, error) {
	bapis, err := openRepo("bapis")
	if err != nil {
		return nil, err
	}
	commit, err := bapis.resolve(ctx, reference)
	if err != nil {
		return nil, err
	}
	home, err := repoHome()
	if err != nil {
		return nil, err
	}
	file := filepath.Join(home, "descriptors", commit+".desc")
	if _, err := os.Stat(file); err == nil {
		return map[string]any{"file": file}, nil
	}
	paths, err := bapis.files(ctx, commit, "bilibili")
	if err != nil {
		return nil, err
	}
	roots := []string{}
	for _, name := range paths {
		if strings.HasSuffix(name, ".proto") {
			roots = append(roots, name)
		}
	}
	if len(roots) == 0 {
		return nil, errors.New("PROTOCOL_SOURCE_NO_PROTOS")
	}
	thirdParty, err := bapis.files(ctx, commit, "third_party")
	if err != nil {
		return nil, err
	}
	includes := map[string]string{}
	for _, name := range thirdParty {
		if !strings.HasSuffix(name, ".proto") {
			continue
		}
		raw, err := bapis.show(ctx, commit, name)
		if err != nil {
			return nil, err
		}
		includes[strings.TrimPrefix(name, "third_party/")] = string(raw)
	}
	bundle, err := CompileBapis(ctx, BapisInput{Repository: bapis.dir, Reference: commit, Roots: roots, Includes: includes})
	if err != nil {
		return nil, err
	}
	if err := writeFileAtomic(file, bundle.Descriptor); err != nil {
		return nil, err
	}
	return map[string]any{"file": file}, nil
}

func writeFileAtomic(name string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(name), ".tmp-")
	if err != nil {
		return err
	}
	temp := file.Name()
	defer os.Remove(temp)
	_, err = file.Write(data)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Chmod(temp, 0o600); err != nil {
		return err
	}
	return os.Rename(temp, name)
}
