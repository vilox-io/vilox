package android

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/providers"
)

func (p *Provider) PlanExecutorReplacement(ctx context.Context, r contracts.PreparationRecord, id string) (providers.ExecutorReplacementScope, error) {
	var s providers.ExecutorReplacementScope
	if r.BaseDevice.Platform != "android" || r.DeviceID != r.BaseDevice.DeviceID || id == "" {
		return s, errors.New("EXECUTOR_REPLACEMENT_SCOPE_INVALID")
	}
	t, err := p.pinLifecycleTransport(ctx, r.BaseDevice)
	if err != nil {
		return s, err
	}
	user, err := p.currentUser(ctx, t)
	if err != nil || user != providers.BindingString(r, "androidUserId") {
		return s, errors.New("ANDROID_PREPARATION_USER_CHANGED_OR_UNCONFIRMED")
	}
	boot, err := transportBoot(ctx, t)
	if err != nil {
		return s, err
	}
	if err = t.verify(ctx); err != nil {
		return s, err
	}
	return providers.ExecutorReplacementScope{Device: r.BaseDevice, PreparationID: r.PreparationID, ReplacementID: id, Hardware: t.identity, Boot: boot, UserID: user, TransportID: t.id, PackageID: "dev.vilox.mobile"}, nil
}

func replacementDigest(s providers.ExecutorReplacementScope) string {
	raw, _ := json.Marshal(s)
	return digest.Hash(raw)
}
func replacementDirectory(s providers.ExecutorReplacementScope) string {
	return "/data/local/tmp/vilox-executor-replacement-" + replacementDigest(s)
}
func (p *Provider) replacementTransport(ctx context.Context, s providers.ExecutorReplacementScope) (*lifecycleTransport, error) {
	if s.Device.Platform != "android" || s.Hardware != s.Device.PlatformIdentityRef || s.PackageID != "dev.vilox.mobile" || s.ReplacementID == "" || s.PreparationID == "" || !bootUUID.MatchString(s.Boot) || !canonicalDecimal(s.UserID, 32, false) {
		return nil, errors.New("EXECUTOR_REPLACEMENT_SCOPE_INVALID")
	}
	t, err := p.pinTransport(ctx, s.Device, s.Boot)
	if err != nil {
		return nil, err
	}
	user, err := p.currentUser(ctx, t)
	if err != nil || user != s.UserID {
		return nil, errors.New("ANDROID_PREPARATION_USER_CHANGED_OR_UNCONFIRMED")
	}
	return t, nil
}

// One platform transaction, with an immutable on-device receipt for a lost ADB
// response. mkdir is an effect gate: this transaction is never started twice.
func replacementScript(s providers.ExecutorReplacementScope) string {
	dir, owner := shellWord(replacementDirectory(s)), shellWord(replacementDigest(s))
	guard := "[ \"$(cat /proc/sys/kernel/random/boot_id)\" = " + shellWord(s.Boot) + " ] && [ \"$(am get-current-user)\" = " + shellWord(s.UserID) + " ] || exit 71\n"
	return "umask 077\n" + guard + "mkdir " + dir + " || exit 72\ncd " + dir + " || exit 73\nprintf '%s' " + owner + " > owner\n" +
		guard + "am force-stop --user " + shellWord(s.UserID) + " dev.vilox.mobile > stop.out 2>&1\nstop=$?\n" +
		"if [ \"$stop\" = 0 ] && [ ! -s stop.out ]; then\n" + guard + "pm uninstall --user " + shellWord(s.UserID) + " dev.vilox.mobile > uninstall.out 2>&1\nuninstall=$?\nelse\nuninstall=125\n: > uninstall.out\nfi\n" +
		guard + "printf '{\"owner\":\"%s\",\"stopExit\":%s,\"uninstallExit\":%s,\"stopOutput\":\"' " + owner + " \"$stop\" \"$uninstall\" > done.tmp\n" +
		"base64 < stop.out | tr -d '\\n' >> done.tmp\nprintf '\",\"uninstallOutput\":\"' >> done.tmp\nbase64 < uninstall.out | tr -d '\\n' >> done.tmp\nprintf '\"}\\n' >> done.tmp\nmv done.tmp done\ncat done\n"
}

type replacementReceipt struct {
	Owner           string `json:"owner"`
	StopExit        int    `json:"stopExit"`
	UninstallExit   int    `json:"uninstallExit"`
	StopOutput      string `json:"stopOutput"`
	UninstallOutput string `json:"uninstallOutput"`
}

func parseReplacementReceipt(raw []byte, s providers.ExecutorReplacementScope) (providers.ExecutorRetirement, error) {
	var r replacementReceipt
	if len(raw) == 0 || len(raw) > 64<<10 || contracts.DecodeJSON(raw, &r) != nil || r.Owner != replacementDigest(s) {
		return providers.ExecutorRetirement{}, errors.New("EXECUTOR_RETIREMENT_RECEIPT_UNCONFIRMED")
	}
	stop, err := base64.StdEncoding.DecodeString(r.StopOutput)
	if err != nil {
		return providers.ExecutorRetirement{}, err
	}
	uninstall, err := base64.StdEncoding.DecodeString(r.UninstallOutput)
	if err != nil {
		return providers.ExecutorRetirement{}, err
	}
	if r.StopExit != 0 || len(stop) != 0 {
		return providers.ExecutorRetirement{Terminal: true, ErrorCode: "ANDROID_EXECUTOR_FORCE_STOP_FAILED"}, nil
	}
	// AOSP PackageManagerShellCommand distinguishes its synchronous uninstall
	// callback from the exact per-user no-op. Neither is a native input result.
	// https://android.googlesource.com/platform/frameworks/base/+/refs/heads/main/services/core/java/com/android/server/pm/PackageManagerShellCommand.java
	outcome := "uninstalled"
	if r.UninstallExit == 1 && strings.TrimSpace(string(uninstall)) == "Failure [not installed for "+s.UserID+"]" {
		outcome = "already_absent"
	} else if r.UninstallExit != 0 || strings.TrimSpace(string(uninstall)) != "Success" {
		return providers.ExecutorRetirement{Terminal: true, ErrorCode: "ANDROID_EXECUTOR_UNINSTALL_FAILED"}, nil
	}
	return providers.ExecutorRetirement{Terminal: true, Proof: fmt.Sprintf("android-executor-package-retired:%s:%s", outcome, digest.Hash(raw))}, nil
}
func (p *Provider) RetireExecutor(ctx context.Context, s providers.ExecutorReplacementScope) (providers.ExecutorRetirement, error) {
	t, err := p.replacementTransport(ctx, s)
	if err != nil {
		return providers.ExecutorRetirement{}, providers.RejectApp(err)
	}
	raw, err := t.run(ctx, []string{"shell", replacementScript(s)}, 0)
	if err != nil {
		return providers.ExecutorRetirement{}, errors.Join(errors.New("EXECUTOR_RETIREMENT_UNCONFIRMED"), err)
	}
	return parseReplacementReceipt(raw, s)
}
func (p *Provider) InspectExecutorRetirement(ctx context.Context, s providers.ExecutorReplacementScope) (providers.ExecutorRetirement, error) {
	t, err := p.replacementTransport(ctx, s)
	if err != nil {
		return providers.ExecutorRetirement{}, err
	}
	raw, err := t.shell(ctx, []string{"cat", replacementDirectory(s) + "/done"})
	if err != nil {
		return providers.ExecutorRetirement{}, errors.Join(errors.New("EXECUTOR_RETIREMENT_UNCONFIRMED"), err)
	}
	return parseReplacementReceipt(raw, s)
}
