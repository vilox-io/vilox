package publish

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
)

func Status(ctx context.Context, config Config, reference StatusReference) (Result, error) {
	reference.Commit = strings.TrimSpace(reference.Commit)
	hasCommit := reference.Commit != ""
	hasMergeRequest := reference.MergeRequest > 0
	if reference.MergeRequest < 0 {
		return Result{}, errors.New("PUBLISH_REFERENCE_INVALID")
	}
	if hasCommit && hasMergeRequest {
		return Result{}, errors.New("PUBLISH_REFERENCE_AMBIGUOUS")
	}
	if !hasCommit && !hasMergeRequest {
		return Result{}, errors.New("PUBLISH_REFERENCE_REQUIRED")
	}
	prepared, err := prepareConfig(ctx, config)
	if err != nil {
		return Result{}, err
	}
	client, err := newClient(prepared)
	if err != nil {
		return Result{}, err
	}
	if hasMergeRequest {
		mr, err := client.mergeRequest(ctx, reference.MergeRequest)
		if err != nil {
			if errors.Is(err, ErrProjectNotFound) {
				return Result{}, errors.New("PUBLISH_MERGE_REQUEST_NOT_FOUND")
			}
			return Result{}, err
		}
		if mr.IID != reference.MergeRequest || mr.TargetBranch != prepared.Branch {
			return Result{}, errors.New("PUBLISH_MERGE_REQUEST_TARGET_MISMATCH")
		}
		status, err := mergeRequestStatus(mr.State)
		if err != nil {
			return Result{}, err
		}
		commit := mr.MergeCommit
		if commit == "" {
			commit = mr.SHA
		}
		return Result{Contract: contracts.PublishResult{
			Commit:       commit,
			MergeRequest: fmt.Sprint(mr.IID),
			Status:       status,
		}}, nil
	}
	project, err := client.project(ctx)
	if err != nil {
		return Result{}, err
	}
	branchName := prepared.Branch
	if branchName == "" {
		branchName = project.DefaultBranch
	}
	branches, err := client.commitBranches(ctx, reference.Commit)
	if err != nil {
		if errors.Is(err, ErrProjectNotFound) {
			return Result{}, errors.New("PUBLISH_COMMIT_NOT_FOUND")
		}
		return Result{}, err
	}
	if len(branches) == 0 {
		return Result{}, errors.New("PUBLISH_COMMIT_NOT_PUBLISHED")
	}
	status := "draft"
	for _, published := range branches {
		if published == branchName {
			status = "merged"
			break
		}
	}
	return Result{Contract: contracts.PublishResult{Commit: reference.Commit, Status: status}}, nil
}

func mergeRequestStatus(state string) (string, error) {
	switch state {
	case "opened", "reopened", "locked":
		return "draft", nil
	case "merged":
		return "merged", nil
	case "closed":
		return "closed", nil
	default:
		return "", fmt.Errorf("PUBLISH_MR_STATE_INVALID: %s", state)
	}
}
