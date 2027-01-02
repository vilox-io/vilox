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
	modes := map[string]fs.FileMode{}
	for _, input := range matrix.confirmation.Cells {
		name := input.Artifact
		if name == "" {
			continue
		}
		local := filepath.Clean(filepath.FromSlash(name))
		if !filepath.IsLocal(local) || local == "." {
			return fmt.Errorf("RUN_REPLAY_ARTIFACT_OUTSIDE_ROOT: platform=%s device=%s", input.Platform, input.DeviceID)
		}
		mode, seen := modes[local]
		if !seen {
			info, err := workspace.Lstat(local)
			if err == nil && info.Mode()&fs.ModeSymlink != 0 {
				// Retain the missing-artifact diagnosis for a dangling link.
				_, err = workspace.Stat(local)
			}
			if errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("RUN_REPLAY_ARTIFACT_MISSING: platform=%s device=%s path=%s", input.Platform, input.DeviceID, name)
			}
			if err != nil {
				return fmt.Errorf("RUN_REPLAY_ARTIFACT_UNAVAILABLE: platform=%s device=%s path=%s: %w", input.Platform, input.DeviceID, name, err)
			}
			mode = info.Mode()
			modes[local] = mode
		}
		// The same path can be selected for different platforms. Only the
		// simulator's .app is consumed as a directory by Device.
		bundle := input.Platform == "ios" && input.Kind == "simulator" && filepath.Ext(local) == ".app"
		if bundle && !mode.IsDir() || !bundle && !mode.IsRegular() {
			return fmt.Errorf("RUN_REPLAY_ARTIFACT_UNAVAILABLE: platform=%s device=%s path=%s", input.Platform, input.DeviceID, name)
		}
	}
	return nil
}
