package publish

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
)

var entryIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

func PreviewPublish(ctx context.Context, config Config, input Input) (Preview, error) {
	if err := validateInput(input); err != nil {
		return Preview{}, err
	}
	if config.Repository == "" {
		config.Repository = input.TargetSource.Repository
	}
	if config.Branch == "" {
		config.Branch = input.TargetSource.Branch
	}
	prepared, err := prepareConfig(ctx, config)
	if err != nil {
		return Preview{}, err
	}
	client, err := newClient(prepared)
	if err != nil {
		return Preview{}, err
	}
	writer, err := client.currentUser(ctx)
	if err != nil {
		return Preview{}, err
	}
	project, err := client.project(ctx)
	if err != nil {
		return Preview{}, err
	}
	branchName := strings.TrimSpace(prepared.Branch)
	if branchName == "" {
		branchName = project.DefaultBranch
	}
	if branchName == "" {
		return Preview{}, errors.New("PUBLISH_BRANCH_REQUIRED")
	}
	target, err := client.branch(ctx, branchName)
	if err != nil {
		if errors.Is(err, ErrProjectNotFound) {
			return Preview{}, errors.New("PUBLISH_BRANCH_NOT_FOUND")
		}
		return Preview{}, err
	}
	protected, err := client.protectedBranches(ctx)
	if err != nil {
		return Preview{}, err
	}
	rule := findProtectedBranch(protected, branchName)
	direct := target.CanPush && !input.ForceMergeRequest
	sorted := sortedFiles(input.Files)
	files := make([]File, 0, len(sorted))
	previewFiles := make([]map[string]any, 0, len(sorted))
	for _, file := range sorted {
		filePath, err := cleanPath(file.Path)
		if err != nil {
			return Preview{}, err
		}
		state, exists, err := currentFile(ctx, client, filePath, branchName)
		if err != nil {
			return Preview{}, err
		}
		if file.Action == "" {
			if exists {
				file.Action = ActionUpdate
			} else {
				file.Action = ActionCreate
			}
		}
		switch file.Action {
		case ActionCreate:
			if exists {
				return Preview{}, fmt.Errorf("PUBLISH_FILE_CONFLICT: %s already exists", filePath)
			}
		case ActionUpdate:
			if !exists {
				return Preview{}, fmt.Errorf("PUBLISH_FILE_MISSING: %s", filePath)
			}
		case ActionDelete:
			if !exists {
				return Preview{}, fmt.Errorf("PUBLISH_FILE_MISSING: %s", filePath)
			}
		default:
			return Preview{}, fmt.Errorf("PUBLISH_ACTION_INVALID: %s", file.Action)
		}
		file.Path = filePath
		if exists {
			file.lastCommitID = state.LastCommitID
		}
		change := string(file.Action)
		if file.Action == ActionCreate {
			change = "add"
		}
		if file.Action == ActionUpdate {
			change = "modify"
		}
		files = append(files, file)
		previewFiles = append(previewFiles, map[string]any{"path": filePath, "change": change})
	}
	rules := branchRules(rule, direct)
	source := input.TargetSource
	source.Branch = branchName
	return Preview{
		Contract: contracts.PublishPreview{
			TargetSource: source,
			Files:        previewFiles,
			BranchRules:  rules,
			Writer: map[string]any{
				"id":    fmt.Sprint(writer.ID),
				"name":  writer.Name,
				"email": writer.Email,
			},
		},
		Files:    files,
		Direct:   direct,
		StartSHA: target.Commit.ID,
	}, nil
}

func validateInput(input Input) error {
	switch input.Kind {
	case KindCase, KindResource, KindPlugin:
	default:
		return errors.New("PUBLISH_KIND_INVALID")
	}
	if input.EntryID == "" || strings.TrimSpace(input.EntryID) != input.EntryID {
		return errors.New("PUBLISH_ENTRY_ID_INVALID")
	}
	if !entryIDPattern.MatchString(input.EntryID) {
		return errors.New("PUBLISH_ENTRY_ID_INVALID")
	}
	if input.TargetSource.Kind != string(input.Kind) {
		return errors.New("PUBLISH_TARGET_KIND_INVALID")
	}
	manifestPath, err := cleanPath(input.TargetSource.ManifestPath)
	if err != nil {
		return err
	}
	entryRoot := path.Dir(manifestPath)
	if path.Base(entryRoot) != input.EntryID {
		return errors.New("PUBLISH_TARGET_PATH_INVALID")
	}
	if len(input.Files) == 0 {
		return errors.New("PUBLISH_FILES_REQUIRED")
	}
	seen := map[string]bool{}
	for _, file := range input.Files {
		filePath, err := cleanPath(file.Path)
		if err != nil {
			return err
		}
		if !strings.HasPrefix(filePath, entryRoot+"/") || input.Kind == KindResource && filePath != manifestPath {
			return fmt.Errorf("PUBLISH_PATH_OUTSIDE_ENTRY: %s", filePath)
		}
		if seen[filePath] {
			return fmt.Errorf("PUBLISH_FILE_DUPLICATE: %s", filePath)
		}
		seen[filePath] = true
		if file.Action != ActionDelete && len(file.Content) == 0 {
			return fmt.Errorf("PUBLISH_FILE_CONTENT_REQUIRED: %s", filePath)
		}
		switch file.Encoding {
		case "", "text", "base64":
		default:
			return fmt.Errorf("PUBLISH_FILE_ENCODING_INVALID: %s", file.Encoding)
		}
	}
	return nil
}

func currentFile(ctx context.Context, client *gitLabClient, filePath, ref string) (fileState, bool, error) {
	state, err := client.file(ctx, filePath, ref)
	if err == nil {
		return state, true, nil
	}
	if errors.Is(err, ErrFileMissing) {
		return fileState{}, false, nil
	}
	return fileState{}, false, err
}

func findProtectedBranch(branches []protectedBranch, name string) *protectedBranch {
	for i := range branches {
		if branches[i].Name == name {
			return &branches[i]
		}
	}
	return nil
}

func branchRules(rule *protectedBranch, direct bool) []string {
	protection := "protected: false"
	if rule != nil {
		protection = "protected: true"
	}
	if direct {
		return []string{protection, "direct-push: allowed"}
	}
	return []string{protection, "direct-push: merge-request-required"}
}

func cleanPath(value string) (string, error) {
	value = strings.TrimSpace(value)
	clean := path.Clean(value)
	if value == "" || clean != value || path.IsAbs(clean) || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.ContainsAny(clean, "\\\x00\r\n") {
		return "", fmt.Errorf("PUBLISH_FILE_PATH_INVALID: %s", value)
	}
	return clean, nil
}

func sortedFiles(files []File) []File {
	out := append([]File(nil), files...)
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}
