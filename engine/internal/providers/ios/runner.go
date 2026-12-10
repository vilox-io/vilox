package ios

import (
	"errors"
	"path/filepath"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

func plannedRunner(record contracts.PreparationRecord) (string, string, error) {
	name := providers.Parameter(record, "runnerExecutableName")
	bundleID := providers.Parameter(record, "runnerBundleId")
	if bundleID == "" || strings.ContainsAny(bundleID, " \t\r\n") || name == "" ||
		name == "." || name == ".." || filepath.Base(name) != name || strings.ContainsAny(name, "\\\x00\r\n") {
		return "", "", errors.New("invalid iOS Runner plan")
	}
	return name, bundleID, nil
}

// The persisted launch intent owns only this preparation's Runner. Cleanup
// observes the live platform process instead of requiring another receipt.
