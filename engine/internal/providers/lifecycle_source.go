package providers

import (
	"context"

	"dev.vilox/engine/internal/contracts"
)

// LifecycleSourceSpec belongs to one existing NativeInput. Authority persists
// it and its resource reservation before any platform preparation effect.
// App management and preparation reuse platform adapters under their own owners;
// they do not synthesize NativeCommands or NativeInputs to use this port.
type LifecycleSourceSpec struct {
	SourceID    string                  `json:"sourceId"`
	WorkspaceID string                  `json:"workspaceId"`
	HoldID      string                  `json:"holdId"`
	OwnerID     string                  `json:"ownerId"`
	AttemptID   string                  `json:"attemptId"`
	Deadline    string                  `json:"deadline"`
	RequestHash string                  `json:"requestHash"`
	Device      contracts.Device        `json:"device"`
	Command     contracts.NativeCommand `json:"command"`
}

// Partial bindings must survive errors: their prepared source or material may
// still need closure. Ready alone is not a dispatch permit. Spec must remain
// exactly equal to the original persisted specification; State is platform data
// and requires that platform's strict validator at every boundary.
type LifecycleSourceBinding struct {
	Spec  LifecycleSourceSpec `json:"spec"`
	Kind  string              `json:"kind"`
	Ready bool                `json:"ready"`
	State map[string]string   `json:"state"`
}

// A terminal effect receipt, producer exit and material closure are separate
// facts. Missing files/processes never establish an effect's terminal outcome.
type LifecycleSourceInspection struct {
	Evidence        map[string][]byte      `json:"evidence,omitempty"`
	Binding         LifecycleSourceBinding `json:"binding"`
	Receipt         *contracts.Receipt     `json:"receipt,omitempty"`
	ProducerClosed  bool                   `json:"producerClosed"`
	MaterialClosed  bool                   `json:"materialClosed"`
	RetirementProof string                 `json:"retirementProof,omitempty"`
}

type LifecycleSource interface {
	PrepareLifecycle(context.Context, LifecycleSourceSpec) (LifecycleSourceBinding, error)
	DispatchLifecycle(context.Context, LifecycleSourceBinding) error
	InspectLifecycle(context.Context, LifecycleSourceBinding) (LifecycleSourceInspection, error)
	RetireLifecycle(context.Context, LifecycleSourceBinding) (LifecycleSourceInspection, error)
}
