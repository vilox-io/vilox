package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// Engine restart closes host attempts, not a phone. The next execution reset
// joins or replaces the retained native session before any new UI task.
func (a *Authority) Recover(ctx context.Context) error {
	if err := a.recoverNativeLifecycleSources(ctx); err != nil {
		return err
	}
	if err := a.recoverAppOperations(ctx); err != nil {
		return err
	}
	docs, err := a.Store.RunningInputs(ctx)
	if err != nil {
		return err
	}
	for _, doc := range docs {
		input := doc.Value.(contracts.NativeInput)
		input.Settlement, input.ErrorCode, input.FinishedAt = "interrupted", "ENGINE_RESTARTED", store.Now()
		doc.Value = input
		if err := a.Store.Batch(ctx, []store.Doc{doc}, "input.interrupted", doc.ID, nil); err != nil {
			return err
		}
	}

	devices, err := a.Store.List(ctx, "device", "")
	if err != nil {
		return err
	}
	for _, raw := range devices {
		var d contracts.Device
		if err := contracts.DecodeJSON(raw, &d); err != nil {
			return err
		}
		preparationDocs, err := a.interruptPreparation(ctx, d)
		if err != nil {
			return err
		}
		if d.PreparationID != "" {
			var preparation contracts.PreparationRecord
			revision, err := a.Store.Get(ctx, "preparation", d.PreparationID, &preparation)
			if err != nil {
				return err
			}
			// There is no surviving host closure call after this startup barrier.
			// Remote effects and their resources still need their original proof.
			if preparation.State == "closing" {
				preparation.State, preparation.UpdatedAt = "needs_attention", store.Now()
				if preparation.ErrorCode == "" {
					preparation.ErrorCode = "PREPARATION_CLOSE_INTERRUPTED"
				}
				preparationDocs = append(preparationDocs, store.Doc{Kind: "preparation", ID: preparation.PreparationID, Workspace: preparation.WorkspaceID,
					Value: preparation, Expected: &revision})
			}
			if retired, err := a.retirePreparationBinding(ctx, preparation, d, false); err != nil {
				return err
			} else if retired != nil {
				d = *retired
			}
		}
		if d.Readiness == nil {
			d.Readiness = map[string]contracts.Readiness{}
		}
		if d.SessionID != "" {
			d.Control = contracts.DeviceControl{Status: "disconnected", CheckedAt: store.Now(), Basis: "Engine restarted; the executor will be reconnected on demand", SessionID: d.SessionID}
			if d.ActiveInputID != "" {
				d.Fenced = true
			}
		} else {
			d.Readiness["program"] = contracts.Readiness{Status: "needs_setup", Basis: "native executor is not prepared"}
		}
		preparationDocs = append(preparationDocs, store.Doc{Kind: "device", ID: d.DeviceID, Value: d})
		if err := a.Store.Batch(ctx, preparationDocs, "device.startup_recovered", d.DeviceID, nil); err != nil {
			return err
		}
	}
	return nil
}
