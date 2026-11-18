package android

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path"
	"strconv"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

var errNativeProcessFrozen = errors.New("ANDROID_NATIVE_PROCESS_FROZEN")

// This is the process that published the original preparation's listener, not
// whichever process currently shares the package name or Android UID.
type nativeProcessIdentity struct {
	PreparationID, DeviceID, PlatformIdentityRef, BootIdentity string
	UserID, UID, PID, StartTicks, SessionID, Endpoint          string
}

func (p *Provider) nativeProcessIdentity(ctx context.Context, r contracts.PreparationRecord, transport *lifecycleTransport, pid, endpoint string) (nativeProcessIdentity, error) {
	var intent nativeProcessOwner
	if err := readNativeReceipt(p.nativeReceiptPath(r, "intent"), &intent); err != nil || intent != nativeOwner(r) {
		return nativeProcessIdentity{}, errors.New("ANDROID_NATIVE_PROCESS_OWNER_UNCONFIRMED")
	}
	process := nativeProcessIdentity{PreparationID: r.PreparationID, DeviceID: r.DeviceID,
		PlatformIdentityRef: r.BaseDevice.PlatformIdentityRef, BootIdentity: intent.BootIdentity,
		UserID: intent.UserID, PID: pid, Endpoint: endpoint}
	verified := *transport
	verified.boot = process.BootIdentity
	if err := p.verifyNativeReadScope(ctx, r, &verified); err != nil {
		return process, err
	}
	inventory, err := nativeProcessInventory(ctx, &verified)
	if err != nil {
		return process, err
	}
	user, err := strconv.ParseUint(process.UserID, 10, 32)
	if err != nil {
		return process, errors.New("ANDROID_NATIVE_PROCESS_USER_UNCONFIRMED")
	}
	for _, item := range inventory {
		uid, _ := strconv.ParseUint(item.uid, 10, 32)
		if item.pid == pid && item.name == "dev.vilox.mobile" && uid/100000 == user {
			process.UID = item.uid
		}
	}
	if process.UID == "" {
		return process, errors.New("ANDROID_NATIVE_PROCESS_IDENTITY_UNCONFIRMED")
	}
	raw, err := verified.shell(ctx, []string{"cat", "/proc/" + pid + "/stat"})
	if err != nil {
		return process, err
	}
	process.StartTicks, err = sourceProcessBirth(raw, pid)
	if err != nil {
		return process, err
	}
	return process, p.verifyNativeProcess(ctx, r, &verified, process)
}

func inheritedNativeProcess(r contracts.PreparationRecord) (nativeProcessIdentity, error) {
	var process nativeProcessIdentity
	raw, err := json.Marshal(r.BindingProof["androidNativeProcess"])
	if err != nil || contracts.DecodeJSON(raw, &process) != nil ||
		process.PreparationID == "" || process.PreparationID != providers.BindingString(r, "configurationPreparationId") ||
		process.DeviceID != r.DeviceID || process.PlatformIdentityRef != r.BaseDevice.PlatformIdentityRef ||
		process.BootIdentity != providers.BindingString(r, "androidNativeBootIdentity") || !bootUUID.MatchString(process.BootIdentity) ||
		process.UserID != providers.BindingString(r, "androidUserId") || !canonicalDecimal(process.UserID, 32, false) ||
		!canonicalDecimal(process.PID, 32, true) || !canonicalDecimal(process.UID, 32, true) || !canonicalDecimal(process.StartTicks, 64, true) ||
		process.SessionID == "" || process.SessionID != r.BaseDevice.SessionID || process.SessionID != providers.BindingString(r, "sessionId") ||
		process.Endpoint != providers.BindingString(r, "endpoint") {
		return process, errors.New("ANDROID_NATIVE_PROCESS_BINDING_UNCONFIRMED")
	}
	uid, _ := strconv.ParseUint(process.UID, 10, 32)
	user, _ := strconv.ParseUint(process.UserID, 10, 32)
	if _, err := nativeServiceURL(process.Endpoint); err != nil || uid/100000 != user {
		return process, errors.New("ANDROID_NATIVE_PROCESS_BINDING_UNCONFIRMED")
	}
	return process, nil
}

func (p *Provider) verifyNativeProcess(ctx context.Context, r contracts.PreparationRecord, transport *lifecycleTransport, process nativeProcessIdentity) error {
	if process.DeviceID != r.DeviceID || process.PlatformIdentityRef != transport.identity ||
		process.BootIdentity != providers.BindingString(r, "androidNativeBootIdentity") || !bootUUID.MatchString(process.BootIdentity) ||
		process.UserID != providers.BindingString(r, "androidUserId") || !canonicalDecimal(process.PID, 32, true) || !canonicalDecimal(process.StartTicks, 64, true) {
		return errors.New("ANDROID_NATIVE_PROCESS_BINDING_UNCONFIRMED")
	}
	verified := *transport
	verified.boot = process.BootIdentity
	if err := p.verifyNativeReadScope(ctx, r, &verified); err != nil {
		return err
	}
	return readNativeProcessBirth(ctx, &verified, process)
}

// The caller has already validated the process binding and verified the
// carrier's hardware, boot and Android user for this observation.
func readNativeProcessBirth(ctx context.Context, verified *lifecycleTransport, process nativeProcessIdentity) error {
	raw, err := verified.shell(ctx, []string{"cat", "/proc/" + process.PID + "/stat"})
	if err != nil {
		return err
	}
	birth, err := sourceProcessBirth(raw, process.PID)
	if err != nil || birth != process.StartTicks {
		return errors.New("ANDROID_NATIVE_PROCESS_IDENTITY_CHANGED_OR_UNCONFIRMED")
	}
	return nil
}

// A failed diagnostic is not evidence of a frozen process. Keep the original
// hello failure and readiness lifetime; retain the diagnostic cause in the log.
func nativeProcessDiagnosisUnavailable(ctx context.Context, r contracts.PreparationRecord, cause error) error {
	slog.WarnContext(ctx, "Native preparation process health unconfirmed", "deviceId", r.DeviceID, "preparationId", r.PreparationID, "causes", providers.FailureCauses(cause))
	return nil
}

func (p *Provider) diagnoseNativeProcess(ctx context.Context, r contracts.PreparationRecord, transport *lifecycleTransport, process nativeProcessIdentity, cause error) error {
	frozen, err := p.observeNativeProcessFrozen(ctx, r, transport, process)
	if err != nil {
		return nativeProcessDiagnosisUnavailable(ctx, r, err)
	}
	if !frozen {
		return nil
	}
	slog.WarnContext(ctx, "Native preparation process is frozen", "deviceId", r.DeviceID, "preparationId", r.PreparationID,
		"sourcePreparationId", process.PreparationID, "sessionId", process.SessionID, "pid", process.PID, "uid", process.UID, "startTicks", process.StartTicks)
	return &providers.PrepareError{Code: errNativeProcessFrozen.Error(), Cause: errors.Join(cause, errNativeProcessFrozen)}
}

// Both identity checks must succeed before the sampled freezer state is usable.
func (p *Provider) observeNativeProcessFrozen(ctx context.Context, r contracts.PreparationRecord, transport *lifecycleTransport, process nativeProcessIdentity) (bool, error) {
	if err := p.verifyNativeProcess(ctx, r, transport, process); err != nil {
		return false, err
	}
	cgroups, err := transport.shell(ctx, []string{"cat", "/proc/" + process.PID + "/cgroup"})
	if err != nil {
		return false, err
	}
	mounts, err := transport.shell(ctx, []string{"cat", "/proc/self/mountinfo"})
	if err != nil {
		return false, err
	}
	eventsPath, err := nativeCgroupEventsPath(cgroups, mounts)
	if err != nil {
		return false, err
	}
	events, err := transport.shell(ctx, []string{"cat", eventsPath})
	if err != nil {
		return false, err
	}
	frozen, seen := false, false
	for _, line := range strings.Split(strings.TrimSpace(string(events)), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "frozen" {
			if seen || fields[1] != "0" && fields[1] != "1" {
				return false, errors.New("ANDROID_NATIVE_PROCESS_FREEZER_STATE_INVALID")
			}
			frozen, seen = fields[1] == "1", true
		}
	}
	if !seen {
		return false, errors.New("ANDROID_NATIVE_PROCESS_FREEZER_STATE_UNAVAILABLE")
	}
	currentGroups, err := transport.shell(ctx, []string{"cat", "/proc/" + process.PID + "/cgroup"})
	if err != nil || string(currentGroups) != string(cgroups) {
		return false, errors.Join(errors.New("ANDROID_NATIVE_PROCESS_CGROUP_CHANGED_OR_UNCONFIRMED"), err)
	}
	if err := p.verifyNativeProcess(ctx, r, transport, process); err != nil {
		return false, err
	}
	return frozen, nil
}

// Resolve the unified cgroup through its actual filesystem mount. Cgroup v1,
// partial mounts and unreadable kernel state do not establish freezer status.
func nativeCgroupEventsPath(cgroups, mounts []byte) (string, error) {
	group, mount := "", ""
	for _, line := range strings.Split(strings.TrimSpace(string(cgroups)), "\n") {
		fields := strings.SplitN(line, ":", 3)
		if len(fields) == 3 && fields[0] == "0" && fields[1] == "" {
			if group != "" || !path.IsAbs(fields[2]) || path.Clean(fields[2]) != fields[2] {
				return "", errors.New("ANDROID_NATIVE_PROCESS_CGROUP_INVALID")
			}
			group = fields[2]
		}
	}
	unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	for _, line := range strings.Split(strings.TrimSpace(string(mounts)), "\n") {
		before, after, ok := strings.Cut(line, " - ")
		fields, filesystem := strings.Fields(before), strings.Fields(after)
		if ok && len(fields) >= 6 && len(filesystem) >= 3 && filesystem[0] == "cgroup2" && fields[3] == "/" {
			point := unescape.Replace(fields[4])
			if mount != "" || !path.IsAbs(point) || path.Clean(point) != point {
				return "", errors.New("ANDROID_NATIVE_PROCESS_CGROUP_MOUNT_INVALID")
			}
			mount = point
		}
	}
	if group == "" || mount == "" {
		return "", errors.New("ANDROID_NATIVE_PROCESS_CGROUP_UNAVAILABLE")
	}
	return path.Join(mount, group, "cgroup.events"), nil
}
