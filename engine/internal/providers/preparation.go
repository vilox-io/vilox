package providers

import (
	"context"
	"github.com/vilox-io/vilox/engine/contracts"
)

// PreparationAdapter never owns host persistence. Plans have stable resource identities;
// ExecutePreparation performs exactly the recorded step, not an entire hidden workflow.
type PreparationAdapter interface {
	PlanPreparation(context.Context, contracts.PreparationRecord, Preparation) (contracts.PreparationRecord, error)
	ExecutePreparation(context.Context, contracts.PreparationRecord, int) (PreparationResult, error)
}

type PreparationResult struct {
	Device       contracts.Device
	Binding      map[string]any
	Resources    []contracts.ResourceClosure
	LauncherExit LauncherExit
}

// LauncherExit is set only when the execution session depends on the host launcher.
type LauncherExit <-chan struct{}

func (exit LauncherExit) Closed() bool {
	select {
	case <-exit:
		return true
	default:
		return false
	}
}

func AddStep(r *contracts.PreparationRecord, kind string, kinds ...string) {
	step := contracts.PreparationStep{StepID: r.PreparationID + ":" + kind, Kind: kind, ResourceIDs: []string{}}
	for _, resourceKind := range kinds {
		id := r.PreparationID + ":" + resourceKind
		step.ResourceIDs = append(step.ResourceIDs, id)
		r.Resources = append(r.Resources, contracts.ResourceClosure{ResourceID: id, Kind: resourceKind})
	}
	r.Steps = append(r.Steps, step)
}
func FinishedResources(r contracts.PreparationRecord, index int) []contracts.ResourceClosure {
	out := []contracts.ResourceClosure{}
	for _, id := range r.Steps[index].ResourceIDs {
		for _, resource := range r.Resources {
			if resource.ResourceID == id {
				out = append(out, resource)
			}
		}
	}
	return out
}
func ProcessKey(r contracts.PreparationRecord) string {
	return r.BaseDevice.Platform + "/" + r.DeviceID + "/" + r.PreparationID
}
func Parameter(r contracts.PreparationRecord, key string) string {
	v, _ := r.Parameters[key].(string)
	return v
}
func BindingString(r contracts.PreparationRecord, key string) string {
	v, _ := r.Bindings[key].(string)
	return v
}
func BindingInt(r contracts.PreparationRecord, key string) int {
	value, ok := contracts.JSONInteger(r.Bindings[key])
	if !ok || int64(int(value)) != value {
		return 0
	}
	return int(value)
}
