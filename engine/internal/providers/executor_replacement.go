package providers

import (
	"context"
	"dev.vilox/engine/internal/contracts"
)

// ExecutorReplacementScope is private, frozen by the official platform reader.
// It is not a native input receipt and never changes an old input's outcome.
type ExecutorReplacementScope struct {
	Device        contracts.Device `json:"device"`
	PreparationID string           `json:"preparationId"`
	ReplacementID string           `json:"replacementId"`
	Hardware      string           `json:"hardware"`
	Boot          string           `json:"boot"`
	UserID        string           `json:"userId"`
	TransportID   string           `json:"transportId"`
	PackageID     string           `json:"packageId"`
}

type ExecutorRetirement struct {
	Proof     string `json:"proof,omitempty"`
	ErrorCode string `json:"errorCode,omitempty"`
	Terminal  bool   `json:"terminal"`
}

// Retire is called at most once, after Authority's FULL dispatch checkpoint.
// Inspect reads the original platform transaction; it cannot repeat its effects.
type ExecutorReplacementAdapter interface {
	PlanExecutorReplacement(context.Context, contracts.PreparationRecord, string) (ExecutorReplacementScope, error)
	RetireExecutor(context.Context, ExecutorReplacementScope) (ExecutorRetirement, error)
	InspectExecutorRetirement(context.Context, ExecutorReplacementScope) (ExecutorRetirement, error)
}
