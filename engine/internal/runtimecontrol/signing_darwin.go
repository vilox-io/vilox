package runtimecontrol

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// macOS privacy grants use a code requirement, not just the executable path.
// A development build may start unsigned, but it must not replace an existing
// certificate identity with a per-build cdhash or a different signer.
func preserveSigningIdentity(ctx context.Context, candidates []string, previous ...string) error {
	checked := make(map[string]bool)
	for _, path := range previous {
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("RUNTIME_SIGNING_SOURCE_TYPE_INVALID")
		}
		output, err := exec.CommandContext(ctx, "/usr/bin/codesign", "-d", "-r-", "--verbose=2", path).CombinedOutput()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		text := string(output)
		if err != nil {
			if strings.Contains(text, "code object is not signed at all") {
				continue
			}
			return fmt.Errorf("RUNTIME_SIGNING_IDENTITY_UNAVAILABLE: %w", err)
		}
		if strings.Contains(text, "Signature=adhoc") {
			continue
		}
		var requirement, team string
		for _, line := range strings.Split(text, "\n") {
			if value, ok := strings.CutPrefix(line, "designated => "); ok {
				requirement = value
			}
			if value, ok := strings.CutPrefix(line, "TeamIdentifier="); ok {
				team = value
			}
		}
		if requirement == "" || team == "" || team == "not set" || strings.Contains(requirement, "cdhash ") {
			return errors.New("RUNTIME_SIGNING_IDENTITY_INVALID")
		}
		if checked[requirement] {
			continue
		}
		for _, candidate := range candidates {
			if err = exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--strict", "-R", "="+requirement, candidate).Run(); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return fmt.Errorf("RUNTIME_SIGNING_IDENTITY_CHANGED: %w", err)
			}
		}
		checked[requirement] = true
	}
	return nil
}
