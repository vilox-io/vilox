package authority

import (
	"context"
	"reflect"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

type closingControlProvider struct {
	*bindingLifecycleProvider
	entered chan struct{}
	release chan struct{}
}

func (p *closingControlProvider) ProbeControl(ctx context.Context, _ contracts.Device) error {
	close(p.entered)
	select {
	case <-p.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestPreparationClosureRetiresControlBeforeLateResponses(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "closed", true: "closure-unconfirmed"}[fail], func(t *testing.T) {
			a, base, id := bindingLifecycleFixture(t)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			prepared, err := a.Prepare(ctx, id, providers.Preparation{WorkspaceID: "w"})
			if err != nil {
				t.Fatal(err)
			}
			before := prepared.Device
			if fail {
				base.failClose = before.PreparationID
			}
			p := &closingControlProvider{bindingLifecycleProvider: base, entered: make(chan struct{}), release: make(chan struct{})}
			a.providers["android"] = p
			done := make(chan error, 1)
			go func() { done <- a.probeControl(ctx, before, false) }()
			select {
			case <-p.entered:
			case <-ctx.Done():
				t.Fatal("control probe never entered")
			}
			closed, err := a.ClosePreparationResources(ctx, "w", before.PreparationID)
			if fail && err == nil || !fail && (err != nil || closed.State != "resources_closed") {
				t.Fatal(closed, err)
			}
			retired, err := a.Device(ctx, id)
			if err != nil || retired.Control.Status != "unprepared" || retired.Readiness["program"].Status != "needs_setup" {
				t.Fatal("closure retained usability or lost its source identity", retired, err)
			}
			if fail {
				if !retired.Fenced || !sameControlConnection(before, retired) {
					t.Fatal("unconfirmed closure lost its recovery binding", retired)
				}
			} else if retired.Fenced || retired.PreparationID != "" || retired.ProviderInstance != "" || retired.ControllerBinding != "" || retired.JournalInstanceID != "" || retired.ConnectionGeneration != "" || !sameControlConnection(before, closed.CandidateDevice) {
				t.Fatal("closed connection remained published or its historical binding was lost", retired, closed)
			}
			copy := retired
			if confirmControl(&copy, before, time.Now().UTC().Format(time.RFC3339Nano), "late native observation") || !reflect.DeepEqual(copy, retired) {
				t.Fatal("late native observation revived a retired connection", copy)
			}
			close(p.release)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			after, err := a.Device(ctx, id)
			if err != nil || !reflect.DeepEqual(retired, after) {
				t.Fatal("late successful probe revived a retired connection", after, err)
			}
		})
	}
}
