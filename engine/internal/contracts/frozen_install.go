package contracts

import (
	"encoding/json"
	"errors"
)

// Resolve only explicit frozen target selectors. An unknown runtime can consume
// a material declared for both environments; platform-specific SDK checks still
// run before the installation intent through the actual Provider.
func InstallArtifactFor(config map[string]any, device Device) (map[string]any, error) {
	raw, exists := config["frozenInstallArtifacts"]
	if !exists {
		return nil, nil
	}
	bytes, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var entries []map[string]any
	if DecodeJSON(bytes, &entries) != nil {
		return nil, errors.New("INVALID_FROZEN_INSTALL_TARGET_SET")
	}
	var selected map[string]any
	for _, entry := range entries {
		if Validate("FrozenInstallArtifact", entry) != nil {
			return nil, errors.New("INVALID_FROZEN_INSTALL_ARTIFACT")
		}
		var metadata FrozenInstallArtifact
		b, _ := json.Marshal(entry)
		_ = DecodeJSON(b, &metadata)
		if metadata.Platform != device.Platform {
			continue
		}
		matches := false
		if device.Kind == "unknown" {
			matches = len(metadata.RuntimeKinds) == 2
		} else {
			for _, kind := range metadata.RuntimeKinds {
				if kind == device.Kind {
					matches = true
				}
			}
		}
		if !matches {
			continue
		}
		if selected != nil {
			return nil, errors.New("AMBIGUOUS_FROZEN_INSTALL_TARGET")
		}
		selected = entry
	}
	if len(entries) > 0 && selected == nil {
		return nil, errors.New("INSTALL_TARGET_NOT_QUALIFIED")
	}
	return selected, nil
}
