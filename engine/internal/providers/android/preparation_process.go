package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"regexp"
	"strconv"
	"strings"
)

var signerSHA256 = regexp.MustCompile(`(?m)^Signer #1 certificate SHA-256 digest: ([0-9a-fA-F]{64})\r?$`)
var installedAPKPath = regexp.MustCompile(`^/data/app/[A-Za-z0-9_./+=~@%-]+/base\.apk$`)
var hashSHA256 = regexp.MustCompile(`^[0-9a-f]{64}$`)

func verifiedAPKSigner(ctx context.Context, artifact string) (string, error) {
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

func (p *Provider) currentUser(ctx context.Context, d contracts.Device) (string, error) {
	out, err := p.shell(ctx, d, []string{"am", "get-current-user"})
	user := strings.TrimSpace(string(out))
	n, parseErr := strconv.ParseUint(user, 10, 32)
	if err != nil || parseErr != nil || strconv.FormatUint(n, 10) != user {
		return "", errors.New("ANDROID_CURRENT_USER_UNCONFIRMED")
	}
	return user, nil
}

func (p *Provider) verifyOwnedInstallation(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device) error {
	installed := false
	for _, step := range r.Steps {
		if step.Kind == "install_commit" && step.State == "completed" {
			installed = true
		}
	}
	session := providers.BindingString(r, "installSessionId")
	if _, err := strconv.ParseUint(session, 10, 32); !installed || err != nil || !strings.HasPrefix(providers.BindingString(r, "installCommitReceipt"), "package-session-commit:"+session+":") {
		return errors.New("ANDROID_OWNED_MOBILE_INSTALL_RECEIPT_REQUIRED")
	}
	expectedHash := providers.Parameter(r, "artifactHash")
	if !hashSHA256.MatchString(expectedHash) || !hashSHA256.MatchString(providers.Parameter(r, "artifactSignerSha256")) {
		return errors.New("ANDROID_FROZEN_SIGNED_MOBILE_IDENTITY_REQUIRED")
	}
	user, err := p.currentUser(ctx, carrier)
	if err != nil || user != providers.BindingString(r, "androidUserId") {
		return errors.New("ANDROID_PREPARATION_USER_CHANGED_OR_UNCONFIRMED")
	}
	out, err := p.shell(ctx, carrier, []string{"pm", "path", "--user", user, "dev.vilox.mobile"})
	path := strings.TrimPrefix(strings.TrimSpace(string(out)), "package:")
	if err != nil || !installedAPKPath.MatchString(path) || strings.Contains(path, "/../") || strings.Contains(path, "/./") {
		return errors.New("ANDROID_INSTALLED_MOBILE_APK_UNCONFIRMED")
	}
	out, err = p.shell(ctx, carrier, []string{"sha256sum", path})
	parts := strings.Fields(string(out))
	if err != nil || len(parts) != 2 || parts[0] != expectedHash || parts[1] != path {
		return errors.New("ANDROID_INSTALLED_MOBILE_APK_CHANGED_OR_UNCONFIRMED")
	}
	return nil
}

func (p *Provider) verifyProcessCarrier(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device) error {
	serial := providers.BindingString(r, "androidSerial")
	if !hardwareSerial.MatchString(serial) || carrier.PlatformIdentityRef != "android:"+serial || carrier.PlatformIdentityRef != r.BaseDevice.PlatformIdentityRef || carrier.Platform != "android" {
		return errors.New("PREPARATION_CARRIER_IDENTITY_MISMATCH")
	}
	if err := p.verifyDeviceIdentity(ctx, carrier); err != nil {
		return err
	}
	boot, err := p.Boot(ctx, carrier)
	if err != nil || boot == "" || boot != providers.BindingString(r, "androidBootIdentity") {
		return errors.New("ANDROID_PREPARATION_BOOT_CHANGED_OR_UNCONFIRMED")
	}
	return p.verifyOwnedInstallation(ctx, r, carrier)
}

func (p *Provider) closeOwnedNativeProcess(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device) (string, error) {
	if err := p.verifyProcessCarrier(ctx, r, carrier); err != nil {
		return "", err
	}
	user := providers.BindingString(r, "androidUserId")
	out, err := p.shell(ctx, carrier, []string{"am", "force-stop", "--user", user, "dev.vilox.mobile"})
	if err != nil || strings.TrimSpace(string(out)) != "" {
		return "", errors.New("ANDROID_OWNED_MOBILE_STOP_UNCONFIRMED")
	}
	out, err = p.shell(ctx, carrier, []string{"ps", "-A", "-o", "PID,NAME"})
	if err != nil {
		return "", errors.New("ANDROID_OWNED_MOBILE_PROCESS_INVENTORY_UNAVAILABLE")
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) == 0 || strings.Join(strings.Fields(lines[0]), " ") != "PID NAME" {
		return "", errors.New("ANDROID_OWNED_MOBILE_PROCESS_INVENTORY_INVALID")
	}
	for _, line := range lines[1:] {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			return "", errors.New("ANDROID_OWNED_MOBILE_PROCESS_INVENTORY_INVALID")
		}
		if _, err := strconv.ParseUint(fields[0], 10, 32); err != nil {
			return "", errors.New("ANDROID_OWNED_MOBILE_PROCESS_INVENTORY_INVALID")
		}
		if fields[1] == "dev.vilox.mobile" || strings.HasPrefix(fields[1], "dev.vilox.mobile:") {
			return "", errors.New("ANDROID_OWNED_MOBILE_PROCESS_STILL_PRESENT")
		}
	}
	if err = p.verifyProcessCarrier(ctx, r, carrier); err != nil {
		return "", err
	}
	return "owned-android-mobile-process-closed:" + r.PreparationID, nil
}

func (p *Provider) ClosePreparationResourceVia(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, carrier contracts.Device) (string, error) {
	if resource.OwnerID != r.PreparationID || resource.DeviceID != r.DeviceID {
		return "", errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
	}
	if resource.Kind != "android_native_process" {
		return "", errors.New("PREPARATION_RESOURCE_CARRIER_UNSUPPORTED")
	}
	if err := providers.ValidatePreparationCarrier(r, carrier); err != nil {
		return "", err
	}
	return p.closeOwnedNativeProcess(ctx, r, carrier)
}
