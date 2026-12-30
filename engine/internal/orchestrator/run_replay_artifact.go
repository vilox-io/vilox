package orchestrator

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

// An imported snapshot can name an application package on the source
// machine. Check the target workspace before scheduling any device.
func validateReplayArtifacts(root string, definition workersup.Definition, devices []contracts.Device, cases []rundir.Case, cells []rundir.CellRef) error {
	workspace, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer workspace.Close()
	selected := selectedCellSet(cells)
	tests := map[string]workersup.ManifestTest{}
	for _, test := range definition.Manifest {
		tests[test.TestID] = test
	}
	for _, device := range devices {
		targets := planDeviceTargets(definition, device, "")
		checked := map[string]bool{}
		for _, item := range cases {
			test, found := tests[item.TestID]
			if !found || !selected.includes(item.CaseID, device.DeviceID) || !runTestApplies(test, device) {
				continue
			}
			target, err := targets.resolveCellTarget(item.AppID, test.Options.Reset[device.Platform])
			if err != nil {
				return err
			}
			name := target.artifact
			if name == "" || checked[name] {
				continue
			}
			checked[name] = true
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
	}
	return nil
}
