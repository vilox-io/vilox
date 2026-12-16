package orchestrator

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

// An imported snapshot can name an application package on the source
// machine. Check the target workspace before scheduling any device.
func validateReplayArtifacts(root string, definition workersup.Definition, devices []contracts.Device) error {
	workspace, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer workspace.Close()
	for _, device := range devices {
		name := declaredArtifact(definition, device)
		if name == "" {
			continue
		}
		if !filepath.IsLocal(name) || filepath.Clean(name) == "." {
			return fmt.Errorf("RUN_REPLAY_ARTIFACT_OUTSIDE_ROOT: platform=%s device=%s", device.Platform, device.DeviceID)
		}
		if _, err := workspace.Stat(filepath.FromSlash(name)); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("RUN_REPLAY_ARTIFACT_MISSING: platform=%s device=%s path=%s", device.Platform, device.DeviceID, name)
			}
			return fmt.Errorf("RUN_REPLAY_ARTIFACT_UNAVAILABLE: platform=%s device=%s path=%s: %w", device.Platform, device.DeviceID, name, err)
		}
	}
	return nil
}
