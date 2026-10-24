package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"strconv"
	"strings"
)

func (p *Provider) currentUser(ctx context.Context, transport *lifecycleTransport) (string, error) {
	out, err := transport.shell(ctx, []string{"am", "get-current-user"})
	user := strings.TrimSpace(string(out))
	n, parseErr := strconv.ParseUint(user, 10, 32)
	if err != nil || parseErr != nil || strconv.FormatUint(n, 10) != user {
		return "", errors.New("ANDROID_CURRENT_USER_UNCONFIRMED")
	}
	return user, nil
}

func (p *Provider) verifyOwnedInstallation(ctx context.Context, r contracts.PreparationRecord, transport *lifecycleTransport) error {
	installed, verified := false, false
	for _, step := range r.Steps {
		if step.Kind == "install_commit" && step.State == "completed" {
			installed = true
		}
		if step.Kind == "verify_installation" && step.State == "completed" {
			verified = providers.BindingString(r, "installedArtifactHash") == providers.Parameter(r, "artifactHash")
		}
	}
	session := providers.BindingString(r, "installSessionId")
	_, sessionErr := strconv.ParseUint(session, 10, 32)
	installed = installed && sessionErr == nil && strings.HasPrefix(providers.BindingString(r, "installCommitReceipt"), "package-session-commit:"+session+":")
	if !installed && !verified {
		return errors.New("ANDROID_OWNED_MOBILE_INSTALL_RECEIPT_REQUIRED")
	}
	return verifyMobileArtifact(ctx, r, transport)
}

func (p *Provider) verifyProcessCarrier(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device) (*lifecycleTransport, error) {
	if carrier.PlatformIdentityRef != r.BaseDevice.PlatformIdentityRef || carrier.Platform != "android" || carrier.Kind != r.BaseDevice.Kind || carrier.DebugTarget != r.BaseDevice.DebugTarget {
		return nil, errors.New("PREPARATION_CARRIER_IDENTITY_MISMATCH")
	}
	transport, err := p.cleanupPreparationTransport(ctx, r)
	if err != nil {
		return nil, err
	}
	if err := p.verifyOwnedInstallation(ctx, r, transport); err != nil {
		return nil, err
	}
	return transport, nil
}

func (p *Provider) closeOwnedNativeProcess(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device) (string, error) {
	transport, err := p.verifyProcessCarrier(ctx, r, carrier)
	if err != nil {
		return "", err
	}
	if transport.id != providers.BindingString(r, "androidTransportId") {
		// The same APK may have been configured by another controller. A
		// replacement carrier may stop only the recorded bootstrap owner.
		// Query before stopping: resolving its ContentProvider can start Mobile.
		owned := false
		for _, step := range r.Steps {
			owned = owned || step.Kind == "bootstrap" && step.State == "completed"
		}
		expected := providers.BindingString(r, "bootstrapHash")
		if !owned || !hashSHA256.MatchString(expected) {
			return "", errors.New("ANDROID_OWNED_MOBILE_BOOTSTRAP_REQUIRED")
		}
		out, err := transport.shell(ctx, []string{"content", "query", "--uri", "content://dev.vilox.mobile.bootstrap/commit"})
		if err != nil || strings.TrimSpace(string(out)) != "Row: 0 hash="+expected {
			return "", errors.New("ANDROID_OWNED_MOBILE_BOOTSTRAP_CHANGED_OR_UNCONFIRMED")
		}
		if err := transport.verify(ctx); err != nil {
			return "", err
		}
		if user, err := p.currentUser(ctx, transport); err != nil || user != providers.BindingString(r, "androidUserId") {
			return "", errors.New("ANDROID_PREPARATION_USER_CHANGED_OR_UNCONFIRMED")
		}
	}
	user := providers.BindingString(r, "androidUserId")
	out, err := transport.shell(ctx, []string{"am", "force-stop", "--user", user, "dev.vilox.mobile"})
	if err != nil || strings.TrimSpace(string(out)) != "" {
		return "", errors.New("ANDROID_OWNED_MOBILE_STOP_UNCONFIRMED")
	}
	out, err = transport.shell(ctx, []string{"ps", "-A", "-o", "PID,NAME"})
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
	// Finish on the carrier that performed the stop, never select a second
	// replacement while assembling this closure proof.
	if err := transport.verify(ctx); err != nil {
		return "", err
	}
	if user, err := p.currentUser(ctx, transport); err != nil || user != providers.BindingString(r, "androidUserId") {
		return "", errors.New("ANDROID_PREPARATION_USER_CHANGED_OR_UNCONFIRMED")
	}
	if err := p.verifyOwnedInstallation(ctx, r, transport); err != nil {
		return "", err
	}
	return "owned-android-mobile-process-closed:" + r.PreparationID, nil
}

// Reboot recovery is observation only. If the old transport is gone, a newly
// pinned carrier may prove the same hardware has a different boot and no Mobile
// process. It never becomes the carrier for normal cleanup or further steps.
func (p *Provider) processClosedAfterBoot(ctx context.Context, r contracts.PreparationRecord) (string, bool, error) {
	if providers.BindingString(r, "platformIdentityRef") != r.BaseDevice.PlatformIdentityRef {
		return "", false, errors.New("ANDROID_PREPARATION_HARDWARE_BINDING_REQUIRED")
	}
	transport, err := p.preparationTransport(r)
	if err == nil {
		transport.boot = ""
		err = transport.verify(ctx)
	}
	if err != nil {
		observed := r.BaseDevice
		observed.BootIdentity = ""
		transport, err = p.pinLifecycleTransport(ctx, observed)
		if err != nil {
			return "", false, err
		}
	}
	return providers.VerifyProcessClosedAfterBoot(ctx, providers.BindingString(r, "androidBootIdentity"),
		func(ctx context.Context) (string, error) {
			if err := transport.verify(ctx); err != nil {
				return "", err
			}
			return transportBoot(ctx, transport)
		},
		func(ctx context.Context) ([]byte, error) {
			return transport.shell(ctx, []string{"ps", "-A", "-o", "PID,NAME"})
		})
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
