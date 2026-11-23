package harmony

import (
	"errors"
	"regexp"
	"slices"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

var abilityComponent = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.]{0,255}$`)

// aa maps RESOLVE_ABILITY_ERR to this complete diagnostic after StartAbility
// returns. Recognize only this target-resolution refusal, not an arbitrary aa
// error or a host process exit. Advice is not a terminal machine fact; the
// execution source must independently prove complete capture and source closure.
// https://github.com/openharmony/ability_ability_runtime/blob/6c18fdc9bdef6cfcf5888517cd8ed9448584f6e8/tools/aa/src/ability_command.cpp#L297-L299
const abilityTargetNotFound = "error: failed to start ability.\n" +
	"Error Code:10104001  Error Message:The specified ability does not exist\n" +
	"Error cause: The specified Ability is not installed\n"

const abilityScreenLocked = "error: failed to start ability.\n" +
	"Error Code:10106102  Error Message:The device screen is locked during the application launch, unlock screen failed.\n" +
	"Error cause: The current mode is developer mode, and the screen cannot be unlocked automatically\n"

func launchShell(r providers.AppRequest) (string, error) {
	if r.Action != "launch" || providers.ValidateAppRequest(r) != nil || r.Artifact != "" || r.URL != "" {
		return "", errors.New("HARMONY_LAUNCH_REQUEST_INVALID")
	}
	if !abilityComponent.MatchString(r.Ability) || !abilityComponent.MatchString(r.Module) {
		return "", errors.New("HARMONY_LAUNCH_ABILITY_AND_MODULE_REQUIRED")
	}
	args := []string{"aa", "start", "-b", r.AppID, "-a", r.Ability, "-m", r.Module}
	for i, arg := range args {
		args[i] = word(arg)
	}
	return strings.Join(args, " "), nil
}

func launchFailure(stdout, stderr []byte, r providers.AppRequest) *providers.AppTerminalError {
	text := strings.ReplaceAll(string(stdout), "\r\n", "\n")
	if len(stderr) != 0 || strings.ContainsAny(text, "\r\x00") {
		return nil
	}
	prefix, code, platformCode := abilityTargetNotFound, "HARMONY_LAUNCH_TARGET_NOT_FOUND", "10104001"
	if strings.HasPrefix(text, abilityScreenLocked) {
		prefix, code, platformCode = abilityScreenLocked, "HARMONY_LAUNCH_SCREEN_LOCKED", "10106102"
	} else if !strings.HasPrefix(text, prefix) {
		return nil
	}
	advice := false
	for _, line := range strings.Split(strings.TrimPrefix(text, prefix), "\n") {
		if strings.Trim(line, " \t") == "" {
			continue
		}
		if !advice && line == "  Try the following:" {
			advice = true
			continue
		}
		if !advice || !strings.HasPrefix(line, "  > ") || strings.TrimSpace(strings.TrimPrefix(line, "  > ")) == "" || strings.ContainsAny(line, "\v\f") {
			return nil
		}
		lower := strings.ToLower(line)
		for _, conflicting := range []string{"error:", "error code:", "error message:", "error cause:", "start ability successfully."} {
			if strings.Contains(lower, conflicting) {
				return nil
			}
		}
	}
	return &providers.AppTerminalError{Code: code, Proof: "hdc-launch-failed:" + r.AppID + ":" + r.Ability + ":" + r.Module + ":aa:" + platformCode, Stdout: append([]byte(nil), stdout...), Stderr: append([]byte(nil), stderr...)}
}

func launchResult(output []byte, err error, r providers.AppRequest) error {
	var stderr []byte
	if err != nil {
		var failure *providers.CommandError
		if !errors.As(err, &failure) || failure.ContextErr != nil || failure.Signal != nil || failure.ExitCode <= 0 || !failure.OutputComplete {
			return errors.New("HARMONY_APP_TOOL_RECEIPT_UNCONFIRMED")
		}
		output, stderr = failure.Stdout, failure.Stderr
	}
	if failure := launchFailure(output, stderr, r); failure != nil {
		return failure
	}
	if err != nil || strings.ReplaceAll(string(output), "\r\n", "\n") != "start ability successfully.\n" {
		return errors.New("HARMONY_APP_TOOL_RECEIPT_UNCONFIRMED")
	}
	return nil
}

func (p *Provider) interpretLaunchFailure(d contracts.Device, r providers.AppRequest, c providers.Command, stdout, stderr []byte) (*providers.AppTerminalError, error) {
	expected := strings.TrimPrefix(d.PlatformIdentityRef, "harmony:")
	shell, err := launchShell(r)
	if err != nil || d.Platform != "harmony" || d.PlatformIdentityRef != "harmony:"+expected || len(expected) != 64 || !hardwareUDID.MatchString(expected) || d.DebugTarget == "" || strings.ContainsAny(d.DebugTarget, " \t\r\n\x00") || c.Tool != p.Tool || len(c.Stdin) != 0 || !slices.Equal(c.Args, []string{"-t", d.DebugTarget, "shell", shell}) {
		return nil, errors.New("HARMONY_LAUNCH_RECEIPT_BINDING_MISMATCH")
	}
	if failure := launchFailure(stdout, stderr, r); failure != nil {
		return failure, nil
	}
	return nil, errors.New("HARMONY_LAUNCH_RECEIPT_UNCONFIRMED")
}
