package orchestrator

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// An imported snapshot can name an application package on the source
// machine. Check the target workspace before scheduling any device.
func validateReplayArtifacts(root string, matrix *runMatrix) error {
	workspace, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer workspace.Close()
	checked := map[string]bool{}
	for _, input := range matrix.confirmation.Cells {
		name := input.Artifact
		if name == "" || checked[name] {
			continue
		}
		checked[name] = true
		if !filepath.IsLocal(name) || filepath.Clean(name) == "." {
			return fmt.Errorf("RUN_REPLAY_ARTIFACT_OUTSIDE_ROOT: platform=%s device=%s", input.Platform, input.DeviceID)
		}
		if _, err := workspace.Stat(filepath.FromSlash(name)); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("RUN_REPLAY_ARTIFACT_MISSING: platform=%s device=%s path=%s", input.Platform, input.DeviceID, name)
			}
			return fmt.Errorf("RUN_REPLAY_ARTIFACT_UNAVAILABLE: platform=%s device=%s path=%s: %w", input.Platform, input.DeviceID, name, err)
		}
	}
	return nil
}
