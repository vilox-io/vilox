package ios

import (
	"errors"
	"path/filepath"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

func plannedRunner(record contracts.PreparationRecord) (string, error) {
	name := providers.Parameter(record, "runnerExecutableName")
	if providers.Parameter(record, "runnerBundleId") != runnerBundleID || name == "" ||
		name == "." || name == ".." || filepath.Base(name) != name || strings.ContainsAny(name, "\\\x00\r\n") {
		return "", errors.New("invalid iOS Runner plan")
	}
	return name, nil
}

// The persisted launch intent owns only this preparation's Runner. Cleanup
// observes the live platform process instead of requiring another receipt.
