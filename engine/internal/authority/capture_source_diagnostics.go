package authority

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/errs"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

// This is a private command observation, never a stop acknowledgement or exit
// proof. Byte slices preserve the original retained output, including non-UTF8.
type captureSourceCommandDiagnostic struct {
	WorkspaceID          string   `json:"workspaceId"`
	PreparationID        string   `json:"preparationId"`
	ResourceID           string   `json:"resourceId"`
	ResourceKind         string   `json:"resourceKind"`
	ResourceOwnerID      string   `json:"resourceOwnerId"`
	DeviceID             string   `json:"deviceId"`
	CaptureID            string   `json:"captureId"`
	SessionID            string   `json:"sessionId"`
	ConnectionGeneration string   `json:"connectionGeneration"`
	SourceRequestID      string   `json:"sourceRequestId"`
	StopRequestID        string   `json:"stopRequestId"`
	Phase                string   `json:"phase"`
	ObservedAt           string   `json:"observedAt"`
	ErrorCode            string   `json:"errorCode"`
	CommandErrorCode     string   `json:"commandErrorCode"`
	Tool                 string   `json:"tool"`
	Args                 []string `json:"args"`
	ExitCode             int      `json:"exitCode"`
	Signal               string   `json:"signal"`
	ContextError         string   `json:"contextError"`
	Cause                string   `json:"cause"`
	Stdout               []byte   `json:"stdout"`
	Stderr               []byte   `json:"stderr"`
	OutputComplete       bool     `json:"outputComplete"`
}

func (a *Authority) captureSourceCommandDiagnostic(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, authorization providers.SourceRetirementAuthorization, phase string, original error) (contracts.ResourceClosure, func(), error) {
	var command *providers.CommandError
	if !errors.As(original, &command) {
		return resource, nil, original
	}
	diagnostic := captureSourceCommandDiagnostic{
		WorkspaceID: r.WorkspaceID, PreparationID: r.PreparationID,
		ResourceID: resource.ResourceID, ResourceKind: resource.Kind,
		ResourceOwnerID: resource.OwnerID, DeviceID: resource.DeviceID,
		CaptureID: authorization.CaptureID, SessionID: authorization.SessionID,
		ConnectionGeneration: authorization.ConnectionGeneration,
		SourceRequestID:      authorization.RequestID, StopRequestID: authorization.StopRequestID,
		Phase: phase, ObservedAt: store.Now(), ErrorCode: errs.CodeOf(original),
		CommandErrorCode: command.Error(), Tool: command.Tool, Args: command.Args,
		ExitCode: command.ExitCode, Stdout: command.Stdout, Stderr: command.Stderr,
		OutputComplete: command.OutputComplete,
	}
	if command.Signal != nil {
		diagnostic.Signal = command.Signal.String()
	}
	if command.ContextErr != nil {
		diagnostic.ContextError = command.ContextErr.Error()
	}
	if cause := errors.Unwrap(command); cause != nil {
		diagnostic.Cause = cause.Error()
	}
	// Check the encoded-size bound before JSON allocation, including retained
	// references. PutPinned admits the body under the existing publication quota
	// and memory budgets.
	_, err := evidence.MetadataSizeBound([]any{diagnostic, resource.Metadata["diagnosticEvidence"]})
	if err != nil {
		return resource, nil, errors.Join(original, err)
	}
	var refs []any
	switch existing := resource.Metadata["diagnosticEvidence"].(type) {
	case nil:
	case []any: // The current reference contract after a preparation DB read.
		refs = existing
	case []providers.PreparationDiagnosticReference:
		for _, ref := range existing {
			refs = append(refs, ref)
		}
	default:
		return resource, nil, errors.Join(original, errors.New("PREPARATION_DIAGNOSTICS_REFERENCE_INVALID"))
	}
	body, err := json.Marshal(diagnostic)
	if err != nil {
		return resource, nil, errors.Join(original, err)
	}
	persist, done := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer done()
	item, release, err := a.Evidence.PutPinned(persist, r.WorkspaceID, "capture-source-command-diagnostic", body)
	if err != nil {
		return resource, nil, errors.Join(original, err)
	}
	ref := providers.PreparationDiagnosticReference{
		EvidenceID: item.EvidenceID, Kind: item.Kind, SHA256: item.Hash,
		Metadata: map[string]string{"preparationId": r.PreparationID, "resourceId": resource.ResourceID, "captureId": authorization.CaptureID, "phase": phase},
	}
	resource.Metadata = maps.Clone(resource.Metadata)
	if resource.Metadata == nil {
		resource.Metadata = map[string]any{}
	}
	resource.Metadata["diagnosticEvidence"] = append(append([]any(nil), refs...), ref)
	// closePreparation owns this pin until its normal unresolved-resource CAS
	// finishes. The diagnostic cannot advance the source termination protocol.
	return resource, release, original
}
