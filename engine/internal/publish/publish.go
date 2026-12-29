package publish

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
)

// Publish uses the client that identified the writer and the bytes checked
// against the caller's review. Nothing is resolved again after this point.
func Publish(ctx context.Context, reviewed contracts.PublishPreview, current Preview) (contracts.PublishResult, error) {
	if !reflect.DeepEqual(reviewed, current.Contract) {
		return contracts.PublishResult{}, errors.New("PUBLISH_PLAN_STALE")
	}

	if len(current.files) == 0 {
		return contracts.PublishResult{}, errors.New("PUBLISH_NO_CHANGES")
	}
	client := current.client
	branch := reviewed.CommitBranch
	viaMR := reviewed.WriteMode == "merge-request"
	if viaMR {
		if err := client.createBranch(ctx, branch, reviewed.BaseCommit); err != nil {
			return contracts.PublishResult{}, &RemoteActionError{Action: "PUBLISH_BRANCH_FAILED", Branch: branch, Err: err}
		}
	}
	commit, err := client.commit(ctx, commitRequest{
		Branch:        branch,
		CommitMessage: current.message,
		Actions:       commitActions(current.files),
	})
	if err == nil && commit.ID == "" {
		err = errors.New("PUBLISH_COMMIT_RECEIPT_MISSING")
	}
	if err != nil {
		if viaMR {
			return contracts.PublishResult{Status: "partial", Branch: branch, FailedAction: "commit", Error: err.Error()}, nil
		}
		return contracts.PublishResult{}, &RemoteActionError{Action: "PUBLISH_COMMIT_FAILED", Branch: branch, Err: err}
	}
	result := contracts.PublishResult{Commit: commit.ID, Branch: branch, Status: "merged"}
	if !viaMR {
		return result, nil
	}
	mr, err := client.createMergeRequest(ctx, mergeRequestRequest{
		SourceBranch: branch,
		TargetBranch: reviewed.TargetSource.Branch,
		Title:        current.message,
	})
	if err == nil && mr.IID <= 0 {
		err = errors.New("PUBLISH_MERGE_REQUEST_RECEIPT_MISSING")
	}
	if err != nil {
		result.Status = "partial"
		result.FailedAction = "mergeRequest"
		result.Error = err.Error()
		return result, nil
	}
	result.Status = "draft"
	result.MergeRequest = fmt.Sprint(mr.IID)
	return result, nil
}

func commitMessage(input Input) string {
	if strings.TrimSpace(input.CommitMessage) != "" {
		return strings.TrimSpace(input.CommitMessage)
	}
	if input.EntryID == "" {
		return "publish"
	}
	return "publish " + string(input.Kind) + " " + input.EntryID
}

func commitActions(files []File) []commitAction {
	out := make([]commitAction, 0, len(files))
	for _, file := range files {
		action := string(file.Action)
		if file.Action == ActionCreate {
			action = "create"
		}
		if file.Action == ActionUpdate {
			action = "update"
		}
		entry := commitAction{Action: action, FilePath: file.Path, LastCommitID: file.lastCommitID}
		if file.Action != ActionDelete {
			entry.Encoding = file.Encoding
			if entry.Encoding == "" {
				entry.Encoding = "text"
			}
			if entry.Encoding == "base64" {
				entry.Content = base64.StdEncoding.EncodeToString(file.Content)
			} else {
				entry.Content = string(file.Content)
			}
		}
		out = append(out, entry)
	}
	return out
}
