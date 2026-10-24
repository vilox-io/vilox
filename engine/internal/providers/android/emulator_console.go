package android

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"dev.vilox/engine/internal/providers"
)

var emulatorCarrier = regexp.MustCompile(`^emulator-[1-9][0-9]*$`)

// ADB's emulator console does not accept a transport ID. Resolve only that
// read-only query through the pinned transport's own serial, and verify both
// serial and boot on that same transport around the console query. Shell and
// mutating lifecycle commands continue to use the original transport ID.
func (p *Provider) pinnedAVDPath(ctx context.Context, transport string) ([]byte, error) {
	read := func(args ...string) (string, error) {
		raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: append([]string{"-t", transport}, args...), Timeout: 5 * time.Second})
		return strings.TrimSpace(string(raw)), err
	}
	serial, err := read("get-serialno")
	if err != nil || !emulatorCarrier.MatchString(serial) {
		return nil, errors.New("ANDROID_AVD_CARRIER_UNCONFIRMED")
	}
	boot, err := read("shell", "cat '/proc/sys/kernel/random/boot_id'")
	if err != nil || !bootUUID.MatchString(boot) {
		return nil, errors.New("ANDROID_AVD_BOOT_UNCONFIRMED")
	}
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-s", serial, "emu", "avd", "path"}, Timeout: 5 * time.Second})
	if err != nil {
		return nil, err
	}
	afterSerial, err := read("get-serialno")
	if err != nil || afterSerial != serial {
		return nil, errors.New("ANDROID_AVD_CARRIER_CHANGED")
	}
	afterBoot, err := read("shell", "cat '/proc/sys/kernel/random/boot_id'")
	if err != nil || afterBoot != boot {
		return nil, errors.New("ANDROID_AVD_BOOT_CHANGED")
	}
	return raw, nil
}
