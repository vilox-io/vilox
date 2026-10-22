package providers

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"errors"
	"os"
	"strconv"
	"strings"
)

// A restarted engine cannot signal a PID it did not retain. It can establish
// that no original host launcher remains using a complete OS inventory. This
// closes only the host launcher; native input and device-process proofs remain
// independent resources, and the authority refuses closure while inputs exist.
func (p *PlatformProvider) priorLauncherClosure(ctx context.Context, r contracts.PreparationRecord) (string, error) {
	inventory, err := Run(ctx, Command{Tool: "/bin/ps", Args: []string{"-axww", "-o", "uid=,pid=,command="}})
	if err != nil {
		return "", errors.New("PRIOR_LAUNCHER_INVENTORY_UNAVAILABLE")
	}
	if err = absentPriorLauncher(inventory, os.Getuid(), p.Name, r); err != nil {
		return "", err
	}
	return "host-launcher-inventory-closed:" + r.PreparationID, nil
}

func absentPriorLauncher(inventory []byte, uid int, platform string, r contracts.PreparationRecord) error {
	if len(inventory) == 0 || len(inventory) >= 4<<20 || inventory[len(inventory)-1] != '\n' {
		return errors.New("PRIOR_LAUNCHER_INVENTORY_INCOMPLETE")
	}
	target := BindingString(r, "debugTarget")
	if target == "" || r.PreparationID == "" || strings.ContainsAny(target, " \t\r\n") {
		return errors.New("PRIOR_LAUNCHER_IDENTITY_REQUIRED")
	}
	if platform != "android" && platform != "ios" && platform != "harmony" {
		return errors.New("PRIOR_LAUNCHER_PLATFORM_UNSUPPORTED")
	}
	for _, line := range strings.Split(strings.TrimSpace(string(inventory)), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			return errors.New("PRIOR_LAUNCHER_INVENTORY_INVALID")
		}
		owner, ownerErr := strconv.Atoi(fields[0])
		pid, pidErr := strconv.Atoi(fields[1])
		if ownerErr != nil || pidErr != nil || int64(owner) < -2147483648 || uint64(max(owner, 0)) > 4294967295 || pid < 1 {
			return errors.New("PRIOR_LAUNCHER_INVENTORY_INVALID")
		}
		if owner != uid {
			continue
		}
		command := strings.Join(fields[2:], " ")
		matches := false
		switch platform {
		case "android":
			matches = strings.Contains(command, target) && strings.Contains(command, "dev.vilox.mobile/.ViloxInstrumentation")
		case "ios":
			matches = strings.Contains(command, "xcodebuild") && strings.Contains(command, r.PreparationID) && strings.Contains(command, "run.xctestrun")
		case "harmony":
			matches = strings.Contains(command, target) && strings.Contains(command, r.PreparationID) && strings.Contains(command, "vilox_action")
		}
		if matches {
			return errors.New("PRIOR_LAUNCHER_STILL_PRESENT")
		}
	}
	return nil
}
