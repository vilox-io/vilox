package authority

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

type diagnosticPreparationProvider struct {
	*stagedPreparation
	failure        error
	closedProducer bool
	body           []byte
	beforeDelete   func(contracts.PreparationRecord, contracts.ResourceClosure) error
}

func (p *diagnosticPreparationProvider) PlanPreparation(ctx context.Context, r contracts.PreparationRecord, prep providers.Preparation) (contracts.PreparationRecord, error) {
	r, err := p.stagedPreparation.PlanPreparation(ctx, r, prep)
	r.Resources[0].Kind = "private_material"
	return r, err
}
func (p *diagnosticPreparationProvider) InspectPreparationDiagnostics(context.Context, contracts.PreparationRecord, contracts.ResourceClosure) (providers.PreparationDiagnostics, error) {
	return providers.PreparationDiagnostics{ProducerClosed: p.closedProducer, Items: []providers.PreparationDiagnostic{{Kind: "runner-diagnostic", Bytes: p.body, Metadata: map[string]string{"purpose": "diagnostic only"}}}}, p.failure
}
func (p *diagnosticPreparationProvider) ClosePreparationResource(ctx context.Context, r contracts.PreparationRecord, res contracts.ResourceClosure) (string, error) {
	if res.Kind == "private_material" && p.beforeDelete != nil {
		if err := p.beforeDelete(r, res); err != nil {
			return "", err
		}
	}
	return p.stagedPreparation.ClosePreparationResource(ctx, r, res)
}
func diagnosticPreparation(t *testing.T) (*Authority, *diagnosticPreparationProvider, contracts.PreparationRecord) {
	t.Helper()
	a, staged := stagedSetup(t)
	p := &diagnosticPreparationProvider{stagedPreparation: staged, closedProducer: true, body: []byte("actual retained SDK failure\x00\xff")}
	a.providers["android"] = p
	prepared, err := a.Prepare(context.Background(), "fake-device", providers.Preparation{WorkspaceID: "w"})
	if err != nil {
		t.Fatal(err)
	}
	var r contracts.PreparationRecord
	if _, err = a.Store.Get(context.Background(), "preparation", prepared.Device.PreparationID, &r); err != nil {
		t.Fatal(err)
	}
	return a, p, r
}
func TestPreparationDiagnosticsAreEvidenceBeforePrivateDeletion(t *testing.T) {
	a, p, r := diagnosticPreparation(t)
	ctx := context.Background()
	var evidenceID string
	p.beforeDelete = func(current contracts.PreparationRecord, res contracts.ResourceClosure) error {
		raw, err := json.Marshal(res.Metadata["diagnosticEvidence"])
		if err != nil {
			return err
		}
		var refs []providers.PreparationDiagnosticReference
		if err = json.Unmarshal(raw, &refs); err != nil || len(refs) != 1 {
			return errors.New("missing durable reference")
		}
		evidenceID = refs[0].EvidenceID
		body, item, release, err := a.Evidence.ReadOwned(ctx, evidenceID, r.WorkspaceID)
		if err != nil {
			return err
		}
		defer release()
		if !reflect.DeepEqual(body, p.body) || item.Hash != refs[0].SHA256 {
			return errors.New("original bytes lost")
		}
		var durable contracts.PreparationRecord
		if _, err = a.Store.Get(ctx, "preparation", r.PreparationID, &durable); err != nil {
			return err
		}
		if !reflect.DeepEqual(current, durable) {
			return errors.New("reference not checkpointed")
		}
		encoded, _ := json.Marshal(durable)
		if strings.Contains(string(encoded), "actual retained SDK failure") {
			return errors.New("diagnostic payload embedded in state")
		}
		a.Evidence.DB.EvidenceState().Gate.Lock()
		pinned := a.Evidence.DB.EvidenceState().Leases[evidenceID]
		a.Evidence.DB.EvidenceState().Gate.Unlock()
		if pinned != 0 {
			return errors.New("pin should release after durable parent checkpoint")
		}
		return nil
	}
	closed, err := a.ClosePreparationResources(ctx, r.WorkspaceID, r.PreparationID)
	if err != nil || closed.State != "resources_closed" || evidenceID == "" {
		t.Fatal(closed, err)
	}
	if !reflect.DeepEqual(closed.Steps, r.Steps) || closed.ErrorCode != r.ErrorCode {
		t.Fatal("diagnostic changed effect/step state")
	}
	body, _, release, err := a.Evidence.ReadOwned(ctx, evidenceID, r.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if !reflect.DeepEqual(body, p.body) {
		t.Fatal(body)
	}
}
func TestPreparationDiagnosticsFailureRetainsPrivateOwner(t *testing.T) {
	for _, mode := range []string{"inspector", "producer", "evidence"} {
		t.Run(mode, func(t *testing.T) {
			a, p, r := diagnosticPreparation(t)
			ctx := context.Background()
			sentinel := errors.New("original producer diagnostic failure")
			switch mode {
			case "inspector":
				p.failure = sentinel
			case "producer":
				p.closedProducer = false
			case "evidence":
				if err := a.Evidence.Close(ctx); err != nil {
					t.Fatal(err)
				}
			}
			deleted := false
			p.beforeDelete = func(contracts.PreparationRecord, contracts.ResourceClosure) error { deleted = true; return nil }
			closed, err := a.ClosePreparationResources(ctx, r.WorkspaceID, r.PreparationID)
			if err == nil || deleted || closed.Resources[0].Status == "closed" {
				t.Fatal("private material deleted without diagnostic", closed, err)
			}
			if mode == "inspector" && !errors.Is(err, sentinel) {
				t.Fatal("original error lost", err)
			}
		})
	}
}

func TestPreparationDiagnosticsCASFailureDoesNotArchiveIntoChangedOwner(t *testing.T) {
	a, p, r := diagnosticPreparation(t)
	stale := r
	r.State = "changed"
	if err := a.Store.Put(context.Background(), "preparation", r.PreparationID, r.WorkspaceID, r); err != nil {
		t.Fatal(err)
	}
	_, err := a.checkpointPreparationDiagnostics(context.Background(), stale, stale.Resources[0], p)
	if err == nil || !strings.Contains(err.Error(), "REVISION_CHANGED") {
		t.Fatal(err)
	}
	var current contracts.PreparationRecord
	_, err = a.Store.Get(context.Background(), "preparation", r.PreparationID, &current)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := current.Resources[0].Metadata["diagnosticEvidence"]; ok {
		t.Fatal("stale owner acquired evidence")
	}
}

func TestPreparationDiagnosticsPinSurvivesUntilParentCAS(t *testing.T) {
	a, p, r := diagnosticPreparation(t)
	lane := a.lane(r.DeviceID)
	lane.Lock()
	locked := true
	defer func() {
		if locked {
			lane.Unlock()
		}
	}()
	done := make(chan error, 1)
	go func() {
		_, err := a.checkpointPreparationDiagnostics(context.Background(), r, r.Resources[0], p)
		done <- err
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var item contracts.EvidenceItem
	for {
		wake := a.Store.Wake()
		rows, err := a.Store.List(ctx, "evidence", r.WorkspaceID)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) > 0 {
			if err = json.Unmarshal(rows[0], &item); err != nil {
				t.Fatal(err)
			}
			break
		}
		select {
		case <-wake:
		case <-ctx.Done():
			t.Fatal("no evidence publication", ctx.Err())
		}
	}
	state := a.Store.EvidenceState()
	state.Gate.Lock()
	pinned := state.Leases[item.EvidenceID]
	state.Gate.Unlock()
	if pinned != 1 {
		t.Fatal("parent CAS waiting without publication pin", pinned)
	}
	var before contracts.PreparationRecord
	if _, err := a.Store.Get(ctx, "preparation", r.PreparationID, &before); err != nil {
		t.Fatal(err)
	}
	if before.Resources[0].Metadata["diagnosticEvidence"] != nil {
		t.Fatal("parent changed while lane locked")
	}
	lane.Unlock()
	locked = false
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	state.Gate.Lock()
	pinned = state.Leases[item.EvidenceID]
	state.Gate.Unlock()
	if pinned != 0 {
		t.Fatal("durable parent left permanent pin", pinned)
	}
}
