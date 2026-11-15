package iospreparation

import "context"

const PhysicalSettingsScope = "physical-wifi-settings"

// Nil public fields mean unreadable, not empty. No password is captured or
// synthesized: authenticated configurations are outside this writer's scope.
type PhysicalProxyConfiguration struct {
	Mode           string  `json:"mode"`
	Server         *string `json:"server,omitempty"`
	Port           *string `json:"port,omitempty"`
	Authentication *bool   `json:"authentication,omitempty"`
	PACURL         *string `json:"pacUrl,omitempty"`
}

type PhysicalWiFiSnapshot struct {
	NetworkName     string                     `json:"networkName"`
	Proxy           PhysicalProxyConfiguration `json:"proxy"`
	ObservationRefs []string                   `json:"observationRefs"`
}

type PhysicalPlan struct {
	Original *PhysicalWiFiSnapshot `json:"original,omitempty"`
	Desired  PhysicalWiFiSnapshot  `json:"desired"`
}

// A phase is a single admitted producer. Repeated PhaseIDs query the original
// native children; they never start another producer or replay a saved write.
type PhysicalPhaseRequest struct {
	PhaseID           string                `json:"phaseId"`
	PlanID            string                `json:"planId"`
	PlanHash          string                `json:"planHash"`
	Binding           Binding               `json:"binding"`
	Kind              string                `json:"kind"`
	Original          *PhysicalWiFiSnapshot `json:"original,omitempty"`
	Expected          *PhysicalWiFiSnapshot `json:"expected,omitempty"`
	Desired           *PhysicalWiFiSnapshot `json:"desired,omitempty"`
	AttemptID         string                `json:"attemptId,omitempty"`
	EndpointID        string                `json:"endpointId,omitempty"`
	ReconcilesPhaseID string                `json:"reconcilesPhaseId,omitempty"`
}

type PhysicalPhaseResult struct {
	PhaseID            string                `json:"phaseId"`
	State              string                `json:"state"` // completed, rejected, unknown
	HoldID             string                `json:"holdId,omitempty"`
	Snapshot           *PhysicalWiFiSnapshot `json:"snapshot,omitempty"`
	InputRefs          []string              `json:"inputRefs"`
	ObservationRefs    []string              `json:"observationRefs"`
	ProofRef           string                `json:"proofRef,omitempty"`
	ErrorCode          string                `json:"errorCode,omitempty"`
	QuiescenceProofRef string                `json:"quiescenceProofRef,omitempty"`
}

type PhysicalPhaseState struct {
	Request    PhysicalPhaseRequest `json:"request"`
	Result     *PhysicalPhaseResult `json:"result,omitempty"`
	StartedAt  string               `json:"startedAt"`
	FinishedAt string               `json:"finishedAt,omitempty"`
}

// The Authority implements this interface through its existing native input
// spine. NetworkSession retains configuration ownership after phase holds end.
type PhysicalPlatform interface {
	RunPhase(context.Context, PhysicalPhaseRequest) (PhysicalPhaseResult, error)
}
