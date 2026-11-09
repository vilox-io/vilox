package iossimcapture

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"dev.vilox/engine/internal/providers"
)

// This is an independent source-retirement observation. It never supplies a
// missing original configure PID or changes that operation's unknown outcome.
type ControllerRetirementProof struct {
	HostBoot      string
	UID           int
	Executable    string
	BuildIdentity string
	ObservedAt    string
	Scanned       int
	NoController  bool
}

// Caller holds the singleton capture operation mutex and durable provider owner
// throughout retirement. No new managed writer can be admitted during this
// exact-executable process-set observation and the following stop/remove steps.
func (c Component) ObserveControllerRetired(ctx context.Context) (ControllerRetirementProof, error) {
	var proof ControllerRetirementProof
	if err := c.validate(ctx); err != nil {
		return proof, err
	}
	executable, err := filepath.EvalSymlinks(c.Executable)
	if err != nil {
		return proof, err
	}
	boot, err := providers.ReadHostRuntimeBoot()
	if err != nil {
		return proof, err
	}
	pids, err := controllerUIDProcesses()
	if err != nil {
		return proof, err
	}
	for _, pid := range pids {
		process, alive, readErr := providers.ReadRuntimeProcess(pid)
		if readErr != nil {
			return proof, readErr
		}
		if !alive {
			continue
		}
		if process.UID != os.Getuid() {
			return proof, errors.New("IOS_SIMULATOR_CAPTURE_PROCESS_ENUMERATION_OWNER_CHANGED")
		}
		if process.Executable == executable {
			return proof, errors.New("IOS_SIMULATOR_CAPTURE_CONFIGURE_PRODUCER_STILL_ACTIVE")
		}
	}
	return ControllerRetirementProof{HostBoot: boot, UID: os.Getuid(), Executable: executable, BuildIdentity: c.Identity, ObservedAt: time.Now().UTC().Format(time.RFC3339Nano), Scanned: len(pids), NoController: true}, nil
}
