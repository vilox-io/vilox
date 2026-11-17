package providers

import (
	"context"
	"encoding/json"

	"dev.vilox/engine/internal/contracts"
)

// ExecutorReplacementScope is private, frozen by the official platform reader.
// It is not a native input receipt and never changes an old input's outcome.
type ExecutorReplacementScope struct {
	Device        contracts.Device                 `json:"device"`
	PreparationID string                           `json:"preparationId"`
	ReplacementID string                           `json:"replacementId"`
	Hardware      string                           `json:"hardware"`
	Boot          string                           `json:"boot"`
	UserID        string                           `json:"userId"`
	TransportID   string                           `json:"transportId"`
	PackageID     string                           `json:"packageId"`
	Harmony       *HarmonyExecutorReplacementFacts `json:"harmony,omitempty"`
}

type HarmonyExecutorReplacementFacts struct {
	AppID                    string                          `json:"appId"`
	AppIdentifier            string                          `json:"appIdentifier"`
	UID                      int                             `json:"uid"`
	SDKProcesses             []HarmonyExecutorSDKProcess     `json:"sdkProcesses"`
	SDKInventoryComplete     bool                            `json:"sdkInventoryComplete"`
	PackageProcesses         []HarmonyExecutorPackageProcess `json:"packageProcesses"`
	ProcessInventoryComplete bool                            `json:"processInventoryComplete"`
}

type HarmonyExecutorPackageProcess struct {
	PID   int    `json:"pid"`
	UID   int    `json:"uid"`
	Name  string `json:"name"`
	Start string `json:"start"`
}

type HarmonyExecutorSDKProcess struct {
	PID   int    `json:"pid"`
	Start string `json:"start"`
	Token string `json:"token"`
}

type ExecutorRetirement struct {
	Proof     string          `json:"proof,omitempty"`
	ErrorCode string          `json:"errorCode,omitempty"`
	Terminal  bool            `json:"terminal"`
	Evidence  json.RawMessage `json:"evidence,omitempty"`
}

// Retire is called at most once, after Authority's FULL dispatch checkpoint.
// Inspect reads the original platform transaction; it cannot repeat its effects.
type ExecutorReplacementAdapter interface {
	PlanExecutorReplacement(context.Context, contracts.PreparationRecord, string) (ExecutorReplacementScope, error)
	RetireExecutor(context.Context, ExecutorReplacementScope) (ExecutorRetirement, error)
	InspectExecutorRetirement(context.Context, ExecutorReplacementScope) (ExecutorRetirement, error)
}

// ExecutorUninstallFencer can settle the original operation before uninstall
// only by claiming its existing, once-only platform dispatch gate. It never
// issues another package command or treats an absent receipt as proof.
type ExecutorUninstallFencer interface {
	FenceExecutorUninstall(context.Context, ExecutorReplacementScope) (ExecutorRetirement, error)
}
