package publish

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
)

func Publish(ctx context.Context, config Config, preview Preview, input Input) (Result, error) {
	if config.Repository == "" {
		config.Repository = preview.Contract.TargetSource.Repository
	}
	if config.Branch == "" {
		config.Branch = preview.Contract.TargetSource.Branch
	}
	prepared, err := prepareConfig(ctx, config)
	if err != nil {
		return Result{}, err
	}
	if !preview.Direct {
		return publishMergeRequest(ctx, prepared, preview, input)
	}
	client, err := newClient(prepared)
	if err != nil {
		return Result{}, err
	}
	response, err := client.commit(ctx, commitRequest{
		Branch:        preview.Contract.TargetSource.Branch,
		CommitMessage: commitMessage(input),
		Actions:       commitActions(preview.Files),
	})
	if err != nil {
		return Result{}, &RemoteActionError{Action: "PUBLISH_COMMIT_FAILED", Branch: preview.Contract.TargetSource.Branch, Err: err}
	}
	return Result{Contract: commitResult(response.ID)}, nil
}

func publishMergeRequest(ctx context.Context, config Config, preview Preview, input Input) (Result, error) {
	client, err := newClient(config)
	if err != nil {
		return Result{}, err
	}
	branchName := "vilox/publish/" + string(input.Kind) + "/" + input.EntryID
	if err := client.createBranch(ctx, branchName, preview.StartSHA); err != nil {
		return Result{}, &RemoteActionError{Action: "PUBLISH_BRANCH_FAILED", Branch: branchName, Err: err}
	}
	commit, err := client.commit(ctx, commitRequest{
		Branch:        branchName,
		CommitMessage: commitMessage(input),
		Actions:       commitActions(preview.Files),
	})
	if err != nil {
		return Result{}, &RemoteActionError{Action: "PUBLISH_COMMIT_FAILED", Branch: branchName, Err: err}
	}
	mr, err := client.createMergeRequest(ctx, mergeRequestRequest{
		SourceBranch: branchName,
		TargetBranch: preview.Contract.TargetSource.Branch,
		Title:        commitMessage(input),
	})
	if err != nil {
		return Result{Contract: contracts.PublishResult{Commit: commit.ID, Status: "draft"}}, &RemoteActionError{
			Action: "PUBLISH_MERGE_REQUEST_FAILED",
			Commit: commit.ID,
			Branch: branchName,
			Err:    err,
		}
	}
	return Result{Contract: contracts.PublishResult{
		Commit:       commit.ID,
		MergeRequest: fmt.Sprint(mr.IID),
		Status:       "draft",
	}}, nil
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

func commitResult(sha string) contracts.PublishResult {
	if sha == "" {
		return contracts.PublishResult{}
	}
	return contracts.PublishResult{Commit: sha, Status: "merged"}
}
