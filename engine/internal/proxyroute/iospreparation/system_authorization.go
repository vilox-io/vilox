package iospreparation

import (
	"context"
	"encoding/json"
	"errors"
)

type SystemOperation string

const (
	SystemApply   SystemOperation = "apply"
	SystemRestore SystemOperation = "restore"
)

var (
	ErrSystemAuthorizationRequired = errors.New("IOS_PROXY_SYSTEM_AUTHORIZATION_REQUIRED")
	ErrInteractiveRestoreRequired  = errors.New("IOS_PROXY_INTERACTIVE_RESTORE_REQUIRED")
)

type humanSystemApprovalKey struct{}
type writerTransactionKey struct{}
type heldSystemAuthorizationKey struct{}
type humanSystemApproval struct {
	planID, planHash, bindingHash string
	operation                     SystemOperation
}
type writerTransaction struct {
	plan      Plan
	operation SystemOperation
}

// WithHumanSystemAuthorization records an exact product approval, not an OS
// credential. Only the authority's verified human entry point may call it.
// The bounded component obtains and holds AuthorizationRef for this Session.
func WithHumanSystemAuthorization(ctx context.Context, p Plan, a Authorization, op SystemOperation) (context.Context, error) {
	if !systemWriterPlanValid(p) || op != SystemApply && op != SystemRestore || !authorized(p, a) {
		return ctx, ErrAuthorization
	}
	return context.WithValue(ctx, humanSystemApprovalKey{}, humanSystemApproval{p.ID, p.Hash, p.BindingHash, op}), nil
}

func systemWriterPlanValid(p Plan) bool {
	return p.ID != "" && p.Scope == "shared-mac-host" && len(p.Changes) != 0 && p.Hash != "" && p.Hash == PlanHash(p) && p.BindingHash == BindingHash(p.Binding)
}

func withWriterTransaction(ctx context.Context, p Plan, op SystemOperation) context.Context {
	return context.WithValue(ctx, writerTransactionKey{}, writerTransaction{p, op})
}

func systemApprovalMatches(ctx context.Context, p Plan, op SystemOperation) bool {
	a, ok := ctx.Value(humanSystemApprovalKey{}).(humanSystemApproval)
	return ok && a == (humanSystemApproval{p.ID, p.Hash, p.BindingHash, op})
}

// SystemWriterPreflight checks per-request product consent only. It never asks
// Security Server for rights and does not claim macOS granted permission.
func SystemWriterPreflight(ctx context.Context, p Plan) error {
	if !systemWriterPlanValid(p) {
		return ErrInvalid
	}
	if held, ok := ctx.Value(heldSystemAuthorizationKey{}).(string); ok && held == p.Hash {
		return nil
	}
	op := SystemApply
	if tx, ok := ctx.Value(writerTransactionKey{}).(writerTransaction); ok {
		op = tx.operation
	} else if a, ok := ctx.Value(humanSystemApprovalKey{}).(humanSystemApproval); ok {
		op = a.operation
	}
	if !systemApprovalMatches(ctx, p, op) {
		if op == SystemRestore {
			return ErrInteractiveRestoreRequired
		}
		return ErrSystemAuthorizationRequired
	}
	return nil
}

func withHeldSystemAuthorization(ctx context.Context, p Plan) context.Context {
	return context.WithValue(ctx, heldSystemAuthorizationKey{}, p.Hash)
}

func requiresSystemAuthorization(p Platform) bool {
	return p.SystemAuthorizationRequired()
}

type componentSystemAuthorization struct {
	Plan             []byte          `json:"plan"`
	PlanHash         string          `json:"planHash"`
	BindingHash      string          `json:"bindingHash"`
	Operation        SystemOperation `json:"operation"`
	AllowInteraction bool            `json:"allowInteraction"`
}

type componentSwapRequest struct {
	Swap
	Authorization componentSystemAuthorization `json:"authorization"`
}

func boundComponentSwap(ctx context.Context, change Swap) (componentSwapRequest, error) {
	tx, ok := ctx.Value(writerTransactionKey{}).(writerTransaction)
	if !ok || !systemWriterPlanValid(tx.plan) || tx.operation != SystemApply && tx.operation != SystemRestore {
		return componentSwapRequest{}, ErrAuthorization
	}
	p := tx.plan
	allow := systemApprovalMatches(ctx, p, tx.operation)
	if _, present := ctx.Value(humanSystemApprovalKey{}).(humanSystemApproval); present && !allow {
		return componentSwapRequest{}, ErrAuthorization
	}
	p.Hash = ""
	raw, err := json.Marshal(p)
	if err != nil {
		return componentSwapRequest{}, err
	}
	return componentSwapRequest{change, componentSystemAuthorization{raw, tx.plan.Hash, p.BindingHash, tx.operation, allow}}, nil
}
