package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"regexp"
	"strings"
)

var signerSHA256 = regexp.MustCompile(`(?m)^Signer #1 certificate SHA-256 digest: ([0-9a-fA-F]{64})\r?$`)
var installedAPKPath = regexp.MustCompile(`^/data/app/[A-Za-z0-9_./+=~@%-]+/base\.apk$`)
var hashSHA256 = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Preflight and the frozen installation input must identify the same signed
// Mobile APK; draft build outputs may be replaced between those two stages.
func verifiedMobileAPKSigner(ctx context.Context, artifact string) (string, error) {
	aapt, err := androidTool("aapt2")
	if err != nil {
		return "", err
	}
	badging, err := providers.Run(ctx, providers.Command{Tool: aapt, Args: []string{"dump", "badging", artifact}})
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(string(badging), "package: name='dev.vilox.mobile'") {
		return "", errors.New("ANDROID_EXECUTOR_PACKAGE_MISMATCH")
	}
	tool, err := androidTool("apksigner")
	if err != nil {
		return "", err
	}
	out, err := providers.Run(ctx, providers.Command{Tool: tool, Args: []string{"verify", "--print-certs", artifact}})
	matches := signerSHA256.FindAllStringSubmatch(string(out), -1)
	if err != nil || len(matches) != 1 || strings.Contains(string(out), "Signer #2 certificate") {
		return "", errors.New("ANDROID_SIGNED_MOBILE_APK_REQUIRED")
	}
	return strings.ToLower(matches[0][1]), nil
}

// An exact installed APK can be used without creating another installer
// session. A failed or malformed read never means that installation is needed.
func installedMobileHash(ctx context.Context, transport *lifecycleTransport, user string) (string, error) {
	out, err := transport.shell(ctx, []string{"pm", "path", "--user", user, "dev.vilox.mobile"})
	if err != nil {
		var failure *providers.CommandError
		if errors.As(err, &failure) && failure.ExitCode == 1 && failure.ContextErr == nil && failure.Signal == nil && failure.OutputComplete && len(failure.Stdout) == 0 && len(failure.Stderr) == 0 {
			return "", nil
		}
		return "", err
	}
	line := strings.TrimSpace(string(out))
	if line == "" {
		return "", nil
	}
	path := strings.TrimPrefix(line, "package:")
	if !strings.HasPrefix(line, "package:") || !installedAPKPath.MatchString(path) || strings.Contains(path, "/../") || strings.Contains(path, "/./") {
		return "", errors.New("invalid installed Android APK path")
	}
	out, err = transport.shell(ctx, []string{"sha256sum", path})
	if err != nil {
		return "", err
	}
	parts := strings.Fields(string(out))
	if len(parts) != 2 || !hashSHA256.MatchString(parts[0]) || parts[1] != path {
		return "", errors.New("invalid installed Android APK hash")
	}
	return parts[0], nil
}

func verifyMobileArtifact(ctx context.Context, r contracts.PreparationRecord, transport *lifecycleTransport) error {
	expected := providers.Parameter(r, "artifactHash")
	if !hashSHA256.MatchString(expected) || !hashSHA256.MatchString(providers.Parameter(r, "artifactSignerSha256")) {
		return errors.New("ANDROID_FROZEN_SIGNED_MOBILE_IDENTITY_REQUIRED")
	}
	hash, err := installedMobileHash(ctx, transport, providers.BindingString(r, "androidUserId"))
	if err != nil {
		return err
	}
	if hash != expected {
		return errors.New("installed Android APK does not match the prepared artifact")
	}
	return nil
}
