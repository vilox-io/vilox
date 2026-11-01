package authority

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/executiontrace"
	"dev.vilox/engine/internal/store"
)

type nativeOperation struct {
	scope    *nativeScope
	journal  contracts.NativeOperationJournal
	revision int64
	effected bool
}

func (a *Authority) beginNativeOperation(ctx context.Context, workspace, hold, attempt, kind, id string, request any) (*nativeOperation, contracts.NativeOperationOutcome, error) {
	empty := contracts.NativeOperationOutcome{OperationID: id, Status: "running", ObservationRefs: []string{}, InputRefs: []string{}, EvidenceRefs: []string{}}
	if err := ctx.Err(); err != nil {
		return nil, empty, err
	}
	raw, err := json.Marshal(request)
	if err != nil {
		return nil, empty, err
	}
	hash, err := a.InputRequestHash(workspace, map[string]any{"kind": kind, "request": json.RawMessage(raw)})
	if err != nil {
		return nil, empty, err
	}
	prior := func() (contracts.NativeOperationOutcome, error) {
		var journal contracts.NativeOperationJournal
		_, err := a.Store.GetInWorkspace(ctx, "native_operation", id, workspace, &journal)
		if err != nil {
			return empty, err
		}
		if journal.HoldID != hold || journal.AttemptID != attempt || journal.Kind != kind || journal.RequestHash != hash {
			return journal.Outcome, errors.New("NATIVE_OPERATION_ID_CONFLICT")
		}
		return journal.Outcome, nil
	}
	if existing, err := prior(); err == nil || !errors.Is(err, store.ErrNotFound) {
		return nil, existing, err
	}
	scope, err := a.nativeScope(ctx, workspace, hold, attempt)
	if err != nil {
		return nil, empty, err
	}
	journal := contracts.NativeOperationJournal{OperationID: id, WorkspaceID: workspace, HoldID: hold, AttemptID: attempt, DeviceID: scope.device.DeviceID, Kind: kind, RequestHash: hash, Request: raw, Outcome: empty, StartedAt: store.Now()}
	if err = a.Store.Batch(ctx, []store.Doc{{Kind: "native_operation", ID: id, Workspace: workspace, Value: journal, CreateOnly: true}}, "native.operation_started", id, nil); err != nil {
		if errors.Is(err, store.ErrConflict) {
			existing, queryErr := prior()
			return nil, existing, queryErr
		}
		return nil, empty, err
	}
	var stored contracts.NativeOperationJournal
	revision, err := a.Store.GetInWorkspace(ctx, "native_operation", id, workspace, &stored)
	if err != nil {
		return nil, empty, err
	}
	operation := &nativeOperation{scope: scope, journal: journal, revision: revision}
	scope.record = func(ctx context.Context, observation contracts.Observation) error {
		operation.journal.Outcome.ObservationID = observation.ObsID
		operation.journal.Outcome.ObservationRefs = append([]string{}, scope.observations...)
		operation.journal.Outcome.EvidenceRefs = append([]string{}, scope.evidence...)
		return operation.save(ctx)
	}
	return operation, empty, nil
}
func (n *nativeOperation) save(ctx context.Context) error {
	defer executiontrace.Stage(ctx, "store.native_operation")()
	if n.journal.Outcome.Act != nil {
		result := actResultMetadata(*n.journal.Outcome.Act)
		n.journal.Outcome.Act = &result
	}
	// Only this first admission updates its journal. Concurrent repeats are
	// immutable queries, not a second operation owner or a resumed producer.
	bounded, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := n.scope.authority.Store.Batch(bounded, []store.Doc{{Kind: "native_operation", ID: n.journal.OperationID, Workspace: n.scope.workspace, Value: n.journal, Expected: &n.revision}}, "native.operation_updated", n.journal.OperationID, nil); err != nil {
		return err
	}
	n.revision++
	return nil
}
func (n *nativeOperation) finish(ctx context.Context, status string, err error) (contracts.NativeOperationOutcome, error) {
	if err != nil {
		n.journal.Outcome.Code = nativeFailureCode(err)
		if n.effected && status == "failed" {
			status = "partial"
		}
		var native *Error
		if errors.As(err, &native) && native.Code == "NATIVE_EXECUTION_INTERRUPTED" {
			status = "interrupted"
		}
	}
	n.journal.Outcome.Status = status
	n.journal.FinishedAt = store.Now()
	if saveErr := n.save(ctx); saveErr != nil {
		return n.journal.Outcome, saveErr
	}
	return n.journal.Outcome, nil
}
