package appsource

import (
	"context"
	"errors"
	"regexp"
	"strings"
)

var androidLauncherComponent = regexp.MustCompile(`^[A-Za-z0-9_.$]+$`)

// CanManuallyRelease establishes local producer closure only. It never proves
// that an unknown remote effect succeeded, failed or stopped. Inspectable
// platform transactions must use their transaction recovery instead.
func CanManuallyRelease(s Snapshot) bool {
	return s.Closed && !s.Alive && s.Journal.Binding.Spec.Retire == nil &&
		s.Journal.Result != nil && s.Journal.Result.Outcome == "unknown" &&
		len(s.Journal.Commands) > 0 && commandsClosed(s.Journal.Commands) &&
		(len(s.Journal.Transactions) == 0 || androidLauncherHasOnlyDeviceContext(s.Journal)) &&
		s.Journal.Installation == nil &&
		s.Retirement == nil && s.Resolution == nil && s.InstallationResolution == nil &&
		(s.Gate == "dispatched" || s.Gate == "closed")
}

func androidLauncherHasOnlyDeviceContext(j Journal) bool {
	spec := j.Binding.Spec
	if spec.Device.Platform != "android" || spec.Request.Action != "launch" ||
		len(j.Transactions) != 1 || len(j.Commands) != 1 {
		return false
	}
	// The context identifies the shell target. There is no remote installer
	// or other transaction to retire for this one-shot launch command.
	target := j.Transactions["android-device-context"]
	if len(target) != 5 || target["hardware"] == "" || target["hardware"] != spec.Device.PlatformIdentityRef ||
		target["boot"] == "" || target["boot"] != spec.Device.BootIdentity ||
		target["debugTarget"] == "" || target["debugTarget"] != spec.Device.DebugTarget ||
		!androidIdentityNumber.MatchString(target["userId"]) || !androidIdentityNumber.MatchString(target["transportId"]) {
		return false
	}
	c := j.Commands[0]
	if c.Number != 1 || len(c.Args) != 4 || c.Args[0] != "-t" ||
		c.Args[1] != target["transportId"] || c.Args[2] != "shell" {
		return false
	}
	prefix := "'am' 'start' '-W' '--user' '" + target["userId"] +
		"' '-a' 'android.intent.action.MAIN' '-c' 'android.intent.category.LAUNCHER' '-f' '0x10200000' '-n' '" +
		spec.Request.AppID + "/"
	component, ok := strings.CutPrefix(c.Args[3], prefix)
	return ok && strings.HasSuffix(component, "'") && androidLauncherComponent.MatchString(strings.TrimSuffix(component, "'"))
}

// CloseForManualRelease closes only the gate of an already exited source.
// Authority must durably record the operator's decision before calling this.
// The original journal and unknown result remain unchanged.
func (m *Manager) CloseForManualRelease(ctx context.Context, b Binding) (Snapshot, error) {
	s, err := m.Inspect(ctx, b)
	if err != nil {
		return s, err
	}
	if !CanManuallyRelease(s) {
		return s, errors.New("APP_MANUAL_RELEASE_SOURCE_NOT_CLOSED")
	}
	dir, err := m.directory(b.Spec)
	if err != nil {
		return s, err
	}
	if err = withGate(ctx, dir, func(string) (string, error) { return "closed", nil }); err != nil {
		return s, err
	}
	return m.Inspect(ctx, b)
}
