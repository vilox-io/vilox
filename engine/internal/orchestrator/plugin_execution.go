package orchestrator

import (
	"context"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/extensions"
	"github.com/vilox-io/vilox/engine/internal/resourceinjection"
	"github.com/vilox-io/vilox/engine/internal/resources"
)

// Keep action code scoped to a locked revision. Resolving versions belongs
// to preparation, before a case or operator invocation starts.
type lockedReader interface {
	ReadLocked(context.Context, string, contracts.ResourceBinding, string) (resources.Content, error)
}

func (o *Orchestrator) lockedResources() lockedReader {
	if o.Protocol == nil || o.Protocol.Resources == nil {
		return nil
	}
	return o.Protocol.Resources
}

// PrepareActionResourceBindings resolves the locked workspace resources a
// directly invoked action reads. The caller passes the selection it already
// loaded for the plugin, so one invocation does not resolve the same selection
// twice. Frozen attempts already carry their bindings and do not call this.
func (o *Orchestrator) PrepareActionResourceBindings(ctx context.Context, workspace string, selection extensions.WorkspaceSelection, app contracts.RunApp, plugin extensions.Installed, action extensions.Action, input map[string]any) (contracts.RunBindings, error) {
	prepared := contracts.RunBindings{
		Plugins: []contracts.CatalogEntryRef{}, Resources: []contracts.ResourceBinding{}, Cases: []contracts.CatalogEntryRef{},
	}
	if len(action.ResourceInputs) == 0 {
		return prepared, nil
	}
	// Reject caller-supplied host fields before resolving resources so a
	// conflicting input cannot trigger a fetch or build resolution.
	for _, resource := range action.ResourceInputs {
		if err := resourceinjection.CheckInput(resource, input); err != nil {
			return contracts.RunBindings{}, err
		}
	}
	if workspace == "" {
		return prepared, nil
	}
	selected, err := actionResourceBindings(selection, plugin.ID, action)
	if err != nil {
		return contracts.RunBindings{}, err
	}
	prepared.Resources, err = o.resolveBindingResources(ctx, workspace, app, selected)
	if err != nil {
		return contracts.RunBindings{}, err
	}
	return prepared, nil
}
