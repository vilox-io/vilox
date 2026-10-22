package providers

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
)

var kernelBootNonce = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// VerifyProcessClosedAfterBoot is read-only. The caller's boot reader must pin
// the original hardware, and both reads must identify the same new kernel.
// A current process is never stopped based on a previous boot's ownership.
// This closes only an old process resource, not an input's historical outcome.
func VerifyProcessClosedAfterBoot(ctx context.Context, oldBoot string, boot func(context.Context) (string, error), processes func(context.Context) ([]byte, error)) (string, bool, error) {
	if !kernelBootNonce.MatchString(oldBoot) {
		return "", false, errors.New("PREPARATION_BOOT_IDENTITY_REQUIRED")
	}
	next, err := boot(ctx)
	if err != nil || !kernelBootNonce.MatchString(next) {
		return "", false, errors.New("CURRENT_KERNEL_BOOT_UNCONFIRMED")
	}
	if next == oldBoot {
		return "", false, nil
	}
	raw, err := processes(ctx)
	if err != nil || len(raw) == 0 || len(raw) >= 4<<20 || raw[len(raw)-1] != '\n' {
		return "", true, errors.New("REBOOTED_PROCESS_INVENTORY_UNCONFIRMED")
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if strings.Join(strings.Fields(lines[0]), " ") != "PID NAME" {
		return "", true, errors.New("REBOOTED_PROCESS_INVENTORY_INVALID")
	}
	for _, line := range lines[1:] {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			return "", true, errors.New("REBOOTED_PROCESS_INVENTORY_INVALID")
		}
		pid, err := strconv.ParseUint(fields[0], 10, 32)
		if err != nil || pid == 0 {
			return "", true, errors.New("REBOOTED_PROCESS_INVENTORY_INVALID")
		}
		if fields[1] == "dev.vilox.mobile" || strings.HasPrefix(fields[1], "dev.vilox.mobile:") {
			return "", true, errors.New("REBOOTED_MOBILE_PROCESS_PRESENT")
		}
	}
	confirmed, err := boot(ctx)
	if err != nil || confirmed != next {
		return "", true, errors.New("KERNEL_BOOT_CHANGED_DURING_CLOSURE")
	}
	return "old-process-absent-after-boot:" + oldBoot + ":" + next, true, nil
}
