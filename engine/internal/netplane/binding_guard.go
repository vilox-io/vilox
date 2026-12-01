package netplane

import (
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func preapplicationBindingGuard(workspace string, binding contracts.Binding) store.Doc {
	return store.Doc{Kind: "binding", ID: binding.BindingID, Workspace: workspace, ReadOnly: true,
		Check: func(raw json.RawMessage) error {
			var actual contracts.Binding
			if contracts.DecodeJSON(raw, &actual) != nil || actual.BindingID != binding.BindingID ||
				actual.Revision != binding.Revision {
				return errors.New("NETWORK_PREAPPLICATION_OWNER_CHANGED")
			}
			return nil
		}}
}
